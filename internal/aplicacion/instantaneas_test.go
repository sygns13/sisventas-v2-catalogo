package aplicacion

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// catalogos es un doble de Instantaneas: el catálogo de cada tenant.
type catalogos struct {
	orden   []uuid.UUID
	de      map[uuid.UUID]*catalogoMem
	eventos []Evento
	abierta bool // hay una transacción en curso
	fallar  string
}

type catalogoMem struct {
	c         *catalogos
	maestros  []dominio.Maestro
	unidades  []dominio.UnidadMedida
	productos []dominio.Producto // en orden de id
	nuevos    []Evento
}

func (c *catalogos) agregar(m *catalogoMem) uuid.UUID {
	id := uuid.New()
	m.c = c
	if c.de == nil {
		c.de = map[uuid.UUID]*catalogoMem{}
	}
	c.de[id] = m
	c.orden = append(c.orden, id)
	return id
}

func (c *catalogos) Tenants(context.Context) ([]uuid.UUID, error) {
	if c.fallar == "tenants" {
		return nil, errBD
	}
	return c.orden, nil
}

func (c *catalogos) EnInstantanea(ctx context.Context, fn func(tx TxInstantanea) error) error {
	tid, _ := tenant.From(ctx)
	m := c.de[tid]
	if m == nil {
		m = &catalogoMem{c: c}
	}
	m.nuevos, c.abierta = nil, true
	defer func() { c.abierta = false }()
	if err := fn(m); err != nil {
		return err
	}
	c.eventos = append(c.eventos, m.nuevos...)
	return nil
}

func (m *catalogoMem) f(metodo string) error {
	if m.c.fallar == metodo {
		return errBD
	}
	return nil
}

func (m *catalogoMem) Productos(_ context.Context, ids []uuid.UUID) (out []dominio.Producto, err error) {
	for _, p := range m.productos {
		if slices.Contains(ids, p.ID) {
			out = append(out, p)
		}
	}
	return out, m.f("productos")
}

func (m *catalogoMem) ProductosDesde(_ context.Context, desde uuid.UUID, limite int) (out []dominio.Producto, err error) {
	for _, p := range m.productos {
		if bytes.Compare(p.ID[:], desde[:]) > 0 && len(out) < limite {
			out = append(out, p)
		}
	}
	return out, m.f("desde")
}

func (m *catalogoMem) TodosLosMaestros(_ context.Context, tipo dominio.TipoMaestro) (out []dominio.Maestro, err error) {
	for _, v := range m.maestros {
		if v.Tipo == tipo {
			out = append(out, v)
		}
	}
	return out, m.f("maestros")
}

func (m *catalogoMem) TodasLasUnidades(context.Context) ([]dominio.UnidadMedida, error) {
	return m.unidades, m.f("unidades")
}

func (m *catalogoMem) Publicar(_ context.Context, evs ...Evento) error {
	m.nuevos = append(m.nuevos, evs...)
	return m.f("publicar")
}

// productosDe: n productos en orden de id, con una descripción de largo dado.
func productosDe(n, largo int) []dominio.Producto {
	d := strings.Repeat("x", largo)
	out := make([]dominio.Producto, n)
	for i := range out {
		out[i] = dominio.Producto{ID: uuid.Must(uuid.NewV7()), Codigo: "P", Descripcion: &d, TipoItem: dominio.TipoBien, Version: 1}
	}
	slices.SortFunc(out, func(a, b dominio.Producto) int { return bytes.Compare(a.ID[:], b.ID[:]) })
	return out
}

func paginas(t *testing.T, evs []Evento) []paginaSnapshot {
	t.Helper()
	out := make([]paginaSnapshot, 0, len(evs))
	for i, e := range evs {
		p := e.Data.(paginaSnapshot)
		if e.Tipo != TipoCatalogoSnapshot || e.Agregado != p.SnapshotID || e.Version != p.Pagina ||
			p.Pagina != i+1 || p.TotalPaginas != len(evs) || p.SnapshotID != evs[0].Agregado {
			t.Fatalf("evento %d: %s %s v%d, página %d de %d", i, e.Tipo, e.Agregado, e.Version, p.Pagina, p.TotalPaginas)
		}
		if len(p.Productos) > MaxProductosLote {
			t.Fatalf("página %d con %d productos", p.Pagina, len(p.Productos))
		}
		b, err := json.Marshal(p)
		if err != nil || len(b) > maxBytesPagina+1024 {
			t.Fatalf("página %d: %d bytes, %v", p.Pagina, len(b), err)
		}
		out = append(out, p)
	}
	return out
}

