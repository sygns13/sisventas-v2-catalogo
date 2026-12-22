// Integración HTTP → aplicación → PostgreSQL (RLS) de los maestros
// (04-catalogo T4, H-CAT-02), con tokens del IdP falso de
// libs-go/auth/testkit (dos tenants), el kit de seguridad y la validación de
// los eventos del outbox contra los JSON Schema del contrato. Aquí los
// productos se siembran en la BD; por REST, en productos_test.go.
package integracion_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/idem"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	graphqlapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/graphql"
	httpapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/contratos"
	"github.com/sygns13/sisventas-v2-catalogo/internal/permisos"
)

type api struct {
	entorno
	idp   *authkit.IdP
	h     http.Handler
	relay *pgxpool.Pool
	inv   *inventarioPrueba
	sql   *contadorSQL // sentencias del subgrafo GraphQL
}

// nuevaAPI levanta una BD migrada (sin datos de tenant) y el handler HTTP
// real. Al terminar, todo evento del outbox debe cumplir su JSON Schema.
func nuevaAPI(t *testing.T) *api {
	t.Helper()
	if testing.Short() {
		t.Skip("integración: requiere Docker")
	}
	t.Parallel()
	return levantarAPI(t)
}

// levantarAPI es nuevaAPI sin t.Parallel: Go corre primero las pruebas
// secuenciales, así que las de rendimiento no compiten con las demás.
func levantarAPI(t *testing.T) *api {
	t.Helper()
	if testing.Short() {
		t.Skip("integración: requiere Docker")
	}
	a := &api{entorno: nuevoEntorno(t), idp: authkit.NuevoIdP(t), inv: &inventarioPrueba{}, sql: &contadorSQL{}}
	a.relay = testkit.Pool(t, a.bd.Relay)
	cfg := a.idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfgPool, err := pgxpool.ParseConfig(a.bd.App)
	if err != nil {
		t.Fatal(err)
	}
	cfgPool.ConnConfig.Tracer = a.sql
	pool, err := pgxpool.NewWithConfig(t.Context(), cfgPool)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	consultas, err := aplicacion.NuevasConsultas(pg.NuevoLector(pool), 50)
	if err != nil {
		t.Fatal(err)
	}
	a.h = httpx.Handler(httpx.Config{}, httpapi.Rutas(httpapi.Opciones{
		Autenticacion: auth.HTTPMiddleware(v),
		Idempotencia:  idem.Middleware(a.app, idem.Opciones{}),
		Catalogo:      aplicacion.NuevoServicio(pg.NuevoRepositorio(a.app), a.inv),
		GraphQL:       graphqlapi.Handler(consultas),
	}))
	val, err := contratos.NuevoValidador("../../contratos/eventos")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		n := 0
		for _, e := range a.eventos(t) {
			if err := val.Validar(e.tipo, e.payload); err != nil {
				t.Errorf("evento %s no cumple su JSON Schema: %v\n%s", e.tipo, err, e.payload)
			}
			n++
		}
		t.Logf("contrato: %d eventos validados contra su JSON Schema", n)
	})
	return a
}

func (a *api) token(tid uuid.UUID) string {
	return a.idp.Firmar(a.idp.Usuario(tid, "almacenero").Con("sub", "sub-"+tid.String()[35:]))
}

type resp struct {
	*httptest.ResponseRecorder
	t *testing.T
}

// llamar sin t.Fatal: se puede usar desde otras goroutines.
func (a *api) llamar(t *testing.T, metodo, ruta, token, cuerpo string, cab ...string) resp {
	req := httptest.NewRequestWithContext(t.Context(), metodo, httpapi.Prefijo+ruta, strings.NewReader(cuerpo))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(cab); i += 2 {
		req.Header.Set(cab[i], cab[i+1])
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return resp{rec, t}
}

func (r resp) estado(want int) resp {
	r.t.Helper()
	if r.Code != want {
		r.t.Fatalf("estado %d, se esperaba %d: %s", r.Code, want, r.Body)
	}
	return r
}

func (r resp) json() map[string]any {
	r.t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &m); err != nil {
		r.t.Fatal(err)
	}
	return m
}

