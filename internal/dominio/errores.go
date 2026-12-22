package dominio

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Errores de dominio; los adaptadores los traducen (HTTP: 404, 412, 422, 503).
var (
	// ErrNoEncontrado: el recurso no existe en el tenant (de otro tenant
	// también: RLS no lo ve).
	ErrNoEncontrado = errors.New("no encontrado")
	// ErrVersion: la versión de If-Match no es la actual (concurrencia optimista).
	ErrVersion = errors.New("la versión cambió")
	// ErrInventario: Inventario no respondió la consulta de CAT-R7 y el cambio
	// no se guardó (503, fallar cerrado).
	ErrInventario = errors.New("inventario no disponible")
)

// Errores acumula mensajes por campo (nombres del contrato REST, camelCase).
type Errores map[string][]string

// Agregar suma un mensaje al campo.
func (e Errores) Agregar(campo, msg string) { e[campo] = append(e[campo], msg) }

// Err devuelve *ErrValidacion si hay errores, nil si no.
func (e Errores) Err() error {
	if len(e) == 0 {
		return nil
	}
	return &ErrValidacion{Campos: maps.Clone(e)}
}

// ErrValidacion: datos inválidos o regla de negocio incumplida (422 con
// errors[campo]).
type ErrValidacion struct {
	Campos map[string][]string
}

func (e *ErrValidacion) Error() string {
	return "datos inválidos: " + strings.Join(slices.Sorted(maps.Keys(e.Campos)), ", ")
}

// Validacion arma un *ErrValidacion de un solo campo.
func Validacion(campo, msg string) error {
	return &ErrValidacion{Campos: map[string][]string{campo: {msg}}}
}

// ErrMaestroEnUso: productos activos usan el maestro y no se puede
// desactivar (CAT-R6; 422 con productosActivos).
type ErrMaestroEnUso struct {
	ProductosActivos int
}

func (e *ErrMaestroEnUso) Error() string {
	return fmt.Sprintf("maestro en uso por %d productos activos", e.ProductosActivos)
}
