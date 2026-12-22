package graphqlapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/google/uuid"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vikstrous/dataloadgen"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/graphql/modelo"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// esperaLote: cuánto junta claves cada DataLoader antes de consultar. Las
// listas y _entities no dependen de esta espera: su resolver precarga el lote
// completo (cargador.precargar); la espera solo agrupa lo que gqlgen pide en
// paralelo fuera de ellas (R233).
var esperaLote = 3 * time.Millisecond

// cargador: DataLoader con su lectura por lotes, para poder precargarlo.
type cargador[K comparable, V any] struct {
	dl    *dataloadgen.Loader[K, V]
	leer  func(context.Context, []K) ([]V, error)
	clave func(V) K
}

func nuevoCargador[K comparable, V any](leer func(context.Context, []K) ([]V, error), clave func(V) K) cargador[K, V] {
	return cargador[K, V]{leer: leer, clave: clave, dl: dataloadgen.NewMappedLoader(
		func(ctx context.Context, ks []K) (map[K]V, error) {
			vs, err := leer(ctx, ks)
			if err != nil {
				return nil, err
			}
			m := make(map[K]V, len(vs))
			for _, v := range vs {
				m[clave(v)] = v
			}
			return m, nil
		}, dataloadgen.WithWait(esperaLote))}
}

// uno carga una clave; nil si no existe en el tenant.
func (c cargador[K, V]) uno(ctx context.Context, k K) (*V, error) {
	v, err := c.dl.Load(ctx, k)
	switch {
	case errors.Is(err, dataloadgen.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return &v, nil
}

// referido: como uno, para una clave foránea. Si no existe es un error
// interno (las FK de la BD lo impiden).
func (c cargador[K, V]) referido(ctx context.Context, k K) (*V, error) {
	v, err := c.uno(ctx, k)
	if err == nil && v == nil {
		return nil, fmt.Errorf("graphql: %T %v no existe", v, k)
	}
	return v, err
}

// varios lee las claves en una sola consulta y las deja en el caché.
func (c cargador[K, V]) varios(ctx context.Context, ks []K) (map[K]V, error) {
	unicas := make([]K, 0, len(ks))
	vistas := make(map[K]bool, len(ks))
	for _, k := range ks {
		if !vistas[k] {
			vistas[k] = true
			unicas = append(unicas, k)
		}
	}
	if len(unicas) == 0 {
		return nil, nil
	}
	vs, err := c.leer(ctx, unicas)
	if err != nil {
		return nil, err
	}
	out := make(map[K]V, len(vs))
	for _, v := range vs {
		k := c.clave(v)
		out[k] = v
		c.dl.Prime(k, v)
	}
	return out, nil
}

// precargar: varios sin resultado. Si falla, el resolver del campo vuelve a
// pedir la clave e informa el error.
func (c cargador[K, V]) precargar(ctx context.Context, ks []K) { _, _ = c.varios(ctx, ks) }

// cargadores: DataLoader por petición. El caché dura lo que la petición; el
// tenant es el de su contexto (ADR-005).
type cargadores struct {
	productos      cargador[uuid.UUID, dominio.Producto]
	unidadesVenta  cargador[uuid.UUID, aplicacion.UnidadVenta]
	categorias     cargador[uuid.UUID, dominio.Maestro]
	marcas         cargador[uuid.UUID, dominio.Maestro]
	presentaciones cargador[uuid.UUID, dominio.Maestro]
	unidadesMedida cargador[uuid.UUID, dominio.UnidadMedida]
	afectaciones   cargador[string, dominio.AfectacionIgv]
}

func nuevosCargadores(l aplicacion.Lecturas) *cargadores {
	maestros := func(tipo dominio.TipoMaestro) cargador[uuid.UUID, dominio.Maestro] {
		return nuevoCargador(func(ctx context.Context, ids []uuid.UUID) ([]dominio.Maestro, error) {
			return l.MaestrosPorID(ctx, tipo, ids)
		}, func(m dominio.Maestro) uuid.UUID { return m.ID })
	}
	return &cargadores{
		productos:      nuevoCargador(l.ProductosPorID, func(p dominio.Producto) uuid.UUID { return p.ID }),
		unidadesVenta:  nuevoCargador(l.UnidadesVentaPorID, func(u aplicacion.UnidadVenta) uuid.UUID { return u.ID }),
		categorias:     maestros(dominio.Categoria),
		marcas:         maestros(dominio.Marca),
		presentaciones: maestros(dominio.Presentacion),
		unidadesMedida: nuevoCargador(l.UnidadesMedidaPorID, func(u dominio.UnidadMedida) uuid.UUID { return u.ID }),
		// El catálogo 07 tiene 19 códigos: se lee entero.
		afectaciones: nuevoCargador(func(ctx context.Context, _ []string) ([]dominio.AfectacionIgv, error) {
			return l.AfectacionesIgv(ctx)
		}, func(a dominio.AfectacionIgv) string { return a.Codigo }),
	}
}

type claveCargadores struct{}

// conCargadores pone DataLoader nuevos en el contexto de cada petición.
func conCargadores(l aplicacion.Lecturas, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), claveCargadores{}, nuevosCargadores(l))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func cargadoresDe(ctx context.Context) *cargadores {
	c, _ := ctx.Value(claveCargadores{}).(*cargadores)
	return c
}

// porIDs lee entidades por id de texto con una sola consulta y devuelve una
// por id, en su orden; nil si no existe en el tenant o el id no es un UUID.
func porIDs[V any](ctx context.Context, c cargador[uuid.UUID, V], ids []string) ([]*V, error) {
	claves := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if u, err := uuid.Parse(id); err == nil {
			claves = append(claves, u)
		}
	}
	vs, err := c.varios(ctx, claves)
	if err != nil {
		return nil, err
	}
	out := make([]*V, len(ids))
	for i, id := range ids {
		if u, err := uuid.Parse(id); err == nil {
			if v, ok := vs[u]; ok {
				out[i] = &v
			}
		}
	}
	return out, nil
}

