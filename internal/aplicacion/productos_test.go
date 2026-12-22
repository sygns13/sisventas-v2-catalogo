package aplicacion

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// inventarioFalso cuenta las consultas y puede actuar durante la llamada.
type inventarioFalso struct {
	ex       dominio.Existencias
	err      error
	llamadas int
	durante  func()
}

func (i *inventarioFalso) ExistenciasYMovimientos(context.Context, uuid.UUID) (dominio.Existencias, error) {
	i.llamadas++
	if i.durante != nil {
		i.durante()
	}
	return i.ex, i.err
}

type escenario struct {
	*Servicio
	repo           *memoria
	inv            *inventarioFalso
	cat, und, caja uuid.UUID
}

func nuevoEscenario(t *testing.T) *escenario {
	t.Helper()
	e := &escenario{repo: nuevaMemoria(), inv: &inventarioFalso{}}
	e.Servicio = NuevoServicio(e.repo, e.inv)
	m, err1 := e.CrearMaestro(t.Context(), "sub", dominio.Categoria, dominio.DatosMaestro{Nombre: "Útiles"})
	u, err2 := e.CrearUnidad(t.Context(), "sub", unidad("Unidad", "UND", "NIU"))
	c, err3 := e.CrearUnidad(t.Context(), "sub", unidad("Caja", "CJ", "BX"))
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}
	e.cat, e.und, e.caja = m.ID, u.ID, c.ID
	e.repo.eventos, e.repo.auditoria = nil, nil
	return e
}

func (e *escenario) datos(codigo string) dominio.DatosProducto {
	return dominio.DatosProducto{Codigo: codigo, Nombre: "Producto " + codigo, CategoriaID: e.cat, AfectacionIgv: "10"}
}

func (e *escenario) lista(factorCaja string) []dominio.DatosUnidadVenta {
	return []dominio.DatosUnidadVenta{{UnidadMedidaID: e.und, Factor: "1", EsBase: true}, {UnidadMedidaID: e.caja, Factor: factorCaja}}
}

