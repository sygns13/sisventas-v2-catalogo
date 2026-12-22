// Package httpapi expone los comandos REST del servicio
// (contratos/openapi/catalogo.v1.yaml, design §3.1) con errores RFC 9457.
// Las lecturas van por el subgrafo GraphQL, en POST /graphql con la misma
// autenticación (Opciones.GraphQL).
package httpapi

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/problem"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
	"github.com/sygns13/sisventas-v2-catalogo/internal/permisos"
)

// Prefijo de las rutas detrás de Traefik (PathPrefix /api/catalogo).
const Prefijo = "/api/catalogo"

// Opciones de las rutas (todas obligatorias).
type Opciones struct {
	// Autenticacion: auth.HTTPMiddleware(verificador). Valida el JWT aunque la
	// petición no venga por Traefik (ADR-019) y deja el tenant del token en el
	// contexto. La política va en el verificador (permisos.Politica()).
	Autenticacion func(http.Handler) http.Handler
	// Idempotencia: middleware Idempotency-Key (idem.Middleware) para las altas.
	Idempotencia func(http.Handler) http.Handler
	// Catalogo: casos de uso (aplicacion.NuevoServicio).
	Catalogo Catalogo
	// GraphQL: subgrafo de lectura (graphqlapi.Handler), en POST RutaGraphQL.
	// Está fuera de Prefijo: Traefik no lo expone, solo lo llama el router.
	GraphQL http.Handler
}

// RutaGraphQL: routing_url del subgrafo en el supergrafo
// (http://catalogo:8080/graphql).
const RutaGraphQL = "/graphql"

// Rutas registra las rutas del servicio en r (httpx.NewServer). Todo lo que
// cuelga de Prefijo exige JWT válido y empresa activa (RequiereEmpresa),
// incluso las rutas inexistentes (404) y los métodos no admitidos (405).
func Rutas(opt Opciones) func(r chi.Router) {
	switch {
	case opt.Autenticacion == nil:
		panic("httpapi: falta Opciones.Autenticacion (auth.HTTPMiddleware)")
	case opt.Idempotencia == nil:
		panic("httpapi: falta Opciones.Idempotencia (idem.Middleware)")
	case opt.Catalogo == nil:
		panic("httpapi: falta Opciones.Catalogo (aplicacion.NuevoServicio)")
	case opt.GraphQL == nil:
		panic("httpapi: falta Opciones.GraphQL (graphqlapi.Handler)")
	}
	h := handlers{cat: opt.Catalogo}
	editar := auth.Require(permisos.Editar)
	return func(r chi.Router) {
		r.With(opt.Autenticacion, RequiereEmpresa).Post(RutaGraphQL, opt.GraphQL.ServeHTTP)
		r.Route(Prefijo, func(r chi.Router) {
			r.Use(opt.Autenticacion, RequiereEmpresa)
			// Antes de las subrutas: chi copia el manejador a los subrouters.
			r.MethodNotAllowed(metodoNoAdmitido)

			// Maestros (H-CAT-02) y productos (H-CAT-01). Sin DELETE (CAT-R4) ni
			// mutaciones por GET: 405.
			recurso := func(ruta string, crear, modificar http.HandlerFunc, estado func(activo bool) http.HandlerFunc, extra ...func(chi.Router)) {
				r.Route(ruta, func(r chi.Router) {
					r.Use(editar)
					r.With(opt.Idempotencia).Post("/", crear)
					r.Put("/{id}", modificar)
					r.Post("/{id}/activar", estado(true))
					r.Post("/{id}/desactivar", estado(false))
					for _, fn := range extra {
						fn(r)
					}
				})
			}
			for ruta, tipo := range map[string]dominio.TipoMaestro{
				"/categorias": dominio.Categoria, "/marcas": dominio.Marca, "/presentaciones": dominio.Presentacion,
			} {
				recurso(ruta, h.crearMaestro(tipo, ruta), h.modificarMaestro(tipo),
					func(activo bool) http.HandlerFunc { return h.estadoMaestro(tipo, activo) })
			}
			recurso("/unidades-medida", h.crearUnidad, h.modificarUnidad, h.estadoUnidad)
			recurso("/productos", h.crearProducto, h.modificarProducto, h.estadoProducto,
				func(r chi.Router) { r.Put("/{id}/unidades", h.reemplazarUnidades) })

			// En el subrouter de Prefijo, chi atiende NotFound después de sus
			// middlewares: una ruta desconocida también exige token.
			r.NotFound(func(w http.ResponseWriter, r *http.Request) {
				problem.Write(w, r, problem.NotFound("Recurso no encontrado."))
			})
		})
	}
}

func metodoNoAdmitido(w http.ResponseWriter, r *http.Request) {
	problem.Write(w, r, problem.New(http.StatusMethodNotAllowed, "Método no admitido en este recurso."))
}
