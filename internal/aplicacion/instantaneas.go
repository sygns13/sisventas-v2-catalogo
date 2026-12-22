package aplicacion

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// TipoCatalogoSnapshot: página de la instantánea del tenant (design §4; ADR-015 §7).
const TipoCatalogoSnapshot = "pe.sisventas.catalogo.CatalogoSnapshot.v1"

const (
	// MaxProductosLote: productos por lote del gRPC y por página del snapshot
	// (contrato).
	MaxProductosLote = 500
	// maxBytesPagina: tamaño de los elementos de una página, en JSON compacto.
	// NATS acepta mensajes de 1 MB con cabeceras; el sobre y los espacios que
	// jsonb agrega al payload del outbox suman cerca de un 10 %.
	maxBytesPagina = 800 << 10
)

// Instantaneas: lecturas para reconstruir réplicas (H-CAT-07).
type Instantaneas interface {
	// Tenants con catálogo o con la réplica de módulos, de todas las empresas.
	Tenants(ctx context.Context) ([]uuid.UUID, error)
	// EnInstantanea ejecuta fn en una transacción del tenant del contexto en
	// la que todas las lecturas ven el mismo estado (REPEATABLE READ): commit
	// si devuelve nil, rollback si no.
	EnInstantanea(ctx context.Context, fn func(tx TxInstantanea) error) error
}

// TxInstantanea: lo que se lee, y se publica, dentro de EnInstantanea.
type TxInstantanea interface {
	// Productos con todas sus unidades, por id; los que no existen se omiten.
	Productos(ctx context.Context, ids []uuid.UUID) ([]dominio.Producto, error)
	// ProductosDesde: los limite siguientes a desde en orden de id (uuid.Nil
	// = desde el principio), activos o no.
	ProductosDesde(ctx context.Context, desde uuid.UUID, limite int) ([]dominio.Producto, error)
	TodosLosMaestros(ctx context.Context, tipo dominio.TipoMaestro) ([]dominio.Maestro, error)
	TodasLasUnidades(ctx context.Context) ([]dominio.UnidadMedida, error)
	Publicar(ctx context.Context, evs ...Evento) error
}

// Replicas: casos de uso del gRPC interno (design §3.2).
type Replicas struct {
	repo    Instantaneas
	nuevoID func() (uuid.UUID, error)
}

// NuevasReplicas crea los casos de uso.
func NuevasReplicas(repo Instantaneas) *Replicas { return &Replicas{repo: repo, nuevoID: uuid.NewV7} }

// ObtenerProductos del tenant del contexto, activos o no. Los que no existen
// se omiten. El llamador acota ids a MaxProductosLote.
func (r *Replicas) ObtenerProductos(ctx context.Context, ids []uuid.UUID) (out []ProductoVista, err error) {
	err = r.repo.EnInstantanea(ctx, func(tx TxInstantanea) error {
		ps, err := tx.Productos(ctx, ids)
		out = vistas(ps)
		return err
	})
	return out, err
}

// ListarProductos entrega todos los productos del tenant del contexto, en
// orden de id. Cada lote se lee en su propia transacción y enviar corre sin
// ninguna abierta: un cliente lento no retiene conexiones.
func (r *Replicas) ListarProductos(ctx context.Context, enviar func(ProductoVista) error) error {
	desde := uuid.Nil
	for {
		var ps []dominio.Producto
		if err := r.repo.EnInstantanea(ctx, func(tx TxInstantanea) (err error) {
			ps, err = tx.ProductosDesde(ctx, desde, MaxProductosLote)
			return err
		}); err != nil {
			return err
		}
		for _, v := range vistas(ps) {
			if err := enviar(v); err != nil {
				return err
			}
		}
		if len(ps) < MaxProductosLote {
			return nil
		}
		desde = ps[len(ps)-1].ID
	}
}

func vistas(ps []dominio.Producto) []ProductoVista {
	out := make([]ProductoVista, 0, len(ps))
	for _, p := range ps {
		out = append(out, VistaProducto(p))
	}
	return out
}

// paginaSnapshot: data de CatalogoSnapshot (PaginaSnapshot de _tipos/catalogo).
type paginaSnapshot struct {
	SnapshotID   uuid.UUID         `json:"snapshotId"`
	Pagina       int               `json:"pagina"`
	TotalPaginas int               `json:"totalPaginas"`
	Referencias  []json.RawMessage `json:"referencias"`
	Productos    []json.RawMessage `json:"productos"`
}

