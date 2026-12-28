package pg

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

func (t *txPG) BloquearProductos(ctx context.Context) error {
	return t.q.BloquearProductosDelTenant(ctx, t.tenant)
}

// ProductoParaActualizar bloquea la fila y después lee: así ve lo último
// confirmado, también los datos de las unidades de medida.
func (t *txPG) ProductoParaActualizar(ctx context.Context, id uuid.UUID) (dominio.Producto, error) {
	if _, err := t.q.ProductoBloqueado(ctx, id); err != nil {
		return dominio.Producto{}, noEncontrado(err)
	}
	ps, err := t.Productos(ctx, []uuid.UUID{id})
	if err != nil {
		return dominio.Producto{}, err
	}
	if len(ps) != 1 {
		return dominio.Producto{}, dominio.ErrNoEncontrado
	}
	return ps[0], nil
}

func (t *txPG) MaestroActivo(ctx context.Context, tipo dominio.TipoMaestro, id uuid.UUID) (bool, error) {
	activo, err := false, errTipo(tipo)
	switch tipo {
	case dominio.Categoria:
		activo, err = t.q.CategoriaCompartida(ctx, id)
	case dominio.Marca:
		activo, err = t.q.MarcaCompartida(ctx, id)
	case dominio.Presentacion:
		activo, err = t.q.PresentacionCompartida(ctx, id)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return activo, err
}

func (t *txPG) UnidadesCompartidas(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]dominio.UnidadMedida, error) {
	filas, err := t.q.UnidadesCompartidas(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]dominio.UnidadMedida, len(filas))
	for _, f := range filas {
		out[f.ID] = dominio.UnidadMedida{ID: f.ID, Nombre: f.Nombre, Abreviatura: f.Abreviatura, CodigoSunat: f.CodigoSunat, Activo: f.Activo}
	}
	return out, nil
}

func (t *txPG) CodigosEnUso(ctx context.Context, codigos []string, excluir uuid.UUID) ([]string, error) {
	return t.q.CodigosEnUso(ctx, sqlc.CodigosEnUsoParams{Codigos: codigos, ProductoID: excluir})
}

func (t *txPG) ExisteCombinacion(ctx context.Context, p dominio.Producto) (bool, error) {
	return t.q.ExisteCombinacion(ctx, sqlc.ExisteCombinacionParams{
		Nombre: p.Nombre, CategoriaID: p.CategoriaID, MarcaID: aUUID(p.MarcaID), PresentacionID: aUUID(p.PresentacionID), Excluir: p.ID,
	})
}

func (t *txPG) ExisteAfectacionIgv(ctx context.Context, codigo string) (bool, error) {
	return t.q.ExisteAfectacionIgv(ctx, codigo)
}

func (t *txPG) ExisteTasa(ctx context.Context, nombre string) (bool, error) {
	return t.q.ExisteTasa(ctx, nombre)
}

func (t *txPG) InventarioEncendido(ctx context.Context) (bool, error) {
	return t.q.InventarioEncendido(ctx)
}

func (t *txPG) InsertarProducto(ctx context.Context, p dominio.Producto, actor string) error {
	isc := deIsc(p.Isc)
	if err := unicidad(t.q.InsertarProducto(ctx, sqlc.InsertarProductoParams{
		ID: p.ID, TenantID: t.tenant, Codigo: p.Codigo, Nombre: p.Nombre, Descripcion: aTexto(p.Descripcion),
		TipoItem: p.TipoItem, CategoriaID: p.CategoriaID, MarcaID: aUUID(p.MarcaID), PresentacionID: aUUID(p.PresentacionID),
		AfectacionIgv: p.AfectacionIgv, CodigoTasa: aTexto(p.CodigoTasa), IscSistema: isc.sistema, IscTasa: isc.tasa, IscMonto: isc.monto, IscPrecioSugerido: isc.precioSugerido,
		Icbper: p.Icbper, CodigoProductoSunat: aTexto(p.CodigoProductoSunat), ControlaLotes: p.ControlaLotes,
		StockMinimo: aNumeric(p.StockMinimo), Ubicacion: aTexto(p.Ubicacion), Activo: p.Activo,
		Version: int32(p.Version), //nolint:gosec // G115: versión pequeña
		Actor:   texto(actor),
	})); err != nil {
		return err
	}
	return t.guardarUnidades(ctx, p.ID, p.Unidades)
}

