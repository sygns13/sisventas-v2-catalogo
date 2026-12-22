// Integración HTTP → aplicación → PostgreSQL (RLS) de los productos y sus
// unidades de venta (04-catalogo T5): H-CAT-01, H-CAT-03, H-CAT-04, CAT-R1 a
// R9 y la contraparte de los escenarios 1, 2, 4, 6, 7 y 8 de T1.
package integracion_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// inventarioPrueba hace de 07.
type inventarioPrueba struct {
	mu       sync.Mutex
	ex       dominio.Existencias
	err      error
	llamadas int
	durante  func() // corre durante la consulta
}

func (i *inventarioPrueba) ExistenciasYMovimientos(context.Context, uuid.UUID) (dominio.Existencias, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.llamadas++
	if i.durante != nil {
		i.durante()
	}
	return i.ex, i.err
}

func (i *inventarioPrueba) responder(ex dominio.Existencias, err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.ex, i.err = ex, err
}

type obj = map[string]any

// con copia o y le aplica los cambios.
func con(o obj, cambios obj) obj {
	o = maps.Clone(o)
	maps.Copy(o, cambios)
	return o
}

func sin(o obj, campos ...string) obj {
	o = maps.Clone(o)
	for _, c := range campos {
		delete(o, c)
	}
	return o
}

