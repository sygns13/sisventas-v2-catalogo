package aplicacion

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

var errBD = errors.New("bd caída")

// memoria es un doble de Repositorio: aplica los cambios solo si EnTx
// termina sin error. fallar hace que ese método devuelva errBD.
type memoria struct {
	maestros  map[uuid.UUID]dominio.Maestro
	unidades  map[uuid.UUID]dominio.UnidadMedida
	productos []dominio.Producto
	enUso     int // productos activos que usan cualquier maestro
	auditoria []Auditoria
	eventos   []Evento
	fallar    string
	lotes     []int
	tasas     []string
	apagado   bool // módulo Inventario
}

func nuevaMemoria() *memoria {
	return &memoria{maestros: map[uuid.UUID]dominio.Maestro{}, unidades: map[uuid.UUID]dominio.UnidadMedida{}}
}

func (m *memoria) EnTx(_ context.Context, fn func(tx Tx) error) error {
	c := *m
	c.maestros, c.unidades = map[uuid.UUID]dominio.Maestro{}, map[uuid.UUID]dominio.UnidadMedida{}
	for k, v := range m.maestros {
		c.maestros[k] = v
	}
	for k, v := range m.unidades {
		c.unidades[k] = v
	}
	c.productos = slices.Clone(m.productos)
	if err := fn(&c); err != nil {
		return err
	}
	*m = c
	return nil
}

func (m *memoria) f(metodo string) error {
	if m.fallar == metodo {
		return errBD
	}
	return nil
}

func (m *memoria) MaestroParaActualizar(_ context.Context, tipo dominio.TipoMaestro, id uuid.UUID) (dominio.Maestro, error) {
	v, ok := m.maestros[id]
	if !ok || v.Tipo != tipo {
		return v, dominio.ErrNoEncontrado
	}
	return v, nil
}

func (m *memoria) ExisteMaestro(_ context.Context, tipo dominio.TipoMaestro, nombre string, excluir uuid.UUID) (bool, error) {
	for _, v := range m.maestros {
		if v.Tipo == tipo && v.ID != excluir && strings.EqualFold(v.Nombre, nombre) {
			return true, nil
		}
	}
	return false, m.f("existe")
}

func (m *memoria) InsertarMaestro(ctx context.Context, v dominio.Maestro, actor string) error {
	return m.GuardarMaestro(ctx, v, actor)
}

func (m *memoria) GuardarMaestro(_ context.Context, v dominio.Maestro, _ string) error {
	m.maestros[v.ID] = v
	return m.f("guardar")
}

func (m *memoria) ProductosActivosDeMaestro(context.Context, dominio.TipoMaestro, uuid.UUID) (int, error) {
	return m.enUso, m.f("contar")
}

func (m *memoria) UnidadParaActualizar(_ context.Context, id uuid.UUID) (dominio.UnidadMedida, error) {
	v, ok := m.unidades[id]
	if !ok {
		return v, dominio.ErrNoEncontrado
	}
	return v, nil
}

func (m *memoria) UnidadesDuplicadas(_ context.Context, nombre, abreviatura string, excluir uuid.UUID) (d UnidadDuplicada, err error) {
	for _, v := range m.unidades {
		if v.ID != excluir {
			d.Nombre = d.Nombre || strings.EqualFold(v.Nombre, nombre)
			d.Abreviatura = d.Abreviatura || strings.EqualFold(v.Abreviatura, abreviatura)
		}
	}
	return d, m.f("existe")
}

func (m *memoria) ExisteUnidadSunatActiva(_ context.Context, codigo string) (bool, error) {
	return codigo == "NIU" || codigo == "BX", m.f("sunat")
}

func (m *memoria) InsertarUnidad(ctx context.Context, u dominio.UnidadMedida, actor string) error {
	return m.GuardarUnidad(ctx, u, actor)
}

func (m *memoria) GuardarUnidad(_ context.Context, u dominio.UnidadMedida, _ string) error {
	m.unidades[u.ID] = u
	return m.f("guardar")
}

func (m *memoria) ProductosActivosDeUnidad(context.Context, uuid.UUID) (int, error) {
	return m.enUso, m.f("contar")
}

func (m *memoria) SubirVersionDeProductosConUnidad(context.Context, uuid.UUID, string) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	for i := range m.productos {
		m.productos[i].Version++
		ids = append(ids, m.productos[i].ID)
	}
	return ids, m.f("subir")
}

func (m *memoria) Productos(_ context.Context, ids []uuid.UUID) ([]dominio.Producto, error) {
	m.lotes = append(m.lotes, len(ids))
	var out []dominio.Producto
	for _, p := range m.productos {
		if slices.Contains(ids, p.ID) {
			out = append(out, p)
		}
	}
	return out, m.f("productos")
}

