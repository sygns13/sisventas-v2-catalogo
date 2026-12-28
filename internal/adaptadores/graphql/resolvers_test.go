package graphqlapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"

	graphqlapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/graphql"
	httpapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
	"github.com/sygns13/sisventas-v2-catalogo/internal/permisos"
)

var tenantA = uuid.MustParse("0193a1c0-0000-7000-8000-00000000000a")

// memoria implementa aplicacion.Lecturas y cuenta las llamadas. La búsqueda,
// los filtros y el aislamiento se prueban con PostgreSQL (test/integracion).
type memoria struct {
	mu        sync.Mutex
	llamadas  map[string]int
	falla     error
	productos []dominio.Producto
	maestros  []dominio.Maestro
	medidas   []dominio.UnidadMedida
}

func (m *memoria) llamar(metodo string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.llamadas[metodo]++
	return m.falla
}

func filtrar[T any](vs []T, si func(T) bool) []T {
	return slices.DeleteFunc(slices.Clone(vs), func(v T) bool { return !si(v) })
}

func (m *memoria) BuscarProductos(_ context.Context, f aplicacion.FiltroProductos) ([]dominio.Producto, int, error) {
	n := min(f.Limite, len(m.productos))
	return m.productos[:n], len(m.productos), m.llamar("BuscarProductos")
}

func (m *memoria) ProductosPorID(_ context.Context, ids []uuid.UUID) ([]dominio.Producto, error) {
	return filtrar(m.productos, func(p dominio.Producto) bool { return slices.Contains(ids, p.ID) }), m.llamar("ProductosPorID")
}

func (m *memoria) unidades() (out []aplicacion.UnidadVenta) {
	for _, p := range m.productos {
		for _, u := range p.Unidades {
			out = append(out, aplicacion.UnidadVenta{ProductoID: p.ID, ProductoUnidad: u})
		}
	}
	return out
}

func (m *memoria) UnidadesVentaPorID(_ context.Context, ids []uuid.UUID) ([]aplicacion.UnidadVenta, error) {
	return filtrar(m.unidades(), func(u aplicacion.UnidadVenta) bool { return slices.Contains(ids, u.ID) }), m.llamar("UnidadesVentaPorID")
}

func (m *memoria) UnidadVentaPorCodigoBarras(_ context.Context, codigo string) (*aplicacion.UnidadVenta, error) {
	err := m.llamar("UnidadVentaPorCodigoBarras")
	for _, u := range m.unidades() {
		if u.CodigoBarras != nil && *u.CodigoBarras == codigo {
			return &u, err
		}
	}
	return nil, err
}

func (m *memoria) Maestros(_ context.Context, tipo dominio.TipoMaestro, _ aplicacion.Filtro) ([]dominio.Maestro, int, error) {
	vs := filtrar(m.maestros, func(x dominio.Maestro) bool { return x.Tipo == tipo })
	return vs, len(vs), m.llamar("Maestros")
}

func (m *memoria) MaestrosPorID(_ context.Context, tipo dominio.TipoMaestro, ids []uuid.UUID) ([]dominio.Maestro, error) {
	return filtrar(m.maestros, func(x dominio.Maestro) bool { return x.Tipo == tipo && slices.Contains(ids, x.ID) }), m.llamar("MaestrosPorID." + string(tipo))
}

func (m *memoria) UnidadesMedida(context.Context, aplicacion.Filtro) ([]dominio.UnidadMedida, int, error) {
	return m.medidas, len(m.medidas), m.llamar("UnidadesMedida")
}

func (m *memoria) UnidadesMedidaPorID(_ context.Context, ids []uuid.UUID) ([]dominio.UnidadMedida, error) {
	return filtrar(m.medidas, func(u dominio.UnidadMedida) bool { return slices.Contains(ids, u.ID) }), m.llamar("UnidadesMedidaPorID")
}

func (m *memoria) UnidadesSunat(_ context.Context, activo *bool) ([]dominio.UnidadSunat, error) {
	return filtrar([]dominio.UnidadSunat{{Codigo: "BX", Descripcion: "Caja", Activo: true}, {Codigo: "KMT", Descripcion: "Kilómetro"}},
		func(u dominio.UnidadSunat) bool { return activo == nil || u.Activo == *activo }), m.llamar("UnidadesSunat")
}

func (m *memoria) AfectacionesIgv(context.Context) ([]dominio.AfectacionIgv, error) {
	return []dominio.AfectacionIgv{
		{Codigo: "10", Descripcion: "Gravado - Operación Onerosa", Tributo: "1000"},
		{Codigo: "17", Descripcion: "Gravado - IVAP", Tributo: "1016", TributoGratuito: new("9996")},
	}, m.llamar("AfectacionesIgv")
}