func TestSnapshot_Paginas(t *testing.T) {
	maestros := []dominio.Maestro{
		{ID: uuid.New(), Tipo: dominio.Presentacion}, {ID: uuid.New(), Tipo: dominio.Categoria}, {ID: uuid.New(), Tipo: dominio.Marca},
	}
	medidas := []dominio.UnidadMedida{{ID: uuid.New()}}
	for nombre, c := range map[string]struct {
		cat       catalogoMem
		productos []int // por página
	}{
		"vacío":                  {catalogoMem{}, []int{0}},
		"solo maestros":          {catalogoMem{maestros: maestros, unidades: medidas}, []int{0}},
		"un lote exacto":         {catalogoMem{maestros: maestros, productos: productosDe(500, 1)}, []int{500}},
		"corta por cantidad":     {catalogoMem{maestros: maestros, unidades: medidas, productos: productosDe(1001, 1)}, []int{500, 500, 1}},
		"corta antes por tamaño": {catalogoMem{productos: productosDe(3, 300<<10)}, []int{2, 1}},
	} {
		t.Run(nombre, func(t *testing.T) {
			repo := &catalogos{}
			tid := repo.agregar(&c.cat)
			n, err := NuevasReplicas(repo).SolicitarSnapshots(t.Context(), []uuid.UUID{tid, tid}) // repetido: una vez
			if err != nil || n != len(c.productos) || len(repo.eventos) != n {
				t.Fatalf("%d eventos (%d encolados), %v", n, len(repo.eventos), err)
			}
			var refs, prods []json.RawMessage
			for i, p := range paginas(t, repo.eventos) {
				if len(p.Productos) != c.productos[i] {
					t.Fatalf("página %d: %d productos, se esperaban %d", i+1, len(p.Productos), c.productos[i])
				}
				if len(p.Referencias) > 0 && len(prods) > 0 {
					t.Fatal("maestros después de productos")
				}
				refs, prods = append(refs, p.Referencias...), append(prods, p.Productos...)
			}
			if len(refs) != len(c.cat.maestros)+len(c.cat.unidades) {
				t.Fatalf("%d referencias", len(refs))
			}
			for i, p := range prods {
				var v struct{ ID uuid.UUID }
				if err := json.Unmarshal(p, &v); err != nil || v.ID != c.cat.productos[i].ID {
					t.Fatalf("producto %d: %s, %v", i, v.ID, err)
				}
			}
		})
	}
}

func TestSnapshot_Tenants(t *testing.T) {
	repo := &catalogos{}
	a, b := repo.agregar(&catalogoMem{productos: productosDe(1, 1)}), repo.agregar(&catalogoMem{})
	r := NuevasReplicas(repo)
	if n, err := r.SolicitarSnapshots(t.Context(), []uuid.UUID{a, uuid.New()}); !errors.Is(err, dominio.ErrNoEncontrado) || n != 0 || len(repo.eventos) != 0 {
		t.Fatalf("desconocido: %d, %v, %d eventos", n, err, len(repo.eventos))
	}
	if n, err := r.SolicitarSnapshots(t.Context(), nil); err != nil || n != 2 || repo.eventos[0].Agregado == repo.eventos[1].Agregado {
		t.Fatalf("todos: %d, %v", n, err)
	}
	if n, err := r.SolicitarSnapshots(t.Context(), []uuid.UUID{b}); err != nil || n != 1 {
		t.Fatalf("b: %d, %v", n, err)
	}
	r.nuevoID = func() (uuid.UUID, error) { return uuid.Nil, errBD }
	if _, err := r.SolicitarSnapshots(t.Context(), nil); !errors.Is(err, errBD) {
		t.Fatalf("id: %v", err)
	}
}

func TestReplicas_Errores(t *testing.T) {
	for _, metodo := range []string{"tenants", "maestros", "unidades", "desde", "publicar"} {
		repo := &catalogos{fallar: metodo}
		repo.agregar(&catalogoMem{productos: productosDe(1, 1)})
		if n, err := NuevasReplicas(repo).SolicitarSnapshots(t.Context(), nil); !errors.Is(err, errBD) || n != 0 || len(repo.eventos) != 0 {
			t.Errorf("%s: %d, %v, %d eventos", metodo, n, err, len(repo.eventos))
		}
	}
	repo := &catalogos{fallar: "productos"}
	if _, err := NuevasReplicas(repo).ObtenerProductos(t.Context(), nil); !errors.Is(err, errBD) {
		t.Errorf("obtener: %v", err)
	}
	repo.fallar = "desde"
	if err := NuevasReplicas(repo).ListarProductos(t.Context(), nil); !errors.Is(err, errBD) {
		t.Errorf("listar: %v", err)
	}
}

func TestReplicas_Productos(t *testing.T) {
	repo := &catalogos{}
	ps := productosDe(1000, 1)
	ctx := tenant.With(t.Context(), repo.agregar(&catalogoMem{productos: ps}))
	r := NuevasReplicas(repo)
	var ids []uuid.UUID
	if err := r.ListarProductos(ctx, func(p ProductoVista) error {
		if repo.abierta {
			t.Fatal("se envía con la transacción abierta")
		}
		ids = append(ids, p.ID)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(ids) != len(ps) || !slices.EqualFunc(ids, ps, func(id uuid.UUID, p dominio.Producto) bool { return id == p.ID }) {
		t.Fatalf("%d productos, se esperaban %d en orden", len(ids), len(ps))
	}
	n := 0
	if err := r.ListarProductos(ctx, func(ProductoVista) error { n++; return errBD }); !errors.Is(err, errBD) || n != 1 {
		t.Fatalf("un envío fallido termina la lista: %v tras %d", err, n)
	}
	out, err := r.ObtenerProductos(ctx, []uuid.UUID{ps[3].ID, uuid.New()})
	if err != nil || len(out) != 1 || out[0].ID != ps[3].ID {
		t.Fatalf("obtener: %v %v", out, err)
	}
}
