package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
	"github.com/sygns13/sisventas-v2-catalogo/internal/permisos"
)

const idFijo = "01938f00-0000-7000-8000-0000000c0001"

// falso registra la última llamada y devuelve err.
type falso struct {
	err      error
	llamadas int
	tenant   uuid.UUID
	actor    string
	tipo     dominio.TipoMaestro
	version  int
	activo   *bool
	unidad   dominio.DatosUnidad
}

func (f *falso) reg(ctx context.Context, actor string) {
	f.llamadas++
	f.actor = actor
	f.tenant, _ = tenant.From(ctx)
}

func (f *falso) CrearMaestro(ctx context.Context, actor string, tipo dominio.TipoMaestro, d dominio.DatosMaestro) (dominio.Maestro, error) {
	f.reg(ctx, actor)
	f.tipo = tipo
	return dominio.NuevoMaestro(uuid.MustParse(idFijo), tipo, d), f.err
}

func (f *falso) ModificarMaestro(ctx context.Context, actor string, tipo dominio.TipoMaestro, id uuid.UUID, version int, d dominio.DatosMaestro) (dominio.Maestro, error) {
	f.reg(ctx, actor)
	f.tipo, f.version = tipo, version
	return dominio.Maestro{ID: id, Tipo: tipo, Nombre: d.Nombre, Version: version + 1}, f.err
}

func (f *falso) CambiarEstadoMaestro(ctx context.Context, actor string, tipo dominio.TipoMaestro, _ uuid.UUID, activo bool) error {
	f.reg(ctx, actor)
	f.tipo, f.activo = tipo, &activo
	return f.err
}

func (f *falso) CrearUnidad(ctx context.Context, actor string, d dominio.DatosUnidad) (dominio.UnidadMedida, error) {
	f.reg(ctx, actor)
	f.unidad = d
	return dominio.NuevaUnidad(uuid.MustParse(idFijo), d, nil), f.err
}

func (f *falso) ModificarUnidad(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosUnidad) (dominio.UnidadMedida, error) {
	f.reg(ctx, actor)
	f.version, f.unidad = version, d
	return dominio.UnidadMedida{ID: id, Nombre: d.Nombre, Version: version + 1}, f.err
}

func (f *falso) CambiarEstadoUnidad(ctx context.Context, actor string, _ uuid.UUID, activo bool) error {
	f.reg(ctx, actor)
	f.activo = &activo
	return f.err
}

type prueba struct {
	idp  *authkit.IdP
	h    http.Handler
	cat  *falso
	idem int // peticiones que pasaron por el middleware de idempotencia
}

func nuevaPrueba(t *testing.T) *prueba {
	t.Helper()
	p := &prueba{idp: authkit.NuevoIdP(t), cat: &falso{}}
	cfg := p.idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	p.h = httpx.Handler(httpx.Config{}, httpapi.Rutas(httpapi.Opciones{
		Autenticacion: auth.HTTPMiddleware(v),
		Idempotencia: func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { p.idem++; next.ServeHTTP(w, r) })
		},
		Catalogo: p.cat,
	}))
	return p
}

func (p *prueba) pedir(t *testing.T, metodo, ruta, token, cuerpo, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), metodo, httpapi.Prefijo+ruta, strings.NewReader(cuerpo))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	rec := httptest.NewRecorder()
	p.h.ServeHTTP(rec, req)
	return rec
}

func (p *prueba) rol(rol string) string { return p.idp.Firmar(p.idp.Usuario(testkit.TenantA, rol)) }

func TestRutas_Autorizacion(t *testing.T) {
	p := nuevaPrueba(t)
	admin := p.rol("empresa-admin")
	for _, c := range []struct {
		nombre, metodo, ruta, token string
		want                        int
	}{
		{"sin token", "POST", "/categorias", "", 401},
		{"sin token, ruta inexistente", "GET", "/nada", "", 401},
		{"clave no publicada", "POST", "/categorias", p.idp.FirmarNoPublicada(p.idp.Usuario(testkit.TenantA, "empresa-admin")), 401},
		{"platform-admin", "POST", "/categorias", p.idp.Firmar(p.idp.Plataforma()), 403},
		{"vendedor", "POST", "/categorias", p.rol("vendedor"), 403},
		{"cajero", "POST", "/unidades-medida", p.rol("cajero"), 403},
		{"reportes", "POST", "/marcas/" + idFijo + "/activar", p.rol("reportes-lectura"), 403},
		{"ruta inexistente", "GET", "/nada", admin, 404},
		{"DELETE", "DELETE", "/categorias/" + idFijo, admin, 405},
		{"mutación por GET", "GET", "/marcas/" + idFijo + "/desactivar", admin, 405},
		{"listado REST", "GET", "/unidades-medida", admin, 405},
	} {
		if rec := p.pedir(t, c.metodo, c.ruta, c.token, `{"nombre":"x"}`, ""); rec.Code != c.want ||
			rec.Header().Get("Content-Type") != "application/problem+json" {
			t.Errorf("%s: %d %s, se esperaba %d", c.nombre, rec.Code, rec.Body, c.want)
		}
	}
	if p.cat.llamadas != 0 {
		t.Fatalf("%d llamadas a los casos de uso", p.cat.llamadas)
	}
	for _, rol := range []string{"empresa-owner", "empresa-admin", "almacenero"} {
		if rec := p.pedir(t, "POST", "/categorias", p.rol(rol), `{"nombre":"x"}`, ""); rec.Code != 201 {
			t.Errorf("%s: %d", rol, rec.Code)
		}
	}
}