// errores exige 422 y que los campos con error sean exactamente esos.
func (r resp) errores(campos ...string) {
	r.t.Helper()
	errs, _ := r.estado(http.StatusUnprocessableEntity).json()["errors"].(map[string]any)
	if len(errs) != len(campos) {
		r.t.Fatalf("errores %v, se esperaban %v", errs, campos)
	}
	for _, c := range campos {
		if errs[c] == nil {
			r.t.Fatalf("errores %v, falta %s", errs, c)
		}
	}
}

func (a *api) crear(t *testing.T, tid uuid.UUID, ruta, cuerpo string) resp {
	return a.llamar(t, http.MethodPost, ruta, a.token(tid), cuerpo, "Idempotency-Key", uuid.NewString())
}

func (a *api) crearOK(t *testing.T, tid uuid.UUID, ruta, cuerpo string) string {
	t.Helper()
	return a.crear(t, tid, ruta, cuerpo).estado(http.StatusCreated).json()["id"].(string)
}

func (a *api) modificar(t *testing.T, tid uuid.UUID, ruta string, version int, cuerpo string) resp {
	return a.llamar(t, http.MethodPut, ruta, a.token(tid), cuerpo, "If-Match", fmt.Sprintf("%q", fmt.Sprint(version)))
}

func (a *api) accion(t *testing.T, tid uuid.UUID, ruta string) resp {
	return a.llamar(t, http.MethodPost, ruta, a.token(tid), "")
}

type evento struct {
	tipo, agregado string
	tenant         uuid.UUID
	version        int
	data           map[string]any
	payload        []byte
}

// eventos devuelve el outbox en orden (rol relay).
func (a *api) eventos(t *testing.T) []evento {
	t.Helper()
	filas, err := a.relay.Query(context.WithoutCancel(t.Context()), `SELECT tipo, tenant_id, payload FROM outbox ORDER BY creado_en, id`)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(filas, func(f pgx.CollectableRow) (e evento, err error) {
		if err = f.Scan(&e.tipo, &e.tenant, &e.payload); err != nil {
			return e, err
		}
		var sobre struct {
			Subject          string         `json:"subject"`
			AggregateVersion int            `json:"aggregateversion"`
			Data             map[string]any `json:"data"`
		}
		err = json.Unmarshal(e.payload, &sobre)
		e.agregado, e.version, e.data = sobre.Subject, sobre.AggregateVersion, sobre.Data
		return e, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// sembrarSQL ejecuta una sentencia con la app en el tenant.
func (a *api) sembrarSQL(t *testing.T, tid uuid.UUID, s string, args ...any) {
	t.Helper()
	if _, err := a.exec(t.Context(), tid, s, args...); err != nil {
		t.Fatal(err)
	}
}

// producto siembra un producto con su unidad base.
func (a *api) producto(t *testing.T, tid uuid.UUID, codigo, categoria, unidad string) string {
	t.Helper()
	p := uuid.Must(uuid.NewV7()).String()
	a.sembrarSQL(t, tid, `INSERT INTO productos (id, tenant_id, codigo, nombre, categoria_id, afectacion_igv)
	                      VALUES ($1, '{T}', $2, $2, $3, '10')`, p, codigo, categoria)
	a.unidadVenta(t, tid, p, unidad, "1", true)
	return p
}

func (a *api) unidadVenta(t *testing.T, tid uuid.UUID, producto, unidad, factor string, base bool) {
	t.Helper()
	a.sembrarSQL(t, tid, `INSERT INTO producto_unidades (id, tenant_id, producto_id, unidad_medida_id, factor, es_base)
	                      VALUES ($1, '{T}', $2, $3, $4::text::numeric, $5)`, uuid.Must(uuid.NewV7()), producto, unidad, factor, base)
}

func (a *api) version(t *testing.T, tid uuid.UUID, tabla, id string) (v int) {
	t.Helper()
	if err := a.enTenant(t.Context(), tid, func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), "SELECT version FROM "+tabla+" WHERE id = $1", id).Scan(&v)
	}); err != nil {
		t.Fatal(err)
	}
	return v
}

func nombre(n string) string {
	b, _ := json.Marshal(map[string]string{"nombre": n})
	return string(b)
}

func medida(n, abrev, sunat string) string {
	b, _ := json.Marshal(map[string]string{"nombre": n, "abreviatura": abrev, "codigoSunat": sunat})
	return string(b)
}