func js(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// maestros de un tenant para crear productos.
type maestros struct{ cat, mar, pre, und, caja, paq string }

func (a *api) maestros(t *testing.T, tid uuid.UUID) maestros {
	t.Helper()
	return maestros{
		cat: a.crearOK(t, tid, "/categorias", nombre("Útiles")), mar: a.crearOK(t, tid, "/marcas", nombre("Atlas")),
		pre: a.crearOK(t, tid, "/presentaciones", nombre("Resma")), und: a.crearOK(t, tid, unidades, medida("Unidad", "UND", "NIU")),
		caja: a.crearOK(t, tid, unidades, medida("Caja", "CJ", "BX")), paq: a.crearOK(t, tid, unidades, medida("Paquete", "PQ", "PK")),
	}
}

func venta(medida, factor string, base bool, barras ...string) obj {
	o := obj{"unidadMedidaId": medida, "factor": factor, "esBase": base}
	if len(barras) > 0 {
		o["codigoBarras"] = barras[0]
	}
	return o
}

func lista(us ...obj) obj { return obj{"unidades": us} }

// alta: cuerpo mínimo con unidad base y caja de 12.
func (m maestros) alta(codigo string) obj {
	return obj{
		"codigo": codigo, "nombre": "Producto " + codigo, "categoriaId": m.cat, "afectacionIgv": "10",
		"unidades": []obj{venta(m.und, "1", true), venta(m.caja, "12", false)},
	}
}

func (a *api) desdeEvento(t *testing.T, antes int, tipos ...string) []evento {
	t.Helper()
	evs := a.eventos(t)[antes:]
	var got []string
	for _, e := range evs {
		got = append(got, e.tipo)
	}
	if !slices.Equal(got, tipos) {
		t.Fatalf("eventos %v, se esperaban %v", got, tipos)
	}
	return evs
}

func TestProductos_Ciclo(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	m, mB := a.maestros(t, tA), a.maestros(t, tB)
	a.sembrarSQL(t, tA, `INSERT INTO tasas_tenant (tenant_id, nombre) VALUES ('{T}', 'IGV 18 %')`)
	antes := len(a.eventos(t))

	completo := con(m.alta("PAP-A4"), obj{
		"nombre": "  Papel fotográfico ", "descripcion": "Brillante\n180 g", "marcaId": m.mar, "presentacionId": m.pre, "codigoTasa": "IGV 18 %",
		"isc": obj{"sistema": "02", "monto": "2.250000"}, "icbper": true, "codigoProductoSunat": "14111507", "stockMinimo": "0.5", "ubicacion": "A1",
		"unidades": []obj{venta(m.caja, "12.5", false, "7750002"), venta(m.und, "1.0", true, "PAP-A4")},
	})
	alta := a.crear(t, tA, "/productos", js(completo)).estado(201)
	p := alta.json()
	id := p["id"].(string)
	ruta := "/productos/" + id
	us := p["unidades"].([]any)
	isc := p["isc"].(obj)
	if p["nombre"] != "Papel fotográfico" || p["tipoItem"] != "BIEN" || p["activo"] != true || p["marcaId"] != m.mar || p["codigoTasa"] != "IGV 18 %" ||
		isc["monto"] != "2.25" || isc["tasa"] != nil || p["icbper"] != true || p["stockMinimo"] != "0.5" || p["descripcion"] != "Brillante\n180 g" ||
		alta.Header().Get("ETag") != `"1"` || alta.Header().Get("Location") != httpapi.Prefijo+ruta || len(us) != 2 {
		t.Fatalf("%v %v", p, alta.Header())
	}
	porMedida := func(p obj) map[string]obj {
		out := map[string]obj{}
		for _, u := range p["unidades"].([]any) {
			out[u.(obj)["unidadMedidaId"].(string)] = u.(obj)
		}
		return out
	}
	antesUs := porMedida(p)
	if u := antesUs[m.caja]; u["factor"] != "12.5" || u["codigoUnidadSunat"] != "BX" || u["nombre"] != "Caja" || u["esBase"] != false || u["codigoBarras"] != "7750002" {
		t.Fatalf("%v", u)
	}
	// Otra empresa puede usar los mismos códigos, y no toca lo ajeno.
	a.crearOK(t, tB, "/productos", js(con(mB.alta("PAP-A4"), obj{"unidades": []obj{venta(mB.und, "1", true, "7750002")}})))
	cambio := sin(completo, "unidades")
	a.modificar(t, tB, ruta, 1, js(con(cambio, obj{"categoriaId": mB.cat, "marcaId": nil, "presentacionId": nil, "codigoTasa": nil, "codigo": "ROBO"}))).estado(404)
	a.modificar(t, tB, ruta+"/unidades", 1, js(lista(venta(mB.und, "1", true)))).estado(404)
	a.accion(t, tB, ruta+"/activar").estado(404)
	a.accion(t, tB, ruta+"/desactivar").estado(404)
	// Los maestros de otra empresa no existen para esta.
	a.crear(t, tB, "/productos", js(con(m.alta("X"), obj{"marcaId": m.mar, "presentacionId": m.pre}))).
		errores("categoriaId", "marcaId", "presentacionId", "unidades[0].unidadMedidaId", "unidades[1].unidadMedidaId")
	a.crear(t, tB, "/productos", js(con(mB.alta("X"), obj{"codigoTasa": "IGV 18 %"}))).errores("codigoTasa") // la tasa es de A

	// PUT: estado completo; lo omitido queda en null.
	a.modificar(t, tA, ruta, 7, js(cambio)).estado(412)
	m2 := a.modificar(t, tA, ruta, 1, js(obj{"codigo": "pap-a4", "nombre": "Papel", "categoriaId": m.cat, "afectacionIgv": "20"})).estado(200)
	if p := m2.json(); m2.Header().Get("ETag") != `"2"` || p["marcaId"] != nil || p["isc"] != nil || p["codigoTasa"] != nil || p["stockMinimo"] != nil ||
		p["icbper"] != false || p["version"] != 2.0 || len(p["unidades"].([]any)) != 2 {
		t.Fatalf("%v", p)
	}

	// Unidades: se conservan los ids; la omitida se desactiva y vuelve con el suyo.
	a.modificar(t, tA, ruta+"/unidades", 1, js(lista(venta(m.und, "1", true)))).estado(412)
	r := a.modificar(t, tA, ruta+"/unidades", 2, js(lista(venta(m.und, "1", true), venta(m.paq, "6", false, "7750002x")))).estado(200).json()
	got := porMedida(r)
	if len(got) != 3 || got[m.und]["id"] != antesUs[m.und]["id"] || got[m.und]["codigoBarras"] != nil ||
		got[m.caja]["activo"] != false || got[m.caja]["codigoBarras"] != "7750002" || got[m.paq]["activo"] != true {
		t.Fatalf("%v", got)
	}
	// Los códigos de barras pueden pasar de una unidad a otra en el mismo cambio.
	r = a.modificar(t, tA, ruta+"/unidades", 3, js(lista(venta(m.und, "1", true, "7750002x"), venta(m.paq, "6", false, "7750002"), venta(m.caja, "12.5", false)))).
		estado(200).json()
	if got = porMedida(r); got[m.caja]["id"] != antesUs[m.caja]["id"] || got[m.caja]["activo"] != true || got[m.und]["codigoBarras"] != "7750002x" {
		t.Fatalf("%v", got)
	}

	a.accion(t, tA, ruta+"/desactivar").estado(204)
	a.accion(t, tA, ruta+"/desactivar").estado(204)
	a.accion(t, tA, ruta+"/activar").estado(204)
	if a.inv.llamadas != 0 {
		t.Fatalf("%d consultas a Inventario sin necesidad", a.inv.llamadas)
	}

	var propios []evento
	for _, e := range a.eventos(t)[antes:] {
		if e.agregado == id {
			propios = append(propios, e)
		}
	}
	want := []struct {
		tipo    string
		version int
	}{
		{aplicacion.TipoProductoRegistrado, 1}, {aplicacion.TipoProductoActualizado, 2},
		{aplicacion.TipoProductoActualizado, 3}, {aplicacion.TipoUnidadVentaActualizada, 3},
		{aplicacion.TipoProductoActualizado, 4}, {aplicacion.TipoUnidadVentaActualizada, 4},
		{aplicacion.TipoProductoDadoDeBaja, 5}, {aplicacion.TipoProductoActualizado, 6},
	}
	if len(propios) != len(want) {
		t.Fatalf("%d eventos", len(propios))
	}
	for i, w := range want {
		e := propios[i]
		if e.tipo != w.tipo || e.version != w.version || e.tenant != tA || e.data["version"] != float64(w.version) {
			t.Errorf("evento %d: %+v", i, e)
		}
		if e.tipo == aplicacion.TipoUnidadVentaActualizada && (e.data["productoId"] != id || len(e.data["unidades"].([]any)) != 3) {
			t.Errorf("evento %d: %v", i, e.data)
		}
	}
	var acciones string
	if err := a.enTenant(t.Context(), tA, func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), `SELECT string_agg(accion, ' ' ORDER BY creado_en, id) FROM auditoria_catalogo
			WHERE entidad = 'producto' AND entidad_id = $1 AND actor = 'sub-a' AND (antes IS NULL) = (accion = 'CREAR')`, id).Scan(&acciones)
	}); err != nil || acciones != "CREAR MODIFICAR MODIFICAR MODIFICAR DESACTIVAR ACTIVAR" {
		t.Errorf("auditoría %q, %v", acciones, err)
	}
}

