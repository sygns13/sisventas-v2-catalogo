package aplicacion

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Orden de bloqueo de los comandos de producto: candado de productos del
// tenant → maestros y unidades de medida (FOR SHARE) → producto. El mismo de
// las unidades de medida (maestro → productos): no se interbloquean.

// CrearProducto aplica POST /productos (H-CAT-01, H-CAT-03, H-CAT-04).
func (s *Servicio) CrearProducto(ctx context.Context, actor string, d dominio.DatosProducto, us []dominio.DatosUnidadVenta) (dominio.Producto, error) {
	d = d.Normalizar()
	var res dominio.Producto
	err := s.repo.EnTx(ctx, func(tx Tx) error {
		if err := tx.BloquearProductos(ctx); err != nil {
			return err
		}
		datos, errs := d.Validar()
		if err := validarReferencias(ctx, tx, datos, errs); err != nil {
			return err
		}
		lista, err := validarUnidadesVenta(ctx, tx, us, errs)
		if err != nil {
			return err
		}
		if err := validarUnicidad(ctx, tx, datos, errs); err != nil {
			return err
		}
		if err := validarCodigosBarras(ctx, tx, lista, uuid.Nil, errs); err != nil {
			return err
		}
		if err := errs.Err(); err != nil {
			return err
		}
		id, err := s.id()
		if err != nil {
			return err
		}
		unidades, err := dominio.NuevasUnidades(lista, s.id)
		if err != nil {
			return err
		}
		res = dominio.NuevoProducto(id, datos, unidades)
		if err := tx.InsertarProducto(ctx, res, actor); err != nil {
			return err
		}
		return registrarProducto(ctx, tx, actor, AccionCrear, nil, res, TipoProductoRegistrado)
	})
	return res, err
}

// ModificarProducto aplica PUT /productos/{id}: todo menos las unidades
// (R323). Cambiar "controla lotes" consulta a Inventario (CAT-R7).
func (s *Servicio) ModificarProducto(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosProducto) (dominio.Producto, error) {
	d = d.Normalizar()
	var res dominio.Producto
	err := s.conInventario(ctx, id, func(tx Tx, consultar func() (dominio.Existencias, error)) error {
		if err := tx.BloquearProductos(ctx); err != nil {
			return err
		}
		datos, errs := d.Validar()
		if err := validarReferencias(ctx, tx, datos, errs); err != nil {
			return err
		}
		actual, err := productoConVersion(ctx, tx, id, version)
		if err != nil {
			return err
		}
		res = actual.Modificar(datos)
		if err := validarUnicidad(ctx, tx, res, errs); err != nil {
			return err
		}
		if err := errs.Err(); err != nil {
			return err
		}
		if res.ControlaLotes != actual.ControlaLotes {
			ex, err := consultar()
			if err != nil {
				return err
			}
			if ex.EnUso() {
				return dominio.Validacion("controlaLotes", dominio.MsgLotesConStock)
			}
		}
		if err := tx.GuardarProducto(ctx, res, actor); err != nil {
			return err
		}
		return registrarProducto(ctx, tx, actor, AccionModificar, &actual, res, TipoProductoActualizado)
	})
	return res, err
}

// ReemplazarUnidades aplica PUT /productos/{id}/unidades (H-CAT-03, R323).
// Cambiar la unidad base o un factor consulta a Inventario (CAT-R7).
func (s *Servicio) ReemplazarUnidades(ctx context.Context, actor string, id uuid.UUID, version int, us []dominio.DatosUnidadVenta) (dominio.Producto, error) {
	var res dominio.Producto
	err := s.conInventario(ctx, id, func(tx Tx, consultar func() (dominio.Existencias, error)) error {
		if err := tx.BloquearProductos(ctx); err != nil {
			return err
		}
		errs := dominio.Errores{}
		lista, err := validarUnidadesVenta(ctx, tx, us, errs)
		if err != nil {
			return err
		}
		actual, err := productoConVersion(ctx, tx, id, version)
		if err != nil {
			return err
		}
		if err := validarCodigosBarras(ctx, tx, lista, id, errs); err != nil {
			return err
		}
		if err := errs.Err(); err != nil {
			return err
		}
		var cambio dominio.CambioUnidades
		if res, cambio, err = actual.ReemplazarUnidades(lista, s.id); err != nil {
			return err
		}
		if cambio.RequiereInventario() {
			ex, err := consultar()
			if err != nil {
				return err
			}
			if err := ex.ValidarCambio(cambio); err != nil {
				return err
			}
		}
		if err := tx.GuardarProducto(ctx, res, actor); err != nil {
			return err
		}
		if err := tx.GuardarUnidadesVenta(ctx, id, cambio.Guardar); err != nil {
			return err
		}
		return registrarProducto(ctx, tx, actor, AccionModificar, &actual, res, TipoProductoActualizado, TipoUnidadVentaActualizada)
	})
	return res, err
}