const unidades = "/unidades-medida"

// recursos: los cuatro maestros, con un cuerpo válido para un nombre dado.
var recursos = []struct {
	ruta, tabla, columna, tipo string
	cuerpo                     func(n string) string
}{
	{"/categorias", "categorias", "categoria_id", "CATEGORIA", nombre},
	{"/marcas", "marcas", "marca_id", "MARCA", nombre},
	{"/presentaciones", "presentaciones", "presentacion_id", "PRESENTACION", nombre},
	{unidades, "unidades_medida", "", "UNIDAD", func(n string) string { return medida(n, "a-"+n, "NIU") }},
}

// H-CAT-02: ciclo completo de cada maestro con dos tenants.
func TestMaestros_Ciclo(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	for _, r := range recursos {
		t.Run(r.tabla, func(t *testing.T) {
			antes := len(a.eventos(t))
			alta := a.crear(t, tA, r.ruta, r.cuerpo("  Papelería ")).estado(http.StatusCreated)
			m := alta.json()
			id := m["id"].(string)
			ruta := r.ruta + "/" + id
			if m["nombre"] != "Papelería" || m["activo"] != true || alta.Header().Get("ETag") != `"1"` ||
				alta.Header().Get("Location") != httpapi.Prefijo+ruta {
				t.Fatalf("%v %v", m, alta.Header())
			}

			// L3: único sin distinguir mayúsculas; otra empresa puede repetirlo.
			if errs := a.crear(t, tA, r.ruta, r.cuerpo("PAPELERÍA")).estado(422).json()["errors"].(map[string]any); errs["nombre"] == nil {
				t.Fatalf("%v", errs)
			}
			idB := a.crearOK(t, tB, r.ruta, r.cuerpo("Papelería"))
			otro := a.crearOK(t, tA, r.ruta, r.cuerpo("Otro"))
			if errs := a.modificar(t, tA, r.ruta+"/"+otro, 1, r.cuerpo("papelería")).estado(422).json()["errors"].(map[string]any); errs["nombre"] == nil {
				t.Fatalf("%v", errs)
			}

			// El tenant B no toca lo de A (404, sin cambios).
			a.modificar(t, tB, ruta, 1, r.cuerpo("Robado")).estado(http.StatusNotFound)
			a.accion(t, tB, ruta+"/desactivar").estado(http.StatusNotFound)
			a.accion(t, tB, ruta+"/activar").estado(http.StatusNotFound)

			// Modificar: If-Match; cambiar solo mayúsculas de su propio nombre.
			a.modificar(t, tA, ruta, 7, r.cuerpo("X")).estado(http.StatusPreconditionFailed)
			if e := a.modificar(t, tA, ruta, 1, r.cuerpo("PAPELERÍA")).estado(200).Header().Get("ETag"); e != `"2"` {
				t.Fatalf("ETag %s", e)
			}

			// Desactivar y activar, idempotentes. El nombre de uno inactivo sigue ocupado.
			a.accion(t, tA, ruta+"/desactivar").estado(204)
			a.accion(t, tA, ruta+"/desactivar").estado(204)
			a.crear(t, tA, r.ruta, r.cuerpo("papelería")).estado(422)
			a.accion(t, tA, ruta+"/activar").estado(204)
			if v := a.version(t, tA, r.tabla, id); v != 4 {
				t.Fatalf("versión %d", v)
			}

			// Eventos: uno por cambio, con la versión y el tenant.
			var propios []evento
			for _, e := range a.eventos(t)[antes:] {
				if e.agregado == id {
					propios = append(propios, e)
				} else if e.agregado == idB && e.tenant != tB {
					t.Errorf("evento de B con tenant %s", e.tenant)
				}
			}
			if len(propios) != 4 {
				t.Fatalf("%d eventos de %s", len(propios), id)
			}
			for i, e := range propios {
				if e.tipo != aplicacion.TipoReferenciaActualizada || e.version != i+1 || e.tenant != tA ||
					e.data["tipo"] != r.tipo || e.data["activo"] != (i != 2) {
					t.Errorf("evento %d: %+v", i, e)
				}
			}

			// Auditoría: quién y qué, con antes y después.
			var acciones, actor string
			if err := a.enTenant(t.Context(), tA, func(tx pgx.Tx) error {
				return tx.QueryRow(t.Context(), `SELECT string_agg(accion, ' ' ORDER BY creado_en, id), min(actor)
					FROM auditoria_catalogo WHERE entidad_id = $1 AND (antes IS NULL) = (accion = 'CREAR') AND despues IS NOT NULL`, id).
					Scan(&acciones, &actor)
			}); err != nil || acciones != "CREAR MODIFICAR DESACTIVAR ACTIVAR" || actor != "sub-a" {
				t.Errorf("auditoría %q de %q, %v", acciones, actor, err)
			}
		})
	}
}

