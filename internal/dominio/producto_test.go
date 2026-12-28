package dominio

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func datosProducto() DatosProducto {
	return DatosProducto{Codigo: " P1 ", Nombre: " Papel ", CategoriaID: uuid.New(), AfectacionIgv: "10"}
}

func camposDe(errs Errores) string { return strings.Join(slices.Sorted(maps.Keys(errs)), " ") }

func TestDatosProducto_Validar(t *testing.T) {
	d := datosProducto()
	d.Descripcion, d.Ubicacion = new("  "), new(" A1 ")
	d.StockMinimo, d.CodigoTasa = new("0"), new(" IGV 18 % ")
	p, errs := d.Normalizar().Validar()
	if len(errs) != 0 || p.Codigo != "P1" || p.Nombre != "Papel" || p.Descripcion != nil || *p.Ubicacion != "A1" ||
		*p.StockMinimo != 0 || *p.CodigoTasa != "IGV 18 %" || p.TipoItem != TipoBien {
		t.Fatalf("%+v %v", p, errs)
	}

	for _, c := range []struct {
		nombre string
		fn     func(d *DatosProducto)
		campos string
	}{
		{"vacío", func(d *DatosProducto) { *d = DatosProducto{} }, "afectacionIgv codigo nombre"},
		{"largos", func(d *DatosProducto) {
			d.Codigo, d.Nombre = strings.Repeat("ñ", 201), strings.Repeat("ñ", 151)
			d.Descripcion, d.Ubicacion = new(strings.Repeat("a", 501)), new(strings.Repeat("a", 101))
		}, "codigo descripcion nombre ubicacion"},
		{"largos en el límite", func(d *DatosProducto) {
			d.Codigo, d.Nombre = strings.Repeat("ñ", 200), strings.Repeat("ñ", 150)
			d.Descripcion, d.Ubicacion = new(strings.Repeat("a", 500)), new(strings.Repeat("a", 100))
		}, ""},
		{"control", func(d *DatosProducto) { d.Codigo, d.Descripcion = "a\x00", new("a\x00") }, "codigo descripcion"},
		{"descripción de varias líneas", func(d *DatosProducto) { d.Descripcion = new("a\r\n\tb") }, ""},
		{"opcionales vacíos", func(d *DatosProducto) { d.CodigoTasa, d.CodigoProductoSunat = new(" "), new("") }, "codigoProductoSunat codigoTasa"},
		{"afectación", func(d *DatosProducto) { d.AfectacionIgv = "1x" }, "afectacionIgv"},
		{"tasa con IVAP", func(d *DatosProducto) { d.AfectacionIgv, d.CodigoTasa = "17", new("IVAP") }, ""},
		{"tasa en exonerado", func(d *DatosProducto) { d.AfectacionIgv, d.CodigoTasa = "20", new("IGV 18 %") }, "codigoTasa"},
		{"tasa en exportación", func(d *DatosProducto) { d.AfectacionIgv, d.CodigoTasa = "40", new("IGV 18 %") }, "codigoTasa"},
		{"stock negativo", func(d *DatosProducto) { d.StockMinimo = new("-1") }, "stockMinimo"},
		{"ISC al valor", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "01", Tasa: new("100")} }, ""},
		{"ISC precio público", func(d *DatosProducto) {
			d.Isc = &DatosIsc{Sistema: "03", Tasa: new("0.000001"), PrecioSugerido: new("0.000001")}
		}, ""},
		{"ISC 03 sin precio sugerido", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "03", Tasa: new("10")} }, "isc.precioSugerido"},
		{"ISC 03 con precio 0", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "03", Tasa: new("10"), PrecioSugerido: new("0.00")} }, "isc.precioSugerido"},
		{"ISC 03 con 7 decimales", func(d *DatosProducto) {
			d.Isc = &DatosIsc{Sistema: "03", Tasa: new("10"), PrecioSugerido: new("4.5000001")}
		}, "isc.precioSugerido"},
		{"ISC 03 vacío", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "03"} }, "isc.precioSugerido isc.tasa"},
		{"ISC 01 con precio sugerido", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "01", Tasa: new("10"), PrecioSugerido: new("4.5")} }, "isc.precioSugerido"},
		{"ISC 02 con precio sugerido", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "02", Monto: new("1"), PrecioSugerido: new("4.5")} }, "isc.precioSugerido"},
		{"ISC fijo", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "02", Monto: new("2.25")} }, ""},
		{"ISC sin sistema", func(d *DatosProducto) { d.Isc = &DatosIsc{} }, "isc.sistema"},
		{"ISC sin tasa", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "01", Monto: new("1")} }, "isc.monto isc.tasa"},
		{"ISC sin monto", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "02", Tasa: new("1")} }, "isc.monto isc.tasa"},
		{"ISC tasa 0", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "01", Tasa: new("0")} }, "isc.tasa"},
		{"ISC tasa mayor que 100", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "01", Tasa: new("100.000001")} }, "isc.tasa"},
		{"ISC monto 0", func(d *DatosProducto) { d.Isc = &DatosIsc{Sistema: "02", Monto: new("0.0")} }, "isc.monto"},
	} {
		d := datosProducto().Normalizar()
		c.fn(&d)
		if _, errs := d.Normalizar().Validar(); camposDe(errs) != c.campos {
			t.Errorf("%s: %v, se esperaba %q", c.nombre, errs, c.campos)
		}
	}
}

