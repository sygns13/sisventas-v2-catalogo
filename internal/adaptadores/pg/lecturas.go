package pg

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sygns13/sisventas-v2-libs-go/datos"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Lector implementa aplicacion.Lecturas (subgrafo GraphQL, T6) sobre el pool
// de catalogo_app: las lecturas del tenant en datos.InTenantTx (RLS), las de
// los catálogos SUNAT directo sobre el pool.
type Lector struct {
	pool *pgxpool.Pool
}

// NuevoLector crea el lector.
func NuevoLector(pool *pgxpool.Pool) *Lector { return &Lector{pool: pool} }

var _ aplicacion.Lecturas = (*Lector)(nil)

func (l *Lector) enTenant(ctx context.Context, fn func(q *sqlc.Queries) error) error {
	return datos.InTenantTx(ctx, l.pool, func(tx pgx.Tx) error { return fn(sqlc.New(tx)) })
}

// BuscarProductos busca los ids de la página y luego lee esos productos, en
// la misma transacción.
func (l *Lector) BuscarProductos(ctx context.Context, f aplicacion.FiltroProductos) ([]dominio.Producto, int, error) {
	var out []dominio.Producto
	var total int64
	err := l.enTenant(ctx, func(q *sqlc.Queries) error {
		r, err := q.BuscarProductos(ctx, sqlc.BuscarProductosParams{
			Texto: f.Texto, Palabras: f.Palabras, Activo: aBool(f.Activo), CategoriaID: aUUID(f.CategoriaID), MarcaID: aUUID(f.MarcaID),
			Limite: int32(f.Limite), //nolint:gosec // G115: validado (≤ máximo de resultados)
			Desde:  int64(f.Desde),
		})
		if err != nil {
			return err
		}
		total = r.Total
		if len(r.Ids) == 0 {
			return nil
		}
		ps, err := leerProductos(ctx, q, r.Ids)
		if err != nil {
			return err
		}
		porID := make(map[uuid.UUID]dominio.Producto, len(ps))
		for _, p := range ps {
			porID[p.ID] = p
		}
		out = make([]dominio.Producto, 0, len(ps))
		for _, id := range r.Ids {
			if p, ok := porID[id]; ok {
				out = append(out, p)
			}
		}
		return nil
	})
	return out, int(total), err
}

// ProductosPorID con todas sus unidades.
func (l *Lector) ProductosPorID(ctx context.Context, ids []uuid.UUID) (out []dominio.Producto, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) (err error) {
		out, err = leerProductos(ctx, q, ids)
		return err
	})
	return out, err
}

// UnidadesVentaPorID implementa aplicacion.Lecturas.
func (l *Lector) UnidadesVentaPorID(ctx context.Context, ids []uuid.UUID) (out []aplicacion.UnidadVenta, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) error {
		filas, err := q.UnidadesVentaPorIds(ctx, ids)
		if err != nil {
			return err
		}
		out = make([]aplicacion.UnidadVenta, 0, len(filas))
		for _, f := range filas {
			u, err := unidadVenta(sqlc.UnidadesDeProductosRow(f))
			if err != nil {
				return err
			}
			out = append(out, aplicacion.UnidadVenta{ProductoID: f.ProductoID, ProductoUnidad: u})
		}
		return nil
	})
	return out, err
}

// UnidadVentaPorCodigoBarras implementa aplicacion.Lecturas.
func (l *Lector) UnidadVentaPorCodigoBarras(ctx context.Context, codigo string) (out *aplicacion.UnidadVenta, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) error {
		filas, err := q.UnidadVentaPorCodigoBarras(ctx, codigo)
		if err != nil || len(filas) == 0 {
			return err
		}
		u, err := unidadVenta(sqlc.UnidadesDeProductosRow(filas[0]))
		out = &aplicacion.UnidadVenta{ProductoID: filas[0].ProductoID, ProductoUnidad: u}
		return err
	})
	return out, err
}

// Maestros: página y total, en la misma transacción.
func (l *Lector) Maestros(ctx context.Context, tipo dominio.TipoMaestro, f aplicacion.Filtro) (out []dominio.Maestro, total int, err error) {
	p := sqlc.CategoriasPaginaParams{
		Palabras: f.Palabras, Activo: aBool(f.Activo), Desde: int64(f.Desde),
		Limite: int32(f.Limite), //nolint:gosec // G115: validado (≤ 100)
	}
	n := sqlc.ContarCategoriasParams{Palabras: p.Palabras, Activo: p.Activo}
	err = l.enTenant(ctx, func(q *sqlc.Queries) error {
		err := errTipo(tipo)
		var cuenta int64
		switch tipo {
		case dominio.Categoria:
			var filas []sqlc.CategoriasPaginaRow
			if filas, err = q.CategoriasPagina(ctx, p); err == nil {
				out = deMaestros(tipo, filas)
				cuenta, err = q.ContarCategorias(ctx, n)
			}
		case dominio.Marca:
			var filas []sqlc.MarcasPaginaRow
			if filas, err = q.MarcasPagina(ctx, sqlc.MarcasPaginaParams(p)); err == nil {
				out = deMaestros(tipo, filas)
				cuenta, err = q.ContarMarcas(ctx, sqlc.ContarMarcasParams(n))
			}
		case dominio.Presentacion:
			var filas []sqlc.PresentacionesPaginaRow
			if filas, err = q.PresentacionesPagina(ctx, sqlc.PresentacionesPaginaParams(p)); err == nil {
				out = deMaestros(tipo, filas)
				cuenta, err = q.ContarPresentaciones(ctx, sqlc.ContarPresentacionesParams(n))
			}
		}
		total = int(cuenta)
		return err
	})
	return out, total, err
}