func TestMaestros_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	tok := p.idp.Firmar(p.idp.Usuario(testkit.TenantA, "almacenero").Con("sub", "sub-1"))
	for ruta, tipo := range map[string]dominio.TipoMaestro{
		"/categorias": dominio.Categoria, "/marcas": dominio.Marca, "/presentaciones": dominio.Presentacion,
	} {
		p.idem = 0
		rec := p.pedir(t, "POST", ruta, tok, `{"nombre":"Andina"}`, "")
		if rec.Code != 201 || rec.Header().Get("ETag") != `"1"` || rec.Header().Get("Location") != httpapi.Prefijo+ruta+"/"+idFijo ||
			rec.Body.String() != `{"id":"`+idFijo+`","nombre":"Andina","activo":true,"version":1}` {
			t.Fatalf("%s: %d %v %s", ruta, rec.Code, rec.Header(), rec.Body)
		}
		if p.cat.tipo != tipo || p.cat.actor != "sub-1" || p.cat.tenant != testkit.TenantA || p.idem != 1 {
			t.Fatalf("%s: %+v idem=%d", ruta, p.cat, p.idem)
		}
		rec = p.pedir(t, "PUT", ruta+"/"+idFijo, tok, `{"nombre":"B"}`, `"3"`)
		if rec.Code != 200 || rec.Header().Get("ETag") != `"4"` || p.cat.version != 3 || p.cat.tipo != tipo {
			t.Fatalf("PUT %s: %d %s", ruta, rec.Code, rec.Body)
		}
		for accion, activo := range map[string]bool{"activar": true, "desactivar": false} {
			if rec := p.pedir(t, "POST", ruta+"/"+idFijo+"/"+accion, tok, "", ""); rec.Code != 204 || *p.cat.activo != activo || p.cat.tipo != tipo {
				t.Fatalf("%s %s: %d", accion, ruta, rec.Code)
			}
		}
		if p.idem != 1 {
			t.Fatalf("Idempotency-Key solo en las altas: %d", p.idem)
		}
	}
}

func TestUnidades_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	tok := p.rol("empresa-admin")
	const cuerpo = `{"nombre":"Caja x 10","abreviatura":"CJ10","codigoSunat":"BX","factorSugerido":"10"}`
	rec := p.pedir(t, "POST", "/unidades-medida", tok, cuerpo, "")
	if rec.Code != 201 || rec.Header().Get("Location") != httpapi.Prefijo+"/unidades-medida/"+idFijo ||
		p.cat.unidad.CodigoSunat != "BX" || *p.cat.unidad.FactorSugerido != "10" {
		t.Fatalf("%d %s %+v", rec.Code, rec.Body, p.cat.unidad)
	}
	if rec := p.pedir(t, "PUT", "/unidades-medida/"+idFijo, tok, cuerpo, `"1"`); rec.Code != 200 || rec.Header().Get("ETag") != `"2"` {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := p.pedir(t, "POST", "/unidades-medida/"+idFijo+"/desactivar", tok, "", ""); rec.Code != 204 || *p.cat.activo {
		t.Fatalf("%d", rec.Code)
	}
}