func TestProducto_ModificarYEstado(t *testing.T) {
	datos, _ := datosProducto().Normalizar().Validar()
	id := uuid.New()
	p := NuevoProducto(id, datos, []ProductoUnidad{{EsBase: true}})
	if p.ID != id || !p.Activo || p.Version != 1 || len(p.Unidades) != 1 {
		t.Fatalf("%+v", p)
	}
	if _, cambio := p.ConActivo(true); cambio {
		t.Fatal("activar uno activo no es un cambio")
	}
	p, _ = p.ConActivo(false)
	p.TipoItem = "SERVICIO" // CAT-R9: modificar no cambia el tipo
	datos.Nombre = "Otro"
	if m := p.Modificar(datos); m.ID != id || m.Activo || m.Version != 3 || m.Nombre != "Otro" || m.TipoItem != "SERVICIO" || len(m.Unidades) != 1 {
		t.Fatalf("%+v", m)
	}
}

// CAT-R3: una sola base con factor 1; factores > 0 con hasta 6 decimales.
func TestValidarUnidades(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	u := func(m uuid.UUID, factor string, base bool, barras ...string) DatosUnidadVenta {
		d := DatosUnidadVenta{UnidadMedidaID: m, Factor: factor, EsBase: base}
		if len(barras) > 0 {
			d.CodigoBarras = &barras[0]
		}
		return d
	}
	for _, x := range []struct {
		nombre string
		us     []DatosUnidadVenta
		campos string
	}{
		{"correcta", []DatosUnidadVenta{u(a, "1.000000", true, "775"), u(b, "0.000001", false), u(c, "999999999999.999999", false, "776")}, ""},
		{"vacía", nil, "unidades"},
		{"sin base", []DatosUnidadVenta{u(a, "1", false)}, "unidades"},
		{"dos bases", []DatosUnidadVenta{u(a, "1", true), u(b, "1", true)}, "unidades"},
		{"base con otro factor", []DatosUnidadVenta{u(a, "2", true)}, "unidades[0].factor"},
		{"factores inválidos", []DatosUnidadVenta{u(a, "1", true), u(b, "0", false), u(c, "1.0000001", false)}, "unidades[1].factor unidades[2].factor"},
		{"unidad repetida", []DatosUnidadVenta{u(a, "1", true), u(a, "6", false)}, "unidades[1].unidadMedidaId"},
		{"barras repetido", []DatosUnidadVenta{u(a, "1", true, "abc"), u(b, "6", false, " ABC ")}, "unidades[1].codigoBarras"},
		{"barras vacío o largo", []DatosUnidadVenta{u(a, "1", true, " "), u(b, "6", false, strings.Repeat("1", 51))}, "unidades[0].codigoBarras unidades[1].codigoBarras"},
	} {
		if _, errs := ValidarUnidades(x.us); camposDe(errs) != x.campos {
			t.Errorf("%s: %v, se esperaba %q", x.nombre, errs, x.campos)
		}
	}
}

