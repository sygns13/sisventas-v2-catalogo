package dominio

import (
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// TipoMaestro: los tres maestros que solo tienen nombre. Los valores son los
// de `tipo` en ReferenciaCatalogoActualizada.
type TipoMaestro string

// Tipos de maestro. Categorías planas (R330).
const (
	Categoria    TipoMaestro = "CATEGORIA"
	Marca        TipoMaestro = "MARCA"
	Presentacion TipoMaestro = "PRESENTACION"
)

// Largos máximos del contrato (los del legado, R327).
const (
	maxNombreMaestro = 250
	maxNombreUnidad  = 200
	maxAbreviatura   = 45
)

// Maestro: categoría, marca o presentación (H-CAT-02). Nunca se borra: se
// desactiva (CAT-R4).
type Maestro struct {
	ID      uuid.UUID
	Tipo    TipoMaestro
	Nombre  string
	Activo  bool
	Version int
}

// DatosMaestro: lo que el usuario envía (MaestroDatos del contrato).
type DatosMaestro struct {
	Nombre string
}

// Normalizar recorta los textos.
func (d DatosMaestro) Normalizar() DatosMaestro {
	d.Nombre = strings.TrimSpace(d.Nombre)
	return d
}

// Validar revisa los datos ya normalizados. La unicidad (L3) la verifica el
// caso de uso.
func (d DatosMaestro) Validar() Errores {
	errs := Errores{}
	requerido(errs, "nombre", d.Nombre, maxNombreMaestro)
	return errs
}

// NuevoMaestro arma un maestro activo, versión 1.
func NuevoMaestro(id uuid.UUID, tipo TipoMaestro, d DatosMaestro) Maestro {
	return Maestro{ID: id, Tipo: tipo, Nombre: d.Nombre, Activo: true, Version: 1}
}

// Modificar aplica los datos y sube la versión.
func (m Maestro) Modificar(d DatosMaestro) Maestro {
	m.Nombre = d.Nombre
	m.Version++
	return m
}

// ConActivo cambia el estado; sin cambio no sube la versión.
func (m Maestro) ConActivo(activo bool) (Maestro, bool) {
	if m.Activo == activo {
		return m, false
	}
	m.Activo = activo
	m.Version++
	return m, true
}

// UnidadMedida del tenant, con su código SUNAT (H-CAT-02, CAT-R8).
type UnidadMedida struct {
	ID             uuid.UUID
	Nombre         string
	Abreviatura    string
	CodigoSunat    string
	FactorSugerido *Decimal // se propone al asignarla a un producto
	Activo         bool
	Version        int
}

// DatosUnidad: lo que el usuario envía (UnidadMedidaDatos del contrato).
type DatosUnidad struct {
	Nombre         string
	Abreviatura    string
	CodigoSunat    string
	FactorSugerido *string // decimal en texto; lo interpreta Validar
}

// Normalizar recorta los textos.
func (d DatosUnidad) Normalizar() DatosUnidad {
	d.Nombre = strings.TrimSpace(d.Nombre)
	d.Abreviatura = strings.TrimSpace(d.Abreviatura)
	d.CodigoSunat = strings.TrimSpace(d.CodigoSunat)
	return d
}

var reCodigoSunat = regexp.MustCompile(`^[0-9A-Z]{2,3}$`)

// Validar revisa los datos ya normalizados y devuelve el factor sugerido
// interpretado. La unicidad (L3) y que el código SUNAT esté activo en el
// catálogo 03 (CAT-R8) los verifica el caso de uso.
func (d DatosUnidad) Validar() (*Decimal, Errores) {
	errs := Errores{}
	requerido(errs, "nombre", d.Nombre, maxNombreUnidad)
	requerido(errs, "abreviatura", d.Abreviatura, maxAbreviatura)
	switch {
	case d.CodigoSunat == "":
		errs.Agregar("codigoSunat", "Es obligatorio.")
	case !reCodigoSunat.MatchString(d.CodigoSunat):
		errs.Agregar("codigoSunat", MsgCodigoSunat)
	}
	if d.FactorSugerido == nil {
		return nil, errs
	}
	f, err := ParseDecimal(*d.FactorSugerido)
	if err != nil || f == 0 {
		errs.Agregar("factorSugerido", "Debe ser un número mayor que 0, con hasta 12 enteros y 6 decimales.")
		return nil, errs
	}
	return &f, errs
}

// MsgCodigoSunat: código con formato inválido, inexistente o inactivo.
const MsgCodigoSunat = "No es una unidad disponible del catálogo SUNAT 03."

// NuevaUnidad arma una unidad activa, versión 1.
func NuevaUnidad(id uuid.UUID, d DatosUnidad, factor *Decimal) UnidadMedida {
	u := UnidadMedida{ID: id, Activo: true}.Modificar(d, factor)
	return u
}

// Modificar aplica los datos y sube la versión.
func (u UnidadMedida) Modificar(d DatosUnidad, factor *Decimal) UnidadMedida {
	u.Nombre, u.Abreviatura, u.CodigoSunat, u.FactorSugerido = d.Nombre, d.Abreviatura, d.CodigoSunat, factor
	u.Version++
	return u
}

// ConActivo cambia el estado; sin cambio no sube la versión.
func (u UnidadMedida) ConActivo(activo bool) (UnidadMedida, bool) {
	if u.Activo == activo {
		return u, false
	}
	u.Activo = activo
	u.Version++
	return u, true
}

// CambiaEnProductos indica si el cambio u → n toca lo que los eventos
// Producto* copian de la unidad (R328). El factor sugerido y el estado no.
func (u UnidadMedida) CambiaEnProductos(n UnidadMedida) bool {
	return u.Nombre != n.Nombre || u.Abreviatura != n.Abreviatura || u.CodigoSunat != n.CodigoSunat
}