type sub struct {
	t   *testing.T
	idp *authkit.IdP
	mem *memoria
	h   http.Handler
}

// nuevo: 20 productos con tres unidades de venta (la tercera, desactivada),
// 4 categorías, marca en los pares y presentación en los múltiplos de 4.
func nuevo(t *testing.T) *sub {
	t.Helper()
	m := &memoria{llamadas: map[string]int{}}
	maestro := func(tipo dominio.TipoMaestro, n string) uuid.UUID {
		id := uuid.New()
		m.maestros = append(m.maestros, dominio.Maestro{ID: id, Tipo: tipo, Nombre: n, Activo: true, Version: 3})
		return id
	}
	var cats []uuid.UUID
	for i := range 4 {
		cats = append(cats, maestro(dominio.Categoria, fmt.Sprintf("Categoría %d", i)))
	}
	marca, pres := maestro(dominio.Marca, "Atlas"), maestro(dominio.Presentacion, "Resma")
	m.medidas = []dominio.UnidadMedida{
		{ID: uuid.New(), Nombre: "Unidad", Abreviatura: "UND", CodigoSunat: "NIU", Activo: true, Version: 1},
		{ID: uuid.New(), Nombre: "Caja", Abreviatura: "CJ", CodigoSunat: "BX", FactorSugerido: decimal(t, "12"), Activo: true, Version: 2},
		{ID: uuid.New(), Nombre: "Paquete", Abreviatura: "PQ", CodigoSunat: "PK", Activo: true, Version: 1},
	}
	for i := range 20 {
		p := dominio.Producto{
			ID: uuid.New(), Codigo: fmt.Sprintf("P%02d", i), Nombre: fmt.Sprintf("Producto %02d", i), TipoItem: dominio.TipoBien,
			CategoriaID: cats[i%4], AfectacionIgv: "10", StockMinimo: decimal(t, "0.5"), Activo: true, Version: i + 1,
		}
		if i%2 == 0 {
			p.MarcaID = &marca
			p.Isc = &dominio.Isc{Sistema: "03", Tasa: decimal(t, "10"), PrecioSugerido: decimal(t, "4.5")}
		}
		if i%4 == 0 {
			p.PresentacionID = &pres
		}
		for k, u := range m.medidas {
			p.Unidades = append(p.Unidades, dominio.ProductoUnidad{
				ID: uuid.New(), UnidadMedidaID: u.ID, Factor: *decimal(t, []string{"1", "12", "2.5"}[k]), EsBase: k == 0,
				CodigoBarras: new(fmt.Sprintf("775%02d%d", i, k)), Activo: k < 2,
			})
		}
		m.productos = append(m.productos, p)
	}
	idp := authkit.NuevoIdP(t)
	cfg := idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	c, err := aplicacion.NuevasConsultas(m, 50)
	if err != nil {
		t.Fatal(err)
	}
	return &sub{t: t, idp: idp, mem: m, h: auth.HTTPMiddleware(v)(httpapi.RequiereEmpresa(graphqlapi.Handler(c)))}
}

func decimal(t *testing.T, s string) *dominio.Decimal {
	t.Helper()
	d, err := dominio.ParseDecimal(s)
	if err != nil {
		t.Fatal(err)
	}
	return &d
}

type respuesta struct {
	Data   map[string]any `json:"data"`
	Errors []struct {
		Message    string         `json:"message"`
		Extensions map[string]any `json:"extensions"`
	} `json:"errors"`
}

func (s *sub) http(token, consulta string, vars map[string]any) *httptest.ResponseRecorder {
	s.t.Helper()
	b, _ := json.Marshal(map[string]any{"query": consulta, "variables": vars})
	req := httptest.NewRequestWithContext(s.t.Context(), http.MethodPost, "/graphql", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, req)
	return rec
}

func (s *sub) consultar(token, consulta string, vars map[string]any) respuesta {
	s.t.Helper()
	rec := s.http(token, consulta, vars)
	var r respuesta
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		s.t.Fatalf("HTTP %d: %v: %s", rec.Code, err, rec.Body)
	}
	return r
}

// leer consulta como vendedor y exige que no haya errores.
func (s *sub) leer(consulta string, vars map[string]any) map[string]any {
	s.t.Helper()
	r := s.consultar(s.idp.Firmar(s.idp.Usuario(tenantA, "vendedor")), consulta, vars)
	if len(r.Errors) > 0 {
		s.t.Fatalf("errores: %+v", r.Errors)
	}
	return r.Data
}

