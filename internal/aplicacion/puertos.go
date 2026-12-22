package aplicacion

import (
	"context"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Repositorio abre transacciones del tenant del contexto.
type Repositorio interface {
	// EnTx ejecuta fn en una transacción con RLS del tenant del contexto:
	// commit si devuelve nil, rollback si no.
	EnTx(ctx context.Context, fn func(tx Tx) error) error
}

// Tx: lo que los casos de uso hacen dentro de una transacción. Los métodos
// …ParaActualizar bloquean la fila y devuelven dominio.ErrNoEncontrado si no
// existe en el tenant. Insertar… y Guardar… devuelven *dominio.ErrValidacion
// si un índice único rechaza una carrera (segunda barrera de L3).
type Tx interface {
	MaestroParaActualizar(ctx context.Context, tipo dominio.TipoMaestro, id uuid.UUID) (dominio.Maestro, error)
	// ExisteMaestro: otro maestro (≠ excluir) del tipo con ese nombre.
	ExisteMaestro(ctx context.Context, tipo dominio.TipoMaestro, nombre string, excluir uuid.UUID) (bool, error)
	InsertarMaestro(ctx context.Context, m dominio.Maestro, actor string) error
	GuardarMaestro(ctx context.Context, m dominio.Maestro, actor string) error
	// ProductosActivosDeMaestro cuenta los productos activos que lo usan (CAT-R6).
	ProductosActivosDeMaestro(ctx context.Context, tipo dominio.TipoMaestro, id uuid.UUID) (int, error)

	UnidadParaActualizar(ctx context.Context, id uuid.UUID) (dominio.UnidadMedida, error)
	UnidadesDuplicadas(ctx context.Context, nombre, abreviatura string, excluir uuid.UUID) (UnidadDuplicada, error)
	ExisteUnidadSunatActiva(ctx context.Context, codigo string) (bool, error)
	InsertarUnidad(ctx context.Context, u dominio.UnidadMedida, actor string) error
	GuardarUnidad(ctx context.Context, u dominio.UnidadMedida, actor string) error
	// ProductosActivosDeUnidad cuenta los productos activos que la tienen
	// como unidad de venta activa (CAT-R6, R333).
	ProductosActivosDeUnidad(ctx context.Context, id uuid.UUID) (int, error)

	// SubirVersionDeProductosConUnidad bloquea todos los productos que usan
	// la unidad (activos o no, R334), sube su versión y devuelve sus ids.
	SubirVersionDeProductosConUnidad(ctx context.Context, unidadID uuid.UUID, actor string) ([]uuid.UUID, error)
	// Productos lee los productos con todas sus unidades.
	Productos(ctx context.Context, ids []uuid.UUID) ([]dominio.Producto, error)

	Auditar(ctx context.Context, a Auditoria) error
	// Publicar encola los eventos en el outbox, en orden (ADR-015).
	Publicar(ctx context.Context, evs ...Evento) error
}

// UnidadDuplicada: qué campos ya usa otra unidad del tenant (L3).
type UnidadDuplicada struct {
	Nombre, Abreviatura bool
}

// Auditoria de un cambio (R319). Antes es nil en las altas.
type Auditoria struct {
	Actor, Accion, Entidad, EntidadID string
	Antes, Despues                    any
}

// Evento para el outbox: Data es el estado completo del agregado.
type Evento struct {
	Tipo     string
	Agregado uuid.UUID
	Version  int
	Data     any
}
