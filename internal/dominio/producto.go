package dominio

import (
	"strings"

	"github.com/google/uuid"
)

// TipoBien: único tipo de ítem que se crea en esta entrega; SERVICIO está
// reservado (CAT-R9).
const TipoBien = "BIEN"

// Largos máximos del contrato (los del legado, R327).
const (
	maxCodigoProducto = 200
	maxNombreProducto = 150
	maxDescripcion    = 500
	maxUbicacion      = 100
	maxCodigoBarras   = 50
)

const (
	unidadDecimal     Decimal = 1_000_000   // 1
	cienPorCiento     Decimal = 100_000_000 // 100
	sistemaIscFijo            = "02"        // catálogo 08: monto fijo
	sistemaIscPublico         = "03"        // catálogo 08: precio de venta al público
)

// Producto con sus unidades de venta (H-CAT-01, H-CAT-03). La versión cubre
// también a las unidades. Nunca se borra: se desactiva (CAT-R4).
type Producto struct {
	ID                  uuid.UUID
	Codigo              string
	Nombre              string
	Descripcion         *string
	TipoItem            string
	CategoriaID         uuid.UUID
	MarcaID             *uuid.UUID
	PresentacionID      *uuid.UUID
	AfectacionIgv       string
	CodigoTasa          *string
	Isc                 *Isc
	Icbper              bool
	CodigoProductoSunat *string
	ControlaLotes       bool
	StockMinimo         *Decimal
	Ubicacion           *string
	Activo              bool
	Version             int
	Unidades            []ProductoUnidad
}

// Isc del ítem (R322): Tasa en los sistemas 01 y 03; Monto en el 02.
// PrecioSugerido solo en el 03: soles por unidad base, con ISC e IGV (R506);
// nil si el producto se registró antes de que existiera el dato (R507).
type Isc struct {
	Sistema        string
	Tasa           *Decimal
	Monto          *Decimal
	PrecioSugerido *Decimal
}

// DatosProducto: lo que el usuario envía (ProductoCambio del contrato; el
// alta agrega las unidades). Los decimales van en texto: los interpreta Validar.
type DatosProducto struct {
	Codigo              string
	Nombre              string
	Descripcion         *string
	CategoriaID         uuid.UUID
	MarcaID             *uuid.UUID
	PresentacionID      *uuid.UUID
	AfectacionIgv       string
	CodigoTasa          *string
	Isc                 *DatosIsc
	Icbper              bool
	CodigoProductoSunat *string
	ControlaLotes       bool
	StockMinimo         *string
	Ubicacion           *string
}

// DatosIsc: IscPorcentual o IscMontoFijo del contrato.
type DatosIsc struct {
	Sistema                     string
	Tasa, Monto, PrecioSugerido *string
}

// Normalizar recorta los textos.
func (d DatosProducto) Normalizar() DatosProducto {
	d.Codigo = strings.TrimSpace(d.Codigo)
	d.Nombre = strings.TrimSpace(d.Nombre)
	d.Descripcion = recortarONulo(d.Descripcion)
	d.Ubicacion = recortarONulo(d.Ubicacion)
	d.CodigoTasa = recortar(d.CodigoTasa)
	d.CodigoProductoSunat = recortar(d.CodigoProductoSunat)
	return d
}

// Mensajes de los datos tributarios.
const (
	MsgAfectacion      = "No es un código del catálogo SUNAT 07."
	MsgTasaSinGravar   = "Solo se indica en productos gravados con IGV o IVAP (afectación 10 a 17)."
	MsgTasaInexistente = "La empresa no tiene una tasa con ese nombre."
)