func (s *sub) exigirLlamadas(want map[string]int) {
	s.t.Helper()
	s.mem.mu.Lock()
	defer s.mem.mu.Unlock()
	if fmt.Sprint(s.mem.llamadas) != fmt.Sprint(want) {
		s.t.Errorf("llamadas %v, se esperaban %v", s.mem.llamadas, want)
	}
	s.mem.llamadas = map[string]int{}
}

func ruta(m any, claves ...any) any {
	for _, k := range claves {
		switch c := k.(type) {
		case string:
			m = m.(map[string]any)[c]
		case int:
			m = m.([]any)[c]
		}
	}
	return m
}

// Todas las consultas del SDL, para los permisos.
var consultasRaiz = []string{
	`{ productos { total } }`, `{ producto(id: "x") { id } }`, `{ productoPorCodigoBarras(codigo: "1") { id } }`,
	`{ categorias { total } }`, `{ marcas { total } }`, `{ presentaciones { total } }`, `{ unidadesMedida { total } }`,
	`{ unidadesSunat { codigo } }`, `{ afectacionesIgv { codigo } }`,
	`{ _entities(representations: [{__typename: "Producto", id: "x"}]) { __typename } }`,
	`{ _entities(representations: [{__typename: "ProductoUnidad", id: "x"}]) { __typename } }`,
}

// Permiso por resolver: sin catalogo:leer ninguna consulta llega a la BD.
func TestPermisos_PorResolver(t *testing.T) {
	s := nuevo(t)
	sinPermiso := s.idp.Firmar(s.idp.Usuario(tenantA, "rol-desconocido"))
	for _, q := range consultasRaiz {
		r := s.consultar(sinPermiso, q, nil)
		if len(r.Errors) == 0 || r.Errors[0].Extensions["code"] != graphqlapi.CodigoProhibido || r.Errors[0].Message != "No tiene permiso para esta operación." {
			t.Errorf("%s sin permiso: %+v", q, r)
		}
	}
	s.exigirLlamadas(map[string]int{})
	for _, q := range consultasRaiz {
		s.leer(q, nil)
	}
	// Una consulta nueva del SDL debe agregarse a consultasRaiz. _service no expone datos.
	for _, f := range ruta(s.leer(`{ __schema { queryType { fields { name } } } }`, nil), "__schema", "queryType", "fields").([]any) {
		nombre := ruta(f, "name").(string)
		if nombre != "_service" && !slices.ContainsFunc(consultasRaiz, func(q string) bool { return strings.HasPrefix(q, "{ "+nombre) }) {
			t.Errorf("falta probar el permiso de %s", nombre)
		}
	}
}

func TestAutenticacionHTTP(t *testing.T) {
	s := nuevo(t)
	for nombre, c := range map[string]struct {
		token string
		want  int
	}{
		"sin token": {"", 401}, "platform-admin": {s.idp.Firmar(s.idp.Plataforma()), 403}, "servicio": {s.idp.Firmar(s.idp.Servicio("svc-ventas")), 403},
	} {
		if rec := s.http(c.token, consultasRaiz[0], nil); rec.Code != c.want {
			t.Errorf("%s: %d", nombre, rec.Code)
		}
	}
}

const camposProducto = `id codigo nombre tipoItem activo version stockMinimo isc { sistema tasa monto precioSugerido }
  categoria { nombre version } marca { nombre } presentacion { nombre } afectacionIgv { codigo tributo }
  unidades { id factor esBase codigoBarras unidadMedida { abreviatura codigoSunat factorSugerido } producto { codigo categoria { nombre } } }
  unidadBase { esBase unidadMedida { nombre } }`