// T1 escenarios 1 y 2 (se preservan): código y combinación únicos → 422. La
// v2 suma el código de barras y el cruce código ↔ código de barras (CAT-R1).
func TestProductos_Unicidad(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	p1 := a.crearOK(t, tA, "/productos", js(con(m.alta("P1"), obj{"unidades": []obj{venta(m.und, "1", true, "B1")}})))
	p2 := a.crearOK(t, tA, "/productos", js(con(m.alta("P2"), obj{"marcaId": m.mar})))
	antes := len(a.eventos(t))

	a.crear(t, tA, "/productos", js(m.alta("p1"))).errores("codigo", "nombre")
	a.crear(t, tA, "/productos", js(con(m.alta("P3"), obj{"nombre": "PRODUCTO P1"}))).errores("nombre")
	a.crear(t, tA, "/productos", js(m.alta("b1"))).errores("codigo")
	a.crear(t, tA, "/productos", js(con(m.alta("P3"), obj{"unidades": []obj{venta(m.und, "1", true, "p2"), venta(m.caja, "2", false, "b1")}}))).
		errores("unidades[0].codigoBarras", "unidades[1].codigoBarras")
	cambio := sin(m.alta("P2"), "unidades")
	a.modificar(t, tA, "/productos/"+p2, 1, js(con(cambio, obj{"codigo": "B1"}))).errores("codigo")
	a.modificar(t, tA, "/productos/"+p2, 1, js(con(cambio, obj{"nombre": "producto p1"}))).errores("nombre")
	a.modificar(t, tA, "/productos/"+p2+"/unidades", 1, js(lista(venta(m.und, "1", true, "P1"), venta(m.caja, "12", false)))).errores("unidades[0].codigoBarras")
	// Con otra marca la combinación es distinta; un producto inactivo sigue ocupando sus códigos.
	a.modificar(t, tA, "/productos/"+p2, 1, js(con(cambio, obj{"nombre": "producto p1", "marcaId": m.mar}))).estado(200)
	a.accion(t, tA, "/productos/"+p1+"/desactivar").estado(204)
	a.crear(t, tA, "/productos", js(con(m.alta("P1"), obj{"nombre": "Otro"}))).errores("codigo")
	a.desdeEvento(t, antes, aplicacion.TipoProductoActualizado, aplicacion.TipoProductoDadoDeBaja)
}

