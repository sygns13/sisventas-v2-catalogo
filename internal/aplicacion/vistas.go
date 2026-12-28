package aplicacion

import (
	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Tipos de evento (contratos/eventos/catalogo, design §4).
const (
	TipoReferenciaActualizada  = "pe.sisventas.catalogo.ReferenciaCatalogoActualizada.v1"
	TipoProductoRegistrado     = "pe.sisventas.catalogo.ProductoRegistrado.v1"
	TipoProductoActualizado    = "pe.sisventas.catalogo.ProductoActualizado.v1"
	TipoProductoDadoDeBaja     = "pe.sisventas.catalogo.ProductoDadoDeBaja.v1"
	TipoUnidadVentaActualizada = "pe.sisventas.catalogo.UnidadVentaProductoActualizada.v1"
)

// tipoUnidad: `tipo` de las unidades de medida en ReferenciaCatalogoActualizada.
const tipoUnidad = "UNIDAD"

// Acciones y entidades de la auditoría (R319).
const (
	AccionCrear      = "CREAR"
	AccionModificar  = "MODIFICAR"
	AccionActivar    = "ACTIVAR"
	AccionDesactivar = "DESACTIVAR"
	EntidadUnidad    = "unidad_medida"
	EntidadProducto  = "producto"
)

var entidadMaestro = map[dominio.TipoMaestro]string{
	dominio.Categoria:    "categoria",
	dominio.Marca:        "marca",
	dominio.Presentacion: "presentacion",
}

// Mensajes de unicidad (L3, CAT-R1, CAT-R2); el adaptador pg los usa también cuando el
// índice único rechaza una carrera.
const (
	MsgUnidadNombreDuplicado      = "Ya existe una unidad de medida con ese nombre."
	MsgUnidadAbreviaturaDuplicada = "Ya existe una unidad de medida con esa abreviatura."
	MsgCodigoDuplicado            = "Ya lo usa otro producto, como código o como código de barras."
	MsgBarrasDuplicado            = "Ya lo usa otro producto, como código de barras o como código."
	MsgCombinacionDuplicada       = "Ya existe un producto con ese nombre, categoría, marca y presentación."
)

// MsgMaestroDuplicado: nombre repetido, por tipo de maestro.
var MsgMaestroDuplicado = map[dominio.TipoMaestro]string{
	dominio.Categoria:    "Ya existe una categoría con ese nombre.",
	dominio.Marca:        "Ya existe una marca con ese nombre.",
	dominio.Presentacion: "Ya existe una presentación con ese nombre.",
}

// MaestroVista: Maestro del contrato REST; también en el evento y la auditoría.
type MaestroVista struct {
	ID      uuid.UUID `json:"id"`
	Nombre  string    `json:"nombre"`
	Activo  bool      `json:"activo"`
	Version int       `json:"version"`
}

// VistaMaestro convierte la entidad.
func VistaMaestro(m dominio.Maestro) MaestroVista {
	return MaestroVista{ID: m.ID, Nombre: m.Nombre, Activo: m.Activo, Version: m.Version}
}

// UnidadVista: UnidadMedida del contrato REST; también en el evento y la auditoría.
type UnidadVista struct {
	ID             uuid.UUID `json:"id"`
	Nombre         string    `json:"nombre"`
	Abreviatura    string    `json:"abreviatura"`
	CodigoSunat    string    `json:"codigoSunat"`
	FactorSugerido *string   `json:"factorSugerido"`
	Activo         bool      `json:"activo"`
	Version        int       `json:"version"`
}

// VistaUnidad convierte la entidad.
func VistaUnidad(u dominio.UnidadMedida) UnidadVista {
	return UnidadVista{
		ID: u.ID, Nombre: u.Nombre, Abreviatura: u.Abreviatura, CodigoSunat: u.CodigoSunat,
		FactorSugerido: texto(u.FactorSugerido), Activo: u.Activo, Version: u.Version,
	}
}

// referenciaMaestro y referenciaUnidad: data de ReferenciaCatalogoActualizada (Referencia de
// _tipos/catalogo) = tipo + la vista del maestro o de la unidad.
type referenciaMaestro struct {
	Tipo string `json:"tipo"`
	MaestroVista
}

type referenciaUnidad struct {
	Tipo string `json:"tipo"`
	UnidadVista
}

// ProductoVista: Producto del contrato REST y de _tipos/catalogo (data de los
// eventos Producto*); también en la auditoría.
type ProductoVista struct {
	ID                  uuid.UUID             `json:"id"`
	Codigo              string                `json:"codigo"`
	Nombre              string                `json:"nombre"`
	Descripcion         *string               `json:"descripcion"`
	TipoItem            string                `json:"tipoItem"`
	CategoriaID         uuid.UUID             `json:"categoriaId"`
	MarcaID             *uuid.UUID            `json:"marcaId"`
	PresentacionID      *uuid.UUID            `json:"presentacionId"`
	AfectacionIgv       string                `json:"afectacionIgv"`
	CodigoTasa          *string               `json:"codigoTasa"`
	Isc                 *IscVista             `json:"isc"`
	Icbper              bool                  `json:"icbper"`
	CodigoProductoSunat *string               `json:"codigoProductoSunat"`
	ControlaLotes       bool                  `json:"controlaLotes"`
	StockMinimo         *string               `json:"stockMinimo"`
	Ubicacion           *string               `json:"ubicacion"`
	Activo              bool                  `json:"activo"`
	Version             int                   `json:"version"`
	Unidades            []ProductoUnidadVista `json:"unidades"`
}

// IscVista: {sistema, tasa} o {sistema, monto} (R322); en el 03, además,
// precioSugerido, si se registró (R506, R507).
type IscVista struct {
	Sistema        string  `json:"sistema"`
	Tasa           *string `json:"tasa,omitempty"`
	Monto          *string `json:"monto,omitempty"`
	PrecioSugerido *string `json:"precioSugerido,omitempty"`
}

// ProductoUnidadVista: unidad de venta dentro de ProductoVista.
type ProductoUnidadVista struct {
	ID                uuid.UUID `json:"id"`
	UnidadMedidaID    uuid.UUID `json:"unidadMedidaId"`
	Nombre            string    `json:"nombre"`
	Abreviatura       string    `json:"abreviatura"`
	CodigoUnidadSunat string    `json:"codigoUnidadSunat"`
	Factor            string    `json:"factor"`
	EsBase            bool      `json:"esBase"`
	CodigoBarras      *string   `json:"codigoBarras"`
	Activo            bool      `json:"activo"`
}

// unidadesProducto: data de UnidadVentaProductoActualizada.
type unidadesProducto struct {
	ProductoID uuid.UUID             `json:"productoId"`
	Unidades   []ProductoUnidadVista `json:"unidades"`
	Version    int                   `json:"version"`
}

// VistaProducto convierte la entidad.
func VistaProducto(p dominio.Producto) ProductoVista {
	v := ProductoVista{
		ID: p.ID, Codigo: p.Codigo, Nombre: p.Nombre, Descripcion: p.Descripcion, TipoItem: p.TipoItem,
		CategoriaID: p.CategoriaID, MarcaID: p.MarcaID, PresentacionID: p.PresentacionID,
		AfectacionIgv: p.AfectacionIgv, CodigoTasa: p.CodigoTasa, Icbper: p.Icbper,
		CodigoProductoSunat: p.CodigoProductoSunat, ControlaLotes: p.ControlaLotes,
		StockMinimo: texto(p.StockMinimo), Ubicacion: p.Ubicacion, Activo: p.Activo, Version: p.Version,
		Unidades: make([]ProductoUnidadVista, 0, len(p.Unidades)),
	}
	if p.Isc != nil {
		v.Isc = &IscVista{Sistema: p.Isc.Sistema, Tasa: texto(p.Isc.Tasa), Monto: texto(p.Isc.Monto), PrecioSugerido: texto(p.Isc.PrecioSugerido)}
	}
	for _, u := range p.Unidades {
		v.Unidades = append(v.Unidades, ProductoUnidadVista{
			ID: u.ID, UnidadMedidaID: u.UnidadMedidaID, Nombre: u.Nombre, Abreviatura: u.Abreviatura,
			CodigoUnidadSunat: u.CodigoSunat, Factor: u.Factor.String(), EsBase: u.EsBase,
			CodigoBarras: u.CodigoBarras, Activo: u.Activo,
		})
	}
	return v
}

func texto(d *dominio.Decimal) *string {
	if d == nil {
		return nil
	}
	return new(d.String())
}
