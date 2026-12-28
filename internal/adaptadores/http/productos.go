package httpapi

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// productoJSON = ProductoCambio del contrato. Punteros: distinguir "falta" de "vacío".
type productoJSON struct {
	Codigo              *string  `json:"codigo"`
	Nombre              *string  `json:"nombre"`
	Descripcion         *string  `json:"descripcion"`
	CategoriaID         *string  `json:"categoriaId"`
	MarcaID             *string  `json:"marcaId"`
	PresentacionID      *string  `json:"presentacionId"`
	AfectacionIgv       *string  `json:"afectacionIgv"`
	CodigoTasa          *string  `json:"codigoTasa"`
	Isc                 *iscJSON `json:"isc"`
	Icbper              bool     `json:"icbper"`
	CodigoProductoSunat *string  `json:"codigoProductoSunat"`
	ControlaLotes       bool     `json:"controlaLotes"`
	StockMinimo         *string  `json:"stockMinimo"`
	Ubicacion           *string  `json:"ubicacion"`
}

type iscJSON struct {
	Sistema        *string `json:"sistema"`
	Tasa           *string `json:"tasa"`
	Monto          *string `json:"monto"`
	PrecioSugerido *string `json:"precioSugerido"`
}

// productoAltaJSON = ProductoAlta: agrega las unidades de venta.
type productoAltaJSON struct {
	productoJSON
	Unidades *[]unidadVentaJSON `json:"unidades"`
}

// unidadesJSON = UnidadesCambio.
type unidadesJSON struct {
	Unidades *[]unidadVentaJSON `json:"unidades"`
}

type unidadVentaJSON struct {
	UnidadMedidaID *string `json:"unidadMedidaId"`
	Factor         *string `json:"factor"`
	EsBase         bool    `json:"esBase"`
	CodigoBarras   *string `json:"codigoBarras"`
}

// leerUUID interpreta un id del cuerpo; mal formado → error del campo.
func leerUUID(errs dominio.Errores, campo string, v *string) *uuid.UUID {
	if v == nil {
		return nil
	}
	id, err := uuid.Parse(*v)
	if err != nil {
		errs.Agregar(campo, "No es un identificador válido.")
		return nil
	}
	return &id
}

func (j productoJSON) datos(errs dominio.Errores) dominio.DatosProducto {
	obligatorios(errs, map[string]bool{
		"codigo": j.Codigo == nil, "nombre": j.Nombre == nil, "categoriaId": j.CategoriaID == nil,
		"afectacionIgv": j.AfectacionIgv == nil, "isc.sistema": j.Isc != nil && j.Isc.Sistema == nil,
	})
	d := dominio.DatosProducto{
		Codigo: valor(j.Codigo), Nombre: valor(j.Nombre), Descripcion: j.Descripcion,
		CategoriaID: valor(leerUUID(errs, "categoriaId", j.CategoriaID)), MarcaID: leerUUID(errs, "marcaId", j.MarcaID),
		PresentacionID: leerUUID(errs, "presentacionId", j.PresentacionID),
		AfectacionIgv:  valor(j.AfectacionIgv), CodigoTasa: j.CodigoTasa, Icbper: j.Icbper,
		CodigoProductoSunat: j.CodigoProductoSunat, ControlaLotes: j.ControlaLotes, StockMinimo: j.StockMinimo, Ubicacion: j.Ubicacion,
	}
	if j.Isc != nil {
		d.Isc = &dominio.DatosIsc{Sistema: valor(j.Isc.Sistema), Tasa: j.Isc.Tasa, Monto: j.Isc.Monto, PrecioSugerido: j.Isc.PrecioSugerido}
	}
	return d
}

func datosUnidades(errs dominio.Errores, us *[]unidadVentaJSON) []dominio.DatosUnidadVenta {
	if us == nil {
		obligatorios(errs, map[string]bool{"unidades": true})
		return nil
	}
	out := make([]dominio.DatosUnidadVenta, 0, len(*us))
	for i, u := range *us {
		campo := dominio.CampoUnidad(i, "unidadMedidaId")
		obligatorios(errs, map[string]bool{campo: u.UnidadMedidaID == nil, dominio.CampoUnidad(i, "factor"): u.Factor == nil})
		out = append(out, dominio.DatosUnidadVenta{
			UnidadMedidaID: valor(leerUUID(errs, campo, u.UnidadMedidaID)), Factor: valor(u.Factor), EsBase: u.EsBase, CodigoBarras: u.CodigoBarras,
		})
	}
	return out
}

func valor[T any](v *T) (cero T) {
	if v == nil {
		return cero
	}
	return *v
}

// POST /productos, con Idempotency-Key.
func (h handlers) crearProducto(w http.ResponseWriter, r *http.Request) {
	var j productoAltaJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	d, us := j.datos(errs), datosUnidades(errs, j.Unidades)
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	p, err := h.cat.CrearProducto(r.Context(), actor(r), d, us)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	w.Header().Set("Location", Prefijo+"/productos/"+p.ID.String())
	escribirJSON(w, r, http.StatusCreated, p.Version, aplicacion.VistaProducto(p))
}

// PUT /productos/{id}.
func (h handlers) modificarProducto(w http.ResponseWriter, r *http.Request) {
	id, version, err := leerModificacion(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	var j productoJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	d := j.datos(errs)
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	p, err := h.cat.ModificarProducto(r.Context(), actor(r), id, version, d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, p.Version, aplicacion.VistaProducto(p))
}

// PUT /productos/{id}/unidades.
func (h handlers) reemplazarUnidades(w http.ResponseWriter, r *http.Request) {
	id, version, err := leerModificacion(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	var j unidadesJSON
	if err := leerJSON(w, r, &j); err != nil {
		escribirError(w, r, err)
		return
	}
	errs := dominio.Errores{}
	us := datosUnidades(errs, j.Unidades)
	if err := errs.Err(); err != nil {
		escribirError(w, r, err)
		return
	}
	p, err := h.cat.ReemplazarUnidades(r.Context(), actor(r), id, version, us)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, p.Version, aplicacion.VistaProducto(p))
}

func (h handlers) estadoProducto(activo bool) http.HandlerFunc {
	return cambiarEstado(func(ctx context.Context, actor string, id uuid.UUID) error {
		return h.cat.CambiarEstadoProducto(ctx, actor, id, activo)
	})
}