// Idempotency-Key: repetir el alta no crea dos ni publica dos veces.
func TestMaestros_Idempotencia(t *testing.T) {
	a := nuevaAPI(t)
	tok := a.token(testkit.TenantA)
	r1 := a.llamar(t, "POST", "/marcas", tok, nombre("Atlas"), "Idempotency-Key", "k1").estado(201)
	r2 := a.llamar(t, "POST", "/marcas", tok, nombre("Atlas"), "Idempotency-Key", "k1").estado(201)
	if r1.Body.String() != r2.Body.String() || r2.Header().Get("Idempotent-Replayed") != "true" || len(a.eventos(t)) != 1 {
		t.Fatalf("%s / %s, %d eventos", r1.Body, r2.Body, len(a.eventos(t)))
	}
	a.llamar(t, "POST", "/marcas", tok, nombre("Otra"), "Idempotency-Key", "k1").estado(422)
	a.llamar(t, "POST", "/marcas", tok, nombre("Otra")).estado(400)
}

// CAT-R8 y datos de la unidad.
func TestUnidades_Validacion(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	r := a.crear(t, tA, unidades, `{"nombre":"Caja x 10","abreviatura":"CJ10","codigoSunat":"BX","factorSugerido":"10.500000"}`).estado(201).json()
	if r["factorSugerido"] != "10.5" || r["codigoSunat"] != "BX" {
		t.Fatalf("%v", r)
	}
	a.crear(t, tA, unidades, medida("Docena", "DOC", "XXX")).errores("codigoSunat") // no existe
	a.crear(t, tA, unidades, medida("Docena", "DOC", "C62")).errores("codigoSunat") // existe, inactiva
	a.crear(t, tA, unidades, medida("Docena", "DOC", "")).errores("codigoSunat")
	a.crear(t, tA, unidades, medida("caja X 10", "cj10", "BX")).errores("nombre", "abreviatura")
	a.crear(t, tA, unidades, medida("Docena", "cj10", "ZZZ")).errores("abreviatura", "codigoSunat")
	a.crear(t, tA, unidades, medida("a\x00b", "D", "NIU")).errores("nombre") // no llega a la BD
	a.crear(t, tA, unidades, `{"nombre":"D","abreviatura":"D","codigoSunat":"NIU","factorSugerido":"0"}`).errores("factorSugerido")

	// Un factor omitido en el PUT queda en null (estado completo).
	m := a.modificar(t, tA, unidades+"/"+r["id"].(string), 1, medida("Caja x 10", "CJ10", "BX")).estado(200).json()
	if v, ok := m["factorSugerido"]; !ok || v != nil {
		t.Fatalf("%v", m)
	}
}