// CambiarEstadoProducto aplica POST …/activar y …/desactivar. Idempotente:
// sin cambio no sube la versión ni publica. Desactivar se permite con
// existencias; activar exige que sus maestros estén activos (R329).
func (s *Servicio) CambiarEstadoProducto(ctx context.Context, actor string, id uuid.UUID, activo bool) error {
	return s.repo.EnTx(ctx, func(tx Tx) error {
		if err := tx.BloquearProductos(ctx); err != nil {
			return err
		}
		if activo {
			// Con el candado, nadie cambia sus maestros entre esta lectura y el bloqueo.
			ps, err := tx.Productos(ctx, []uuid.UUID{id})
			if err != nil {
				return err
			}
			if len(ps) == 1 && !ps[0].Activo {
				if err := validarMaestrosActivos(ctx, tx, ps[0]); err != nil {
					return err
				}
			}
		}
		actual, err := tx.ProductoParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		nuevo, cambio := actual.ConActivo(activo)
		if !cambio {
			return nil
		}
		if err := tx.GuardarProducto(ctx, nuevo, actor); err != nil {
			return err
		}
		tipo := TipoProductoDadoDeBaja
		if activo {
			tipo = TipoProductoActualizado // R324
		}
		return registrarProducto(ctx, tx, actor, accionEstado(activo), &actual, nuevo, tipo)
	})
}

// errConsultar: la transacción necesita la respuesta de Inventario.
var errConsultar = errors.New("aplicacion: falta consultar a Inventario")

// conInventario ejecuta fn en una transacción y, solo si fn pide consultar,
// la deshace, llama a Inventario fuera de ella (no se retienen bloqueos
// durante la llamada) y repite fn en otra con la respuesta. If-Match garantiza
// que las dos ven el mismo producto. Sin respuesta → dominio.ErrInventario.
//
// Un movimiento que Inventario registre entre la consulta y el commit no se
// ve: es la ventana aceptada de una validación entre servicios.
func (s *Servicio) conInventario(ctx context.Context, producto uuid.UUID, fn func(tx Tx, consultar func() (dominio.Existencias, error)) error) error {
	err := s.repo.EnTx(ctx, func(tx Tx) error {
		return fn(tx, func() (dominio.Existencias, error) { return dominio.Existencias{}, errConsultar })
	})
	if !errors.Is(err, errConsultar) {
		return err
	}
	ex, err := s.inventario.ExistenciasYMovimientos(ctx, producto)
	if err != nil {
		return fmt.Errorf("%w: %w", dominio.ErrInventario, err)
	}
	return s.repo.EnTx(ctx, func(tx Tx) error {
		return fn(tx, func() (_ dominio.Existencias, err error) {
			ex.InventarioEncendido, err = tx.InventarioEncendido(ctx)
			return ex, err
		})
	})
}

func productoConVersion(ctx context.Context, tx Tx, id uuid.UUID, version int) (dominio.Producto, error) {
	p, err := tx.ProductoParaActualizar(ctx, id)
	if err == nil && p.Version != version {
		err = dominio.ErrVersion
	}
	return p, err
}

// Los validar… agregan a errs los errores del usuario y devuelven solo los
// del puerto. No consultan la BD con un texto inválido (U+0000 la haría fallar).

// validarReferencias: afectación (CAT-R8), tasa (R199) y maestros activos.
func validarReferencias(ctx context.Context, tx Tx, p dominio.Producto, errs dominio.Errores) error {
	if errs["afectacionIgv"] == nil {
		ok, err := tx.ExisteAfectacionIgv(ctx, p.AfectacionIgv)
		if err != nil {
			return err
		}
		if !ok {
			errs.Agregar("afectacionIgv", dominio.MsgAfectacion)
		}
	}
	if p.CodigoTasa != nil && errs["codigoTasa"] == nil {
		ok, err := tx.ExisteTasa(ctx, *p.CodigoTasa)
		if err != nil {
			return err
		}
		if !ok {
			errs.Agregar("codigoTasa", dominio.MsgTasaInexistente)
		}
	}
	return validarMaestros(ctx, tx, p, errs)
}

// validarMaestros bloquea y exige activos la categoría, la marca y la presentación.
func validarMaestros(ctx context.Context, tx Tx, p dominio.Producto, errs dominio.Errores) error {
	for _, m := range []struct {
		campo string
		tipo  dominio.TipoMaestro
		id    *uuid.UUID
	}{
		{"categoriaId", dominio.Categoria, &p.CategoriaID},
		{"marcaId", dominio.Marca, p.MarcaID},
		{"presentacionId", dominio.Presentacion, p.PresentacionID},
	} {
		if m.id == nil {
			continue
		}
		activo, err := tx.MaestroActivo(ctx, m.tipo, *m.id)
		if err != nil {
			return err
		}
		if !activo {
			errs.Agregar(m.campo, dominio.MsgMaestroNoValido)
		}
	}
	return nil
}

