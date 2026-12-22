package dominio

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// ProductoUnidad: unidad de venta, con los datos de su unidad de medida.
type ProductoUnidad struct {
	ID             uuid.UUID
	UnidadMedidaID uuid.UUID
	Nombre         string
	Abreviatura    string
	CodigoSunat    string
	Factor         Decimal // unidades base que contiene
	EsBase         bool
	CodigoBarras   *string
	Activo         bool
}

// DatosUnidadVenta: lo que el usuario envía (ProductoUnidadDatos del contrato).
type DatosUnidadVenta struct {
	UnidadMedidaID uuid.UUID
	Factor         string // decimal en texto; lo interpreta ValidarUnidades
	EsBase         bool
	CodigoBarras   *string
}

// Mensajes de las unidades de venta.
const (
	MsgUnaBase         = "Debe haber exactamente una unidad base."
	MsgFactorBase      = "El factor de la unidad base es 1."
	MsgUnidadRepetida  = "La unidad de medida está repetida en el producto."
	MsgBarrasRepetido  = "El código de barras está repetido en el producto (cuentan las unidades desactivadas)."
	MsgBaseOmitida     = "La unidad base no se puede quitar del producto."
	MsgMaestroNoValido = "No existe o está inactivo."
	MsgLotesConStock   = "No se puede cambiar: el producto tiene existencias o movimientos en Inventario."
	MsgBaseConStock    = "No se puede cambiar la unidad base: el producto tiene existencias o movimientos en Inventario."
	MsgFactorConMovs   = "No se puede cambiar el factor: la unidad tiene movimientos en Inventario."
)

// CampoUnidad: nombre del campo de la unidad i en errors ("unidades[0].factor").
func CampoUnidad(i int, campo string) string { return fmt.Sprintf("unidades[%d].%s", i, campo) }

// ValidarUnidades revisa la lista completa (CAT-R3) y la devuelve
// interpretada, en el mismo orden y sin identidad ni datos de la unidad de medida.
func ValidarUnidades(ds []DatosUnidadVenta) ([]ProductoUnidad, Errores) {
	errs := Errores{}
	out := make([]ProductoUnidad, 0, len(ds))
	bases := 0
	medidas, barras := map[uuid.UUID]bool{}, map[string]bool{}
	for i, d := range ds {
		u := ProductoUnidad{UnidadMedidaID: d.UnidadMedidaID, EsBase: d.EsBase, CodigoBarras: recortar(d.CodigoBarras), Activo: true}
		if medidas[u.UnidadMedidaID] {
			errs.Agregar(CampoUnidad(i, "unidadMedidaId"), MsgUnidadRepetida)
		}
		medidas[u.UnidadMedidaID] = true

		f, err := ParseDecimal(d.Factor)
		switch {
		case err != nil || f == 0:
			errs.Agregar(CampoUnidad(i, "factor"), msgPositivo)
		case d.EsBase && f != unidadDecimal:
			errs.Agregar(CampoUnidad(i, "factor"), MsgFactorBase)
		}
		u.Factor = f
		if d.EsBase {
			bases++
		}

		campo := CampoUnidad(i, "codigoBarras")
		opcional(errs, campo, u.CodigoBarras, maxCodigoBarras)
		if u.CodigoBarras != nil && errs[campo] == nil {
			clave := strings.ToLower(*u.CodigoBarras)
			if barras[clave] {
				errs.Agregar(campo, MsgBarrasRepetido)
			}
			barras[clave] = true
		}
		out = append(out, u)
	}
	if bases != 1 {
		errs.Agregar("unidades", MsgUnaBase)
	}
	return out, errs
}

// CambioUnidades: qué cambia ReemplazarUnidades. Factores: índice en la
// lista pedida → id de la unidad de venta cuyo factor cambia (CAT-R7).
type CambioUnidades struct {
	CambiaBase bool
	Factores   map[int]uuid.UUID
	Guardar    []ProductoUnidad // nuevas y modificadas
}