// paso de una ruta de la consulta: un campo y el tipo del objeto que lo
// contiene (para los fragmentos "... on Tipo").
type paso struct{ tipo, campo string }

// pedido informa si la selección del campo actual incluye la ruta. Evita
// precargar lo que la consulta no pide.
func pedido(ctx context.Context, ruta ...paso) bool {
	fc := graphql.GetFieldContext(ctx)
	if fc == nil || !graphql.HasOperationContext(ctx) {
		return false
	}
	oc := graphql.GetOperationContext(ctx)
	sel := fc.Field.Selections
	for _, p := range ruta {
		var sig ast.SelectionSet
		hay := false
		for _, f := range graphql.CollectFields(oc, sel, []string{p.tipo}) {
			if f.Name == p.campo {
				sig, hay = append(sig, f.Selections...), true
			}
		}
		if !hay {
			return false
		}
		sel = sig
	}
	return true
}

func mas(ruta []paso, p ...paso) []paso { return append(ruta[:len(ruta):len(ruta)], p...) }

// tareas en paralelo: cada lote usa su propia conexión. Un pánico no tumba el
// proceso; el resolver del campo vuelve a pedir la clave.
type tareas struct{ wg sync.WaitGroup }

func (t *tareas) si(ctx context.Context, hacer bool, fn func()) {
	if !hacer {
		return
	}
	t.wg.Go(func() {
		defer func() {
			if p := recover(); p != nil {
				slog.ErrorContext(ctx, "pánico en una precarga", slog.Any("panico", p))
			}
		}()
		fn()
	})
}

// precargarProductos carga, en un lote por tipo, lo que la consulta pide de
// una lista de productos. ruta: dónde están dentro del campo actual.
func precargarProductos(ctx context.Context, ps []*modelo.Producto, ruta ...paso) {
	c := cargadoresDe(ctx)
	var categorias, marcas, presentaciones, medidas []uuid.UUID
	var afectaciones []string
	for _, p := range ps {
		if p == nil {
			continue
		}
		c.productos.dl.Prime(p.ID, p.Producto)
		categorias = append(categorias, p.CategoriaID)
		afectaciones = append(afectaciones, p.AfectacionIgv)
		if p.MarcaID != nil {
			marcas = append(marcas, *p.MarcaID)
		}
		if p.PresentacionID != nil {
			presentaciones = append(presentaciones, *p.PresentacionID)
		}
		for _, u := range p.Unidades {
			medidas = append(medidas, u.UnidadMedidaID)
		}
	}
	pide := func(campo string) bool { return pedido(ctx, mas(ruta, paso{"Producto", campo})...) }
	pideMedida := func(campo string) bool {
		return pedido(ctx, mas(ruta, paso{"Producto", campo}, paso{"ProductoUnidad", "unidadMedida"})...)
	}
	var t tareas
	t.si(ctx, pide("categoria"), func() { c.categorias.precargar(ctx, categorias) })
	t.si(ctx, pide("marca"), func() { c.marcas.precargar(ctx, marcas) })
	t.si(ctx, pide("presentacion"), func() { c.presentaciones.precargar(ctx, presentaciones) })
	t.si(ctx, pide("afectacionIgv"), func() { c.afectaciones.precargar(ctx, afectaciones) })
	t.si(ctx, pideMedida("unidades") || pideMedida("unidadBase"), func() { c.unidadesMedida.precargar(ctx, medidas) })
	t.wg.Wait()
}

// precargarUnidades: igual, para las unidades de venta que son el campo actual
// (_entities, productoPorCodigoBarras).
func precargarUnidades(ctx context.Context, us []*modelo.ProductoUnidad) {
	c := cargadoresDe(ctx)
	var medidas, productos []uuid.UUID
	for _, u := range us {
		if u != nil {
			medidas = append(medidas, u.UnidadMedidaID)
			productos = append(productos, u.ProductoID)
		}
	}
	producto := paso{"ProductoUnidad", "producto"}
	var t tareas
	t.si(ctx, pedido(ctx, paso{"ProductoUnidad", "unidadMedida"}), func() { c.unidadesMedida.precargar(ctx, medidas) })
	t.si(ctx, pedido(ctx, producto), func() {
		vs, err := c.productos.varios(ctx, productos)
		if err != nil {
			return
		}
		ps := make([]*modelo.Producto, 0, len(vs))
		for _, p := range vs {
			ps = append(ps, &modelo.Producto{Producto: p})
		}
		precargarProductos(ctx, ps, producto)
	})
	t.wg.Wait()
}