func TestPeticionesInvalidas(t *testing.T) {
	p := nuevaPrueba(t)
	tok := p.rol("empresa-admin")
	for _, c := range []struct {
		nombre, metodo, ruta, cuerpo, ifMatch string
		want                                  int
		campo                                 string
	}{
		{"JSON roto", "POST", "/marcas", `{`, "", 400, ""},
		{"dos objetos", "POST", "/marcas", `{"nombre":"a"}{}`, "", 400, ""},
		{"basura al final", "POST", "/marcas", `{"nombre":"a"}]`, "", 400, ""},
		{"campo desconocido", "POST", "/marcas", `{"nombre":"a","tenantId":"x"}`, "", 422, "tenantId"},
		{"tipo inválido", "POST", "/marcas", `{"nombre":1}`, "", 422, "nombre"},
		{"falta nombre", "POST", "/marcas", `{}`, "", 422, "nombre"},
		{"nombre null", "POST", "/marcas", `{"nombre":null}`, "", 422, "nombre"},
		{"cuerpo enorme", "POST", "/marcas", `{"nombre":"` + strings.Repeat("a", 65<<10) + `"}`, "", 413, ""},
		{"unidad sin SUNAT", "POST", "/unidades-medida", `{"nombre":"a","abreviatura":"b"}`, "", 422, "codigoSunat"},
		{"factor numérico", "POST", "/unidades-medida", `{"nombre":"a","abreviatura":"b","codigoSunat":"BX","factorSugerido":10}`, "", 422, "factorSugerido"},
		{"PUT sin If-Match", "PUT", "/marcas/" + idFijo, `{"nombre":"a"}`, "", 400, ""},
		{"If-Match sin comillas", "PUT", "/unidades-medida/" + idFijo, `{}`, "3", 400, ""},
		{"PUT con cuerpo inválido", "PUT", "/marcas/" + idFijo, `{}`, `"1"`, 422, "nombre"},
		{"PUT de unidad inválido", "PUT", "/unidades-medida/" + idFijo, `[]`, `"1"`, 400, ""},
		{"id no UUID", "PUT", "/marcas/7", `{"nombre":"a"}`, `"1"`, 404, ""},
		{"id no UUID al activar", "POST", "/unidades-medida/7/activar", "", "", 404, ""},
	} {
		rec := p.pedir(t, c.metodo, c.ruta, tok, c.cuerpo, c.ifMatch)
		var m struct {
			Errors map[string][]string `json:"errors"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		if rec.Code != c.want || (c.campo != "" && len(m.Errors[c.campo]) == 0) {
			t.Errorf("%s: %d %s, se esperaba %d %s", c.nombre, rec.Code, rec.Body, c.want, c.campo)
		}
	}
	if p.cat.llamadas != 0 {
		t.Fatalf("%d llamadas a los casos de uso", p.cat.llamadas)
	}
}

func TestErrores_HTTP(t *testing.T) {
	p := nuevaPrueba(t)
	tok := p.rol("empresa-admin")
	unidad := `{"nombre":"a","abreviatura":"b","codigoSunat":"BX"}`
	for _, c := range []struct {
		err  error
		want int
		en   string
	}{
		{dominio.Validacion("nombre", "Ya existe"), 422, `"errors":{"nombre":["Ya existe"]}`},
		{&dominio.ErrMaestroEnUso{ProductosActivos: 12}, 422, `"detail":"Lo usan 12 productos activos."`},
		{&dominio.ErrMaestroEnUso{ProductosActivos: 12}, 422, `"productosActivos":12`},
		{&dominio.ErrMaestroEnUso{ProductosActivos: 1}, 422, `"detail":"Lo usa 1 producto activo."`},
		{dominio.ErrNoEncontrado, 404, ""},
		{dominio.ErrVersion, 412, ""},
		{errors.New("secreto interno"), 500, ""},
	} {
		p.cat.err = c.err
		for _, r := range [][4]string{
			{"POST", "/marcas", `{"nombre":"a"}`, ""}, {"PUT", "/marcas/" + idFijo, `{"nombre":"a"}`, `"1"`},
			{"POST", "/marcas/" + idFijo + "/desactivar", "", ""},
			{"POST", "/unidades-medida", unidad, ""}, {"PUT", "/unidades-medida/" + idFijo, unidad, `"1"`},
			{"POST", "/unidades-medida/" + idFijo + "/desactivar", "", ""},
		} {
			rec := p.pedir(t, r[0], r[1], tok, r[2], r[3])
			if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.en) || strings.Contains(rec.Body.String(), "secreto") {
				t.Errorf("%v en %s %s: %d %s", c.err, r[0], r[1], rec.Code, rec.Body)
			}
		}
	}
}

func TestRutas_OpcionesObligatorias(t *testing.T) {
	mw := func(h http.Handler) http.Handler { return h }
	for nombre, o := range map[string]httpapi.Opciones{
		"autenticación": {Idempotencia: mw, Catalogo: &falso{}},
		"idempotencia":  {Autenticacion: mw, Catalogo: &falso{}},
		"catálogo":      {Autenticacion: mw, Idempotencia: mw},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("se esperaba pánico sin %s", nombre)
				}
			}()
			httpapi.Rutas(o)
		}()
	}
}
