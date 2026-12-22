package dominio

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestDecimal(t *testing.T) {
	for in, want := range map[string]string{
		"0": "0", "0.000001": "0.000001", "10": "10", "10.500000": "10.5", "0.5": "0.5",
		"999999999999.999999": "999999999999.999999", "100.10": "100.1",
	} {
		if d, err := ParseDecimal(in); err != nil || d.String() != want {
			t.Errorf("%q → %q, %v (se esperaba %q)", in, d, err, want)
		}
	}
	for _, in := range []string{"", "-1", "+1", "01", ".5", "1.", "1e3", "1,5", "1.0000001", "1000000000000", " 1", "NaN"} {
		if d, err := ParseDecimal(in); !errors.Is(err, ErrDecimal) {
			t.Errorf("%q aceptado: %s", in, d)
		}
	}
}

func campos(errs Errores) string {
	var ev *ErrValidacion
	if !errors.As(errs.Err(), &ev) {
		return ""
	}
	return strings.TrimPrefix(ev.Error(), "datos inválidos: ")
}

func TestDatosMaestro(t *testing.T) {
	if d := (DatosMaestro{Nombre: "  Útiles "}).Normalizar(); d.Nombre != "Útiles" || campos(d.Validar()) != "" {
		t.Fatalf("%+v", d)
	}
	for nombre, v := range map[string]string{
		"vacío": "", "largo": strings.Repeat("ñ", 251), "control": "a\x00b",
	} {
		if got := campos(DatosMaestro{Nombre: v}.Validar()); got != "nombre" {
			t.Errorf("%s: %q", nombre, got)
		}
	}
	// El máximo cuenta caracteres, no bytes.
	if got := campos(DatosMaestro{Nombre: strings.Repeat("ñ", 250)}.Validar()); got != "" {
		t.Errorf("250 ñ: %q", got)
	}
}

func TestDatosUnidad(t *testing.T) {
	ok := DatosUnidad{Nombre: "Caja x 10", Abreviatura: "CJ10", CodigoSunat: "BX", FactorSugerido: new("10.0")}
	if f, errs := ok.Validar(); errs.Err() != nil || f.String() != "10" {
		t.Fatalf("%v %v", f, errs)
	}
	for _, c := range []struct {
		nombre, want string
		cambiar      func(d *DatosUnidad)
	}{
		{"sin factor", "", func(d *DatosUnidad) { d.FactorSugerido = nil }},
		{"todo vacío", "abreviatura, codigoSunat, nombre", func(d *DatosUnidad) { *d = DatosUnidad{} }},
		{"SUNAT en minúsculas", "codigoSunat", func(d *DatosUnidad) { d.CodigoSunat = "bx" }},
		{"abreviatura larga", "abreviatura", func(d *DatosUnidad) { d.Abreviatura = strings.Repeat("a", 46) }},
		{"nombre largo", "nombre", func(d *DatosUnidad) { d.Nombre = strings.Repeat("a", 201) }},
		{"factor cero", "factorSugerido", func(d *DatosUnidad) { d.FactorSugerido = new("0.0") }},
		{"factor negativo", "factorSugerido", func(d *DatosUnidad) { d.FactorSugerido = new("-1") }},
		{"factor con 7 decimales", "factorSugerido", func(d *DatosUnidad) { d.FactorSugerido = new("1.0000001") }},
	} {
		d := ok
		c.cambiar(&d)
		if _, errs := d.Validar(); campos(errs) != c.want {
			t.Errorf("%s: %q, se esperaba %q", c.nombre, campos(errs), c.want)
		}
	}
}

func TestVersiones(t *testing.T) {
	m := NuevoMaestro(uuid.New(), Marca, DatosMaestro{Nombre: "Atlas"})
	if !m.Activo || m.Version != 1 || m.Tipo != Marca {
		t.Fatalf("%+v", m)
	}
	if _, cambio := m.ConActivo(true); cambio {
		t.Error("activar una activa no es un cambio")
	}
	if n, cambio := m.ConActivo(false); !cambio || n.Activo || n.Version != 2 || m.Version != 1 {
		t.Errorf("%+v", n)
	}
	if n := m.Modificar(DatosMaestro{Nombre: "X"}); n.Nombre != "X" || n.Version != 2 || n.ID != m.ID {
		t.Errorf("%+v", n)
	}
}

// R328: solo republican el nombre, la abreviatura y el código SUNAT.
func TestUnidad_CambiaEnProductos(t *testing.T) {
	base := DatosUnidad{Nombre: "Caja", Abreviatura: "CJ", CodigoSunat: "BX"}
	u := NuevaUnidad(uuid.New(), base, nil)
	if u.Version != 1 || !u.Activo {
		t.Fatalf("%+v", u)
	}
	f := Decimal(5)
	inactiva, _ := u.ConActivo(false)
	for nombre, c := range map[string]struct {
		n    UnidadMedida
		want bool
	}{
		"igual":       {u.Modificar(base, nil), false},
		"factor":      {u.Modificar(base, &f), false},
		"estado":      {inactiva, false},
		"nombre":      {u.Modificar(DatosUnidad{Nombre: "Cajón", Abreviatura: "CJ", CodigoSunat: "BX"}, nil), true},
		"abreviatura": {u.Modificar(DatosUnidad{Nombre: "Caja", Abreviatura: "C", CodigoSunat: "BX"}, nil), true},
		"SUNAT":       {u.Modificar(DatosUnidad{Nombre: "Caja", Abreviatura: "CJ", CodigoSunat: "NIU"}, nil), true},
	} {
		if got := u.CambiaEnProductos(c.n); got != c.want {
			t.Errorf("%s: %v", nombre, got)
		}
	}
}
