package dominio

import "github.com/google/uuid"

// Producto con sus unidades de venta. T4 solo lo lee para republicarlo
// (R328); los comandos y sus reglas llegan en T5.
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
type Isc struct {
	Sistema string
	Tasa    *Decimal
	Monto   *Decimal
}

// ProductoUnidad: unidad de venta, con los datos de su unidad de medida.
type ProductoUnidad struct {
	ID             uuid.UUID
	UnidadMedidaID uuid.UUID
	Nombre         string
	Abreviatura    string
	CodigoSunat    string
	Factor         Decimal
	EsBase         bool
	CodigoBarras   *string
	Activo         bool
}
