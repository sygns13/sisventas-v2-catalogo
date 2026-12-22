package pg

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

func (t *txPG) UnidadParaActualizar(ctx context.Context, id uuid.UUID) (dominio.UnidadMedida, error) {
	f, err := t.q.UnidadParaActualizar(ctx, id)
	if err != nil {
		return dominio.UnidadMedida{}, noEncontrado(err)
	}
	return unidadMedida(f)
}

func unidadMedida(f sqlc.UnidadParaActualizarRow) (dominio.UnidadMedida, error) {
	factor, err := deNumeric(f.FactorSugerido)
	if err != nil {
		return dominio.UnidadMedida{}, err
	}
	return dominio.UnidadMedida{
		ID: f.ID, Nombre: f.Nombre, Abreviatura: f.Abreviatura, CodigoSunat: f.CodigoSunat,
		FactorSugerido: factor, Activo: f.Activo, Version: int(f.Version),
	}, nil
}

func (t *txPG) UnidadesDuplicadas(ctx context.Context, nombre, abreviatura string, excluir uuid.UUID) (aplicacion.UnidadDuplicada, error) {
	f, err := t.q.UnidadesDuplicadas(ctx, sqlc.UnidadesDuplicadasParams{Nombre: nombre, Abreviatura: abreviatura, Excluir: excluir})
	return aplicacion.UnidadDuplicada{Nombre: f.Nombre, Abreviatura: f.Abreviatura}, err
}

func (t *txPG) ExisteUnidadSunatActiva(ctx context.Context, codigo string) (bool, error) {
	return t.q.ExisteUnidadSunatActiva(ctx, codigo)
}

func (t *txPG) InsertarUnidad(ctx context.Context, u dominio.UnidadMedida, actor string) error {
	return unicidad(t.q.InsertarUnidad(ctx, sqlc.InsertarUnidadParams{
		ID: u.ID, TenantID: t.tenant, Nombre: u.Nombre, Abreviatura: u.Abreviatura, CodigoSunat: u.CodigoSunat,
		FactorSugerido: aNumeric(u.FactorSugerido), Activo: u.Activo,
		Version: int32(u.Version), //nolint:gosec // G115: versión pequeña
		Actor:   texto(actor),
	}))
}

func (t *txPG) GuardarUnidad(ctx context.Context, u dominio.UnidadMedida, actor string) error {
	return filaActualizada(t.q.ActualizarUnidad(ctx, sqlc.ActualizarUnidadParams{
		ID: u.ID, Nombre: u.Nombre, Abreviatura: u.Abreviatura, CodigoSunat: u.CodigoSunat,
		FactorSugerido: aNumeric(u.FactorSugerido), Activo: u.Activo,
		Version: int32(u.Version), //nolint:gosec // G115: versión pequeña
		Actor:   texto(actor),
	}))
}

func (t *txPG) ProductosActivosDeUnidad(ctx context.Context, id uuid.UUID) (int, error) {
	n, err := t.q.ContarProductosActivosDeUnidad(ctx, id)
	return int(n), err
}

func (t *txPG) SubirVersionDeProductosConUnidad(ctx context.Context, unidadID uuid.UUID, actor string) ([]uuid.UUID, error) {
	ids, err := t.q.ProductosDeUnidadParaActualizar(ctx, unidadID)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	n, err := t.q.SubirVersionProductos(ctx, sqlc.SubirVersionProductosParams{Actor: texto(actor), Ids: ids})
	if err != nil {
		return nil, err
	}
	if n != int64(len(ids)) {
		return nil, fmt.Errorf("pg: %d productos actualizados de %d", n, len(ids))
	}
	return ids, nil
}