func TestProductos_SinNMasUno(t *testing.T) {
	// Con 1 ns los DataLoader no agrupan nada: solo cuenta la precarga (R233).
	defer graphqlapi.ConEsperaLote(time.Nanosecond)()
	s := nuevo(t)
	d := s.leer(`{ productos(tamano: 50) { total items { `+camposProducto+` } } }`, nil)
	items := ruta(d, "productos", "items").([]any)
	p0, p1 := items[0], items[1]
	if ruta(d, "productos", "total") != 20.0 || len(items) != 20 || ruta(p0, "categoria", "nombre") != "Categoría 0" ||
		ruta(p0, "marca", "nombre") != "Atlas" || ruta(p1, "marca") != nil || ruta(p1, "presentacion") != nil || ruta(p1, "isc") != nil ||
		ruta(p0, "isc", "tasa") != "10" || ruta(p0, "isc", "monto") != nil || ruta(p0, "isc", "precioSugerido") != "4.5" || ruta(p0, "stockMinimo") != "0.5" || ruta(p0, "tipoItem") != "BIEN" ||
		ruta(p0, "afectacionIgv", "tributo") != "1000" {
		t.Fatalf("productos: %v\n%v", p0, p1)
	}
	us := ruta(p1, "unidades").([]any)
	if len(us) != 2 || ruta(us, 0, "esBase") != true || ruta(us, 1, "factor") != "12" || ruta(us, 1, "unidadMedida", "factorSugerido") != "12" ||
		ruta(us, 1, "producto", "codigo") != "P01" || ruta(p1, "unidadBase", "unidadMedida", "nombre") != "Unidad" {
		t.Fatalf("unidades: %v", us)
	}
	s.exigirLlamadas(map[string]int{
		"BuscarProductos": 1, "MaestrosPorID.CATEGORIA": 1, "MaestrosPorID.MARCA": 1, "MaestrosPorID.PRESENTACION": 1,
		"AfectacionesIgv": 1, "UnidadesMedidaPorID": 1,
	})
	// Solo se lee lo que la consulta pide.
	s.leer(`{ productos { items { codigo unidades { factor } } } }`, nil)
	s.exigirLlamadas(map[string]int{"BuscarProductos": 1})
	// Fragmentos y alias.
	s.leer(`query { productos { filas: items { ...F } } } fragment F on Producto { cat: categoria { nombre } ... on Producto { unidadBase { m: unidadMedida { id } } } }`, nil)
	s.exigirLlamadas(map[string]int{"BuscarProductos": 1, "MaestrosPorID.CATEGORIA": 1, "UnidadesMedidaPorID": 1})
}

func TestUnidades_FiltroActivo(t *testing.T) {
	s := nuevo(t)
	d := s.leer(`query($id: ID!, $nulo: Boolean) { producto(id: $id) { todas: unidades(activo: $nulo) { id } activas: unidades { id } inactivas: unidades(activo: false) { factor } } }`,
		map[string]any{"id": s.mem.productos[3].ID, "nulo": nil})
	if len(ruta(d, "producto", "todas").([]any)) != 3 || len(ruta(d, "producto", "activas").([]any)) != 2 || ruta(d, "producto", "inactivas", 0, "factor") != "2.5" {
		t.Fatalf("%v", d)
	}
	d = s.leer(`{ a: producto(id: "no-es-uuid") { id } b: producto(id: "`+uuid.NewString()+`") { id } }`, nil)
	if d["a"] != nil || d["b"] != nil {
		t.Fatalf("inexistentes: %v", d)
	}
}

func TestPorCodigoBarras(t *testing.T) {
	s := nuevo(t)
	d := s.leer(`{ productoPorCodigoBarras(codigo: "775051") { factor unidadMedida { nombre } producto { codigo categoria { nombre } unidades { unidadMedida { nombre } } } } otro: productoPorCodigoBarras(codigo: "x") { id } }`, nil)
	if ruta(d, "productoPorCodigoBarras", "producto", "codigo") != "P05" || ruta(d, "productoPorCodigoBarras", "unidadMedida", "nombre") != "Caja" || d["otro"] != nil {
		t.Fatalf("%v", d)
	}
}

func TestEntidades_PorLotes(t *testing.T) {
	defer graphqlapi.ConEsperaLote(time.Nanosecond)()
	s := nuevo(t)
	var reps []any
	for _, p := range s.mem.productos {
		reps = append(reps, map[string]any{"__typename": "Producto", "id": p.ID}, map[string]any{"__typename": "ProductoUnidad", "id": p.Unidades[1].ID})
	}
	reps = append(reps, map[string]any{"__typename": "Producto", "id": uuid.New()}, map[string]any{"__typename": "ProductoUnidad", "id": "x"}, reps[0])
	d := s.leer(`query($r: [_Any!]!) { _entities(representations: $r) {
	  ... on Producto { codigo categoria { nombre } unidades { unidadMedida { nombre } } }
	  ... on ProductoUnidad { factor unidadMedida { nombre } producto { nombre marca { nombre } } } } }`, map[string]any{"r": reps})
	ents := d["_entities"].([]any)
	if len(ents) != 43 || ruta(ents, 2, "codigo") != "P01" || ruta(ents, 3, "producto", "nombre") != "Producto 01" || ruta(ents, 3, "producto", "marca") != nil ||
		ruta(ents, 1, "producto", "marca", "nombre") != "Atlas" || ents[40] != nil || ents[41] != nil || ruta(ents, 42, "codigo") != "P00" {
		t.Fatalf("entidades: %v", ents)
	}
	// ProductosPorID: los de Producto y los de ProductoUnidad.producto; medidas: igual.
	s.exigirLlamadas(map[string]int{
		"ProductosPorID": 2, "UnidadesVentaPorID": 1, "MaestrosPorID.CATEGORIA": 1, "MaestrosPorID.MARCA": 1, "UnidadesMedidaPorID": 2,
	})
}

