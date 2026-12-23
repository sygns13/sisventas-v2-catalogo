//go:build e2e

// Prueba de punta a punta contra el stack local (task e2e, 04-catalogo
// T2): Traefik (HTTPS, ForwardAuth con authz) → servicio (JWT validado otra
// vez), BD migrada con los catálogos y alta de un producto por REST (T5). El
// flujo del almacenero con la búsqueda en GraphQL está en flujo_test.go (T9).
//
// Requiere `task up:catalogo` en ../plataforma y la semilla de usuarios
// sintéticos (en ../identidad: `task k6 -- semilla.js`). Lee del entorno (el
// Taskfile carga ../plataforma/.env): SV_DOMINIO, SV_HTTPS_PORT, SV_PG_PORT,
// SV_PG_CATALOGO_APP_PASSWORD, SV_IDP_ADMIN_USER y SV_IDP_ADMIN_PASSWORD.
package e2e_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

const svc = "catalogo"

func env(t *testing.T, k, def string) string {
	t.Helper()
	if v := os.Getenv(k); v != "" {
		return v
	}
	if def == "" {
		t.Fatalf("falta la variable %s (¿task e2e desde el repo del servicio?)", k)
	}
	return def
}

// cliente HTTPS que resuelve *.<dominio> a 127.0.0.1 (Windows no resuelve
// *.localhost fuera del navegador). El certificado de mkcert es de confianza.
func cliente(t *testing.T) *http.Client {
	puerto := env(t, "SV_HTTPS_PORT", "443")
	d := &net.Dialer{Timeout: 5 * time.Second}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, net.JoinHostPort("127.0.0.1", puerto))
	}
	return &http.Client{Transport: tr, Timeout: 15 * time.Second}
}

type respuesta struct {
	estado int
	cab    http.Header
	cuerpo []byte
}

