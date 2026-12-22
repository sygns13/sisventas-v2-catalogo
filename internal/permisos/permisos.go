// Package permisos: permisos del servicio y su política rol → permisos
// (politica.yaml, embebida; ADR-019).
package permisos

import (
	"embed"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
)

// Permisos (04 requirements §5.1).
const (
	// Leer: productos, maestros y catálogos SUNAT (GraphQL, T6).
	Leer = "catalogo:leer"
	// Editar: crear, modificar, activar y desactivar.
	Editar = "catalogo:editar"

	// Solo cuentas de servicio, en el gRPC interno (T7).

	// LeerProductos: ObtenerProductos y ListarProductosTenant.
	LeerProductos = "catalogo:productos-leer"
	// Snapshots: pedir CatalogoSnapshot de tenants concretos.
	Snapshots = "catalogo:snapshots"
	// SnapshotsTodos: además, pedirlo sin indicar tenants (= todos).
	SnapshotsTodos = "catalogo:snapshots-todos"
)

//go:embed politica.yaml
var fsys embed.FS

// Politica carga la política embebida (pánico si el YAML es inválido: error
// de compilación del servicio, lo detecta la prueba).
func Politica() *auth.Politica { return auth.MustPolitica(fsys, "politica.yaml") }