// T1 escenario 4 corregido: el alta crea su unidad base, sin almacén ni
// precio, y sin ella no hay alta (CAT-R3). Más CAT-R8, tasa y CAT-R9.
func TestProductos_Validacion(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	inactiva := a.crearOK(t, tA, "/categorias", nombre("Vieja"))
	a.accion(t, tA, "/categorias/"+inactiva+"/desactivar").estado(204)
	antes := len(a.eventos(t))
	base := m.alta("P1")
	for nombre, c := range map[string]struct {
		cambios obj
		campos  []string
	}{
		"sin unidades":              {obj{"unidades": []obj{}}, []string{"unidades"}},
		"sin base":                  {obj{"unidades": []obj{venta(m.und, "1", false)}}, []string{"unidades"}},
		"base con factor 2":         {obj{"unidades": []obj{venta(m.und, "2", true)}}, []string{"unidades[0].factor"}},
		"unidad repetida":           {obj{"unidades": []obj{venta(m.und, "1", true), venta(m.und, "2", false)}}, []string{"unidades[1].unidadMedidaId"}},
		"categoría inactiva":        {obj{"categoriaId": inactiva}, []string{"categoriaId"}},
		"afectación fuera del 07":   {obj{"afectacionIgv": "18"}, []string{"afectacionIgv"}},
		"tasa sin réplica":          {obj{"codigoTasa": "IGV 18 %"}, []string{"codigoTasa"}},
		"tasa en exonerado":         {obj{"codigoTasa": "IGV 18 %", "afectacionIgv": "20"}, []string{"codigoTasa"}},
		"U+0000 no llega a la BD":   {obj{"codigo": "a\x00", "nombre": "b\x00", "afectacionIgv": "\x00"}, []string{"codigo", "nombre", "afectacionIgv"}},
		"precio no es de Catálogo":  {obj{"precioVenta": "1"}, []string{"precioVenta"}},
		"servicio (CAT-R9)":         {obj{"tipoItem": "SERVICIO"}, []string{"tipoItem"}},
		"stock mínimo como número":  {obj{"stockMinimo": 1}, []string{"stockMinimo"}},
		"ISC con tasa mayor de 100": {obj{"isc": obj{"sistema": "01", "tasa": "101"}}, []string{"isc.tasa"}},
	} {
		t.Run(nombre, func(t *testing.T) { a.crear(t, tA, "/productos", js(con(base, c.cambios))).errores(c.campos...) })
	}
	if n := len(a.eventos(t)); n != antes {
		t.Fatalf("un rechazo publicó %d eventos", n-antes)
	}
	// Idempotency-Key: repetir el alta no crea dos.
	tok := a.token(tA)
	r1 := a.llamar(t, "POST", "/productos", tok, js(base), "Idempotency-Key", "k").estado(201)
	r2 := a.llamar(t, "POST", "/productos", tok, js(base), "Idempotency-Key", "k").estado(201)
	if r1.Body.String() != r2.Body.String() {
		t.Fatalf("%s / %s", r1.Body, r2.Body)
	}
	a.desdeEvento(t, antes, aplicacion.TipoProductoRegistrado)
}

