// BuscarParaVenta (design §3.3) contra el escenario 10 de la caracterización
// (04-catalogo T1): router Cosmo real en Testcontainers, subgrafo real de
// Catálogo y subgrafos falsos de 07 (existencias) y 06 (precios). Una sola
// petición debe traer la misma información que productosventa del legado.
package integracion_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/http"
)

const (
	imagenRouter = "ghcr.io/wundergraph/cosmo/router:0.386.0" // la de 13-graphql-lectura
	dirVenta     = "testdata/venta/"
	golden10     = "../caracterizacion/golden/productos-venta-forma.json"
)

var sellar = flag.Bool("sellar", false, "reescribe el sello del supergrafo (lo usa `task gql:componer`)")

// El supergrafo versionado corresponde a sus fuentes: si cambia un SDL sin
// `task gql:componer`, falla. No requiere Docker ni Node.
func TestSupergrafoAlDia(t *testing.T) {
	var b strings.Builder
	for _, f := range []string{"../../contratos/graphql/catalogo.graphql", dirVenta + "inventario.graphql", dirVenta + "precios.graphql",
		dirVenta + "compose.yaml", dirVenta + "supergrafo.json"} {
		fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(bytes.ReplaceAll(leerArchivo(t, f), []byte("\r\n"), []byte("\n"))), f)
	}
	const sello = dirVenta + "supergrafo.sha256"
	if *sellar {
		if err := os.WriteFile(sello, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if string(bytes.ReplaceAll(leerArchivo(t, sello), []byte("\r\n"), []byte("\n"))) != b.String() {
		t.Fatal("el supergrafo no corresponde a sus fuentes: corra `task gql:componer`")
	}
}

// La copia del dorado es la del repo caracterizacion (si está al lado).
func TestDorados_IgualesACaracterizacion(t *testing.T) {
	original, err := os.ReadFile("../../../caracterizacion/golden/catalogo/productos-venta-forma.json")
	if err != nil {
		t.Skip("sin el repo caracterizacion")
	}
	if !bytes.Equal(original, leerArchivo(t, golden10)) {
		t.Fatal("el dorado cambió en caracterizacion: copie la versión nueva")
	}
}

func leerArchivo(t testing.TB, ruta string) []byte {
	t.Helper()
	b, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// subgrafoFalso responde _entities con un ejecutor mínimo: entidad da el
// objeto de cada representación; un valor func(args) es un campo con
// argumentos.
type subgrafoFalso struct {
	peticiones atomic.Int64
	sinToken   atomic.Int64
	entidad    func(tipo, id string) obj
}

type conArgs func(args map[string]any) any

func (s *subgrafoFalso) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.peticiones.Add(1)
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		s.sinToken.Add(1)
	}
	var p struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	doc, err := parser.ParseQuery(&ast.Source{Input: p.Query})
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	raiz := obj{"_entities": conArgs(func(args map[string]any) any {
		var out []any
		for _, rep := range args["representations"].([]any) {
			m := rep.(map[string]any)
			e := s.entidad(m["__typename"].(string), m["id"].(string))
			e["__typename"], e["id"] = m["__typename"], m["id"]
			out = append(out, e)
		}
		return out
	})}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(obj{"data": proyectar(raiz, doc.Operations[0].SelectionSet, doc, p.Variables)})
}

func proyectar(v any, sel ast.SelectionSet, doc *ast.QueryDocument, vars map[string]any) any {
	switch v := v.(type) {
	case []any:
		out := make([]any, len(v))
		for i := range v {
			out[i] = proyectar(v[i], sel, doc, vars)
		}
		return out
	case obj:
		if v == nil {
			return nil
		}
		out := obj{}
		for _, s := range sel {
			switch s := s.(type) {
			case *ast.Field:
				hijo := v[s.Name]
				if f, ok := hijo.(conArgs); ok {
					args := map[string]any{}
					for _, a := range s.Arguments {
						args[a.Name], _ = a.Value.Value(vars)
					}
					hijo = f(args)
				}
				out[s.Alias] = proyectar(hijo, s.SelectionSet, doc, vars)
			case *ast.InlineFragment:
				if s.TypeCondition == "" || s.TypeCondition == v["__typename"] {
					maps.Copy(out, proyectar(v, s.SelectionSet, doc, vars).(obj))
				}
			case *ast.FragmentSpread:
				maps.Copy(out, proyectar(v, doc.Fragments.ForName(s.Name).SelectionSet, doc, vars).(obj))
			}
		}
		return out
	}
	return v
}

