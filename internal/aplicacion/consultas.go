package aplicacion

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Lecturas: puerto de solo lectura del subgrafo GraphQL (H-CAT-05, H-CAT-06).
// Las del tenant corren en una transacción del tenant del contexto (RLS,
// ADR-005), una por llamada; las de los catálogos SUNAT no tienen tenant. Las
// "PorID" son los lotes de los DataLoader: devuelven solo lo que existe en el
// tenant, sin orden garantizado.
type Lecturas interface {
	// BuscarProductos devuelve la página, con sus unidades y en orden de
	// relevancia, y el total.
	BuscarProductos(ctx context.Context, f FiltroProductos) ([]dominio.Producto, int, error)
	ProductosPorID(ctx context.Context, ids []uuid.UUID) ([]dominio.Producto, error)
	UnidadesVentaPorID(ctx context.Context, ids []uuid.UUID) ([]UnidadVenta, error)
	// UnidadVentaPorCodigoBarras: nil si ninguna unidad activa de un producto
	// activo tiene ese código.
	UnidadVentaPorCodigoBarras(ctx context.Context, codigo string) (*UnidadVenta, error)

	Maestros(ctx context.Context, tipo dominio.TipoMaestro, f Filtro) ([]dominio.Maestro, int, error)
	MaestrosPorID(ctx context.Context, tipo dominio.TipoMaestro, ids []uuid.UUID) ([]dominio.Maestro, error)
	UnidadesMedida(ctx context.Context, f Filtro) ([]dominio.UnidadMedida, int, error)
	UnidadesMedidaPorID(ctx context.Context, ids []uuid.UUID) ([]dominio.UnidadMedida, error)

	// UnidadesSunat: activo nil = todas.
	UnidadesSunat(ctx context.Context, activo *bool) ([]dominio.UnidadSunat, error)
	AfectacionesIgv(ctx context.Context) ([]dominio.AfectacionIgv, error)
}

// UnidadVenta: unidad de venta con el producto al que pertenece.
type UnidadVenta struct {
	ProductoID uuid.UUID
	dominio.ProductoUnidad
}

// Filtro de una página ya validado. Texto es lo buscado, con los espacios
// simplificados; Palabras, sus palabras sin repetir (vacío = sin filtro).
type Filtro struct {
	Texto         string
	Palabras      []string
	Activo        *bool // nil = todos
	Limite, Desde int
}

// FiltroProductos agrega los filtros propios de productos.
type FiltroProductos struct {
	Filtro
	CategoriaID, MarcaID *uuid.UUID
}

// Paginación de los listados. El máximo de productos se configura
// (SV_BUSQUEDA_MAX_RESULTADOS, design §6).
const (
	TamanoPredeterminado   = 20 // el del SDL
	TamanoMaximoMaestros   = 100
	TamanoMaximoProductos  = 50
	buscarMaximo           = 200 // el campo buscable más largo: el código
	msgIdentificador       = "Identificador inválido."
	msgCaracteresInvalidos = "Tiene caracteres no permitidos."
)

// Consultas: casos de uso de lectura del subgrafo. Los permisos los verifica
// cada resolver; aquí, las reglas de paginación y búsqueda.
type Consultas struct {
	l            Lecturas
	maxProductos int
}

// NuevasConsultas crea las consultas sobre el puerto. maxProductos: tamaño
// máximo de la página de productos; no puede ser menor que el predeterminado.
func NuevasConsultas(l Lecturas, maxProductos int) (*Consultas, error) {
	if maxProductos < TamanoPredeterminado {
		return nil, fmt.Errorf("aplicacion: el máximo de resultados de la búsqueda debe ser %d o más, no %d", TamanoPredeterminado, maxProductos)
	}
	return &Consultas{l: l, maxProductos: maxProductos}, nil
}

// Lecturas expone el puerto para los DataLoader del adaptador.
func (c *Consultas) Lecturas() Lecturas { return c.l }

// Pagina de un listado.
type Pagina[T any] struct {
	Items          []T
	Total          int
	Pagina, Tamano int
}

// PedidoPagina: argumentos comunes de los listados, sin validar.
type PedidoPagina struct {
	Buscar         *string
	Activo         *bool
	Pagina, Tamano int
}