// Validar revisa los datos ya normalizados y devuelve el producto con esos
// datos, sin identidad, estado ni unidades. La unicidad (CAT-R1, CAT-R2) y
// que existan los maestros, la afectación y la tasa los verifica el caso de uso.
func (d DatosProducto) Validar() (Producto, Errores) {
	errs := Errores{}
	requerido(errs, "codigo", d.Codigo, maxCodigoProducto)
	requerido(errs, "nombre", d.Nombre, maxNombreProducto)
	if d.Descripcion != nil {
		formato(errs, "descripcion", *d.Descripcion, maxDescripcion, controlSalvoSaltos)
	}
	opcional(errs, "codigoProductoSunat", d.CodigoProductoSunat, sinLimiteDeLargo)
	opcional(errs, "ubicacion", d.Ubicacion, maxUbicacion)
	opcional(errs, "codigoTasa", d.CodigoTasa, sinLimiteDeLargo)
	if !esAfectacion(d.AfectacionIgv) {
		errs.Agregar("afectacionIgv", MsgAfectacion)
	} else if d.CodigoTasa != nil && !gravada(d.AfectacionIgv) {
		errs.Agregar("codigoTasa", MsgTasaSinGravar)
	}
	p := Producto{
		Codigo: d.Codigo, Nombre: d.Nombre, Descripcion: d.Descripcion, TipoItem: TipoBien,
		CategoriaID: d.CategoriaID, MarcaID: d.MarcaID, PresentacionID: d.PresentacionID,
		AfectacionIgv: d.AfectacionIgv, CodigoTasa: d.CodigoTasa, Icbper: d.Icbper,
		CodigoProductoSunat: d.CodigoProductoSunat, ControlaLotes: d.ControlaLotes, Ubicacion: d.Ubicacion,
	}
	if d.StockMinimo != nil {
		s, err := ParseDecimal(*d.StockMinimo)
		if err != nil {
			errs.Agregar("stockMinimo", msgNoNegativo)
		}
		p.StockMinimo = &s
	}
	if d.Isc != nil {
		p.Isc = d.Isc.validar(errs)
	}
	return p, errs
}

// esAfectacion: dos dígitos (formato del catálogo 07).
func esAfectacion(c string) bool {
	return len(c) == 2 && c[0] >= '0' && c[0] <= '9' && c[1] >= '0' && c[1] <= '9'
}

// gravada: afectaciones 10 a 17 del catálogo 07 (IGV e IVAP), las únicas que
// llevan una tasa.
func gravada(afectacion string) bool { return afectacion[0] == '1' }

// validar: sistema 01 y 03 con tasa; 02 con monto fijo (R322); el 03, además,
// con el precio sugerido al público (R507).
func (d DatosIsc) validar(errs Errores) *Isc {
	isc := &Isc{Sistema: d.Sistema}
	switch d.Sistema {
	case "01", sistemaIscPublico:
		if d.Monto != nil {
			errs.Agregar("isc.monto", "Solo se indica en el sistema 02.")
		}
		if d.Tasa == nil {
			errs.Agregar("isc.tasa", msgObligatorio)
			break
		}
		t, err := ParseDecimal(*d.Tasa)
		if err != nil || t == 0 || t > cienPorCiento {
			errs.Agregar("isc.tasa", "Debe ser un porcentaje mayor que 0 y hasta 100, con hasta 6 decimales.")
		}
		isc.Tasa = &t
	case sistemaIscFijo:
		if d.Tasa != nil {
			errs.Agregar("isc.tasa", "Solo se indica en los sistemas 01 y 03.")
		}
		if d.Monto == nil {
			errs.Agregar("isc.monto", msgObligatorio)
			break
		}
		m, err := ParseDecimal(*d.Monto)
		if err != nil || m == 0 {
			errs.Agregar("isc.monto", msgPositivo)
		}
		isc.Monto = &m
	default:
		errs.Agregar("isc.sistema", "Debe ser 01, 02 o 03 (catálogo SUNAT 08).")
		return isc
	}
	switch {
	case d.Sistema != sistemaIscPublico:
		if d.PrecioSugerido != nil {
			errs.Agregar("isc.precioSugerido", "Solo se indica en el sistema 03.")
		}
	case d.PrecioSugerido == nil:
		errs.Agregar("isc.precioSugerido", msgObligatorio)
	default:
		s, err := ParseDecimal(*d.PrecioSugerido)
		if err != nil || s == 0 {
			errs.Agregar("isc.precioSugerido", msgPositivo)
		}
		isc.PrecioSugerido = &s
	}
	return isc
}

// NuevoProducto completa el alta: activo, versión 1. datos sale de
// DatosProducto.Validar y unidades de NuevasUnidades.
func NuevoProducto(id uuid.UUID, datos Producto, unidades []ProductoUnidad) Producto {
	datos.ID, datos.Unidades, datos.Activo, datos.Version = id, unidades, true, 1
	return datos
}

// Modificar aplica los datos de DatosProducto.Validar y sube la versión.
// Conserva identidad, tipo, estado y unidades (van aparte, R323).
func (p Producto) Modificar(datos Producto) Producto {
	datos.ID, datos.TipoItem, datos.Activo, datos.Unidades = p.ID, p.TipoItem, p.Activo, p.Unidades
	datos.Version = p.Version + 1
	return datos
}

// ConActivo cambia el estado; sin cambio no sube la versión.
func (p Producto) ConActivo(activo bool) (Producto, bool) {
	if p.Activo == activo {
		return p, false
	}
	p.Activo = activo
	p.Version++
	return p, true
}