func TestMaestrosYCatalogos(t *testing.T) {
	s := nuevo(t)
	d := s.leer(`{ categorias { total tamano items { id nombre activo version } } marcas { items { nombre } } presentaciones(tamano: 100) { items { nombre } }
	  unidadesMedida { items { nombre factorSugerido } } activas: unidadesSunat { codigo activo } todas: unidadesSunat(activo: null) { codigo }
	  afectacionesIgv { codigo tributoGratuito gratuita } }`, nil)
	if ruta(d, "categorias", "total") != 4.0 || ruta(d, "categorias", "tamano") != 20.0 || ruta(d, "marcas", "items", 0, "nombre") != "Atlas" ||
		ruta(d, "presentaciones", "items", 0, "nombre") != "Resma" || ruta(d, "unidadesMedida", "items", 1, "factorSugerido") != "12" ||
		len(d["activas"].([]any)) != 1 || len(d["todas"].([]any)) != 2 || ruta(d, "afectacionesIgv", 1, "tributoGratuito") != "9996" {
		t.Fatalf("%v", d)
	}
}

// R165: mensajes enmascarados, extensions solo con code.
func TestErrores(t *testing.T) {
	s := nuevo(t)
	token := s.idp.Firmar(s.idp.Usuario(tenantA, "cajero"))
	r := s.consultar(token, `{ productos(tamano: 51, pagina: -1) { total } }`, nil)
	if len(r.Errors) != 1 || r.Errors[0].Extensions["code"] != graphqlapi.CodigoEntrada ||
		r.Errors[0].Message != "pagina: Debe ser 0 o mayor.; tamano: Debe estar entre 1 y 50." {
		t.Fatalf("validación: %+v", r)
	}
	if r = s.consultar(token, `{ noExiste }`, nil); len(r.Errors) != 1 || r.Errors[0].Extensions["code"] != "GRAPHQL_VALIDATION_FAILED" {
		t.Fatalf("consulta inválida: %+v", r)
	}
	s.mem.falla = errors.New(`pq: relation "productos" SELECT secreto`)
	for _, q := range []string{`{ productos { total } }`, `{ categorias { total } }`, `{ unidadesSunat { codigo } }`, `{ producto(id: "` + s.mem.productos[0].ID.String() + `") { id } }`} {
		r = s.consultar(token, q, nil)
		if len(r.Errors) != 1 || r.Errors[0].Message != "Error interno." || r.Errors[0].Extensions["code"] != graphqlapi.CodigoInterno || len(r.Errors[0].Extensions) != 1 {
			t.Errorf("%s: error sin enmascarar: %+v", q, r)
		}
	}
}

// Una referencia rota (la impiden las FK) es un error interno, no un pánico.
func TestReferenciaRota(t *testing.T) {
	s := nuevo(t)
	s.mem.productos[0].CategoriaID = uuid.New()
	s.mem.productos[0].Unidades[0].EsBase = false
	token := s.idp.Firmar(s.idp.Usuario(tenantA, "cajero"))
	for _, campo := range []string{"categoria { nombre }", "unidadBase { id }"} {
		r := s.consultar(token, `{ producto(id: "`+s.mem.productos[0].ID.String()+`") { `+campo+` } }`, nil)
		if len(r.Errors) != 1 || r.Errors[0].Extensions["code"] != graphqlapi.CodigoInterno {
			t.Errorf("%s: %+v", campo, r)
		}
	}
}

// El subgrafo publica el SDL del contrato (_service, composición).
func TestService_SDL(t *testing.T) {
	s := nuevo(t)
	sdl, _ := ruta(s.leer(`{ _service { sdl } }`, nil), "_service", "sdl").(string)
	for _, linea := range []string{`type Producto @key(fields: "id")`, `type ProductoUnidad @key(fields: "id")`, "productoPorCodigoBarras(codigo: String!): ProductoUnidad"} {
		if !strings.Contains(sdl, linea) {
			t.Errorf("SDL sin %q", linea)
		}
	}
}
