package pg

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Las tres tablas de maestros tienen las mismas columnas: sqlc genera una
// consulta y un tipo por tabla, idénticos y convertibles entre sí.

func errTipo(tipo dominio.TipoMaestro) error {
	return fmt.Errorf("pg: tipo de maestro desconocido %q", tipo)
}

func (t *txPG) MaestroParaActualizar(ctx context.Context, tipo dominio.TipoMaestro, id uuid.UUID) (dominio.Maestro, error) {
	var f sqlc.CategoriaParaActualizarRow
	err := errTipo(tipo)
	switch tipo {
	case dominio.Categoria:
		f, err = t.q.CategoriaParaActualizar(ctx, id)
	case dominio.Marca:
		var m sqlc.MarcaParaActualizarRow
		m, err = t.q.MarcaParaActualizar(ctx, id)
		f = sqlc.CategoriaParaActualizarRow(m)
	case dominio.Presentacion:
		var p sqlc.PresentacionParaActualizarRow
		p, err = t.q.PresentacionParaActualizar(ctx, id)
		f = sqlc.CategoriaParaActualizarRow(p)
	}
	if err != nil {
		return dominio.Maestro{}, noEncontrado(err)
	}
	return dominio.Maestro{ID: f.ID, Tipo: tipo, Nombre: f.Nombre, Activo: f.Activo, Version: int(f.Version)}, nil
}

func (t *txPG) ExisteMaestro(ctx context.Context, tipo dominio.TipoMaestro, nombre string, excluir uuid.UUID) (bool, error) {
	p := sqlc.ExisteCategoriaConNombreParams{Nombre: nombre, Excluir: excluir}
	switch tipo {
	case dominio.Categoria:
		return t.q.ExisteCategoriaConNombre(ctx, p)
	case dominio.Marca:
		return t.q.ExisteMarcaConNombre(ctx, sqlc.ExisteMarcaConNombreParams(p))
	case dominio.Presentacion:
		return t.q.ExistePresentacionConNombre(ctx, sqlc.ExistePresentacionConNombreParams(p))
	}
	return false, errTipo(tipo)
}

func (t *txPG) InsertarMaestro(ctx context.Context, m dominio.Maestro, actor string) error {
	tipo := m.Tipo
	p := sqlc.InsertarCategoriaParams{
		ID: m.ID, TenantID: t.tenant, Nombre: m.Nombre, Activo: m.Activo,
		Version: int32(m.Version), //nolint:gosec // G115: versión pequeña
		Actor:   texto(actor),
	}
	switch tipo {
	case dominio.Categoria:
		return unicidad(t.q.InsertarCategoria(ctx, p))
	case dominio.Marca:
		return unicidad(t.q.InsertarMarca(ctx, sqlc.InsertarMarcaParams(p)))
	case dominio.Presentacion:
		return unicidad(t.q.InsertarPresentacion(ctx, sqlc.InsertarPresentacionParams(p)))
	}
	return errTipo(tipo)
}

func (t *txPG) GuardarMaestro(ctx context.Context, m dominio.Maestro, actor string) error {
	tipo := m.Tipo
	p := sqlc.ActualizarCategoriaParams{
		ID: m.ID, Nombre: m.Nombre, Activo: m.Activo,
		Version: int32(m.Version), //nolint:gosec // G115: versión pequeña
		Actor:   texto(actor),
	}
	switch tipo {
	case dominio.Categoria:
		return filaActualizada(t.q.ActualizarCategoria(ctx, p))
	case dominio.Marca:
		return filaActualizada(t.q.ActualizarMarca(ctx, sqlc.ActualizarMarcaParams(p)))
	case dominio.Presentacion:
		return filaActualizada(t.q.ActualizarPresentacion(ctx, sqlc.ActualizarPresentacionParams(p)))
	}
	return errTipo(tipo)
}

func (t *txPG) ProductosActivosDeMaestro(ctx context.Context, tipo dominio.TipoMaestro, id uuid.UUID) (int, error) {
	var n int64
	err := errTipo(tipo)
	switch tipo {
	case dominio.Categoria:
		n, err = t.q.ContarProductosActivosDeCategoria(ctx, id)
	case dominio.Marca:
		n, err = t.q.ContarProductosActivosDeMarca(ctx, pgtype.UUID{Bytes: id, Valid: true})
	case dominio.Presentacion:
		n, err = t.q.ContarProductosActivosDePresentacion(ctx, pgtype.UUID{Bytes: id, Valid: true})
	}
	return int(n), err
}