func (e *escenario) crear(t *testing.T, codigo string) dominio.Producto {
	t.Helper()
	p, err := e.CrearProducto(t.Context(), "sub", e.datos(codigo), e.lista("12"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProductos_Ciclo(t *testing.T) {
	ctx, e := t.Context(), nuevoEscenario(t)
	p := e.crear(t, "P1")
	if p.Version != 1 || p.ID.Version() != 7 || p.Unidades[0].CodigoSunat != "NIU" || p.Unidades[1].Nombre != "Caja" {
		t.Fatalf("%+v", p)
	}
	d := e.datos("P1")
	d.Nombre = "Otro"
	if _, err := e.ModificarProducto(ctx, "sub", p.ID, 9, d); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	if _, err := e.ReemplazarUnidades(ctx, "sub", uuid.New(), 1, e.lista("12")); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	if p, err := e.ModificarProducto(ctx, "sub", p.ID, 1, d); err != nil || p.Version != 2 || len(p.Unidades) != 2 {
		t.Fatalf("%+v %v", p, err)
	}
	if p, err := e.ReemplazarUnidades(ctx, "sub", p.ID, 2, e.lista("12")[:1]); err != nil || p.Version != 3 || p.Unidades[1].Activo {
		t.Fatalf("%+v %v", p, err)
	}
	for _, activo := range []bool{false, false, true, true} {
		if err := e.CambiarEstadoProducto(ctx, "sub", p.ID, activo); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.CambiarEstadoProducto(ctx, "sub", uuid.New(), true); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	if e.inv.llamadas != 0 {
		t.Fatalf("%d consultas a Inventario sin necesidad", e.inv.llamadas)
	}
	want := []struct {
		tipo    string
		version int
	}{
		{TipoProductoRegistrado, 1}, {TipoProductoActualizado, 2}, {TipoProductoActualizado, 3}, {TipoUnidadVentaActualizada, 3},
		{TipoProductoDadoDeBaja, 4}, {TipoProductoActualizado, 5},
	}
	if len(e.repo.eventos) != len(want) || len(e.repo.auditoria) != 5 {
		t.Fatalf("%d eventos, %d auditorías", len(e.repo.eventos), len(e.repo.auditoria))
	}
	for i, w := range want {
		if ev := e.repo.eventos[i]; ev.Tipo != w.tipo || ev.Version != w.version || ev.Agregado != p.ID {
			t.Errorf("evento %d: %+v", i, ev)
		}
	}
}

func TestProductos_Validacion(t *testing.T) {
	ctx, e := t.Context(), nuevoEscenario(t)
	p1 := e.crear(t, "P1")
	e.repo.tasas = []string{"IGV 18 %"}
	sinMarca := uuid.New()

	d := e.datos("p1") // código y combinación repetidos
	d.MarcaID, d.CodigoTasa, d.AfectacionIgv = &sinMarca, new("IGV 10 %"), "18"
	errs := campo(t, second(e.CrearProducto(ctx, "sub", d, []dominio.DatosUnidadVenta{
		{UnidadMedidaID: uuid.New(), Factor: "1", EsBase: true, CodigoBarras: new("P1")}, {UnidadMedidaID: e.caja, Factor: "0"},
	})))
	for _, c := range []string{"codigo", "marcaId", "codigoTasa", "afectacionIgv", "unidades[0].unidadMedidaId", "unidades[0].codigoBarras", "unidades[1].factor"} {
		if errs[c] == nil {
			t.Errorf("falta %s en %v", c, errs)
		}
	}
	if len(errs) != 7 {
		t.Errorf("%v", errs)
	}
	d = e.datos("P2")
	d.Nombre = "PRODUCTO P1"
	if errs := campo(t, second(e.CrearProducto(ctx, "sub", d, e.lista("12")))); len(errs) != 1 || errs["nombre"][0] != MsgCombinacionDuplicada {
		t.Errorf("%v", errs)
	}
	d.CodigoTasa, d.Nombre = new("IGV 18 %"), "P2"
	us := e.lista("12")
	us[0].CodigoBarras = new("P2") // el propio producto puede repetir su código
	p2, err := e.CrearProducto(ctx, "sub", d, us)
	if err != nil {
		t.Fatal(err)
	}
	// CAT-R1 cruzado también al modificar, en los dos sentidos.
	d1 := e.datos("P2")
	d1.Nombre = "x"
	if errs := campo(t, second(e.ModificarProducto(ctx, "sub", p1.ID, 1, d1))); errs["codigo"] == nil {
		t.Errorf("%v", errs)
	}
	us[0].CodigoBarras = new("p1")
	if errs := campo(t, second(e.ReemplazarUnidades(ctx, "sub", p2.ID, 1, us))); errs["unidades[0].codigoBarras"] == nil {
		t.Errorf("%v", errs)
	}
}

// R329: reactivar exige maestros activos; de las unidades, solo las de venta activas.
func TestProductos_ReactivarConMaestroInactivo(t *testing.T) {
	ctx, e := t.Context(), nuevoEscenario(t)
	p := e.crear(t, "P1")
	if err := e.CambiarEstadoProducto(ctx, "sub", p.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(e.CambiarEstadoMaestro(ctx, "sub", dominio.Categoria, e.cat, false), e.CambiarEstadoUnidad(ctx, "sub", e.caja, false)); err != nil {
		t.Fatal(err)
	}
	if errs := campo(t, e.CambiarEstadoProducto(ctx, "sub", p.ID, true)); errs["categoriaId"] == nil || errs["unidades"] == nil {
		t.Fatalf("%v", errs)
	}
	if err := e.CambiarEstadoMaestro(ctx, "sub", dominio.Categoria, e.cat, true); err != nil {
		t.Fatal(err)
	}
	e.repo.productos[0].Unidades[1].Activo = false
	if err := e.CambiarEstadoProducto(ctx, "sub", p.ID, true); err != nil {
		t.Fatal(err)
	}
}

// CAT-R7: qué consulta, qué rechaza y qué pasa si Inventario no responde.
func TestProductos_Inventario(t *testing.T) {
	ctx, e := t.Context(), nuevoEscenario(t)
	p := e.crear(t, "P1")
	lotes := e.datos("P1")
	lotes.ControlaLotes = true
	cambiarBase := []dominio.DatosUnidadVenta{{UnidadMedidaID: e.caja, Factor: "1", EsBase: true}, {UnidadMedidaID: e.und, Factor: "0.5"}}
	comandos := map[string]func(version int) error{
		"controlaLotes": func(v int) error { return second(e.ModificarProducto(ctx, "sub", p.ID, v, lotes)) },
		"unidades":      func(v int) error { return second(e.ReemplazarUnidades(ctx, "sub", p.ID, v, cambiarBase)) },
		"unidades[1].factor": func(v int) error {
			return second(e.ReemplazarUnidades(ctx, "sub", p.ID, v, e.lista("6")))
		},
	}
	antes := len(e.repo.eventos)
	for c, fn := range comandos {
		e.inv.err = errBD
		if err := fn(1); !errors.Is(err, dominio.ErrInventario) || !errors.Is(err, errBD) {
			t.Errorf("%s: %v", c, err)
		}
		e.inv.err, e.inv.ex = nil, dominio.Existencias{Movimientos: true, UnidadesConMovs: []uuid.UUID{p.Unidades[1].ID}}
		if errs := campo(t, fn(1)); errs[c] == nil {
			t.Errorf("%s: %v", c, errs)
		}
		// Con datos inválidos o versión vieja no llega a consultar.
		n := e.inv.llamadas
		if err := fn(7); !errors.Is(err, dominio.ErrVersion) || e.inv.llamadas != n {
			t.Errorf("%s: %v, %d consultas", c, err, e.inv.llamadas-n)
		}
	}
	if len(e.repo.eventos) != antes || e.repo.productos[0].Version != 1 {
		t.Fatal("un rechazo dejó cambios")
	}

	// Stock congelado con el módulo apagado: se consulta igual y se permite.
	e.inv.ex, e.repo.apagado = dominio.Existencias{Fisico: 5_000_000}, true
	n := e.inv.llamadas
	if err := comandos["controlaLotes"](1); err != nil || e.inv.llamadas != n+1 {
		t.Fatal(err)
	}
	e.repo.apagado = false
	lotes.ControlaLotes = false
	if errs := campo(t, comandos["controlaLotes"](2)); errs["controlaLotes"] == nil {
		t.Fatalf("%v", errs)
	}
	// Alguien cambia el producto durante la consulta: 412, sin guardar.
	e.inv.ex = dominio.Existencias{}
	e.inv.durante = func() { e.repo.productos[0].Version++ }
	if err := comandos["unidades"](2); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	e.inv.durante = nil
	if err := comandos["unidades"](3); err != nil {
		t.Fatal(err)
	}
	if u := e.repo.productos[0].Unidades[0]; u.UnidadMedidaID != e.caja || !u.EsBase {
		t.Fatalf("%+v", u)
	}
}

func TestProductos_ErroresDelPuerto(t *testing.T) {
	ctx := t.Context()
	for _, metodo := range []string{"candado", "leer", "maestro", "medidas", "codigos", "combinacion", "afectacion", "tasa", "modulo",
		"insertar", "guardar", "unidades", "productos", "auditar", "publicar"} {
		e := nuevoEscenario(t)
		e.repo.tasas = []string{"IGV"}
		p, inactivo := e.crear(t, "P1"), e.crear(t, "P2")
		if err := e.CambiarEstadoProducto(ctx, "sub", inactivo.ID, false); err != nil {
			t.Fatal(err)
		}
		antes := len(e.repo.eventos)
		e.repo.fallar = metodo
		d := e.datos("P1")
		d.CodigoTasa, d.ControlaLotes = new("IGV"), true
		us := e.lista("6")
		us[0].CodigoBarras = new("775")
		fallos := 0
		for _, err := range []error{
			second(e.CrearProducto(ctx, "sub", e.datos("P3"), e.lista("2"))),
			second(e.ReemplazarUnidades(ctx, "sub", p.ID, 1, us)),
			second(e.ModificarProducto(ctx, "sub", p.ID, 1, d)),
			e.CambiarEstadoProducto(ctx, "sub", inactivo.ID, true),
		} {
			if errors.Is(err, errBD) {
				fallos++
			}
		}
		if fallos == 0 {
			t.Errorf("%s: ningún comando propagó el error", metodo)
		}
		if metodo == "publicar" && len(e.repo.eventos) != antes {
			t.Error("quedaron eventos de una transacción fallida")
		}
	}
	e := nuevoEscenario(t)
	e.nuevoID = func() (uuid.UUID, error) { return uuid.Nil, errBD }
	if _, err := e.CrearProducto(ctx, "sub", e.datos("P1"), e.lista("2")); !errors.Is(err, errBD) {
		t.Error(err)
	}
}