func (m *memoria) Auditar(_ context.Context, a Auditoria) error {
	m.auditoria = append(m.auditoria, a)
	return m.f("auditar")
}

func (m *memoria) Publicar(_ context.Context, evs ...Evento) error {
	m.eventos = append(m.eventos, evs...)
	return m.f("publicar")
}

func (m *memoria) BloquearProductos(context.Context) error { return m.f("candado") }

func (m *memoria) ProductoParaActualizar(_ context.Context, id uuid.UUID) (dominio.Producto, error) {
	for _, p := range m.productos {
		if p.ID == id {
			p.Unidades = slices.Clone(p.Unidades)
			return p, m.f("leer")
		}
	}
	return dominio.Producto{}, dominio.ErrNoEncontrado
}

func (m *memoria) MaestroActivo(_ context.Context, tipo dominio.TipoMaestro, id uuid.UUID) (bool, error) {
	v := m.maestros[id]
	return v.Tipo == tipo && v.Activo, m.f("maestro")
}

func (m *memoria) UnidadesCompartidas(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]dominio.UnidadMedida, error) {
	out := map[uuid.UUID]dominio.UnidadMedida{}
	for _, id := range ids {
		if u, ok := m.unidades[id]; ok {
			out[id] = u
		}
	}
	return out, m.f("medidas")
}

func (m *memoria) CodigosEnUso(_ context.Context, codigos []string, excluir uuid.UUID) ([]string, error) {
	var out []string
	for _, c := range codigos {
		for _, p := range m.productos {
			if p.ID != excluir && (strings.EqualFold(p.Codigo, c) || slices.ContainsFunc(p.Unidades, func(u dominio.ProductoUnidad) bool {
				return u.CodigoBarras != nil && strings.EqualFold(*u.CodigoBarras, c)
			})) {
				out = append(out, c)
				break
			}
		}
	}
	return out, m.f("codigos")
}

func (m *memoria) ExisteCombinacion(_ context.Context, p dominio.Producto) (bool, error) {
	igual := func(a, b *uuid.UUID) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	return slices.ContainsFunc(m.productos, func(o dominio.Producto) bool {
		return o.ID != p.ID && strings.EqualFold(o.Nombre, p.Nombre) && o.CategoriaID == p.CategoriaID &&
			igual(o.MarcaID, p.MarcaID) && igual(o.PresentacionID, p.PresentacionID)
	}), m.f("combinacion")
}

func (m *memoria) ExisteAfectacionIgv(_ context.Context, codigo string) (bool, error) {
	return slices.Contains([]string{"10", "17", "20", "30", "40"}, codigo), m.f("afectacion")
}

func (m *memoria) ExisteTasa(_ context.Context, nombre string) (bool, error) {
	return slices.Contains(m.tasas, nombre), m.f("tasa")
}

func (m *memoria) InventarioEncendido(context.Context) (bool, error) {
	return !m.apagado, m.f("modulo")
}

func (m *memoria) InsertarProducto(_ context.Context, p dominio.Producto, _ string) error {
	m.productos = append(m.productos, p)
	return m.f("insertar")
}

func (m *memoria) GuardarProducto(_ context.Context, p dominio.Producto, _ string) error {
	i := slices.IndexFunc(m.productos, func(o dominio.Producto) bool { return o.ID == p.ID })
	m.productos[i] = p
	return m.f("guardar")
}

func (m *memoria) GuardarUnidadesVenta(context.Context, uuid.UUID, []dominio.ProductoUnidad) error {
	return m.f("unidades")
}

func campo(t *testing.T, err error) map[string][]string {
	t.Helper()
	var v *dominio.ErrValidacion
	if !errors.As(err, &v) {
		t.Fatalf("se esperaba ErrValidacion, fue %v", err)
	}
	return v.Campos
}

