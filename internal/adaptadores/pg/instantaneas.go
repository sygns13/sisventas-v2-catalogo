package pg

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

var _ aplicacion.Instantaneas = (*Repositorio)(nil)

// Tenants implementa aplicacion.Instantaneas (catalogo_tenants(), SECURITY
// DEFINER: catalogo_app no ve otros tenants). Sin tenant en el contexto.
func (r *Repositorio) Tenants(ctx context.Context) ([]uuid.UUID, error) {
	return sqlc.New(r.pool).Tenants(ctx)
}

// EnInstantanea es EnTx en REPEATABLE READ. datos.InTenantTx no permite
// elegir el aislamiento (y ya no se puede cambiar tras su primera sentencia):
// aquí se abre la transacción y se fija el tenant igual que allí.
func (r *Repositorio) EnInstantanea(ctx context.Context, fn func(tx aplicacion.TxInstantanea) error) error {
	tid, ok := tenant.From(ctx)
	if !ok {
		return datos.ErrSinTenant
	}
	return pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tid.String()); err != nil {
			return fmt.Errorf("pg: fijar tenant: %w", err)
		}
		return fn(&txPG{tx: tx, q: sqlc.New(tx), tenant: tid})
	})
}

func (t *txPG) ProductosDesde(ctx context.Context, desde uuid.UUID, limite int) ([]dominio.Producto, error) {
	ids, err := t.q.IdsDeProductosDesde(ctx, sqlc.IdsDeProductosDesdeParams{
		Desde:  desde,
		Limite: int32(limite), //nolint:gosec // G115: MaxProductosLote
	})
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	return leerProductos(ctx, t.q, ids)
}

func (t *txPG) TodosLosMaestros(ctx context.Context, tipo dominio.TipoMaestro) (out []dominio.Maestro, err error) {
	err = errTipo(tipo)
	switch tipo {
	case dominio.Categoria:
		var filas []sqlc.TodasLasCategoriasRow
		filas, err = t.q.TodasLasCategorias(ctx)
		out = deMaestros(tipo, filas)
	case dominio.Marca:
		var filas []sqlc.TodasLasMarcasRow
		filas, err = t.q.TodasLasMarcas(ctx)
		out = deMaestros(tipo, filas)
	case dominio.Presentacion:
		var filas []sqlc.TodasLasPresentacionesRow
		filas, err = t.q.TodasLasPresentaciones(ctx)
		out = deMaestros(tipo, filas)
	}
	return out, err
}

func (t *txPG) TodasLasUnidades(ctx context.Context) ([]dominio.UnidadMedida, error) {
	filas, err := t.q.TodasLasUnidadesMedida(ctx)
	if err != nil {
		return nil, err
	}
	return deUnidadesMedida(filas)
}
