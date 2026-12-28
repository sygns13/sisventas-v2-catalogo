// Integración del subgrafo GraphQL (04-catalogo T6, H-CAT-05, H-CAT-06): HTTP
// real → resolvers → PostgreSQL (RLS) con dos tenants; búsqueda y su orden,
// sentencias SQL constantes (CAT-NF4), p95 con 10 000 productos (CAT-NF1) y
// kit de seguridad.
package integracion_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	graphqlapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/graphql"
	httpapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-catalogo/test/sintetico"
)

// contadorSQL cuenta las sentencias enviadas a PostgreSQL (BEGIN, COMMIT y
// set_config incluidos).
type contadorSQL struct{ n atomic.Int64 }

func (c *contadorSQL) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n.Add(1)
	return ctx
}
func (c *contadorSQL) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

type gqlResp struct {
	Data   map[string]any `json:"data"`
	Errors []struct {
		Message    string         `json:"message"`
		Extensions map[string]any `json:"extensions"`
	} `json:"errors"`
}

func (a *api) post(t testing.TB, token, consulta string, vars obj) (int, gqlResp) {
	t.Helper()
	b, _ := json.Marshal(obj{"query": consulta, "variables": vars})
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, httpapi.RutaGraphQL, strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	var r gqlResp
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatalf("%v: %s", err, rec.Body)
		}
	}
	return rec.Code, r
}

// gql exige 200 sin errores y devuelve data.
func (a *api) gql(t testing.TB, token, consulta string, vars obj) map[string]any {
	t.Helper()
	estado, r := a.post(t, token, consulta, vars)
	if estado != http.StatusOK || len(r.Errors) > 0 {
		t.Fatalf("HTTP %d: %+v", estado, r)
	}
	return r.Data
}

func (a *api) vendedor(tid uuid.UUID) string { return a.idp.Firmar(a.idp.Usuario(tid, "vendedor")) }

func campo(v any, claves ...any) any {
	for _, k := range claves {
		switch k := k.(type) {
		case string:
			m, _ := v.(map[string]any)
			v = m[k]
		case int:
			l, ok := v.([]any)
			if !ok || k >= len(l) {
				return nil
			}
			v = l[k]
		}
	}
	return v
}