// SolicitarSnapshots encola las páginas de CatalogoSnapshot de cada tenant:
// los de tenants o, vacío, todos. Un tenant desconocido →
// dominio.ErrNoEncontrado sin encolar nada. Cada tenant va en su propia
// transacción (todas sus páginas o ninguna). Devuelve los eventos encolados.
func (r *Replicas) SolicitarSnapshots(ctx context.Context, tenants []uuid.UUID) (int, error) {
	todos, err := r.repo.Tenants(ctx)
	if err != nil {
		return 0, err
	}
	if len(tenants) == 0 {
		tenants = todos
	}
	pedidos := make([]uuid.UUID, 0, len(tenants))
	for _, t := range tenants {
		if !slices.Contains(todos, t) {
			return 0, fmt.Errorf("tenant %s: %w", t, dominio.ErrNoEncontrado)
		}
		if !slices.Contains(pedidos, t) {
			pedidos = append(pedidos, t)
		}
	}
	total := 0
	for _, t := range pedidos {
		n, err := r.snapshot(tenant.With(ctx, t))
		if err != nil {
			return total, fmt.Errorf("snapshot del tenant %s: %w", t, err)
		}
		total += n
	}
	return total, nil
}

// snapshot recorre el catálogo dos veces en la misma instantánea: la primera
// cuenta las páginas (totalPaginas va en todas) y la segunda las publica. Así
// nunca hay más de una página en memoria.
func (r *Replicas) snapshot(ctx context.Context) (int, error) {
	id, err := r.nuevoID()
	if err != nil {
		return 0, fmt.Errorf("aplicacion: generar id: %w", err)
	}
	total := 0
	err = r.repo.EnInstantanea(ctx, func(tx TxInstantanea) error {
		if err := paginar(ctx, tx, func(paginaSnapshot) error { total++; return nil }); err != nil {
			return err
		}
		n := 0
		return paginar(ctx, tx, func(p paginaSnapshot) error {
			n++
			p.SnapshotID, p.Pagina, p.TotalPaginas = id, n, total
			return tx.Publicar(ctx, Evento{Tipo: TipoCatalogoSnapshot, Agregado: id, Version: n, Data: p})
		})
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

// paginar arma las páginas (maestros primero, productos después) y las pasa a
// emitir. Siempre hay al menos una, aunque esté vacía.
func paginar(ctx context.Context, tx TxInstantanea, emitir func(paginaSnapshot) error) error {
	vacia := func() paginaSnapshot {
		return paginaSnapshot{Referencias: []json.RawMessage{}, Productos: []json.RawMessage{}}
	}
	pag, bytes := vacia(), 0
	// agregar cierra antes la página si el elemento no cabe.
	agregar := func(v any, producto bool) error {
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("aplicacion: serializar snapshot: %w", err)
		}
		if bytes > 0 && (bytes+len(b) > maxBytesPagina || producto && len(pag.Productos) == MaxProductosLote) {
			if err := emitir(pag); err != nil {
				return err
			}
			pag, bytes = vacia(), 0
		}
		bytes += len(b) + 1 // la coma
		if producto {
			pag.Productos = append(pag.Productos, b)
		} else {
			pag.Referencias = append(pag.Referencias, b)
		}
		return nil
	}

	for _, tipo := range []dominio.TipoMaestro{dominio.Categoria, dominio.Marca, dominio.Presentacion} {
		ms, err := tx.TodosLosMaestros(ctx, tipo)
		if err != nil {
			return err
		}
		for _, m := range ms {
			if err := agregar(referenciaMaestro{Tipo: string(m.Tipo), MaestroVista: VistaMaestro(m)}, false); err != nil {
				return err
			}
		}
	}
	us, err := tx.TodasLasUnidades(ctx)
	if err != nil {
		return err
	}
	for _, u := range us {
		if err := agregar(referenciaUnidad{Tipo: tipoUnidad, UnidadVista: VistaUnidad(u)}, false); err != nil {
			return err
		}
	}
	for desde := uuid.Nil; ; {
		ps, err := tx.ProductosDesde(ctx, desde, MaxProductosLote)
		if err != nil {
			return err
		}
		for _, p := range ps {
			if err := agregar(VistaProducto(p), true); err != nil {
				return err
			}
		}
		if len(ps) < MaxProductosLote {
			return emitir(pag)
		}
		desde = ps[len(ps)-1].ID
	}
}