// MaestrosPorID implementa aplicacion.Lecturas.
func (l *Lector) MaestrosPorID(ctx context.Context, tipo dominio.TipoMaestro, ids []uuid.UUID) (out []dominio.Maestro, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) error {
		err := errTipo(tipo)
		switch tipo {
		case dominio.Categoria:
			var filas []sqlc.CategoriasPorIdsRow
			filas, err = q.CategoriasPorIds(ctx, ids)
			out = deMaestros(tipo, filas)
		case dominio.Marca:
			var filas []sqlc.MarcasPorIdsRow
			filas, err = q.MarcasPorIds(ctx, ids)
			out = deMaestros(tipo, filas)
		case dominio.Presentacion:
			var filas []sqlc.PresentacionesPorIdsRow
			filas, err = q.PresentacionesPorIds(ctx, ids)
			out = deMaestros(tipo, filas)
		}
		return err
	})
	return out, err
}

// deMaestros convierte las filas de cualquiera de las tres tablas.
func deMaestros[F ~struct {
	ID      uuid.UUID
	Nombre  string
	Activo  bool
	Version int32
}](tipo dominio.TipoMaestro, filas []F) []dominio.Maestro {
	out := make([]dominio.Maestro, 0, len(filas))
	for _, fila := range filas {
		f := sqlc.CategoriasPaginaRow(fila)
		out = append(out, dominio.Maestro{ID: f.ID, Tipo: tipo, Nombre: f.Nombre, Activo: f.Activo, Version: int(f.Version)})
	}
	return out
}

// UnidadesMedida: página y total, en la misma transacción.
func (l *Lector) UnidadesMedida(ctx context.Context, f aplicacion.Filtro) (out []dominio.UnidadMedida, total int, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) error {
		filas, err := q.UnidadesMedidaPagina(ctx, sqlc.UnidadesMedidaPaginaParams{
			Palabras: f.Palabras, Activo: aBool(f.Activo), Desde: int64(f.Desde),
			Limite: int32(f.Limite), //nolint:gosec // G115: validado (≤ 100)
		})
		if err != nil {
			return err
		}
		if out, err = deUnidadesMedida(filas); err != nil {
			return err
		}
		n, err := q.ContarUnidadesMedida(ctx, sqlc.ContarUnidadesMedidaParams{Palabras: f.Palabras, Activo: aBool(f.Activo)})
		total = int(n)
		return err
	})
	return out, total, err
}

// UnidadesMedidaPorID implementa aplicacion.Lecturas.
func (l *Lector) UnidadesMedidaPorID(ctx context.Context, ids []uuid.UUID) (out []dominio.UnidadMedida, err error) {
	err = l.enTenant(ctx, func(q *sqlc.Queries) error {
		filas, err := q.UnidadesMedidaPorIds(ctx, ids)
		if err != nil {
			return err
		}
		out, err = deUnidadesMedida(filas)
		return err
	})
	return out, err
}

func deUnidadesMedida[F ~struct {
	ID             uuid.UUID
	Nombre         string
	Abreviatura    string
	CodigoSunat    string
	FactorSugerido pgtype.Numeric
	Activo         bool
	Version        int32
}](filas []F) ([]dominio.UnidadMedida, error) {
	out := make([]dominio.UnidadMedida, 0, len(filas))
	for _, fila := range filas {
		u, err := unidadMedida(sqlc.UnidadParaActualizarRow(fila))
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, nil
}

// ---------------------------------------------------------------- catálogos SUNAT (sin tenant)

// UnidadesSunat: catálogo 03.
func (l *Lector) UnidadesSunat(ctx context.Context, activo *bool) ([]dominio.UnidadSunat, error) {
	filas, err := sqlc.New(l.pool).ListarUnidadesSunat(ctx, aBool(activo))
	if err != nil {
		return nil, err
	}
	out := make([]dominio.UnidadSunat, 0, len(filas))
	for _, f := range filas {
		out = append(out, dominio.UnidadSunat{Codigo: f.Codigo, Descripcion: f.Descripcion, Activo: f.Activo})
	}
	return out, nil
}

// AfectacionesIgv: catálogo 07.
func (l *Lector) AfectacionesIgv(ctx context.Context) ([]dominio.AfectacionIgv, error) {
	filas, err := sqlc.New(l.pool).ListarAfectacionesIgv(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dominio.AfectacionIgv, 0, len(filas))
	for _, f := range filas {
		out = append(out, dominio.AfectacionIgv{
			Codigo: f.Codigo, Descripcion: f.Descripcion, Tributo: f.Tributo, TributoGratuito: deTexto(f.TributoGratuito), Gratuita: f.Gratuita,
		})
	}
	return out, nil
}
