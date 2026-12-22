// Package modelo tiene las entidades federadas y los escalares propios del
// subgrafo; el resto de los tipos son los de dominio (gqlgen.yml).
package modelo

import (
	"fmt"

	"github.com/99designs/gqlgen/graphql"

	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Producto: entidad que extienden Inventario (existencias) y Precios
// (promocionVigente).
type Producto struct{ dominio.Producto }

// IsEntity la marca como entidad federada.
func (Producto) IsEntity() {}

// ProductoUnidad: entidad que extiende Precios (precio). Lleva el id de su
// producto.
type ProductoUnidad struct{ aplicacion.UnidadVenta }

// IsEntity la marca como entidad federada.
func (ProductoUnidad) IsEntity() {}

// DeProductos envuelve los productos.
func DeProductos(ps []dominio.Producto) []*Producto {
	out := make([]*Producto, 0, len(ps))
	for _, p := range ps {
		out = append(out, &Producto{p})
	}
	return out
}

// Venta: las unidades de venta del producto que cumplen el filtro (nil =
// todas), con la base primero.
func (p *Producto) Venta(activo *bool) []*ProductoUnidad {
	out := make([]*ProductoUnidad, 0, len(p.Unidades))
	for _, u := range p.Unidades {
		if activo == nil || u.Activo == *activo {
			out = append(out, &ProductoUnidad{aplicacion.UnidadVenta{ProductoID: p.ID, ProductoUnidad: u}})
		}
	}
	return out
}

// MarshalDecimal escribe Decimal como texto, sin pasar por float (ADR-013).
func MarshalDecimal(d dominio.Decimal) graphql.Marshaler { return graphql.MarshalString(d.String()) }

// UnmarshalDecimal lee el texto del contrato.
func UnmarshalDecimal(v any) (dominio.Decimal, error) {
	s, ok := v.(string)
	if !ok {
		return 0, fmt.Errorf("se esperaba un texto para Decimal, no %T", v)
	}
	return dominio.ParseDecimal(s)
}