// T1 escenario 9 corregido (marca-eliminar-con-productos): CAT-R6. El
// legado borraba la marca con productos activos; la v2 responde 422 con cuántos.
func TestCATR6_MaestroEnUso(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	ids := map[string]string{}
	for _, r := range recursos {
		ids[r.tabla] = a.crearOK(t, tA, r.ruta, r.cuerpo("En uso"))
	}
	base := a.crearOK(t, tA, unidades, medida("Base", "B", "NIU"))
	var productos []string
	for _, c := range []string{"P1", "P2", "P3"} {
		p := a.producto(t, tA, c, ids["categorias"], base)
		a.sembrarSQL(t, tA, `UPDATE productos SET marca_id = $2, presentacion_id = $3 WHERE id = $1`, p, ids["marcas"], ids["presentaciones"])
		a.unidadVenta(t, tA, p, ids["unidades_medida"], "6", false)
		productos = append(productos, p)
	}
	a.sembrarSQL(t, tA, `UPDATE productos SET activo = false WHERE id = $1`, productos[2]) // no cuenta
	eventos := len(a.eventos(t))

	for _, r := range recursos {
		ruta := r.ruta + "/" + ids[r.tabla] + "/desactivar"
		m := a.accion(t, tA, ruta).estado(422).json()
		if m["productosActivos"] != 2.0 || m["title"] != "En uso" || m["detail"] != "Lo usan 2 productos activos." {
			t.Errorf("%s: %v", r.tabla, m)
		}
		if v := a.version(t, tA, r.tabla, ids[r.tabla]); v != 1 {
			t.Errorf("%s: versión %d", r.tabla, v)
		}
	}
	if n := len(a.eventos(t)); n != eventos {
		t.Fatalf("un rechazo publicó %d eventos", n-eventos)
	}

	// Unidad de venta desactivada: deja de contar aunque el producto siga activo (R333).
	a.sembrarSQL(t, tA, `UPDATE producto_unidades SET activo = false WHERE unidad_medida_id = $1`, ids["unidades_medida"])
	a.accion(t, tA, unidades+"/"+ids["unidades_medida"]+"/desactivar").estado(204)
	a.accion(t, tA, unidades+"/"+base+"/desactivar").estado(422)
	// Con todos los productos inactivos, el resto también se desactiva.
	a.sembrarSQL(t, tA, `UPDATE productos SET activo = false`)
	for _, r := range recursos[:3] {
		a.accion(t, tA, r.ruta+"/"+ids[r.tabla]+"/desactivar").estado(204)
	}
}

// T1 escenario 3 corregido (producto-sin-marca-ni-presentacion): sin filas
// fantasma. Una empresa nueva no tiene maestros y un producto puede no tener
// marca ni presentación, y así sale en su evento.
func TestSinFilasFantasma(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	for _, r := range recursos {
		var n int
		if err := a.enTenant(t.Context(), tA, func(tx pgx.Tx) error {
			return tx.QueryRow(t.Context(), "SELECT count(*) FROM "+r.tabla).Scan(&n)
		}); err != nil || n != 0 {
			t.Fatalf("%s: %d filas en una empresa nueva, %v", r.tabla, n, err)
		}
	}
	u := a.crearOK(t, tA, unidades, medida("Unidad", "UND", "NIU"))
	a.producto(t, tA, "P1", a.crearOK(t, tA, "/categorias", nombre("Útiles")), u)
	a.modificar(t, tA, unidades+"/"+u, 1, medida("Unidad", "Und.", "NIU")).estado(200)
	evs := a.eventos(t)
	if e := evs[len(evs)-1]; e.tipo != aplicacion.TipoProductoActualizado || e.data["marcaId"] != nil || e.data["presentacionId"] != nil {
		t.Fatalf("%+v", e)
	}
}

