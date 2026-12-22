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

func (t *txPG) Productos(ctx context.Context, ids []uuid.UUID) ([]dominio.Producto, error) {
	filas, err := t.q.ProductosPorIds(ctx, ids)
	if err != nil {
		return nil, err
	}
	unidades, err := t.q.UnidadesDeProductos(ctx, ids)
	if err != nil {
		return nil, err
	}
	porProducto := make(map[uuid.UUID][]dominio.ProductoUnidad, len(filas))
	for _, u := range unidades {
		factor, err := deNumeric(u.Factor)
		if err != nil {
			return nil, err
		}
		porProducto[u.ProductoID] = append(porProducto[u.ProductoID], dominio.ProductoUnidad{
			ID: u.ID, UnidadMedidaID: u.UnidadMedidaID, Nombre: u.Nombre, Abreviatura: u.Abreviatura,
			CodigoSunat: u.CodigoSunat, Factor: *factor, EsBase: u.EsBase, CodigoBarras: deTexto(u.CodigoBarras),
			Activo: u.Activo,
		})
	}
	out := make([]dominio.Producto, 0, len(filas))
	for _, f := range filas {
		p, err := producto(f)
		if err != nil {
			return nil, err
		}
		p.Unidades = porProducto[p.ID]
		out = append(out, p)
	}
	return out, nil
}

func producto(f sqlc.ProductosPorIdsRow) (dominio.Producto, error) {
	stock, err := deNumeric(f.StockMinimo)
	if err != nil {
		return dominio.Producto{}, err
	}
	p := dominio.Producto{
		ID: f.ID, Codigo: f.Codigo, Nombre: f.Nombre, Descripcion: deTexto(f.Descripcion), TipoItem: f.TipoItem,
		CategoriaID: f.CategoriaID, MarcaID: deUUID(f.MarcaID), PresentacionID: deUUID(f.PresentacionID),
		AfectacionIgv: f.AfectacionIgv, CodigoTasa: deTexto(f.CodigoTasa), Icbper: f.Icbper,
		CodigoProductoSunat: deTexto(f.CodigoProductoSunat), ControlaLotes: f.ControlaLotes, StockMinimo: stock,
		Ubicacion: deTexto(f.Ubicacion), Activo: f.Activo, Version: int(f.Version),
	}
	if f.IscSistema.Valid {
		p.Isc = &dominio.Isc{Sistema: f.IscSistema.String}
		if p.Isc.Tasa, err = deNumeric(f.IscTasa); err != nil {
			return dominio.Producto{}, err
		}
		if p.Isc.Monto, err = deNumeric(f.IscMonto); err != nil {
			return dominio.Producto{}, err
		}
	}
	return p, nil
}
