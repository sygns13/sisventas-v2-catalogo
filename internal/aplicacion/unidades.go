package aplicacion

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// loteRepublicar: productos que se leen y encolan por vez al republicar
// (R328): acota la memoria.
const loteRepublicar = 500

// CrearUnidad aplica POST /unidades-medida (H-CAT-02, CAT-R8).
func (s *Servicio) CrearUnidad(ctx context.Context, actor string, d dominio.DatosUnidad) (dominio.UnidadMedida, error) {
	d = d.Normalizar()
	var res dominio.UnidadMedida
	err := s.repo.EnTx(ctx, func(tx Tx) error {
		factor, err := validarUnidad(ctx, tx, d, uuid.Nil)
		if err != nil {
			return err
		}
		id, err := s.id()
		if err != nil {
			return err
		}
		res = dominio.NuevaUnidad(id, d, factor)
		if err := tx.InsertarUnidad(ctx, res, actor); err != nil {
			return err
		}
		return registrarUnidad(ctx, tx, actor, AccionCrear, nil, res)
	})
	return res, err
}

// ModificarUnidad aplica PUT /unidades-medida/{id}. Si cambian el nombre, la
// abreviatura o el código SUNAT, en la misma transacción sube la versión de
// los productos que la usan y publica su ProductoActualizado (R328).
func (s *Servicio) ModificarUnidad(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosUnidad) (dominio.UnidadMedida, error) {
	d = d.Normalizar()
	var res dominio.UnidadMedida
	err := s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := tx.UnidadParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		if actual.Version != version {
			return dominio.ErrVersion
		}
		factor, err := validarUnidad(ctx, tx, d, id)
		if err != nil {
			return err
		}
		res = actual.Modificar(d, factor)
		if err := tx.GuardarUnidad(ctx, res, actor); err != nil {
			return err
		}
		if err := registrarUnidad(ctx, tx, actor, AccionModificar, &actual, res); err != nil {
			return err
		}
		if !actual.CambiaEnProductos(res) {
			return nil
		}
		return republicarProductos(ctx, tx, actor, id)
	})
	return res, err
}

func republicarProductos(ctx context.Context, tx Tx, actor string, unidadID uuid.UUID) error {
	ids, err := tx.SubirVersionDeProductosConUnidad(ctx, unidadID, actor)
	if err != nil {
		return err
	}
	for lote := range slices.Chunk(ids, loteRepublicar) {
		productos, err := tx.Productos(ctx, lote)
		if err != nil {
			return err
		}
		evs := make([]Evento, 0, len(productos))
		for _, p := range productos {
			evs = append(evs, Evento{Tipo: TipoProductoActualizado, Agregado: p.ID, Version: p.Version, Data: VistaProducto(p)})
		}
		if err := tx.Publicar(ctx, evs...); err != nil {
			return err
		}
	}
	return nil
}

// CambiarEstadoUnidad aplica POST …/activar y …/desactivar, como
// CambiarEstadoMaestro. Los eventos Producto* no llevan el estado de la
// unidad de medida: no se republican.
func (s *Servicio) CambiarEstadoUnidad(ctx context.Context, actor string, id uuid.UUID, activo bool) error {
	return s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := tx.UnidadParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		nueva, cambio := actual.ConActivo(activo)
		if !cambio {
			return nil
		}
		if !activo {
			n, err := tx.ProductosActivosDeUnidad(ctx, id)
			if err != nil {
				return err
			}
			if n > 0 {
				return &dominio.ErrMaestroEnUso{ProductosActivos: n}
			}
		}
		if err := tx.GuardarUnidad(ctx, nueva, actor); err != nil {
			return err
		}
		return registrarUnidad(ctx, tx, actor, accionEstado(activo), &actual, nueva)
	})
}

// validarUnidad: formato, código SUNAT activo (CAT-R8) y unicidad (L3), con
// todos los errores juntos. Devuelve el factor sugerido interpretado.
func validarUnidad(ctx context.Context, tx Tx, d dominio.DatosUnidad, excluir uuid.UUID) (*dominio.Decimal, error) {
	factor, errs := d.Validar()
	// Con texto inválido no se consulta la BD (p. ej. U+0000 la haría fallar).
	if errs["codigoSunat"] == nil {
		ok, err := tx.ExisteUnidadSunatActiva(ctx, d.CodigoSunat)
		if err != nil {
			return nil, err
		}
		if !ok {
			errs.Agregar("codigoSunat", dominio.MsgCodigoSunat)
		}
	}
	if errs["nombre"] == nil && errs["abreviatura"] == nil {
		dup, err := tx.UnidadesDuplicadas(ctx, d.Nombre, d.Abreviatura, excluir)
		if err != nil {
			return nil, err
		}
		if dup.Nombre {
			errs.Agregar("nombre", MsgUnidadNombreDuplicado)
		}
		if dup.Abreviatura {
			errs.Agregar("abreviatura", MsgUnidadAbreviaturaDuplicada)
		}
	}
	return factor, errs.Err()
}

func registrarUnidad(ctx context.Context, tx Tx, actor, accion string, antes *dominio.UnidadMedida, despues dominio.UnidadMedida) error {
	a := Auditoria{
		Actor: actor, Accion: accion, Entidad: EntidadUnidad, EntidadID: despues.ID.String(),
		Despues: VistaUnidad(despues),
	}
	if antes != nil {
		a.Antes = VistaUnidad(*antes)
	}
	if err := tx.Auditar(ctx, a); err != nil {
		return err
	}
	return tx.Publicar(ctx, Evento{
		Tipo: TipoReferenciaActualizada, Agregado: despues.ID, Version: despues.Version,
		Data: referenciaUnidad{Tipo: tipoUnidad, UnidadVista: VistaUnidad(despues)},
	})
}