// R328 y R334: cambiar una unidad republica todos los productos que la usan.
func TestUnidades_RepublicaProductos(t *testing.T) {
	a := nuevaAPI(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	cat := a.crearOK(t, tA, "/categorias", nombre("Útiles"))
	und := a.crearOK(t, tA, unidades, medida("Unidad", "UND", "NIU"))
	caja := a.crearOK(t, tA, unidades, medida("Caja", "CJ", "BX"))
	activo := a.producto(t, tA, "P1", cat, und)
	a.unidadVenta(t, tA, activo, caja, "12.5", false)
	a.sembrarSQL(t, tA, `UPDATE productos SET stock_minimo = 0.25, isc_sistema = '02', isc_monto = 1.5, ubicacion = 'A1' WHERE id = $1`, activo)
	inactivo := a.producto(t, tA, "P2", cat, und)
	a.unidadVenta(t, tA, inactivo, caja, "6", false)
	a.sembrarSQL(t, tA, `UPDATE productos SET activo = false WHERE id = $1`, inactivo)
	desactivada := a.producto(t, tA, "P3", cat, und)
	a.unidadVenta(t, tA, desactivada, caja, "6", false)
	a.sembrarSQL(t, tA, `UPDATE producto_unidades SET activo = false WHERE producto_id = $1 AND NOT es_base`, desactivada)
	ajeno := a.producto(t, tA, "P4", cat, und) // no usa la caja
	catB := a.crearOK(t, tB, "/categorias", nombre("Útiles"))
	cajaB := a.crearOK(t, tB, unidades, medida("Caja", "CJ", "BX"))
	deB := a.producto(t, tB, "P1", catB, cajaB)
	antes := len(a.eventos(t))

	// Solo el factor sugerido: no republica.
	a.modificar(t, tA, unidades+"/"+caja, 1, `{"nombre":"Caja","abreviatura":"CJ","codigoSunat":"BX","factorSugerido":"12"}`).estado(200)
	if n := len(a.eventos(t)) - antes; n != 1 || a.version(t, tA, "productos", activo) != 1 {
		t.Fatalf("%d eventos", n)
	}
	// Un cambio rechazado no toca los productos.
	a.modificar(t, tA, unidades+"/"+caja, 2, medida("Caja", "UND", "BX")).errores("abreviatura")

	antes = len(a.eventos(t))
	a.modificar(t, tA, unidades+"/"+caja, 2, medida("Paquete", "PQ", "PK")).estado(200)
	evs := a.eventos(t)[antes:]
	if len(evs) != 4 || evs[0].tipo != aplicacion.TipoReferenciaActualizada {
		t.Fatalf("%d eventos", len(evs))
	}
	porID := map[string]evento{}
	for _, e := range evs[1:] {
		if e.tipo != aplicacion.TipoProductoActualizado || e.version != 2 || e.data["version"] != 2.0 || e.tenant != tA {
			t.Errorf("%+v", e)
		}
		us := e.data["unidades"].([]any)
		if len(us) != 2 {
			t.Fatalf("unidades %v", us)
		}
		if u := us[1].(map[string]any); u["nombre"] != "Paquete" || u["abreviatura"] != "PQ" || u["codigoUnidadSunat"] != "PK" {
			t.Errorf("%v", u)
		}
		porID[e.agregado] = e
	}
	d := porID[activo].data
	isc, _ := d["isc"].(map[string]any)
	if d["activo"] != true || d["stockMinimo"] != "0.25" || isc["sistema"] != "02" || isc["monto"] != "1.5" || d["ubicacion"] != "A1" ||
		d["unidades"].([]any)[1].(map[string]any)["factor"] != "12.5" {
		t.Errorf("%v", d)
	}
	if porID[inactivo].data["activo"] != false {
		t.Errorf("inactivo: %v", porID[inactivo].data)
	}
	if u := porID[desactivada].data["unidades"].([]any)[1].(map[string]any); u["activo"] != false {
		t.Errorf("unidad desactivada: %v", u)
	}
	for _, id := range []string{activo, inactivo, desactivada} {
		if v := a.version(t, tA, "productos", id); v != 2 {
			t.Errorf("%s: versión %d", id, v)
		}
	}
	if a.version(t, tA, "productos", ajeno) != 1 || a.version(t, tB, "productos", deB) != 1 {
		t.Error("subió la versión de un producto que no usa la unidad")
	}
}

const n = 8 // peticiones a la vez en las pruebas de carreras

// enParalelo llama a fn n veces a la vez y cuenta los resultados.
func enParalelo(fn func(i int) int) map[int]int {
	var wg sync.WaitGroup
	estados := make([]int, n)
	for i := range n {
		wg.Go(func() { estados[i] = fn(i) })
	}
	wg.Wait()
	c := map[int]int{}
	for _, e := range estados {
		c[e]++
	}
	return c
}

// Carreras: el índice único y los bloqueos sostienen las reglas.
func TestMaestros_Concurrencia(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	// n altas con el mismo nombre: una; el resto 422, nunca 500.
	for _, r := range recursos {
		if c := enParalelo(func(int) int { return a.crear(t, tA, r.ruta, r.cuerpo("Igual")).Code }); c[201] != 1 || c[422] != n-1 {
			t.Errorf("%s: %v", r.ruta, c)
		}
	}
	// n modificaciones con la misma versión: una; el resto 412.
	id := a.crearOK(t, tA, "/marcas", nombre("M"))
	if c := enParalelo(func(i int) int { return a.modificar(t, tA, "/marcas/"+id, 1, nombre(fmt.Sprint("M", i))).Code }); c[200] != 1 || c[412] != n-1 {
		t.Errorf("If-Match: %v", c)
	}
	// Unidades distintas que comparten productos, a la vez: sin interbloqueo y una versión por cambio.
	cat := a.crearOK(t, tA, "/categorias", nombre("C"))
	var us, ps []string
	for i := range n {
		us = append(us, a.crearOK(t, tA, unidades, medida(fmt.Sprint("U", i), fmt.Sprint("u", i), "NIU")))
	}
	for i := range 20 {
		p := a.producto(t, tA, fmt.Sprint("P", i), cat, us[i%n])
		for j, u := range us {
			if j != i%n {
				a.unidadVenta(t, tA, p, u, "2", false)
			}
		}
		ps = append(ps, p)
	}
	if c := enParalelo(func(i int) int {
		return a.modificar(t, tA, unidades+"/"+us[i], 1, medida(fmt.Sprint("V", i), fmt.Sprint("v", i), "NIU")).Code
	}); c[200] != n {
		t.Fatalf("unidades compartidas: %v", c)
	}
	for _, p := range ps {
		if v := a.version(t, tA, "productos", p); v != n+1 {
			t.Errorf("%s: versión %d", p, v)
		}
	}
	// La última versión de cada producto lleva los nombres nuevos de todas.
	for _, e := range a.eventos(t) {
		if e.tipo == aplicacion.TipoProductoActualizado && e.version == n+1 {
			for _, u := range e.data["unidades"].([]any) {
				if nom := u.(map[string]any)["nombre"].(string); !strings.HasPrefix(nom, "V") {
					t.Errorf("la última versión lleva la unidad %q", nom)
				}
			}
		}
	}
}

// Kit de seguridad de 02 T5 en un alta y en un cambio de estado.
func TestMaestros_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	id := a.crearOK(t, testkit.TenantA, "/categorias", nombre("Útiles"))
	for _, c := range []struct{ metodo, ruta string }{
		{http.MethodPost, "/categorias"}, {http.MethodPut, "/marcas/" + id},
		{http.MethodPost, "/presentaciones/" + id + "/desactivar"}, {http.MethodPost, unidades},
	} {
		t.Run(c.metodo+c.ruta, func(t *testing.T) {
			authkit.Suite{
				IdP:        a.idp,
				Llamar:     authkit.LlamadaHTTP(a.h, c.metodo, httpapi.Prefijo+c.ruta),
				Valido:     a.idp.Usuario(testkit.TenantA, "almacenero"),
				SinPermiso: a.idp.Usuario(testkit.TenantA, "vendedor"),
				TenantCruzado: func(t *testing.T, token string) {
					a.llamar(t, http.MethodPost, "/categorias/"+id+"/desactivar", token, "").estado(http.StatusNotFound)
				},
			}.Ejecutar(t)
		})
	}
	if v := a.version(t, testkit.TenantA, "categorias", id); v != 1 {
		t.Fatalf("versión %d", v)
	}
}