func (t *txPG) GuardarProducto(ctx context.Context, p dominio.Producto, actor string) error {
	isc := deIsc(p.Isc)
	return filaActualizada(t.q.ActualizarProducto(ctx, sqlc.ActualizarProductoParams{
		ID: p.ID, Codigo: p.Codigo, Nombre: p.Nombre, Descripcion: aTexto(p.Descripcion),
		CategoriaID: p.CategoriaID, MarcaID: aUUID(p.MarcaID), PresentacionID: aUUID(p.PresentacionID),
		AfectacionIgv: p.AfectacionIgv, CodigoTasa: aTexto(p.CodigoTasa), IscSistema: isc.sistema, IscTasa: isc.tasa, IscMonto: isc.monto, IscPrecioSugerido: isc.precioSugerido,
		Icbper: p.Icbper, CodigoProductoSunat: aTexto(p.CodigoProductoSunat), ControlaLotes: p.ControlaLotes,
		StockMinimo: aNumeric(p.StockMinimo), Ubicacion: aTexto(p.Ubicacion), Activo: p.Activo,
		Version: int32(p.Version), //nolint:gosec // G115: versión pequeña
		Actor:   texto(actor),
	}))
}

// GuardarUnidadesVenta libera primero la base y los códigos de barras de las
// que cambian: la base o un código pueden pasar de una a otra.
func (t *txPG) GuardarUnidadesVenta(ctx context.Context, producto uuid.UUID, us []dominio.ProductoUnidad) error {
	ids := make([]uuid.UUID, 0, len(us))
	for _, u := range us {
		ids = append(ids, u.ID)
	}
	if err := t.q.LiberarUnidadesVenta(ctx, ids); err != nil {
		return err
	}
	return t.guardarUnidades(ctx, producto, us)
}

func (t *txPG) guardarUnidades(ctx context.Context, producto uuid.UUID, us []dominio.ProductoUnidad) error {
	for _, u := range us {
		if err := unicidad(t.q.GuardarUnidadVenta(ctx, sqlc.GuardarUnidadVentaParams{
			ID: u.ID, TenantID: t.tenant, ProductoID: producto, UnidadMedidaID: u.UnidadMedidaID, Factor: aNumeric(&u.Factor),
			EsBase: u.EsBase, CodigoBarras: aTexto(u.CodigoBarras), Activo: u.Activo,
		})); err != nil {
			return err
		}
	}
	return nil
}

// columnasIsc: el ISC en las columnas isc_* de productos.
type columnasIsc struct {
	sistema                     pgtype.Text
	tasa, monto, precioSugerido pgtype.Numeric
}

func deIsc(i *dominio.Isc) columnasIsc {
	if i == nil {
		return columnasIsc{}
	}
	return columnasIsc{texto(i.Sistema), aNumeric(i.Tasa), aNumeric(i.Monto), aNumeric(i.PrecioSugerido)}
}

func (t *txPG) Productos(ctx context.Context, ids []uuid.UUID) ([]dominio.Producto, error) {
	return leerProductos(ctx, t.q, ids)
}

// leerProductos con todas sus unidades.
func leerProductos(ctx context.Context, q *sqlc.Queries, ids []uuid.UUID) ([]dominio.Producto, error) {
	filas, err := q.ProductosPorIds(ctx, ids)
	if err != nil {
		return nil, err
	}
	unidades, err := q.UnidadesDeProductos(ctx, ids)
	if err != nil {
		return nil, err
	}
	porProducto := make(map[uuid.UUID][]dominio.ProductoUnidad, len(filas))
	for _, u := range unidades {
		pu, err := unidadVenta(u)
		if err != nil {
			return nil, err
		}
		porProducto[u.ProductoID] = append(porProducto[u.ProductoID], pu)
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

func unidadVenta(u sqlc.UnidadesDeProductosRow) (dominio.ProductoUnidad, error) {
	factor, err := deNumeric(u.Factor)
	if err != nil {
		return dominio.ProductoUnidad{}, err
	}
	return dominio.ProductoUnidad{
		ID: u.ID, UnidadMedidaID: u.UnidadMedidaID, Nombre: u.Nombre, Abreviatura: u.Abreviatura,
		CodigoSunat: u.CodigoSunat, Factor: *factor, EsBase: u.EsBase, CodigoBarras: deTexto(u.CodigoBarras),
		Activo: u.Activo,
	}, nil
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
		if p.Isc.PrecioSugerido, err = deNumeric(f.IscPrecioSugerido); err != nil {
			return dominio.Producto{}, err
		}
	}
	return p, nil
}