func pedir(t *testing.T, c *http.Client, metodo, url string, cab map[string]string, cuerpo string) respuesta {
	t.Helper()
	r, err := pedirErr(t.Context(), c, metodo, url, cab, cuerpo)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// pedirErr no llama a t.Fatal: se puede usar desde otras goroutines.
func pedirErr(ctx context.Context, c *http.Client, metodo, url string, cab map[string]string, cuerpo string) (respuesta, error) {
	req, err := http.NewRequestWithContext(ctx, metodo, url, strings.NewReader(cuerpo))
	if err != nil {
		return respuesta{}, err
	}
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	res, err := c.Do(req)
	if err != nil {
		return respuesta{}, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		return respuesta{}, err
	}
	return respuesta{res.StatusCode, res.Header, b}, nil
}

func dsn(t *testing.T, rol string) string {
	pass := env(t, "SV_PG_"+strings.ToUpper(svc)+"_"+strings.ToUpper(rol)+"_PASSWORD", "")
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(svc+"_"+rol, pass),
		Host:     net.JoinHostPort("127.0.0.1", env(t, "SV_PG_PORT", "56432")),
		Path:     svc,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

func conectar(t *testing.T, rol string) *pgx.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, err := pgx.Connect(ctx, dsn(t, rol))
	if err != nil {
		t.Fatalf("conectar como %s_%s (¿SV_PUBLICAR_PUERTOS=1?): %v", svc, rol, err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func TestE2E(t *testing.T) {
	dominio := env(t, "SV_DOMINIO", "sisventas.localhost")
	base := "https://app." + dominio + "/api/" + svc + "/categorias"
	c := cliente(t)

	// 1. Sin token: 401 en el borde (authz), sin llegar al servicio.
	if r := pedir(t, c, http.MethodGet, base, nil, ""); r.estado != http.StatusUnauthorized ||
		r.cab.Get("Content-Type") != "application/problem+json" || !strings.HasPrefix(r.cab.Get("WWW-Authenticate"), "Bearer") {
		t.Fatalf("GET sin token = %d %q, se esperaba 401 RFC 9457", r.estado, r.cab.Get("WWW-Authenticate"))
	}

	// 2. Token real (vendedor de la empresa A): pasa el borde y el servicio valida
	// el JWT; una ruta inexistente da el 404 RFC 9457 del propio servicio.
	idp := kc.Nuevo(t, "https://auth."+dominio+"/realms/sisventas", c)
	cab := map[string]string{
		"Authorization": "Bearer " + idp.Token(t, kc.VendA), "Content-Type": "application/json", "Idempotency-Key": "e2e-vendedor",
	}
	r := pedir(t, c, http.MethodGet, "https://app."+dominio+"/api/"+svc+"/no-existe", cab, "")
	if r.estado != http.StatusNotFound || r.cab.Get("Content-Type") != "application/problem+json" {
		t.Fatalf("GET con token = %d %s, se esperaba 404 del servicio", r.estado, r.cuerpo)
	}

	// El vendedor no tiene catalogo:editar (política del servicio): 403.
	if r := pedir(t, c, http.MethodPost, base, cab, `{"nombre": "e2e"}`); r.estado != http.StatusForbidden {
		t.Fatalf("POST del vendedor = %d %s, se esperaba 403", r.estado, r.cuerpo)
	}

	// 3. BD del stack migrada: catálogos con los conteos esperados (rol _app).
	app := conectar(t, "app")
	for tabla, esperado := range map[string]int{
		"unidades_sunat": 2117, "afectaciones_igv": 19,
	} {
		var n int
		if err := app.QueryRow(t.Context(), "SELECT count(*) FROM "+tabla).Scan(&n); err != nil || n != esperado {
			t.Errorf("%s: %d filas (se esperan %d), err=%v", tabla, n, esperado, err)
		}
	}
}

// TestE2E_Producto (T5): el administrador de la empresa B crea una categoría,
// una unidad y un producto; cambia "controla lotes", que consulta a Inventario
// (doble sin movimientos en local), y sus eventos salen por NATS. Deja todo
// desactivado: no hay borrado (CAT-R4).
func TestE2E_Producto(t *testing.T) {
	dominio := env(t, "SV_DOMINIO", "sisventas.localhost")
	base := "https://app." + dominio + "/api/" + svc
	c := cliente(t)
	token := kc.Nuevo(t, "https://auth."+dominio+"/realms/sisventas", c).Token(t, kc.AdminB)
	sufijo := uuid.NewString()[:8]
	llamar := func(metodo, ruta, version string, cuerpo any, estado int) map[string]any {
		t.Helper()
		cab := map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": uuid.NewString()}
		if version != "" {
			cab["If-Match"] = `"` + version + `"`
		}
		b, err := json.Marshal(cuerpo)
		if err != nil {
			t.Fatal(err)
		}
		if cuerpo == nil {
			b = nil
		}
		r := pedir(t, c, metodo, base+ruta, cab, string(b))
		if r.estado != estado {
			t.Fatalf("%s %s = %d %s, se esperaba %d", metodo, ruta, r.estado, r.cuerpo, estado)
		}
		var m map[string]any
		if len(r.cuerpo) > 0 {
			if err := json.Unmarshal(r.cuerpo, &m); err != nil {
				t.Fatal(err)
			}
		}
		return m
	}
	type obj = map[string]any
	cat := llamar("POST", "/categorias", "", obj{"nombre": "e2e " + sufijo}, 201)["id"].(string)
	und := llamar("POST", "/unidades-medida", "", obj{"nombre": "e2e " + sufijo, "abreviatura": sufijo, "codigoSunat": "NIU"}, 201)["id"].(string)
	producto := obj{"codigo": "E2E-" + sufijo, "nombre": "e2e " + sufijo, "categoriaId": cat, "afectacionIgv": "10"}
	alta := obj{"unidades": []obj{{"unidadMedidaId": und, "factor": "1", "esBase": true, "codigoBarras": sufijo}}}
	for k, v := range producto {
		alta[k] = v
	}
	p := llamar("POST", "/productos", "", alta, 201)
	ruta := "/productos/" + p["id"].(string)
	llamar("POST", "/productos", "", alta, 422) // CAT-R1
	producto["controlaLotes"] = true
	if m := llamar("PUT", ruta, "1", producto, 200); m["version"] != 2.0 || m["controlaLotes"] != true {
		t.Fatalf("%v", m)
	}
	llamar("PUT", ruta+"/unidades", "2", obj{"unidades": alta["unidades"]}, 200)
	llamar("POST", "/categorias/"+cat+"/desactivar", "", nil, 422) // CAT-R6
	for _, r := range []string{ruta, "/categorias/" + cat, "/unidades-medida/" + und} {
		llamar("POST", r+"/desactivar", "", nil, 204)
	}

	// El relay los publicó: v1, v2, v3 (dos) y la baja v4.
	relay := conectar(t, "relay")
	var publicados, total int
	for fin := time.Now().Add(20 * time.Second); time.Now().Before(fin); time.Sleep(200 * time.Millisecond) {
		if err := relay.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE publicado_en IS NOT NULL), count(*) FROM outbox
			WHERE payload->>'subject' = $1`, p["id"]).Scan(&publicados, &total); err != nil {
			t.Fatal(err)
		}
		if publicados == 5 {
			return
		}
	}
	t.Fatalf("eventos publicados: %d de %d, se esperaban 5", publicados, total)
}