// R335: una unidad usada por 10 000 productos se republica dentro del plazo
// de la petición (25 s): ~1,3 s con eventos.EnqueueLote; ~6,3 s evento por evento.
func TestUnidades_RepublicaDiezMil(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	cat := a.crearOK(t, tA, "/categorias", nombre("C"))
	u := a.crearOK(t, tA, unidades, medida("Unidad", "UND", "NIU"))
	a.sembrarSQL(t, tA, `INSERT INTO productos (id, tenant_id, codigo, nombre, categoria_id, afectacion_igv)
		SELECT gen_random_uuid(), '{T}', 'P' || g, 'Producto ' || g, $1::uuid, '10' FROM generate_series(1, 10000) g`, cat)
	a.sembrarSQL(t, tA, `INSERT INTO producto_unidades (id, tenant_id, producto_id, unidad_medida_id, factor, es_base)
		SELECT gen_random_uuid(), '{T}', id, $1::uuid, 1, true FROM productos`, u)
	inicio := time.Now()
	a.modificar(t, tA, unidades+"/"+u, 1, medida("Unidad", "Und.", "NIU")).estado(200)
	d := time.Since(inicio)
	t.Logf("10 000 productos republicados en %s", d)
	if n := len(a.eventos(t)); n != 10003 {
		t.Fatalf("%d eventos", n)
	}
}
