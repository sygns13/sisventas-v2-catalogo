package aplicacion_test

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// lecturasFalsas guarda el último filtro recibido.
type lecturasFalsas struct {
	aplicacion.Lecturas
	productos aplicacion.FiltroProductos
	filtro    aplicacion.Filtro
	tipo      dominio.TipoMaestro
	codigo    string
	llamadas  int
	err       error
}

func (l *lecturasFalsas) BuscarProductos(_ context.Context, f aplicacion.FiltroProductos) ([]dominio.Producto, int, error) {
	l.productos, l.llamadas = f, l.llamadas+1
	return []dominio.Producto{{Codigo: "P1"}}, 41, l.err
}

func (l *lecturasFalsas) Maestros(_ context.Context, tipo dominio.TipoMaestro, f aplicacion.Filtro) ([]dominio.Maestro, int, error) {
	l.tipo, l.filtro, l.llamadas = tipo, f, l.llamadas+1
	return []dominio.Maestro{{Nombre: "M"}}, 7, l.err
}

func (l *lecturasFalsas) UnidadesMedida(_ context.Context, f aplicacion.Filtro) ([]dominio.UnidadMedida, int, error) {
	l.filtro, l.llamadas = f, l.llamadas+1
	return nil, 0, l.err
}

func (l *lecturasFalsas) UnidadVentaPorCodigoBarras(_ context.Context, codigo string) (*aplicacion.UnidadVenta, error) {
	l.codigo, l.llamadas = codigo, l.llamadas+1
	return &aplicacion.UnidadVenta{}, l.err
}

func consultas(t *testing.T) (*aplicacion.Consultas, *lecturasFalsas) {
	t.Helper()
	l := &lecturasFalsas{}
	c, err := aplicacion.NuevasConsultas(l, 50)
	if err != nil {
		t.Fatal(err)
	}
	return c, l
}

func pedido(buscar string, pagina, tamano int) aplicacion.PedidoPagina {
	return aplicacion.PedidoPagina{Buscar: &buscar, Pagina: pagina, Tamano: tamano}
}

func TestConsultas_Productos(t *testing.T) {
	c, l := consultas(t)
	cat, activo := uuid.NewString(), true
	p := pedido("  papel\tA4  papel ", 2, 20)
	p.Activo = &activo
	pag, err := c.Productos(t.Context(), aplicacion.PedidoProductos{PedidoPagina: p, CategoriaID: &cat})
	if err != nil || pag.Total != 41 || len(pag.Items) != 1 || pag.Pagina != 2 || pag.Tamano != 20 {
		t.Fatalf("%+v, %v", pag, err)
	}
	f := l.productos
	if f.Texto != "papel A4 papel" || !slices.Equal(f.Palabras, []string{"A4", "papel"}) || f.Limite != 20 || f.Desde != 40 ||
		f.CategoriaID.String() != cat || f.MarcaID != nil || !*f.Activo {
		t.Fatalf("filtro: %+v", f)
	}
	// Sin texto: sin palabras, que no es lo mismo que nil (NULL en SQL).
	if _, err := c.Productos(t.Context(), aplicacion.PedidoProductos{PedidoPagina: aplicacion.PedidoPagina{Tamano: 1}}); err != nil ||
		l.productos.Palabras == nil || len(l.productos.Palabras) != 0 {
		t.Fatalf("%#v, %v", l.productos.Palabras, err)
	}
}

func TestConsultas_Validacion(t *testing.T) {
	c, l := consultas(t)
	malo := "no-es-uuid"
	for nombre, caso := range map[string]struct {
		p      aplicacion.PedidoProductos
		campos []string
	}{
		"página negativa":     {aplicacion.PedidoProductos{PedidoPagina: pedido("", -1, 20)}, []string{"pagina"}},
		"página enorme":       {aplicacion.PedidoProductos{PedidoPagina: pedido("", math.MaxInt32+1, 20)}, []string{"pagina"}},
		"tamaño 0":            {aplicacion.PedidoProductos{PedidoPagina: pedido("", 0, 0)}, []string{"tamano"}},
		"tamaño sobre máximo": {aplicacion.PedidoProductos{PedidoPagina: pedido("", 0, 51)}, []string{"tamano"}},
		"texto largo":         {aplicacion.PedidoProductos{PedidoPagina: pedido(strings.Repeat("ñ", 201), 0, 20)}, []string{"buscar"}},
		"carácter de control": {aplicacion.PedidoProductos{PedidoPagina: pedido("a\x00b", 0, 20)}, []string{"buscar"}},
		"ids inválidos": {aplicacion.PedidoProductos{PedidoPagina: pedido("", 0, 20), CategoriaID: &malo, MarcaID: &malo},
			[]string{"categoriaId", "marcaId"}},
	} {
		_, err := c.Productos(t.Context(), caso.p)
		var v *dominio.ErrValidacion
		if !errors.As(err, &v) || !slices.Equal(slices.Sorted(maps.Keys(v.Campos)), caso.campos) {
			t.Errorf("%s: %v", nombre, err)
		}
	}
	if l.llamadas != 0 {
		t.Fatalf("un pedido inválido llegó a la BD")
	}
	if _, err := aplicacion.NuevasConsultas(l, 19); err == nil {
		t.Fatal("un máximo menor que el tamaño predeterminado debe fallar al arrancar")
	}
}

func TestConsultas_Maestros(t *testing.T) {
	c, l := consultas(t)
	p, err := c.Maestros(t.Context(), dominio.Marca, pedido("at", 1, 100))
	if err != nil || p.Total != 7 || l.tipo != dominio.Marca || l.filtro.Desde != 100 {
		t.Fatalf("%+v %+v %v", p, l, err)
	}
	if _, err := c.Maestros(t.Context(), dominio.Marca, pedido("", 0, 101)); err == nil {
		t.Fatal("tamaño 101")
	}
	l.err = errors.New("bd")
	if _, err := c.UnidadesMedida(t.Context(), pedido("", 0, 10)); !errors.Is(err, l.err) {
		t.Fatal(err)
	}
}

func TestConsultas_PorCodigoBarras(t *testing.T) {
	c, l := consultas(t)
	if u, err := c.PorCodigoBarras(t.Context(), " 7750001\r\n"); err != nil || u == nil || l.codigo != "7750001" {
		t.Fatalf("%v %v %q", u, err, l.codigo)
	}
	for _, codigo := range []string{"", "  ", strings.Repeat("9", 201)} {
		if u, err := c.PorCodigoBarras(t.Context(), codigo); err != nil || u != nil {
			t.Fatalf("%q: %v %v", codigo, u, err)
		}
	}
	if _, err := c.PorCodigoBarras(t.Context(), "77\x0050"); err == nil {
		t.Fatal("carácter de control")
	}
	if l.llamadas != 1 {
		t.Fatalf("%d llamadas", l.llamadas)
	}
}