// router levanta Cosmo en modo archivo con el supergrafo versionado y cada
// subgrafo en su servidor de prueba. Devuelve la URL de /graphql.
func router(t *testing.T, subgrafos map[string]http.Handler) string {
	t.Helper()
	var puertos []int
	cfg := `version: "1"
listen_addr: 0.0.0.0:3002
execution_config: { file: { path: /grafo/supergrafo.json } }
graphql_metrics: { enabled: false }
telemetry: { tracing: { enabled: false }, metrics: { otlp: { enabled: false }, prometheus: { enabled: false } } }
headers: { all: { request: [{ op: propagate, named: Authorization }] } }
traffic_shaping: { all: { request_timeout: 10s, retry: { enabled: false } } }
override_routing_url:
  subgraphs:
`
	for _, nombre := range slices.Sorted(maps.Keys(subgrafos)) {
		srv := httptest.NewServer(subgrafos[nombre])
		t.Cleanup(srv.Close)
		u, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		p, err := strconv.Atoi(u.Port())
		if err != nil {
			t.Fatal(err)
		}
		puertos = append(puertos, p)
		cfg += fmt.Sprintf("    %s: http://%s:%d/graphql\n", nombre, testcontainers.HostInternal, p)
	}
	c, err := testcontainers.GenericContainer(t.Context(), testcontainers.GenericContainerRequest{
		Started: true,
		ContainerRequest: testcontainers.ContainerRequest{
			Image: imagenRouter, ExposedPorts: []string{"3002/tcp"}, HostAccessPorts: puertos,
			Env: map[string]string{"CONFIG_PATH": "/grafo/config.yaml"},
			Files: []testcontainers.ContainerFile{
				{Reader: strings.NewReader(cfg), ContainerFilePath: "/grafo/config.yaml", FileMode: 0o644},
				{Reader: bytes.NewReader(leerArchivo(t, dirVenta+"supergrafo.json")), ContainerFilePath: "/grafo/supergrafo.json", FileMode: 0o644},
			},
			WaitingFor: wait.ForHTTP("/health/ready").WithPort("3002/tcp").WithStartupTimeout(time.Minute),
		},
	})
	testcontainers.CleanupContainer(t, c)
	if err != nil {
		if c != nil {
			if l, e := c.Logs(t.Context()); e == nil {
				b, _ := io.ReadAll(l)
				t.Logf("%s", b)
			}
		}
		t.Fatal(err)
	}
	dir, err := c.PortEndpoint(t.Context(), "3002/tcp", "http")
	if err != nil {
		t.Fatal(err)
	}
	return dir + "/graphql"
}

