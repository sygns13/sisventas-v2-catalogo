package aplicacion

import (
	"context"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// CrearMaestro aplica POST /categorias, /marcas y /presentaciones (H-CAT-02).
func (s *Servicio) CrearMaestro(ctx context.Context, actor string, tipo dominio.TipoMaestro, d dominio.DatosMaestro) (dominio.Maestro, error) {
	d = d.Normalizar()
	var res dominio.Maestro
	err := s.repo.EnTx(ctx, func(tx Tx) error {
		if err := validarMaestro(ctx, tx, tipo, d, uuid.Nil); err != nil {
			return err
		}
		id, err := s.id()
		if err != nil {
			return err
		}
		res = dominio.NuevoMaestro(id, tipo, d)
		if err := tx.InsertarMaestro(ctx, res, actor); err != nil {
			return err
		}
		return registrarMaestro(ctx, tx, actor, AccionCrear, nil, res)
	})
	return res, err
}

// ModificarMaestro aplica PUT …/{id}. No republica productos: sus eventos
// solo llevan el id del maestro.
func (s *Servicio) ModificarMaestro(ctx context.Context, actor string, tipo dominio.TipoMaestro, id uuid.UUID, version int, d dominio.DatosMaestro) (dominio.Maestro, error) {
	d = d.Normalizar()
	var res dominio.Maestro
	err := s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := tx.MaestroParaActualizar(ctx, tipo, id)
		if err != nil {
			return err
		}
		if actual.Version != version {
			return dominio.ErrVersion
		}
		if err := validarMaestro(ctx, tx, tipo, d, id); err != nil {
			return err
		}
		res = actual.Modificar(d)
		if err := tx.GuardarMaestro(ctx, res, actor); err != nil {
			return err
		}
		return registrarMaestro(ctx, tx, actor, AccionModificar, &actual, res)
	})
	return res, err
}

// CambiarEstadoMaestro aplica POST …/activar y …/desactivar. Idempotente:
// sin cambio no sube la versión ni publica. Desactivar uno que usan
// productos activos → *dominio.ErrMaestroEnUso (CAT-R6).
func (s *Servicio) CambiarEstadoMaestro(ctx context.Context, actor string, tipo dominio.TipoMaestro, id uuid.UUID, activo bool) error {
	return s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := tx.MaestroParaActualizar(ctx, tipo, id)
		if err != nil {
			return err
		}
		nuevo, cambio := actual.ConActivo(activo)
		if !cambio {
			return nil
		}
		if !activo {
			n, err := tx.ProductosActivosDeMaestro(ctx, tipo, id)
			if err != nil {
				return err
			}
			if n > 0 {
				return &dominio.ErrMaestroEnUso{ProductosActivos: n}
			}
		}
		if err := tx.GuardarMaestro(ctx, nuevo, actor); err != nil {
			return err
		}
		return registrarMaestro(ctx, tx, actor, accionEstado(activo), &actual, nuevo)
	})
}

// validarMaestro: formato y unicidad del nombre por tenant (L3).
func validarMaestro(ctx context.Context, tx Tx, tipo dominio.TipoMaestro, d dominio.DatosMaestro, excluir uuid.UUID) error {
	if err := d.Validar().Err(); err != nil {
		return err
	}
	dup, err := tx.ExisteMaestro(ctx, tipo, d.Nombre, excluir)
	if err != nil {
		return err
	}
	if dup {
		return dominio.Validacion("nombre", MsgMaestroDuplicado[tipo])
	}
	return nil
}

func registrarMaestro(ctx context.Context, tx Tx, actor, accion string, antes *dominio.Maestro, despues dominio.Maestro) error {
	a := Auditoria{
		Actor: actor, Accion: accion, Entidad: entidadMaestro[despues.Tipo], EntidadID: despues.ID.String(),
		Despues: VistaMaestro(despues),
	}
	if antes != nil {
		a.Antes = VistaMaestro(*antes)
	}
	if err := tx.Auditar(ctx, a); err != nil {
		return err
	}
	return tx.Publicar(ctx, Evento{
		Tipo: TipoReferenciaActualizada, Agregado: despues.ID, Version: despues.Version,
		Data: referenciaMaestro{Tipo: string(despues.Tipo), MaestroVista: VistaMaestro(despues)},
	})
}