// validarMaestrosActivos: R329, al reactivar. De las unidades de medida solo
// cuentan las de unidades de venta activas (como R333).
func validarMaestrosActivos(ctx context.Context, tx Tx, p dominio.Producto) error {
	errs := dominio.Errores{}
	if err := validarMaestros(ctx, tx, p, errs); err != nil {
		return err
	}
	var ids []uuid.UUID
	for _, u := range p.Unidades {
		if u.Activo {
			ids = append(ids, u.UnidadMedidaID)
		}
	}
	medidas, err := tx.UnidadesCompartidas(ctx, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if m := medidas[id]; !m.Activo {
			errs.Agregar("unidades", fmt.Sprintf("La unidad de medida %q está inactiva.", m.Nombre))
		}
	}
	return errs.Err()
}

// validarUnidadesVenta interpreta la lista y le pone los datos de cada
// unidad de medida, que debe existir y estar activa.
func validarUnidadesVenta(ctx context.Context, tx Tx, ds []dominio.DatosUnidadVenta, errs dominio.Errores) ([]dominio.ProductoUnidad, error) {
	lista, propios := dominio.ValidarUnidades(ds)
	for campo, msgs := range propios {
		errs[campo] = append(errs[campo], msgs...)
	}
	ids := make([]uuid.UUID, 0, len(lista))
	for _, u := range lista {
		ids = append(ids, u.UnidadMedidaID)
	}
	medidas, err := tx.UnidadesCompartidas(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range lista {
		m := medidas[lista[i].UnidadMedidaID]
		if !m.Activo {
			errs.Agregar(dominio.CampoUnidad(i, "unidadMedidaId"), dominio.MsgMaestroNoValido)
		}
		lista[i].Nombre, lista[i].Abreviatura, lista[i].CodigoSunat = m.Nombre, m.Abreviatura, m.CodigoSunat
	}
	return lista, nil
}

// validarUnicidad: código (CAT-R1) y combinación (CAT-R2) frente a los demás
// productos del tenant; p.ID es el propio (nulo en el alta).
func validarUnicidad(ctx context.Context, tx Tx, p dominio.Producto, errs dominio.Errores) error {
	if errs["codigo"] == nil {
		usados, err := tx.CodigosEnUso(ctx, []string{p.Codigo}, p.ID)
		if err != nil {
			return err
		}
		if len(usados) > 0 {
			errs.Agregar("codigo", MsgCodigoDuplicado)
		}
	}
	if errs["nombre"] == nil {
		dup, err := tx.ExisteCombinacion(ctx, p)
		if err != nil {
			return err
		}
		if dup {
			errs.Agregar("nombre", MsgCombinacionDuplicada)
		}
	}
	return nil
}

// validarCodigosBarras: ninguno lo usa otro producto, ni como código de
// barras ni como código (CAT-R1). El propio producto sí puede repetir su código.
func validarCodigosBarras(ctx context.Context, tx Tx, lista []dominio.ProductoUnidad, producto uuid.UUID, errs dominio.Errores) error {
	indice := map[string]int{}
	var codigos []string
	for i, u := range lista {
		if u.CodigoBarras != nil && errs[dominio.CampoUnidad(i, "codigoBarras")] == nil {
			indice[*u.CodigoBarras] = i
			codigos = append(codigos, *u.CodigoBarras)
		}
	}
	if len(codigos) == 0 {
		return nil
	}
	usados, err := tx.CodigosEnUso(ctx, codigos, producto)
	if err != nil {
		return err
	}
	for _, c := range usados {
		errs.Agregar(dominio.CampoUnidad(indice[c], "codigoBarras"), MsgBarrasDuplicado)
	}
	return nil
}

// registrarProducto audita el cambio y publica un evento por tipo, todos con
// la misma versión (R324).
func registrarProducto(ctx context.Context, tx Tx, actor, accion string, antes *dominio.Producto, despues dominio.Producto, tipos ...string) error {
	vista := VistaProducto(despues)
	a := Auditoria{Actor: actor, Accion: accion, Entidad: EntidadProducto, EntidadID: despues.ID.String(), Despues: vista}
	if antes != nil {
		a.Antes = VistaProducto(*antes)
	}
	if err := tx.Auditar(ctx, a); err != nil {
		return err
	}
	evs := make([]Evento, 0, len(tipos))
	for _, tipo := range tipos {
		ev := Evento{Tipo: tipo, Agregado: despues.ID, Version: despues.Version, Data: vista}
		if tipo == TipoUnidadVentaActualizada {
			ev.Data = unidadesProducto{ProductoID: despues.ID, Unidades: vista.Unidades, Version: despues.Version}
		}
		evs = append(evs, ev)
	}
	return tx.Publicar(ctx, evs...)
}