func TestMaestros(t *testing.T) {
	for _, tipo := range []dominio.TipoMaestro{dominio.Categoria, dominio.Marca, dominio.Presentacion} {
		t.Run(string(tipo), func(t *testing.T) {
			ctx, repo := t.Context(), nuevaMemoria()
			s := NuevoServicio(repo, nil)
			m, err := s.CrearMaestro(ctx, "sub", tipo, dominio.DatosMaestro{Nombre: " Atlas "})
			if err != nil || m.Nombre != "Atlas" || m.ID.Version() != 7 {
				t.Fatalf("%+v %v", m, err)
			}
			if e := campo(t, second(s.CrearMaestro(ctx, "sub", tipo, dominio.DatosMaestro{Nombre: "ATLAS"}))); e["nombre"][0] != MsgMaestroDuplicado[tipo] {
				t.Fatalf("%v", e)
			}
			campo(t, second(s.CrearMaestro(ctx, "sub", tipo, dominio.DatosMaestro{})))

			// Modificar: conserva su propio nombre, exige la versión.
			if _, err := s.ModificarMaestro(ctx, "sub", tipo, m.ID, 9, dominio.DatosMaestro{Nombre: "X"}); !errors.Is(err, dominio.ErrVersion) {
				t.Fatal(err)
			}
			if _, err := s.ModificarMaestro(ctx, "sub", tipo, uuid.New(), 1, dominio.DatosMaestro{Nombre: "X"}); !errors.Is(err, dominio.ErrNoEncontrado) {
				t.Fatal(err)
			}
			campo(t, second(s.ModificarMaestro(ctx, "sub", tipo, m.ID, 1, dominio.DatosMaestro{})))
			if m, err = s.ModificarMaestro(ctx, "sub", tipo, m.ID, 1, dominio.DatosMaestro{Nombre: "atlas"}); err != nil || m.Version != 2 {
				t.Fatalf("%+v %v", m, err)
			}

			// CAT-R6.
			repo.enUso = 3
			var uso *dominio.ErrMaestroEnUso
			if err := s.CambiarEstadoMaestro(ctx, "sub", tipo, m.ID, false); !errors.As(err, &uso) || uso.ProductosActivos != 3 || uso.Error() == "" {
				t.Fatal(err)
			}
			repo.enUso = 0
			for _, activo := range []bool{false, false, true, true} { // idempotente
				if err := s.CambiarEstadoMaestro(ctx, "sub", tipo, m.ID, activo); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.CambiarEstadoMaestro(ctx, "sub", tipo, uuid.New(), true); !errors.Is(err, dominio.ErrNoEncontrado) {
				t.Fatal(err)
			}

			var acciones []string
			for i, a := range repo.auditoria {
				acciones = append(acciones, a.Accion)
				if e := repo.eventos[i]; e.Tipo != TipoReferenciaActualizada || e.Version != i+1 || e.Agregado != m.ID {
					t.Errorf("evento %d: %+v", i, e)
				}
			}
			if got := strings.Join(acciones, " "); got != "CREAR MODIFICAR DESACTIVAR ACTIVAR" || len(repo.eventos) != 4 {
				t.Errorf("auditoría %s, %d eventos", got, len(repo.eventos))
			}
			b, _ := json.Marshal(repo.eventos[0].Data)
			if want := `{"tipo":"` + string(tipo) + `","id":"` + m.ID.String() + `","nombre":"Atlas","activo":true,"version":1}`; string(b) != want {
				t.Errorf("data %s", b)
			}
		})
	}
}

func second[T any](_ T, err error) error { return err }

func unidad(nombre, abrev, sunat string) dominio.DatosUnidad {
	return dominio.DatosUnidad{Nombre: nombre, Abreviatura: abrev, CodigoSunat: sunat}
}

func TestUnidades(t *testing.T) {
	ctx, repo := t.Context(), nuevaMemoria()
	s := NuevoServicio(repo, nil)
	d := unidad("Caja", "CJ", "BX")
	d.FactorSugerido = new("6.50")
	u, err := s.CrearUnidad(ctx, "sub", d)
	if err != nil || u.FactorSugerido.String() != "6.5" {
		t.Fatalf("%+v %v", u, err)
	}
	// Todos los errores juntos: SUNAT inexistente y nombre y abreviatura repetidos.
	if e := campo(t, second(s.CrearUnidad(ctx, "sub", unidad("caja", "cj", "C62")))); len(e) != 3 {
		t.Fatalf("%v", e)
	}
	if _, err := s.ModificarUnidad(ctx, "sub", u.ID, 2, d); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	if _, err := s.ModificarUnidad(ctx, "sub", uuid.New(), 1, d); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	campo(t, second(s.ModificarUnidad(ctx, "sub", u.ID, 1, unidad("", "", ""))))

	repo.enUso = 1
	var uso *dominio.ErrMaestroEnUso
	if err := s.CambiarEstadoUnidad(ctx, "sub", u.ID, false); !errors.As(err, &uso) {
		t.Fatal(err)
	}
	repo.enUso = 0
	for _, activo := range []bool{false, false, true} {
		if err := s.CambiarEstadoUnidad(ctx, "sub", u.ID, activo); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.CambiarEstadoUnidad(ctx, "sub", uuid.New(), false); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	if len(repo.eventos) != 3 || len(repo.auditoria) != 3 {
		t.Fatalf("%d eventos, %d auditorías", len(repo.eventos), len(repo.auditoria))
	}
}

// R328: republica por lotes, con la versión nueva, solo si cambia algo que
// llevan los eventos de producto.
func TestModificarUnidad_Republica(t *testing.T) {
	ctx, repo := t.Context(), nuevaMemoria()
	s := NuevoServicio(repo, nil)
	u, err := s.CrearUnidad(ctx, "sub", unidad("Caja", "CJ", "BX"))
	if err != nil {
		t.Fatal(err)
	}
	tasa, stock := dominio.Decimal(17_000_000), dominio.Decimal(500_000)
	for range loteRepublicar + 1 {
		repo.productos = append(repo.productos, dominio.Producto{
			ID: uuid.New(), Version: 4, StockMinimo: &stock, Isc: &dominio.Isc{Sistema: "01", Tasa: &tasa},
			Unidades: []dominio.ProductoUnidad{{UnidadMedidaID: u.ID, Factor: 1_000_000, EsBase: true}},
		})
	}
	repo.eventos = nil

	d := unidad("Caja", "CJ", "BX")
	d.FactorSugerido = new("2")
	if _, err := s.ModificarUnidad(ctx, "sub", u.ID, 1, d); err != nil || len(repo.eventos) != 1 {
		t.Fatalf("cambiar el factor republicó: %d eventos, %v", len(repo.eventos), err)
	}
	if _, err := s.ModificarUnidad(ctx, "sub", u.ID, 2, unidad("Cajón", "CJ", "BX")); err != nil {
		t.Fatal(err)
	}
	evs := repo.eventos[2:]
	if len(evs) != loteRepublicar+1 || !slices.Equal(repo.lotes, []int{loteRepublicar, 1}) {
		t.Fatalf("%d eventos de producto en lotes %v", len(evs), repo.lotes)
	}
	v := evs[0].Data.(ProductoVista)
	if evs[0].Tipo != TipoProductoActualizado || evs[0].Version != 5 || v.Version != 5 ||
		*v.StockMinimo != "0.5" || *v.Isc.Tasa != "17" || v.Isc.Monto != nil || v.Unidades[0].Factor != "1" {
		t.Fatalf("%+v", evs[0])
	}
}

// Un error del puerto llega al llamador y no deja nada guardado.
func TestErroresDelPuerto(t *testing.T) {
	ctx := t.Context()
	for _, metodo := range []string{"existe", "guardar", "contar", "auditar", "publicar", "sunat", "subir", "productos"} {
		repo := nuevaMemoria()
		s := NuevoServicio(repo, nil)
		m, err1 := s.CrearMaestro(ctx, "sub", dominio.Marca, dominio.DatosMaestro{Nombre: "A"})
		u, err2 := s.CrearUnidad(ctx, "sub", unidad("Caja", "CJ", "BX"))
		if err := errors.Join(err1, err2); err != nil {
			t.Fatal(err)
		}
		repo.productos = []dominio.Producto{{ID: uuid.New()}}
		repo.fallar = metodo
		fallos := 0
		for _, err := range []error{
			second(s.CrearMaestro(ctx, "sub", dominio.Marca, dominio.DatosMaestro{Nombre: "B"})),
			second(s.ModificarMaestro(ctx, "sub", dominio.Marca, m.ID, 1, dominio.DatosMaestro{Nombre: "C"})),
			s.CambiarEstadoMaestro(ctx, "sub", dominio.Marca, m.ID, false),
			second(s.CrearUnidad(ctx, "sub", unidad("Unidad", "U", "NIU"))),
			second(s.ModificarUnidad(ctx, "sub", u.ID, 1, unidad("Cajón", "CJ", "BX"))),
			s.CambiarEstadoUnidad(ctx, "sub", u.ID, false),
		} {
			if errors.Is(err, errBD) {
				fallos++
			}
		}
		if fallos == 0 {
			t.Errorf("%s: ningún comando propagó el error", metodo)
		}
	}
	s := NuevoServicio(nuevaMemoria(), nil)
	s.nuevoID = func() (uuid.UUID, error) { return uuid.Nil, errBD }
	if _, err := s.CrearMaestro(ctx, "sub", dominio.Marca, dominio.DatosMaestro{Nombre: "A"}); !errors.Is(err, errBD) {
		t.Error(err)
	}
	if _, err := s.CrearUnidad(ctx, "sub", unidad("Caja", "CJ", "BX")); !errors.Is(err, errBD) {
		t.Error(err)
	}
}