// CAT-R7. T1 escenario 7 (se preserva): "controla lotes" con stock → 422. T1
// escenario 6 (se preserva): no se quita la unidad base. Sin respuesta de
// Inventario → 503 y no se guarda nada.
func TestCATR7_Inventario(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	p := a.crear(t, tA, "/productos", js(m.alta("P1"))).estado(201).json()
	ruta := "/productos/" + p["id"].(string)
	var idCaja uuid.UUID
	for _, u := range p["unidades"].([]any) {
		if u := u.(obj); u["unidadMedidaId"] == m.caja {
			idCaja = uuid.MustParse(u["id"].(string))
		}
	}
	lotes := js(con(sin(m.alta("P1"), "unidades"), obj{"controlaLotes": true}))
	otraBase := js(lista(venta(m.caja, "1", true), venta(m.und, "0.5", false)))
	otroFactor := js(lista(venta(m.und, "1", true), venta(m.caja, "6", false)))
	antes := len(a.eventos(t))

	a.modificar(t, tA, ruta+"/unidades", 1, js(lista(venta(m.caja, "1", true)))).errores("unidades") // omite la base
	if a.inv.llamadas != 0 {
		t.Fatal("consultó antes de validar")
	}

	a.inv.responder(dominio.Existencias{}, errors.New("sin conexión"))
	for r, cuerpo := range map[string]string{ruta: lotes, ruta + "/unidades": otraBase} {
		if m := a.modificar(t, tA, r, 1, cuerpo).estado(http.StatusServiceUnavailable).json(); m["status"] != 503.0 {
			t.Errorf("%v", m)
		}
	}
	a.modificar(t, tA, ruta+"/unidades", 1, otroFactor).estado(503)

	a.inv.responder(dominio.Existencias{Fisico: 5_000_000, Movimientos: true, UnidadesConMovs: []uuid.UUID{idCaja}}, nil)
	a.modificar(t, tA, ruta, 1, lotes).errores("controlaLotes")
	a.modificar(t, tA, ruta+"/unidades", 1, otroFactor).errores("unidades[1].factor")
	a.modificar(t, tA, ruta+"/unidades", 1, otraBase).errores("unidades", "unidades[0].factor")
	if n := len(a.eventos(t)); n != antes || a.version(t, tA, "productos", p["id"].(string)) != 1 {
		t.Fatalf("un rechazo dejó cambios (%d eventos)", n-antes)
	}

	// Lo que no toca CAT-R7 sigue funcionando con movimientos: quitar una unidad (R323).
	a.modificar(t, tA, ruta+"/unidades", 1, js(lista(venta(m.und, "1", true)))).estado(200)

	// Módulo Inventario apagado: el stock congelado no cuenta, el histórico sí.
	a.sembrarSQL(t, tA, `INSERT INTO modulos_tenant (tenant_id, inventario, version) VALUES ('{T}', false, 1)`)
	a.modificar(t, tA, ruta, 2, lotes).errores("controlaLotes")
	a.inv.responder(dominio.Existencias{Fisico: 5_000_000, Reservas: true}, nil)
	a.modificar(t, tA, ruta, 2, lotes).estado(200)

	// Sin movimientos se cambia la base; ids conservados.
	a.inv.responder(dominio.Existencias{}, nil)
	r := a.modificar(t, tA, ruta+"/unidades", 3, otraBase).estado(200).json()
	if u := r["unidades"].([]any)[0].(obj); u["unidadMedidaId"] != m.caja || u["esBase"] != true || u["id"] != idCaja.String() {
		t.Fatalf("%v", u)
	}

	// Otro cambio confirmado durante la consulta → 412. No espera a la consulta:
	// no hay transacción abierta mientras responde Inventario.
	a.inv.durante = func() { a.accion(t, tA, ruta+"/desactivar").estado(204) }
	a.modificar(t, tA, ruta+"/unidades", 4, js(lista(venta(m.caja, "1", true), venta(m.und, "0.25", false)))).estado(412)
}