// equivalencias: dónde está en la respuesta v2 cada dato del dorado. p =
// producto; u = unidad de venta de la fila; b = unidad base.
var equivalencias = map[string]func(p, u, b any) any{
	"almacen.nombre":                           func(p, _, _ any) any { return campo(p, "existencias", "establecimiento", "nombre") },
	"stock.cantidad":                           func(p, _, _ any) any { return campo(p, "existencias", "disponibleBase") },
	"detalleUnidadProducto.codigoUnidad":       func(_, u, _ any) any { return campo(u, "codigoBarras") },
	"detalleUnidadProducto.precio":             func(_, u, _ any) any { return campo(u, "precio", "precioConImpuesto") },
	"detalleUnidadProducto.unidad.nombre":      func(_, u, _ any) any { return campo(u, "unidadMedida", "nombre") },
	"detalleUnidadProducto.unidad.cantidad":    func(_, u, _ any) any { return campo(u, "factor") },
	"detalleUnidadProducto.unidad.abreviatura": func(_, u, _ any) any { return campo(u, "unidadMedida", "abreviatura") },
	"producto.codigoProducto":                  func(p, _, _ any) any { return campo(p, "codigo") },
	"producto.codigoUnidad":                    func(_, _, b any) any { return campo(b, "codigoBarras") },
	"producto.precioUnidad":                    func(_, _, b any) any { return campo(b, "precio", "precioConImpuesto") },
	"producto.nombre":                          func(p, _, _ any) any { return campo(p, "nombre") },
	"producto.composicion":                     func(p, _, _ any) any { return campo(p, "descripcion") },
	"producto.ubicacion":                       func(p, _, _ any) any { return campo(p, "ubicacion") },
	"producto.stockMinimo":                     func(p, _, _ any) any { return campo(p, "stockMinimo") },
	"producto.activoLotes":                     func(p, _, _ any) any { return bit(campo(p, "controlaLotes") == true) },
	"producto.afectoIgv":                       func(p, _, _ any) any { return bit(campo(p, "afectacionIgv", "codigo") == "10") },
	"producto.afectoIsc":                       func(p, _, _ any) any { return bit(campo(p, "isc") != nil) },
	"producto.tasaIsc":                         func(p, _, _ any) any { return campo(p, "isc", "tasa") },
	"producto.tipoTasaIsc":                     func(p, _, _ any) any { return campo(p, "isc", "sistema") },
	"producto.tipoProducto.tipo":               func(p, _, _ any) any { return campo(p, "categoria", "nombre") },
	"producto.marca.nombre":                    func(p, _, _ any) any { return campo(p, "marca", "nombre") },
	"producto.presentacion.presentacion":       func(p, _, _ any) any { return campo(p, "presentacion", "nombre") },
}

// excluidos: datos del dorado que la consulta v2 no trae, y por qué. Un campo
// del dorado sin equivalencia ni exclusión hace fallar la prueba.
var excluidos = map[string]string{
	"detalleUnidadProducto.costoCompra": "costo: el vendedor no debe verlo",
	"producto.precioCompra":             "costo: el vendedor no debe verlo",
	"producto.prioridad":                "no existe en la v2",
	"almacen.direccion":                 "es de Organización; la búsqueda no la usa",
	"producto.activo":                   "la consulta solo devuelve activos",
	"producto.marca.activo":             "estado del maestro",
	"producto.presentacion.activo":      "estado del maestro",
	"producto.tipoProducto.activo":      "estado del maestro",
	"producto.borrado":                  "borrado lógico del legado",
	"producto.marca.borrado":            "borrado lógico del legado",
	"producto.presentacion.borrado":     "borrado lógico del legado",
	"producto.tipoProducto.borrado":     "borrado lógico del legado",
	"producto.empresaId":                "el tenant sale del token",
	"producto.createdAt":                "auditoría",
	"producto.updatedAd":                "auditoría",
	"producto.userId":                   "auditoría",
	"producto.fecha":                    "auditoría",
	"almacen.id":                        "id del legado",
	"stock.id":                          "id del legado",
	"detalleUnidadProducto.id":          "id del legado",
	"detalleUnidadProducto.unidad.id":   "id del legado",
	"producto.id":                       "id del legado",
	"producto.marca.id":                 "id del legado",
	"producto.presentacion.id":          "id del legado",
	"producto.tipoProducto.id":          "id del legado",
}

func bit(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// hojas no nulas de un objeto JSON, por ruta.
func hojas(prefijo string, v any, out map[string]any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		for k, h := range m {
			hojas(strings.TrimPrefix(prefijo+"."+k, "."), h, out)
		}
	} else if v != nil {
		out[prefijo] = v
	}
	return out
}

