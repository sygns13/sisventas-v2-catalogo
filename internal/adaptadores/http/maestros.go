package httpapi

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"

	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Catalogo son los casos de uso que exponen estas rutas (*aplicacion.Servicio).
type Catalogo interface {
	CrearMaestro(ctx context.Context, actor string, tipo dominio.TipoMaestro, d dominio.DatosMaestro) (dominio.Maestro, error)
	ModificarMaestro(ctx context.Context, actor string, tipo dominio.TipoMaestro, id uuid.UUID, version int, d dominio.DatosMaestro) (dominio.Maestro, error)
	CambiarEstadoMaestro(ctx context.Context, actor string, tipo dominio.TipoMaestro, id uuid.UUID, activo bool) error
	CrearUnidad(ctx context.Context, actor string, d dominio.DatosUnidad) (dominio.UnidadMedida, error)
	ModificarUnidad(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosUnidad) (dominio.UnidadMedida, error)
	CambiarEstadoUnidad(ctx context.Context, actor string, id uuid.UUID, activo bool) error
	CrearProducto(ctx context.Context, actor string, d dominio.DatosProducto, us []dominio.DatosUnidadVenta) (dominio.Producto, error)
	ModificarProducto(ctx context.Context, actor string, id uuid.UUID, version int, d dominio.DatosProducto) (dominio.Producto, error)
	ReemplazarUnidades(ctx context.Context, actor string, id uuid.UUID, version int, us []dominio.DatosUnidadVenta) (dominio.Producto, error)
	CambiarEstadoProducto(ctx context.Context, actor string, id uuid.UUID, activo bool) error
}

type handlers struct {
	cat Catalogo
}

// actor: sub del token (auditoría). Las rutas van después de
// auth.HTTPMiddleware, así que el principal siempre está.
func actor(r *http.Request) string {
	p, _ := auth.FromContext(r.Context())
	return p.Sub
}

// maestroJSON = MaestroDatos del contrato. Punteros: distinguir "falta" de "vacío".
type maestroJSON struct {
	Nombre *string `json:"nombre"`
}

func leerMaestro(w http.ResponseWriter, r *http.Request) (dominio.DatosMaestro, error) {
	var j maestroJSON
	if err := leerJSON(w, r, &j); err != nil {
		return dominio.DatosMaestro{}, err
	}
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{"nombre": j.Nombre == nil})
	if err := errs.Err(); err != nil {
		return dominio.DatosMaestro{}, err
	}
	return dominio.DatosMaestro{Nombre: *j.Nombre}, nil
}

// unidadJSON = UnidadMedidaDatos del contrato.
type unidadJSON struct {
	Nombre         *string `json:"nombre"`
	Abreviatura    *string `json:"abreviatura"`
	CodigoSunat    *string `json:"codigoSunat"`
	FactorSugerido *string `json:"factorSugerido"`
}

func leerUnidad(w http.ResponseWriter, r *http.Request) (dominio.DatosUnidad, error) {
	var j unidadJSON
	if err := leerJSON(w, r, &j); err != nil {
		return dominio.DatosUnidad{}, err
	}
	errs := dominio.Errores{}
	obligatorios(errs, map[string]bool{
		"nombre": j.Nombre == nil, "abreviatura": j.Abreviatura == nil, "codigoSunat": j.CodigoSunat == nil,
	})
	if err := errs.Err(); err != nil {
		return dominio.DatosUnidad{}, err
	}
	return dominio.DatosUnidad{
		Nombre: *j.Nombre, Abreviatura: *j.Abreviatura, CodigoSunat: *j.CodigoSunat, FactorSugerido: j.FactorSugerido,
	}, nil
}

// leerModificacion lee {id} e If-Match de un PUT.
func leerModificacion(r *http.Request) (id uuid.UUID, version int, err error) {
	if id, err = idRecurso(r); err != nil {
		return id, 0, err
	}
	version, err = leerIfMatch(r)
	return id, version, err
}

// POST /categorias, /marcas y /presentaciones, con Idempotency-Key.
func (h handlers) crearMaestro(tipo dominio.TipoMaestro, ruta string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d, err := leerMaestro(w, r)
		if err != nil {
			escribirError(w, r, err)
			return
		}
		m, err := h.cat.CrearMaestro(r.Context(), actor(r), tipo, d)
		if err != nil {
			escribirError(w, r, err)
			return
		}
		w.Header().Set("Location", Prefijo+ruta+"/"+m.ID.String())
		escribirJSON(w, r, http.StatusCreated, m.Version, aplicacion.VistaMaestro(m))
	}
}

// PUT /categorias/{id}, /marcas/{id} y /presentaciones/{id}.
func (h handlers) modificarMaestro(tipo dominio.TipoMaestro) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, version, err := leerModificacion(r)
		if err != nil {
			escribirError(w, r, err)
			return
		}
		d, err := leerMaestro(w, r)
		if err != nil {
			escribirError(w, r, err)
			return
		}
		m, err := h.cat.ModificarMaestro(r.Context(), actor(r), tipo, id, version, d)
		if err != nil {
			escribirError(w, r, err)
			return
		}
		escribirJSON(w, r, http.StatusOK, m.Version, aplicacion.VistaMaestro(m))
	}
}

func (h handlers) estadoMaestro(tipo dominio.TipoMaestro, activo bool) http.HandlerFunc {
	return cambiarEstado(func(ctx context.Context, actor string, id uuid.UUID) error {
		return h.cat.CambiarEstadoMaestro(ctx, actor, tipo, id, activo)
	})
}

// POST /unidades-medida, con Idempotency-Key.
func (h handlers) crearUnidad(w http.ResponseWriter, r *http.Request) {
	d, err := leerUnidad(w, r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	u, err := h.cat.CrearUnidad(r.Context(), actor(r), d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	w.Header().Set("Location", Prefijo+"/unidades-medida/"+u.ID.String())
	escribirJSON(w, r, http.StatusCreated, u.Version, aplicacion.VistaUnidad(u))
}

// PUT /unidades-medida/{id}.
func (h handlers) modificarUnidad(w http.ResponseWriter, r *http.Request) {
	id, version, err := leerModificacion(r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	d, err := leerUnidad(w, r)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	u, err := h.cat.ModificarUnidad(r.Context(), actor(r), id, version, d)
	if err != nil {
		escribirError(w, r, err)
		return
	}
	escribirJSON(w, r, http.StatusOK, u.Version, aplicacion.VistaUnidad(u))
}

func (h handlers) estadoUnidad(activo bool) http.HandlerFunc {
	return cambiarEstado(func(ctx context.Context, actor string, id uuid.UUID) error {
		return h.cat.CambiarEstadoUnidad(ctx, actor, id, activo)
	})
}

// cambiarEstado: POST …/{id}/activar y …/desactivar → 204 (idempotente).
func cambiarEstado(fn func(ctx context.Context, actor string, id uuid.UUID) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := idRecurso(r)
		if err == nil {
			err = fn(r.Context(), actor(r), id)
		}
		if err != nil {
			escribirError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