// T1 escenario 8: dar de baja con stock se permite (no se borra nada, CAT-R4)
// sin consultar a Inventario. Reactivar exige maestros activos (R329).
func TestProductos_BajaYReactivacion(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	id := a.crearOK(t, tA, "/productos", js(con(m.alta("P1"), obj{"marcaId": m.mar})))
	a.inv.responder(dominio.Existencias{Fisico: 1, Movimientos: true}, nil)
	a.accion(t, tA, "/marcas/"+m.mar+"/desactivar").estado(422) // CAT-R6 con un producto por REST
	a.accion(t, tA, "/productos/"+id+"/desactivar").estado(204)
	if a.inv.llamadas != 0 {
		t.Fatal("la baja consultó a Inventario")
	}
	a.llamar(t, http.MethodDelete, "/productos/"+id, a.token(tA), "").estado(405)

	a.accion(t, tA, "/marcas/"+m.mar+"/desactivar").estado(204)
	a.accion(t, tA, unidades+"/"+m.caja+"/desactivar").estado(204)
	a.accion(t, tA, "/productos/"+id+"/activar").errores("marcaId", "unidades")
	// Un inactivo se puede corregir, pero también exige maestros activos.
	a.modificar(t, tA, "/productos/"+id, 2, js(sin(m.alta("P1"), "unidades"))).estado(200)
	a.modificar(t, tA, "/productos/"+id+"/unidades", 3, js(lista(venta(m.und, "1", true)))).estado(200)
	a.accion(t, tA, "/productos/"+id+"/activar").estado(204) // la caja quedó como unidad de venta inactiva: no cuenta
	if v := a.version(t, tA, "productos", id); v != 5 {
		t.Fatalf("versión %d", v)
	}
}

func TestProductos_Concurrencia(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)

	// CAT-R1: el código de uno es el código de barras del otro; ningún índice lo cubre.
	for i := range 5 {
		x, y := fmt.Sprint("X", i), fmt.Sprint("Y", i)
		if c := enParalelo(func(j int) int {
			cod, barras := x, y
			if j%2 == 1 {
				cod, barras = y, x
			}
			return a.crear(t, tA, "/productos", js(con(m.alta(cod), obj{
				"nombre": fmt.Sprint(cod, j), "unidades": []obj{venta(m.und, "1", true, barras)},
			}))).Code
		}); c[201] != 1 || c[422] != n-1 {
			t.Errorf("código ↔ código de barras: %v", c)
		}
	}
	// CAT-R2 y If-Match.
	if c := enParalelo(func(i int) int {
		return a.crear(t, tA, "/productos", js(con(m.alta(fmt.Sprint("C", i)), obj{"nombre": "Igual"}))).Code
	}); c[201] != 1 || c[422] != n-1 {
		t.Errorf("combinación: %v", c)
	}
	id := a.crearOK(t, tA, "/productos", js(m.alta("P")))
	if c := enParalelo(func(i int) int {
		if i%2 == 0 {
			return a.modificar(t, tA, "/productos/"+id, 1, js(con(sin(m.alta("P"), "unidades"), obj{"nombre": fmt.Sprint("N", i)}))).Code
		}
		return a.modificar(t, tA, "/productos/"+id+"/unidades", 1, js(lista(venta(m.und, "1", true)))).Code
	}); c[200] != 1 || c[412] != n-1 {
		t.Errorf("If-Match: %v", c)
	}

	// CAT-R6: usar un maestro y desactivarlo a la vez no deja un producto activo con un maestro inactivo.
	for i := range 5 {
		mar := a.crearOK(t, tA, "/marcas", nombre(fmt.Sprint("M", i)))
		c := enParalelo(func(j int) int {
			if j == 0 {
				return a.accion(t, tA, "/marcas/"+mar+"/desactivar").Code
			}
			return a.crear(t, tA, "/productos", js(con(m.alta(fmt.Sprint("R", i, "-", j)), obj{"marcaId": mar}))).Code
		})
		if c[204]+c[201]+c[422] != n || (c[204] == 1) == (c[201] > 0) {
			t.Errorf("maestro en uso: %v", c)
		}
	}

	// Renombrar unidades de medida mientras se editan sus productos: sin interbloqueos (500).
	ids := make([]string, n)
	for i := range n {
		ids[i] = a.crearOK(t, tA, "/productos", js(m.alta(fmt.Sprint("D", i))))
	}
	vMedida := map[string]int{m.und: 1, m.caja: 1}
	for ronda := range 5 {
		c := enParalelo(func(i int) int {
			switch i {
			case 0:
				return a.modificar(t, tA, unidades+"/"+m.und, vMedida[m.und]+ronda, medida(fmt.Sprint("Unidad", ronda), "UND", "NIU")).Code
			case 1:
				return a.modificar(t, tA, unidades+"/"+m.caja, vMedida[m.caja]+ronda, medida(fmt.Sprint("Caja", ronda), "CJ", "BX")).Code
			}
			// Los cambios de nombre suben la versión del producto: ante un 412, reintenta con la nueva.
			for range 20 {
				v := a.version(t, tA, "productos", ids[i])
				if r := a.modificar(t, tA, "/productos/"+ids[i]+"/unidades", v, js(lista(venta(m.und, "1", true, "D"+fmt.Sprint(i)), venta(m.caja, "12", false)))); r.Code != 412 {
					return r.Code
				}
			}
			return 412
		})
		if c[200] != n {
			t.Errorf("ronda %d: %v", ronda, c)
		}
	}
}