// cargarSintetico siembra n productos en cada tenant y actualiza las
// estadísticas, como hace autovacuum en un servicio en marcha.
func (a *api) cargarSintetico(t *testing.T, n int, tenants ...uuid.UUID) {
	t.Helper()
	for _, tid := range tenants {
		if err := a.enTenant(t.Context(), tid, func(tx pgx.Tx) error { return sintetico.Cargar(t.Context(), tx, tid, n) }); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := testkit.Pool(t, a.bd.Owner).Exec(t.Context(), "ANALYZE"); err != nil {
		t.Fatal(err)
	}
}

const buscar = `query($q: String, $cat: ID, $mar: ID, $act: Boolean, $p: Int = 0, $n: Int = 20) {
  productos(buscar: $q, categoriaId: $cat, marcaId: $mar, activo: $act, pagina: $p, tamano: $n) { total items { codigo } } }`

func (a *api) codigos(t *testing.T, tid uuid.UUID, vars obj) (int, string) {
	t.Helper()
	d := campo(a.gql(t, a.vendedor(tid), buscar, con(obj{"act": true}, vars)), "productos")
	var out []string
	for _, i := range campo(d, "items").([]any) {
		out = append(out, campo(i, "codigo").(string))
	}
	return int(campo(d, "total").(float64)), strings.Join(out, " ")
}

func TestGraphQL_Busqueda(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	m, mB := a.maestros(t, tA), a.maestros(t, tB)
	alta := func(m maestros, tid uuid.UUID, codigo, nombre string, cambios obj) string {
		return a.crearOK(t, tid, "/productos", js(con(con(m.alta(codigo), obj{"nombre": nombre}), cambios)))
	}
	alta(m, tA, "JAB-1", "Jabón líquido 500 ml", obj{"marcaId": m.mar})
	alta(m, tA, "X-JAB", "Agua de colonia", obj{"unidades": []obj{venta(m.und, "1", true, "7750001"), venta(m.caja, "12", false, "JABON")}})
	alta(m, tA, "ZZ-9", "Jaboncillo 100% natural", nil)
	alta(m, tA, "AA-1", "Porta jabón", nil)
	alta(m, tA, "JAB", "Zócalo", nil)
	inactivo := alta(m, tA, "JAB-OLD", "Jabón viejo", obj{"unidades": []obj{venta(m.und, "1", true, "7759999")}})
	a.accion(t, tA, "/productos/"+inactivo+"/desactivar").estado(http.StatusNoContent)
	alta(mB, tB, "JAB-B", "Jabón de B", obj{"unidades": []obj{venta(mB.und, "1", true, "7750001")}})

	for _, c := range []struct {
		vars  obj
		total int
		want  string
	}{
		// Código exacto, código que empieza, nombre que empieza, resto por nombre.
		{obj{"q": "jab"}, 5, "JAB JAB-1 ZZ-9 X-JAB AA-1"},
		{obj{"q": "jabon"}, 4, "X-JAB ZZ-9 JAB-1 AA-1"}, // código de barras exacto primero
		{obj{"q": "JABÓN"}, 3, "ZZ-9 JAB-1 AA-1"},       // por nombre: el orden de la BD (en_US.utf8) ignora tildes y espacios
		{obj{"q": "500 jabon"}, 1, "JAB-1"},             // todas las palabras, en cualquier orden
		{obj{"q": "liqui"}, 1, "JAB-1"},
		{obj{"q": "  "}, 5, "X-JAB ZZ-9 JAB-1 AA-1 JAB"}, // sin texto: por nombre
		{obj{"q": "7750001"}, 1, "X-JAB"},                // código de barras exacto
		{obj{"q": "775000"}, 0, ""},                      // incompleto: no
		{obj{"q": "7759999"}, 0, ""},                     // de un producto inactivo
		{obj{"q": "7759999", "act": nil}, 1, "JAB-OLD"},
		{obj{"q": "%"}, 1, "ZZ-9"}, {obj{"q": "_"}, 0, ""}, {obj{"q": `\`}, 0, ""}, {obj{"q": "'; DROP TABLE productos --"}, 0, ""},
		{obj{"act": false}, 1, "JAB-OLD"},
		{obj{"act": nil}, 6, "X-JAB ZZ-9 JAB-1 JAB-OLD AA-1 JAB"},
		{obj{"mar": m.mar}, 1, "JAB-1"},
		{obj{"cat": m.cat, "q": "jab"}, 5, "JAB JAB-1 ZZ-9 X-JAB AA-1"},
		{obj{"cat": mB.cat}, 0, ""}, // la categoría de otra empresa
		{obj{"q": "jab", "n": 2, "p": 1}, 5, "ZZ-9 X-JAB"},
		{obj{"q": "jab", "n": 2, "p": 9}, 5, ""}, // después de la última página, el total sigue
	} {
		if n, got := a.codigos(t, tA, c.vars); n != c.total || got != c.want {
			t.Errorf("%v: %d [%s], se esperaba %d [%s]", c.vars, n, got, c.total, c.want)
		}
	}
	if n, got := a.codigos(t, tB, obj{"q": "jabon"}); n != 1 || got != "JAB-B" {
		t.Errorf("B: %d %s", n, got)
	}

	// Lector de código de barras: sin distinguir mayúsculas; el mismo código en cada empresa da lo suyo.
	porBarras := `query($c: String!) { productoPorCodigoBarras(codigo: $c) { factor unidadMedida { nombre } producto { codigo } } }`
	for _, c := range []struct {
		tid          uuid.UUID
		codigo       string
		prod, factor any
	}{
		{tA, "7750001", "X-JAB", "1"}, {tB, "7750001", "JAB-B", "1"}, {tA, "jabon\r\n", "X-JAB", "12"}, {tA, "775000", nil, nil},
		{tA, "7759999", nil, nil}, {tB, "JABON", nil, nil},
	} {
		d := a.gql(t, a.vendedor(c.tid), porBarras, obj{"c": c.codigo})
		if campo(d, "productoPorCodigoBarras", "producto", "codigo") != c.prod || campo(d, "productoPorCodigoBarras", "factor") != c.factor {
			t.Errorf("%q en %s: %v", c.codigo, c.tid, d)
		}
	}
	// Una unidad de venta desactivada deja de leerse y de encontrarse.
	id := campo(a.gql(t, a.vendedor(tA), `{ productos(buscar: "X-JAB") { items { id } } }`, nil), "productos", "items", 0, "id").(string)
	a.modificar(t, tA, "/productos/"+id+"/unidades", 1, js(lista(venta(m.und, "1", true, "7750001")))).estado(http.StatusOK)
	if d := a.gql(t, a.vendedor(tA), porBarras, obj{"c": "JABON"}); d["productoPorCodigoBarras"] != nil {
		t.Errorf("unidad desactivada: %v", d)
	}
	if n, got := a.codigos(t, tA, obj{"q": "JABON"}); n != 3 || got != "ZZ-9 JAB-1 AA-1" {
		t.Errorf("con la unidad desactivada, X-JAB ya no coincide: %d %s", n, got)
	}
}

// El detalle del producto, tal como lo guardó REST.
func TestGraphQL_Detalle(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	m := a.maestros(t, tA)
	a.sembrarSQL(t, tA, `INSERT INTO tasas_tenant (tenant_id, nombre) VALUES ('{T}', 'IGV 18 %')`)
	id := a.crearOK(t, tA, "/productos", js(con(m.alta("P1"), obj{
		"descripcion": "Brillante", "marcaId": m.mar, "presentacionId": m.pre, "codigoTasa": "IGV 18 %", "isc": obj{"sistema": "02", "monto": "2.25"},
		"icbper": true, "codigoProductoSunat": "14111507", "stockMinimo": "0.5", "ubicacion": "A1", "controlaLotes": true,
		"unidades": []obj{venta(m.caja, "12.5", false, "775"), venta(m.und, "1", true)},
	})))
	q := `query($id: ID!) { producto(id: $id) { codigo descripcion tipoItem categoria { id nombre } marca { nombre } presentacion { nombre }
	  afectacionIgv { codigo descripcion tributo gratuita } codigoTasa icbper isc { sistema tasa monto precioSugerido } codigoProductoSunat controlaLotes stockMinimo ubicacion
	  unidades { factor esBase codigoBarras activo unidadMedida { id nombre abreviatura codigoSunat version } } unidadBase { factor } activo version } }`
	d := campo(a.gql(t, a.vendedor(tA), q, obj{"id": id}), "producto")
	var want any
	_ = json.Unmarshal([]byte(js(obj{
		"codigo": "P1", "descripcion": "Brillante", "tipoItem": "BIEN", "categoria": obj{"id": m.cat, "nombre": "Útiles"}, "marca": nombreObj("Atlas"),
		"presentacion": nombreObj("Resma"), "codigoTasa": "IGV 18 %", "icbper": true, "isc": obj{"sistema": "02", "tasa": nil, "monto": "2.25", "precioSugerido": nil},
		"afectacionIgv":       obj{"codigo": "10", "descripcion": campo(d, "afectacionIgv", "descripcion"), "tributo": "1000", "gratuita": false},
		"codigoProductoSunat": "14111507", "controlaLotes": true, "stockMinimo": "0.5", "ubicacion": "A1", "activo": true, "version": 1, "unidadBase": obj{"factor": "1"},
		"unidades": []obj{
			{"factor": "1", "esBase": true, "codigoBarras": nil, "activo": true, "unidadMedida": obj{"id": m.und, "nombre": "Unidad", "abreviatura": "UND", "codigoSunat": "NIU", "version": 1}},
			{"factor": "12.5", "esBase": false, "codigoBarras": "775", "activo": true, "unidadMedida": obj{"id": m.caja, "nombre": "Caja", "abreviatura": "CJ", "codigoSunat": "BX", "version": 1}},
		},
	})), &want)
	if js(d) != js(want) {
		t.Fatalf("producto:\n%s\nse esperaba:\n%s", js(d), js(want))
	}

	// Otra empresa no lo ve: ni por id, ni por _entities, ni sus maestros.
	unidad := campo(a.gql(t, a.vendedor(tA), `query($id: ID!) { producto(id: $id) { unidadBase { id } } }`, obj{"id": id}), "producto", "unidadBase", "id")
	reps := []obj{{"__typename": "Producto", "id": id}, {"__typename": "ProductoUnidad", "id": unidad}}
	ent := `query($id: ID!, $r: [_Any!]!) { producto(id: $id) { id } _entities(representations: $r) { ... on Producto { codigo } ... on ProductoUnidad { factor } }
	  categorias { total } marcas { total } presentaciones { total } unidadesMedida { total } }`
	dA, dB := a.gql(t, a.vendedor(tA), ent, obj{"id": id, "r": reps}), a.gql(t, a.vendedor(tB), ent, obj{"id": id, "r": reps})
	if campo(dA, "_entities", 0, "codigo") != "P1" || campo(dA, "_entities", 1, "factor") != "1" || campo(dA, "unidadesMedida", "total") != 3.0 {
		t.Fatalf("A: %v", dA)
	}
	if dB["producto"] != nil || campo(dB, "_entities", 0) != nil || campo(dB, "_entities", 1) != nil || campo(dB, "categorias", "total") != 0.0 ||
		campo(dB, "marcas", "total") != 0.0 || campo(dB, "presentaciones", "total") != 0.0 || campo(dB, "unidadesMedida", "total") != 0.0 {
		t.Fatalf("B ve datos de A: %v", dB)
	}
}

func nombreObj(n string) obj { return obj{"nombre": n} }

// Maestros paginados y con búsqueda (L8, R321) y catálogos SUNAT.
func TestGraphQL_MaestrosYCatalogos(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	for _, n := range []string{"Útiles de aseo", "Abarrotes"} {
		a.crearOK(t, tA, "/categorias", nombre(n))
		a.crearOK(t, tA, "/marcas", nombre(n))
		a.crearOK(t, tA, "/presentaciones", nombre(n))
	}
	a.accion(t, tA, "/categorias/"+m.cat+"/desactivar").estado(http.StatusNoContent)
	d := a.gql(t, a.vendedor(tA), `{ todas: categorias { total items { nombre } } activas: categorias(activo: true) { total } utiles: categorias(buscar: "UTILES") { total }
	  dos: categorias(buscar: "aseo util") { items { nombre } } pagina: categorias(pagina: 1, tamano: 2) { total pagina tamano items { nombre } }
	  marcas(buscar: "abarr") { total items { nombre } } presentaciones(buscar: "RESMA") { total items { nombre } }
	  porAbreviatura: unidadesMedida(buscar: "cj") { total items { nombre codigoSunat } } inactivas: unidadesMedida(activo: false) { total }
	  unidadesSunat { codigo } todasSunat: unidadesSunat(activo: null) { codigo } afectacionesIgv { codigo } }`, nil)
	if campo(d, "todas", "total") != 3.0 || campo(d, "todas", "items", 0, "nombre") != "Abarrotes" || campo(d, "activas", "total") != 2.0 ||
		campo(d, "utiles", "total") != 2.0 || campo(d, "dos", "items", 0, "nombre") != "Útiles de aseo" || campo(d, "pagina", "total") != 3.0 ||
		len(campo(d, "pagina", "items").([]any)) != 1 || campo(d, "marcas", "total") != 1.0 || campo(d, "presentaciones", "items", 0, "nombre") != "Resma" ||
		campo(d, "porAbreviatura", "items", 0, "codigoSunat") != "BX" || campo(d, "inactivas", "total") != 0.0 {
		t.Fatalf("maestros: %v", d)
	}
	if n, todas, af := len(d["unidadesSunat"].([]any)), len(d["todasSunat"].([]any)), len(d["afectacionesIgv"].([]any)); n != 21 || todas != 2117 || af != 19 {
		t.Fatalf("catálogos: %d activas, %d unidades, %d afectaciones", n, todas, af)
	}
}

// Consulta del punto de venta, sin los campos de 06 y 07.
const paraVenta = `query($q: String, $n: Int) { productos(buscar: $q, tamano: $n) { total items { id codigo nombre controlaLotes
  categoria { nombre } marca { nombre } presentacion { nombre } afectacionIgv { codigo } isc { sistema tasa monto }
  unidades { id factor esBase codigoBarras unidadMedida { nombre abreviatura codigoSunat } } } } }`

// CAT-NF4: las sentencias SQL de una petición no dependen de cuántos
// productos devuelve.
func TestGraphQL_SinNMasUno(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	a.cargarSintetico(t, 200, tA)
	token := a.vendedor(tA)
	contar := func(consulta string, vars obj) int64 {
		antes := a.sql.n.Load()
		a.gql(t, token, consulta, vars)
		return a.sql.n.Load() - antes
	}
	// Con 10 productos ya hay marcas y presentaciones; un lote vacío no se consulta.
	pocos, muchos := contar(paraVenta, obj{"n": 10}), contar(paraVenta, obj{"n": 50})
	t.Logf("punto de venta: %d sentencias SQL con 10 productos, %d con 50", pocos, muchos)
	// Página 6 (BEGIN, set_config, búsqueda, productos, unidades, COMMIT) + 4 lotes del tenant × 4 + afectaciones 1.
	if pocos != muchos || muchos != 23 {
		t.Fatalf("N+1: %d con 10 productos, %d con 50; se esperaban 23", pocos, muchos)
	}
	var ps, us []obj
	for _, p := range campo(a.gql(t, token, paraVenta, obj{"n": 50}), "productos", "items").([]any) {
		ps = append(ps, obj{"__typename": "Producto", "id": campo(p, "id")})
		us = append(us, obj{"__typename": "ProductoUnidad", "id": campo(p, "unidades", 0, "id")})
	}
	entidades := `query($r: [_Any!]!) { _entities(representations: $r) { ... on Producto { nombre categoria { nombre } unidades { unidadMedida { nombre } } }
	  ... on ProductoUnidad { unidadMedida { nombre } producto { nombre marca { nombre } } } } }`
	for nombre, reps := range map[string][]obj{"Producto": ps, "ProductoUnidad": us} {
		e10, e50 := contar(entidades, obj{"r": reps[:10]}), contar(entidades, obj{"r": reps})
		t.Logf("_entities de %s: %d sentencias SQL con 10, %d con 50", nombre, e10, e50)
		if e10 != e50 {
			t.Errorf("N+1 en _entities de %s: %d con 10, %d con 50", nombre, e10, e50)
		}
	}
}

// CAT-NF1: con 10 000 productos por tenant (y otro tenant igual en la misma
// tabla), búsqueda por texto p95 < 150 ms y por código de barras p95 < 30 ms.
// Secuencial (levantarAPI): no compite con las otras pruebas.
func TestGraphQL_P95(t *testing.T) {
	a := levantarAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	const productos = 10_000
	a.cargarSintetico(t, productos, tA, tB)
	token := a.vendedor(tA)
	porBarras := `query($q: String!) { productoPorCodigoBarras(codigo: $q) { id factor unidadMedida { abreviatura codigoSunat } producto { id codigo nombre afectacionIgv { codigo } } } }`
	// Cada consulta usa otro texto; w recorre las palabras del generador.
	w := func(i int) string { return sintetico.Palabras[i%len(sintetico.Palabras)] }
	for _, c := range []struct {
		nombre, consulta string
		umbral           time.Duration
		texto            func(i int) string
		hay              func(d map[string]any) bool
	}{
		{"texto: una palabra", paraVenta, 150 * time.Millisecond, w, hayProductos},
		{"texto: dos palabras, sin tildes", paraVenta, 150 * time.Millisecond, func(i int) string { return "clasic " + w(i)[:3] }, func(map[string]any) bool { return true }},
		{"texto: una letra (casi todo coincide)", paraVenta, 150 * time.Millisecond, func(i int) string { return string("aeilo"[i%5]) }, hayProductos},
		{"texto: código", paraVenta, 150 * time.Millisecond, func(i int) string { return sintetico.Codigo(i*41%productos + 1) }, func(map[string]any) bool { return true }},
		{"texto: sin coincidencias", paraVenta, 150 * time.Millisecond, func(i int) string { return fmt.Sprintf("zzz%d", i) }, func(d map[string]any) bool { return !hayProductos(d) }},
		{"código de barras", porBarras, 30 * time.Millisecond, func(i int) string { return sintetico.CodigoBarras(i*sintetico.Inactivos + 7) }, func(d map[string]any) bool { return d["productoPorCodigoBarras"] != nil }},
	} {
		const n = 200
		dur := make([]time.Duration, 0, n)
		for i := range n + 10 { // las 10 primeras calientan conexiones y cachés
			vars := obj{"q": c.texto(i), "n": 15}
			if c.consulta == porBarras {
				delete(vars, "n")
			}
			ini := time.Now()
			d := a.gql(t, token, c.consulta, vars)
			if i >= 10 {
				dur = append(dur, time.Since(ini))
			}
			if !c.hay(d) {
				t.Fatalf("%s %q: %v", c.nombre, vars["q"], d)
			}
		}
		slices.Sort(dur)
		p50, p95 := dur[n/2], dur[n*95/100]
		t.Logf("%-40s p50 %6.2f ms  p95 %6.2f ms  (umbral %v)", c.nombre, ms(p50), ms(p95), c.umbral)
		if p95 >= c.umbral {
			t.Errorf("%s: p95 %v ≥ %v (CAT-NF1)", c.nombre, p95, c.umbral)
		}
	}
}

func hayProductos(d map[string]any) bool { return campo(d, "productos", "total") != 0.0 }

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// Kit de seguridad (02 T5) sobre /graphql: autenticación en HTTP; permiso por
// resolver (FORBIDDEN en errors[] → Prohibido); tenant cruzado sin datos.
func TestGraphQL_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	id := a.crearOK(t, tA, "/productos", js(con(m.alta("P1"), obj{"unidades": []obj{venta(m.und, "1", true, "775")}})))
	for nombre, c := range map[string]struct {
		consulta string
		vacio    func(d map[string]any) bool // lo que ve la otra empresa
	}{
		"productos":               {`{ productos { total } }`, func(d map[string]any) bool { return campo(d, "productos", "total") == 0.0 }},
		"producto":                {`{ producto(id: "` + id + `") { id } }`, func(d map[string]any) bool { return d["producto"] == nil }},
		"productoPorCodigoBarras": {`{ productoPorCodigoBarras(codigo: "775") { id } }`, func(d map[string]any) bool { return d["productoPorCodigoBarras"] == nil }},
		"_entities": {`{ _entities(representations: [{__typename: "Producto", id: "` + id + `"}]) { ... on Producto { id } } }`,
			func(d map[string]any) bool { return campo(d, "_entities", 0) == nil }},
		"categorias": {`{ categorias { total } }`, func(d map[string]any) bool { return campo(d, "categorias", "total") == 0.0 }},
	} {
		t.Run(nombre, func(t *testing.T) {
			authkit.Suite{
				IdP: a.idp, Valido: a.idp.Usuario(tA, "cajero"), SinPermiso: a.idp.Usuario(tA, "rol-desconocido"),
				Llamar: func(t *testing.T, token string) authkit.Resultado {
					estado, r := a.post(t, token, c.consulta, nil)
					var codigo any
					if len(r.Errors) > 0 {
						codigo = r.Errors[0].Extensions["code"]
					}
					switch {
					case estado == http.StatusUnauthorized:
						return authkit.NoAutenticado
					case estado == http.StatusForbidden, codigo == graphqlapi.CodigoProhibido:
						return authkit.Prohibido
					case estado >= 500, codigo == graphqlapi.CodigoInterno:
						return authkit.ErrorServidor
					}
					return authkit.Aceptado
				},
				TenantCruzado: func(t *testing.T, token string) {
					if d := a.gql(t, token, c.consulta, nil); !c.vacio(d) {
						t.Fatalf("la empresa B ve datos de A: %v", d)
					}
				},
			}.Ejecutar(t)
		})
	}
}