// filtro valida el pedido y agrega los problemas a errs.
func (p PedidoPagina) filtro(errs dominio.Errores, maximo int) Filtro {
	if p.Pagina < 0 || p.Pagina > math.MaxInt32 {
		errs.Agregar("pagina", "Debe ser 0 o mayor.")
	}
	if p.Tamano < 1 || p.Tamano > maximo {
		errs.Agregar("tamano", fmt.Sprintf("Debe estar entre 1 y %d.", maximo))
	}
	f := Filtro{Activo: p.Activo, Limite: p.Tamano, Desde: p.Pagina * p.Tamano, Palabras: []string{}}
	if p.Buscar != nil {
		f.Palabras = strings.Fields(*p.Buscar)
		f.Texto = strings.Join(f.Palabras, " ")
		slices.Sort(f.Palabras)
		f.Palabras = slices.Compact(f.Palabras)
	}
	switch {
	case utf8.RuneCountInString(f.Texto) > buscarMaximo:
		errs.Agregar("buscar", fmt.Sprintf("Máximo %d caracteres.", buscarMaximo))
	case strings.ContainsFunc(f.Texto, unicode.IsControl):
		errs.Agregar("buscar", msgCaracteresInvalidos)
	}
	return f
}

// PedidoProductos: argumentos de productos, sin validar.
type PedidoProductos struct {
	PedidoPagina
	CategoriaID, MarcaID *string
}

// Productos: página de productos del tenant (H-CAT-05, H-CAT-06). La
// búsqueda pide todas las palabras, en cualquier parte del código o del
// nombre, sin distinguir mayúsculas ni tildes, o el código de barras exacto.
func (c *Consultas) Productos(ctx context.Context, p PedidoProductos) (Pagina[dominio.Producto], error) {
	errs := dominio.Errores{}
	f := FiltroProductos{Filtro: p.filtro(errs, c.maxProductos)}
	f.CategoriaID = identificador(errs, "categoriaId", p.CategoriaID)
	f.MarcaID = identificador(errs, "marcaId", p.MarcaID)
	if err := errs.Err(); err != nil {
		return Pagina[dominio.Producto]{}, err
	}
	items, total, err := c.l.BuscarProductos(ctx, f)
	return Pagina[dominio.Producto]{Items: items, Total: total, Pagina: p.Pagina, Tamano: p.Tamano}, err
}

func identificador(errs dominio.Errores, campo string, v *string) *uuid.UUID {
	if v == nil {
		return nil
	}
	id, err := uuid.Parse(*v)
	if err != nil {
		errs.Agregar(campo, msgIdentificador)
	}
	return &id
}

// PorCodigoBarras: la unidad de venta que tiene ese código, o nil (lector
// de código de barras, H-CAT-06). Solo unidades y productos activos.
func (c *Consultas) PorCodigoBarras(ctx context.Context, codigo string) (*UnidadVenta, error) {
	codigo = strings.TrimSpace(codigo) // el lector suele agregar un salto de línea
	switch {
	case codigo == "" || utf8.RuneCountInString(codigo) > buscarMaximo:
		return nil, nil
	case strings.ContainsFunc(codigo, unicode.IsControl):
		return nil, dominio.Validacion("codigo", msgCaracteresInvalidos)
	}
	return c.l.UnidadVentaPorCodigoBarras(ctx, codigo)
}

// Maestros: página de categorías, marcas o presentaciones (L8, R321).
func (c *Consultas) Maestros(ctx context.Context, tipo dominio.TipoMaestro, p PedidoPagina) (Pagina[dominio.Maestro], error) {
	return pagina(p, func(f Filtro) ([]dominio.Maestro, int, error) { return c.l.Maestros(ctx, tipo, f) })
}

// UnidadesMedida: página de unidades, por nombre o abreviatura.
func (c *Consultas) UnidadesMedida(ctx context.Context, p PedidoPagina) (Pagina[dominio.UnidadMedida], error) {
	return pagina(p, func(f Filtro) ([]dominio.UnidadMedida, int, error) { return c.l.UnidadesMedida(ctx, f) })
}

func pagina[T any](p PedidoPagina, leer func(Filtro) ([]T, int, error)) (Pagina[T], error) {
	errs := dominio.Errores{}
	f := p.filtro(errs, TamanoMaximoMaestros)
	if err := errs.Err(); err != nil {
		return Pagina[T]{}, err
	}
	items, total, err := leer(f)
	return Pagina[T]{Items: items, Total: total, Pagina: p.Pagina, Tamano: p.Tamano}, err
}