// Segunda barrera: si una fila entra sin pasar por el candado (p. ej. la
// carga de datos), el índice único da 422 por campo, no 500.
func TestProductos_IndicesUnicos(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	for _, c := range []struct {
		nombre, campo string
		cuerpo        obj
	}{
		{"código", "codigo", con(m.alta("RIVAL"), obj{"nombre": "x"})},
		{"combinación", "nombre", con(m.alta("Z"), obj{"nombre": "Rival"})},
		{"código de barras", "unidades", con(m.alta("Z"), obj{"unidades": []obj{venta(m.und, "1", true, "775")}})},
	} {
		t.Run(c.nombre, func(t *testing.T) {
			listo, seguir, fin := make(chan struct{}), make(chan struct{}), make(chan error, 1)
			go func() {
				fin <- a.enTenant(t.Context(), tA, func(tx pgx.Tx) error {
					p := uuid.New()
					_, err := tx.Exec(t.Context(), `INSERT INTO productos (id, tenant_id, codigo, nombre, categoria_id, afectacion_igv) VALUES ($1, $2, 'rival', 'RIVAL', $3, '10')`, p, tA, m.cat)
					if err == nil {
						_, err = tx.Exec(t.Context(), `INSERT INTO producto_unidades (id, tenant_id, producto_id, unidad_medida_id, factor, es_base, codigo_barras) VALUES (gen_random_uuid(), $1, $2, $3, 1, true, '775')`, tA, p, m.und)
					}
					close(listo)
					<-seguir
					return err
				})
			}()
			<-listo
			res := make(chan resp, 1)
			go func() { res <- a.crear(t, tA, "/productos", js(c.cuerpo)) }()
			a.esperarBloqueo(t)
			close(seguir)
			if err := <-fin; err != nil {
				t.Fatal(err)
			}
			(<-res).errores(c.campo)
			a.sembrarSQL(t, tA, `DELETE FROM producto_unidades WHERE codigo_barras = '775'`)
			a.sembrarSQL(t, tA, `DELETE FROM productos WHERE codigo = 'rival'`)
		})
	}
}

// esperarBloqueo espera a que otra sesión de la BD esté detenida por un índice único.
func (a *api) esperarBloqueo(t *testing.T) {
	t.Helper()
	for fin := time.Now().Add(15 * time.Second); time.Now().Before(fin); time.Sleep(20 * time.Millisecond) {
		var n int
		if err := a.app.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND wait_event = 'transactionid'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n > 0 {
			return
		}
	}
	t.Fatal("la petición no llegó a esperar por el índice único")
}

func TestProductos_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	id := a.crearOK(t, tA, "/productos", js(m.alta("P1")))
	for _, c := range []struct{ metodo, ruta string }{
		{http.MethodPost, "/productos"}, {http.MethodPut, "/productos/" + id}, {http.MethodPut, "/productos/" + id + "/unidades"},
		{http.MethodPost, "/productos/" + id + "/desactivar"},
	} {
		t.Run(c.metodo+c.ruta, func(t *testing.T) {
			authkit.Suite{
				IdP:        a.idp,
				Llamar:     authkit.LlamadaHTTP(a.h, c.metodo, httpapi.Prefijo+c.ruta),
				Valido:     a.idp.Usuario(tA, "almacenero"),
				SinPermiso: a.idp.Usuario(tA, "vendedor"),
				TenantCruzado: func(t *testing.T, token string) {
					a.llamar(t, http.MethodPost, "/productos/"+id+"/desactivar", token, "").estado(http.StatusNotFound)
				},
			}.Ejecutar(t)
		})
	}
}
