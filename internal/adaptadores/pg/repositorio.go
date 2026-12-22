package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/trace"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Repositorio implementa aplicacion.Repositorio sobre el pool del rol
// catalogo_app (RLS por tenant).
type Repositorio struct {
	pool *pgxpool.Pool
}

// NuevoRepositorio crea el repositorio.
func NuevoRepositorio(pool *pgxpool.Pool) *Repositorio { return &Repositorio{pool: pool} }

var _ aplicacion.Repositorio = (*Repositorio)(nil)

// EnTx abre una transacción del tenant del contexto (datos.InTenantTx).
func (r *Repositorio) EnTx(ctx context.Context, fn func(tx aplicacion.Tx) error) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	return datos.InTenantTx(ctx, r.pool, func(tx pgx.Tx) error {
		return fn(&txPG{tx: tx, q: sqlc.New(tx), tenant: tid})
	})
}

type txPG struct {
	tx     pgx.Tx
	q      *sqlc.Queries
	tenant uuid.UUID
}

var _ aplicacion.Tx = (*txPG)(nil)

func (t *txPG) Auditar(ctx context.Context, a aplicacion.Auditoria) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("pg: id de auditoría: %w", err)
	}
	antes, err := jsonONulo(a.Antes)
	if err != nil {
		return err
	}
	despues, err := jsonONulo(a.Despues)
	if err != nil {
		return err
	}
	var traza pgtype.Text
	if sc := trace.SpanContextFromContext(ctx); sc.HasTraceID() {
		traza = pgtype.Text{String: sc.TraceID().String(), Valid: true}
	}
	return t.q.InsertarAuditoria(ctx, sqlc.InsertarAuditoriaParams{
		ID: id, TenantID: t.tenant, Actor: a.Actor, Accion: a.Accion, Entidad: a.Entidad,
		EntidadID: a.EntidadID, Antes: antes, Despues: despues, TraceID: traza,
	})
}

func (t *txPG) Publicar(ctx context.Context, evs ...aplicacion.Evento) error {
	lote := make([]eventos.Event, 0, len(evs))
	for _, e := range evs {
		ev, err := eventos.Nuevo(e.Tipo, e.Agregado, int64(e.Version), e.Data)
		if err != nil {
			return err
		}
		lote = append(lote, ev)
	}
	return eventos.EnqueueLote(ctx, t.tx, lote)
}

func noEncontrado(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return dominio.ErrNoEncontrado
	}
	return err
}

// indicesUnicos: índice único → campo del contrato. Segunda barrera de L3,
// CAT-R1 y CAT-R2 (la primera es la consulta de duplicados): cubre las carreras.
var indicesUnicos = map[string]struct{ campo, msg string }{
	"categorias_nombre":           {"nombre", aplicacion.MsgMaestroDuplicado[dominio.Categoria]},
	"marcas_nombre":               {"nombre", aplicacion.MsgMaestroDuplicado[dominio.Marca]},
	"presentaciones_nombre":       {"nombre", aplicacion.MsgMaestroDuplicado[dominio.Presentacion]},
	"unidades_medida_nombre":      {"nombre", aplicacion.MsgUnidadNombreDuplicado},
	"unidades_medida_abreviatura": {"abreviatura", aplicacion.MsgUnidadAbreviaturaDuplicada},
	"productos_codigo":            {"codigo", aplicacion.MsgCodigoDuplicado},
	"productos_combinacion":       {"nombre", aplicacion.MsgCombinacionDuplicada},
	"codigo_barras_tenant":        {"unidades", aplicacion.MsgBarrasDuplicado},
}

func unicidad(err error) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == datos.CodigoUnico {
		if c, ok := indicesUnicos[pe.ConstraintName]; ok {
			return dominio.Validacion(c.campo, c.msg)
		}
	}
	return err
}

// filaActualizada exige que el UPDATE haya tocado una fila.
func filaActualizada(n int64, err error) error {
	if err != nil {
		return unicidad(err)
	}
	if n != 1 {
		return dominio.ErrNoEncontrado
	}
	return nil
}

func jsonONulo(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("pg: serializar auditoría: %w", err)
	}
	return b, nil
}
