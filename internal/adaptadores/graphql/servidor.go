// Package graphqlapi expone el subgrafo de lectura de Catálogo (design §3.3,
// ADR-008; Federation v2.5 con gqlgen). Lo compone el router Cosmo
// (13-graphql-lectura); el servicio lo sirve en POST /graphql
// (httpapi.RutaGraphQL, sin ruta de Traefik: solo lo llama el router), detrás de
// auth.HTTPMiddleware y httpapi.RequiereEmpresa. El router no decide permisos:
// cada consulta y cada entidad verifica catalogo:leer, y el tenant sale siempre
// del token (CAT-R4).
//
// Errores (R165): mensaje enmascarado y extensions.code estable
// (UNAUTHENTICATED, FORBIDDEN, BAD_USER_INPUT, INTERNAL); los de validación de
// la consulta conservan los de gqlgen.
package graphqlapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/datos"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/graphql/generado"
	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/graphql/modelo"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
	"github.com/sygns13/sisventas-v2-catalogo/internal/permisos"
)

// Códigos de extensions.code.
const (
	CodigoNoAutenticado = "UNAUTHENTICATED"
	CodigoProhibido     = "FORBIDDEN"
	CodigoEntrada       = "BAD_USER_INPUT"
	CodigoInterno       = "INTERNAL"
)

// Handler del subgrafo sobre las consultas. Va detrás de la autenticación
// (httpapi.Opciones.GraphQL). Solo POST (el router no usa GET); con
// introspección (servicio interno, R228): los límites de
// profundidad y costo los pone el router.
func Handler(c *aplicacion.Consultas) http.Handler {
	srv := handler.New(generado.NewExecutableSchema(generado.Config{Resolvers: &Resolver{c: c}}))
	srv.AddTransport(transport.POST{})
	srv.SetQueryCache(lru.New[*ast.QueryDocument](1000))
	srv.Use(extension.Introspection{})
	srv.SetErrorPresenter(presentar)
	srv.SetRecoverFunc(func(ctx context.Context, p any) error {
		slog.ErrorContext(ctx, "pánico en un resolver", slog.Any("panico", p))
		return fmt.Errorf("%w: %v", errPanico, p)
	})
	return conCargadores(c.Lecturas(), srv)
}

var errPanico = errors.New("graphql: pánico")

// presentar enmascara los errores de los resolvers (R165). Los de la
// consulta (sintaxis, validación, argumentos) no tienen causa y vienen de
// gqlgen con su código: se dejan.
func presentar(ctx context.Context, err error) *gqlerror.Error {
	g := graphql.DefaultErrorPresenter(ctx, err)
	if g.Err == nil {
		if _, ok := g.Extensions["code"]; ok || g.Message != "" {
			return g
		}
	}
	codigo, mensaje := clasificar(g.Err)
	if codigo == CodigoInterno {
		slog.ErrorContext(ctx, "error en el subgrafo", slog.String("ruta", g.Path.String()), slog.Any("error", g.Err))
	}
	return &gqlerror.Error{
		Message: mensaje, Path: g.Path, Locations: g.Locations,
		Extensions: map[string]any{"code": codigo},
	}
}

func clasificar(err error) (codigo, mensaje string) {
	var val *dominio.ErrValidacion
	switch {
	case errors.Is(err, auth.ErrSinPrincipal):
		return CodigoNoAutenticado, "Falta el token (Authorization: Bearer)."
	case errors.Is(err, auth.ErrSinEmpresa), errors.Is(err, datos.ErrSinTenant):
		return CodigoProhibido, "Esta operación requiere una empresa activa."
	case errors.Is(err, auth.ErrPermiso):
		return CodigoProhibido, "No tiene permiso para esta operación."
	case errors.As(err, &val):
		return CodigoEntrada, mensajeValidacion(val)
	}
	return CodigoInterno, "Error interno."
}

// mensajeValidacion: "campo: mensaje; …" (el router solo deja pasar code
// en extensions; los campos van en el mensaje).
func mensajeValidacion(v *dominio.ErrValidacion) string {
	campos := make([]string, 0, len(v.Campos))
	for c := range v.Campos {
		campos = append(campos, c)
	}
	sort.Strings(campos)
	partes := make([]string, 0, len(campos))
	for _, c := range campos {
		partes = append(partes, c+": "+strings.Join(v.Campos[c], " "))
	}
	return strings.Join(partes, "; ")
}

// leer: catalogo:leer, en cada consulta y en _entities (requirements §5.1).
func leer(ctx context.Context) error { return auth.Autorizar(ctx, permisos.Leer) }

func valor(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

func punteros[T any](v []T) []*T {
	out := make([]*T, 0, len(v))
	for i := range v {
		out = append(out, &v[i])
	}
	return out
}

func ids[T any](reps []T, id func(T) string) []string {
	out := make([]string, len(reps))
	for i, r := range reps {
		out[i] = id(r)
	}
	return out
}

func pedidoPagina(buscar *string, activo *bool, pagina, tamano *int) aplicacion.PedidoPagina {
	return aplicacion.PedidoPagina{
		Buscar: buscar, Activo: activo, Pagina: valor(pagina, 0), Tamano: valor(tamano, aplicacion.TamanoPredeterminado),
	}
}

// productosPorIDs: uno por id, en su orden (nil si no existe en el tenant),
// con lo que la consulta pide de ellos ya cargado.
func productosPorIDs(ctx context.Context, ids []string) ([]*modelo.Producto, error) {
	ps, err := porIDs(ctx, cargadoresDe(ctx).productos, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*modelo.Producto, len(ps))
	for i, p := range ps {
		if p != nil {
			out[i] = &modelo.Producto{Producto: *p}
		}
	}
	precargarProductos(ctx, out)
	return out, nil
}