// ReemplazarUnidades aplica la lista completa (R323): la diferencia va por
// unidad de medida y conserva los ids; una omitida se desactiva y vuelve a
// activarse al enviarla otra vez; omitir la base actual es un error. lista
// sale de ValidarUnidades, ya con los datos de la unidad de medida. Sube la
// versión del producto.
func (p Producto) ReemplazarUnidades(lista []ProductoUnidad, nuevoID func() (uuid.UUID, error)) (Producto, CambioUnidades, error) {
	cambio := CambioUnidades{Factores: map[int]uuid.UUID{}}
	errs := Errores{}
	pedidas := map[uuid.UUID]bool{}
	barras := map[string]int{}
	for i, u := range lista {
		pedidas[u.UnidadMedidaID] = true
		if u.CodigoBarras != nil {
			barras[strings.ToLower(*u.CodigoBarras)] = i
		}
	}

	// Las omitidas quedan desactivadas, con su código de barras reservado.
	var omitidas []ProductoUnidad
	actuales := map[uuid.UUID]ProductoUnidad{}
	for _, a := range p.Unidades {
		actuales[a.UnidadMedidaID] = a
		if pedidas[a.UnidadMedidaID] {
			continue
		}
		if a.EsBase {
			errs.Agregar("unidades", MsgBaseOmitida)
		}
		if a.CodigoBarras != nil {
			if i, ok := barras[strings.ToLower(*a.CodigoBarras)]; ok {
				errs.Agregar(CampoUnidad(i, "codigoBarras"), MsgBarrasRepetido)
			}
		}
		if a.Activo {
			a.Activo = false
			cambio.Guardar = append(cambio.Guardar, a)
		}
		omitidas = append(omitidas, a)
	}

	unidades := make([]ProductoUnidad, 0, len(lista)+len(omitidas))
	for i, u := range lista {
		a, existe := actuales[u.UnidadMedidaID]
		if !existe {
			id, err := nuevoID()
			if err != nil {
				return p, cambio, err
			}
			u.ID = id
		} else {
			u.ID = a.ID
			if a.Factor != u.Factor {
				cambio.Factores[i] = a.ID
			}
		}
		if u.EsBase && (!existe || !a.EsBase) {
			cambio.CambiaBase = true
		}
		if !existe || !mismaUnidad(a, u) {
			cambio.Guardar = append(cambio.Guardar, u)
		}
		unidades = append(unidades, u)
	}
	if err := errs.Err(); err != nil {
		return p, cambio, err
	}
	p.Unidades = ordenarUnidades(append(unidades, omitidas...))
	p.Version++
	return p, cambio, nil
}

// NuevasUnidades: las del alta, con id.
func NuevasUnidades(lista []ProductoUnidad, nuevoID func() (uuid.UUID, error)) ([]ProductoUnidad, error) {
	p, _, err := Producto{}.ReemplazarUnidades(lista, nuevoID)
	return p.Unidades, err
}

func mismaUnidad(a, b ProductoUnidad) bool {
	return a.Factor == b.Factor && a.EsBase == b.EsBase && a.Activo == b.Activo &&
		(a.CodigoBarras == nil) == (b.CodigoBarras == nil) &&
		(a.CodigoBarras == nil || *a.CodigoBarras == *b.CodigoBarras)
}

// ordenarUnidades: la base primero y luego por factor e id, como las lee el repositorio.
func ordenarUnidades(us []ProductoUnidad) []ProductoUnidad {
	slices.SortStableFunc(us, func(a, b ProductoUnidad) int {
		switch {
		case a.EsBase != b.EsBase:
			if a.EsBase {
				return -1
			}
			return 1
		case a.Factor != b.Factor:
			if a.Factor < b.Factor {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
	return us
}

// Existencias: lo que Inventario informa de un producto (CAT-R7).
type Existencias struct {
	Fisico              Decimal
	Reservas            bool
	Movimientos         bool
	UnidadesConMovs     []uuid.UUID
	InventarioEncendido bool
}

// EnUso indica si el producto no admite cambiar "controla lotes" ni la
// unidad base. Con el módulo apagado solo cuenta el histórico (ADR-014).
func (e Existencias) EnUso() bool {
	return e.Movimientos || len(e.UnidadesConMovs) > 0 ||
		(e.InventarioEncendido && (e.Fisico > 0 || e.Reservas))
}

// ValidarCambio aplica CAT-R7 a un cambio de unidades.
func (e Existencias) ValidarCambio(c CambioUnidades) error {
	errs := Errores{}
	if c.CambiaBase && e.EnUso() {
		errs.Agregar("unidades", MsgBaseConStock)
	}
	for i, id := range c.Factores {
		if slices.Contains(e.UnidadesConMovs, id) {
			errs.Agregar(CampoUnidad(i, "factor"), MsgFactorConMovs)
		}
	}
	return errs.Err()
}

// RequiereInventario: el cambio necesita la consulta de CAT-R7.
func (c CambioUnidades) RequiereInventario() bool { return c.CambiaBase || len(c.Factores) > 0 }