// mismoDato compara el dorado con la v2; los números, por valor ("109" = 109.0).
func mismoDato(dorado, v2 any) bool {
	a, b := fmt.Sprint(dorado), fmt.Sprint(v2)
	x, errX := strconv.ParseFloat(a, 64)
	y, errY := strconv.ParseFloat(b, 64)
	return a == b || errX == nil && errY == nil && x == y
}

func TestBuscarParaVenta(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	const est = "0193a1c0-0000-7000-8000-0000000000e1"

	// Los datos del escenario 10, cargados por REST.
	cat := a.crearOK(t, tA, "/categorias", nombre("tipoo producto 2"))
	mar := a.crearOK(t, tA, "/marcas", nombre("Gloria edi"))
	pre := a.crearOK(t, tA, "/presentaciones", nombre("GENERAL"))
	und := a.crearOK(t, tA, "/unidades-medida", js(obj{"nombre": "Unidad", "abreviatura": "Und.", "codigoSunat": "NIU"}))
	tres := a.crearOK(t, tA, "/unidades-medida", js(obj{"nombre": "asdsad", "abreviatura": "3", "codigoSunat": "BX"}))
	id := a.crearOK(t, tA, "/productos", js(obj{
		"codigo": "213dasxxx", "nombre": "producto asds sad sadas", "descripcion": "asd sads asdad",
		"categoriaId": cat, "marcaId": mar, "presentacionId": pre, "afectacionIgv": "10", "isc": obj{"sistema": "01", "tasa": "10"},
		"controlaLotes": true, "stockMinimo": "3", "ubicacion": "asdsad",
		"unidades": []obj{venta(und, "1", true, "213dasxxx"), venta(tres, "3", false, "321321")},
	}))
	sinStock := a.crearOK(t, tA, "/productos", js(obj{
		"codigo": "OTRO", "nombre": "producto sin existencias", "categoriaId": cat, "afectacionIgv": "20",
		"unidades": []obj{venta(und, "1", true)},
	}))
	precios := map[any]obj{}
	for i, u := range campo(a.gql(t, a.vendedor(tA), `query($id: ID!) { producto(id: $id) { unidades { id } } }`, obj{"id": id}), "producto", "unidades").([]any) {
		precios[campo(u, "id")] = []obj{{"valorUnitario": "8.474576", "precioConImpuesto": "11"}, {"valorUnitario": "26.963", "precioConImpuesto": "35"}}[i]
	}

	inventario := &subgrafoFalso{entidad: func(tipo, pid string) obj {
		return obj{"existencias": conArgs(func(args map[string]any) any {
			if tipo != "Producto" || pid != id || args["establecimientoId"] != est {
				return nil
			}
			return obj{"establecimiento": obj{"id": est, "nombre": "Sede Principal"}, "disponibleBase": "109", "estado": "OK"}
		})}
	}}
	precio := &subgrafoFalso{entidad: func(tipo, uid string) obj {
		return obj{"precio": conArgs(func(args map[string]any) any {
			if p, ok := precios[uid]; ok && tipo == "ProductoUnidad" && args["establecimientoId"] == est {
				return p
			}
			return nil
		})}
	}}
	var alCatalogo atomic.Int64
	catalogo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == httpapi.RutaGraphQL {
			alCatalogo.Add(1)
		}
		a.h.ServeHTTP(w, r)
	})
	url := router(t, map[string]http.Handler{"catalogo": catalogo, "inventario": inventario, "precios": precio})

	consulta, token := string(leerArchivo(t, dirVenta+"BuscarParaVenta.graphql")), a.vendedor(tA)
	// buscarVenta hace UNA petición al router y exige una a cada subgrafo, a lo más.
	buscarVenta := func(q string, aOtros int64) any {
		t.Helper()
		alCatalogo.Store(0)
		inventario.peticiones.Store(0)
		precio.peticiones.Store(0)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url,
			strings.NewReader(js(obj{"query": consulta, "operationName": "BuscarParaVenta", "variables": obj{"q": q, "est": est}})))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		cuerpo, _ := io.ReadAll(res.Body)
		var r gqlResp
		if err := json.Unmarshal(cuerpo, &r); err != nil || res.StatusCode != http.StatusOK || len(r.Errors) > 0 {
			t.Fatalf("%q: HTTP %d %v: %s", q, res.StatusCode, err, cuerpo)
		}
		if c, i, p := alCatalogo.Load(), inventario.peticiones.Load(), precio.peticiones.Load(); c != 1 || i != aOtros || p != aOtros {
			t.Errorf("%q: %d peticiones a catálogo, %d a inventario, %d a precios; se esperaban 1, %d y %d", q, c, i, p, aOtros, aOtros)
		}
		return r.Data["productos"]
	}

	var dorado struct {
		Pasos []struct {
			Nombre string `json:"nombre"`
			Cuerpo struct {
				Content       []map[string]any `json:"content"`
				TotalElements int              `json:"totalElements"`
			} `json:"cuerpo"`
		} `json:"pasos"`
	}
	if err := json.Unmarshal(leerArchivo(t, golden10), &dorado); err != nil {
		t.Fatal(err)
	}
	if len(dorado.Pasos) != 3 {
		t.Fatalf("%d pasos en el dorado", len(dorado.Pasos))
	}
	for _, paso := range dorado.Pasos {
		if len(paso.Cuerpo.Content) == 0 {
			if d := buscarVenta("no existe", 0); campo(d, "total") != 0.0 || len(campo(d, "items").([]any)) != 0 {
				t.Errorf("%s: %v", paso.Nombre, d)
			}
			continue
		}
		fila := hojas("", paso.Cuerpo.Content[0], map[string]any{})
		// El legado da una fila por unidad; la v2, el producto con todas sus unidades.
		d := buscarVenta(fila["detalleUnidadProducto.codigoUnidad"].(string), 1)
		p := campo(d, "items", 0)
		var u, b any
		for _, x := range campo(p, "unidades").([]any) {
			if campo(x, "codigoBarras") == fila["detalleUnidadProducto.codigoUnidad"] {
				u = x
			}
			if campo(x, "esBase") == true {
				b = x
			}
		}
		if campo(d, "total") != float64(paso.Cuerpo.TotalElements) {
			t.Errorf("%s: total %v, dorado %d", paso.Nombre, campo(d, "total"), paso.Cuerpo.TotalElements)
		}
		comparados := 0
		for _, r := range slices.Sorted(maps.Keys(fila)) {
			eq, hay := equivalencias[r]
			switch {
			case !hay && excluidos[r] == "":
				t.Errorf("%s: %s (%v) no está en BuscarParaVenta ni excluido", paso.Nombre, r, fila[r])
			case hay && !mismoDato(fila[r], eq(p, u, b)):
				t.Errorf("%s: %s = %v, dorado %v", paso.Nombre, r, eq(p, u, b), fila[r])
			case hay:
				comparados++
			}
		}
		t.Logf("%s: %d datos del dorado iguales, %d excluidos", paso.Nombre, comparados, len(fila)-comparados)
	}

	// Un producto sin existencias en el establecimiento también se ofrece
	// (el legado lo ocultaba), con existencias = null.
	d := buscarVenta("producto", 1)
	items := campo(d, "items").([]any)
	if len(items) != 2 || campo(items, 1, "id") != sinStock || campo(items, 1, "existencias") != nil || campo(items, 0, "existencias", "disponibleBase") != "109" ||
		campo(items, 1, "unidades", 0, "precio") != nil {
		t.Errorf("sin existencias: %v", d)
	}
	if inventario.sinToken.Load()+precio.sinToken.Load() != 0 {
		t.Error("el router no propagó Authorization")
	}
}