func TestReemplazarUnidades(t *testing.T) {
	const uno, seis, doce = Decimal(1_000_000), Decimal(6_000_000), Decimal(12_000_000)
	und, caja, paq := uuid.New(), uuid.New(), uuid.New()
	idUnd, idCaja := uuid.New(), uuid.New()
	p := Producto{Version: 4, Unidades: []ProductoUnidad{
		{ID: idUnd, UnidadMedidaID: und, Factor: uno, EsBase: true, CodigoBarras: new("A"), Activo: true},
		{ID: idCaja, UnidadMedidaID: caja, Factor: doce, CodigoBarras: new("B"), Activo: true},
	}}
	base := func(f Decimal, es bool) ProductoUnidad {
		return ProductoUnidad{UnidadMedidaID: und, Factor: f, EsBase: es, CodigoBarras: new("A"), Activo: true}
	}

	// Sin cambios: nada que guardar ni consultar, pero sube la versión como todo PUT.
	n, c, err := p.ReemplazarUnidades([]ProductoUnidad{base(uno, true), {UnidadMedidaID: caja, Factor: doce, CodigoBarras: new("B"), Activo: true}}, uuid.NewV7)
	if err != nil || c.RequiereInventario() || len(c.Guardar) != 0 || n.Version != 5 {
		t.Fatalf("%+v %+v %v", n, c, err)
	}

	// Omitir la caja la desactiva y agrega el paquete con id nuevo.
	n, c, err = p.ReemplazarUnidades([]ProductoUnidad{base(uno, true), {UnidadMedidaID: paq, Factor: seis, Activo: true}}, uuid.NewV7)
	if err != nil || c.RequiereInventario() || len(c.Guardar) != 2 || len(n.Unidades) != 3 {
		t.Fatalf("%+v %+v %v", n, c, err)
	}
	if n.Unidades[0].ID != idUnd || n.Unidades[1].UnidadMedidaID != paq || n.Unidades[1].ID.Version() != 7 ||
		n.Unidades[2].ID != idCaja || n.Unidades[2].Activo || *n.Unidades[2].CodigoBarras != "B" {
		t.Fatalf("%+v", n.Unidades)
	}
	if !p.Unidades[1].Activo {
		t.Fatal("modificó el producto original")
	}
	// Volver a enviarla la reactiva con su id; con el mismo factor no consulta.
	r, c, err := n.ReemplazarUnidades([]ProductoUnidad{base(uno, true), {UnidadMedidaID: caja, Factor: doce, Activo: true}}, uuid.NewV7)
	if err != nil || c.RequiereInventario() || !r.Unidades[2].Activo || r.Unidades[2].ID != idCaja {
		t.Fatalf("%+v %+v %v", r, c, err)
	}

	// Cambiar un factor y cambiar la base piden la consulta (CAT-R7).
	_, c, err = p.ReemplazarUnidades([]ProductoUnidad{base(uno, true), {UnidadMedidaID: caja, Factor: seis, Activo: true}}, uuid.NewV7)
	if err != nil || c.CambiaBase || !c.RequiereInventario() || c.Factores[1] != idCaja {
		t.Fatalf("%+v %v", c, err)
	}
	n, c, err = p.ReemplazarUnidades([]ProductoUnidad{{UnidadMedidaID: caja, Factor: uno, EsBase: true, Activo: true}, base(seis, false)}, uuid.NewV7)
	if err != nil || !c.CambiaBase || len(c.Factores) != 2 || n.Unidades[0].ID != idCaja {
		t.Fatalf("%+v %v", c, err)
	}

	// Omitir la base, o usar el código de barras de una omitida.
	var v *ErrValidacion
	_, _, err = p.ReemplazarUnidades([]ProductoUnidad{{UnidadMedidaID: paq, Factor: uno, EsBase: true, Activo: true}}, uuid.NewV7)
	if !errors.As(err, &v) || v.Campos["unidades"][0] != MsgBaseOmitida {
		t.Fatal(err)
	}
	_, _, err = p.ReemplazarUnidades([]ProductoUnidad{base(uno, true), {UnidadMedidaID: paq, Factor: seis, CodigoBarras: new("b"), Activo: true}}, uuid.NewV7)
	if !errors.As(err, &v) || v.Campos["unidades[1].codigoBarras"] == nil {
		t.Fatal(err)
	}
	falla := errors.New("sin entropía")
	if _, err := NuevasUnidades([]ProductoUnidad{base(uno, true)}, func() (uuid.UUID, error) { return uuid.Nil, falla }); !errors.Is(err, falla) {
		t.Fatal(err)
	}
}

// CAT-R7 y ADR-014: apagado, solo cuenta el histórico.
func TestExistencias(t *testing.T) {
	id, otra := uuid.New(), uuid.New()
	for _, c := range []struct {
		nombre string
		ex     Existencias
		enUso  bool
	}{
		{"nada", Existencias{InventarioEncendido: true}, false},
		{"stock", Existencias{InventarioEncendido: true, Fisico: 1}, true},
		{"reservas", Existencias{InventarioEncendido: true, Reservas: true}, true},
		{"movimientos", Existencias{InventarioEncendido: true, Movimientos: true}, true},
		{"apagado con stock congelado", Existencias{Fisico: 1, Reservas: true}, false},
		{"apagado con histórico", Existencias{Movimientos: true}, true},
		{"unidad con movimientos", Existencias{UnidadesConMovs: []uuid.UUID{id}}, true},
	} {
		if c.ex.EnUso() != c.enUso {
			t.Errorf("%s: %v", c.nombre, c.ex.EnUso())
		}
	}
	ex := Existencias{Movimientos: true, UnidadesConMovs: []uuid.UUID{id}}
	if err := ex.ValidarCambio(CambioUnidades{Factores: map[int]uuid.UUID{0: otra}}); err != nil {
		t.Error(err)
	}
	var v *ErrValidacion
	if err := ex.ValidarCambio(CambioUnidades{CambiaBase: true, Factores: map[int]uuid.UUID{2: id}}); !errors.As(err, &v) ||
		camposDe(v.Campos) != "unidades unidades[2].factor" {
		t.Error(err)
	}
}
