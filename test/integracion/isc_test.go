package integracion_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	pb "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/grpc/pb/sv/catalogo/v1"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
)

func isc03(tasa, precio string) obj {
	return obj{"isc": obj{"sistema": "03", "tasa": tasa, "precioSugerido": precio}}
}

// iscPorVias: el isc del producto leído por gRPC, GraphQL y snapshot.
func (a *api) iscPorVias(t *testing.T, c pb.CatalogoServiceClient, tid uuid.UUID, id string) map[string]any {
	t.Helper()
	antes := len(a.eventos(t))
	ctx := a.comoServicio(t.Context(), "svc-migracion")
	if _, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: []string{tid.String()}}); err != nil {
		t.Fatal(err)
	}
	snap := a.desdeEvento(t, antes, aplicacion.TipoCatalogoSnapshot)[0]
	res, err := c.ObtenerProductos(ctx, &pb.ObtenerProductosRequest{TenantId: tid.String(), Ids: []string{id}})
	if err != nil || len(res.GetProductos()) != 1 {
		t.Fatalf("gRPC: %v %v", err, res)
	}
	gql := a.gql(t, a.vendedor(tid), `query($id: ID!) { producto(id: $id) { isc { sistema tasa precioSugerido } } }`, obj{"id": id})
	return map[string]any{
		"gRPC": comoJSON(res.GetProductos()[0])["isc"], "GraphQL": campo(gql, "producto", "isc"), "snapshot": campo(snap.data, "productos", 0, "isc"),
	}
}

// T10 (R504, R506): el precio sugerido se registra y se modifica, y llega igual
// por REST, evento, GraphQL, gRPC y snapshot; cada empresa ve solo el suyo.
func TestIscPrecioSugerido_LlegaIgual(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	mA, mB := a.maestros(t, tA), a.maestros(t, tB)
	antes := len(a.eventos(t))
	pA := a.crear(t, tA, "/productos", js(con(mA.alta("CER"), isc03("27.8", "4.500000")))).estado(http.StatusCreated).json()
	pB := a.crear(t, tB, "/productos", js(con(mB.alta("CER"), isc03("10", "0.000001")))).estado(http.StatusCreated).json()
	idA, idB := pA["id"].(string), pB["id"].(string)
	evs := a.desdeEvento(t, antes, aplicacion.TipoProductoRegistrado, aplicacion.TipoProductoRegistrado)
	igual := func(tid uuid.UUID, id string, rest, evento any, tasa, precio string) {
		t.Helper()
		vias := a.iscPorVias(t, c, tid, id)
		vias["REST"], vias["evento"] = rest, evento
		want := js(isc03(tasa, precio)["isc"])
		for via, got := range vias {
			if js(got) != want {
				t.Errorf("%s: %s, se esperaba %s", via, js(got), want)
			}
		}
	}
	igual(tA, idA, pA["isc"], evs[0].data["isc"], "27.8", "4.5")
	igual(tB, idB, pB["isc"], evs[1].data["isc"], "10", "0.000001")

	// Modificar solo el precio: versión y evento nuevos.
	cambio := js(con(sin(mA.alta("CER"), "unidades"), isc03("27.8", "5.2")))
	a.modificar(t, tB, "/productos/"+idA, 1, cambio).estado(http.StatusNotFound)
	antes = len(a.eventos(t))
	m := a.modificar(t, tA, "/productos/"+idA, 1, cambio).estado(http.StatusOK).json()
	ev := a.desdeEvento(t, antes, aplicacion.TipoProductoActualizado)[0]
	if ev.version != 2 {
		t.Errorf("versión %d", ev.version)
	}
	igual(tA, idA, m["isc"], ev.data["isc"], "27.8", "5.2")
	gql := a.gql(t, a.vendedor(tB), `query($id: ID!) { producto(id: $id) { isc { precioSugerido } } }`, obj{"id": idA})
	if gql["producto"] != nil {
		t.Errorf("B ve el producto de A: %v", gql)
	}

	// Al pasar a otro sistema, el precio se va.
	m = a.modificar(t, tA, "/productos/"+idA, 2, js(con(sin(mA.alta("CER"), "unidades"), obj{"isc": obj{"sistema": "01", "tasa": "10"}}))).estado(http.StatusOK).json()
	if js(m["isc"]) != js(obj{"sistema": "01", "tasa": "10"}) {
		t.Errorf("sistema 01: %v", m["isc"])
	}
}

// Alta y modificación: obligatorio en el 03, rechazado en el 01 y el 02 (R507).
func TestIscPrecioSugerido_Validacion(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	id := a.crearOK(t, tA, "/productos", js(m.alta("P0")))
	antes := len(a.eventos(t))
	for nombre, isc := range map[string]obj{
		"03 sin precio":      {"sistema": "03", "tasa": "10"},
		"03 con precio null": {"sistema": "03", "tasa": "10", "precioSugerido": nil},
		"03 con precio 0":    {"sistema": "03", "tasa": "10", "precioSugerido": "0"},
		"03 con número":      {"sistema": "03", "tasa": "10", "precioSugerido": 4.5},
		"01 con precio":      {"sistema": "01", "tasa": "10", "precioSugerido": "4.5"},
		"02 con precio":      {"sistema": "02", "monto": "2.25", "precioSugerido": "4.5"},
	} {
		t.Run(nombre, func(t *testing.T) {
			alta := con(m.alta("P1"), obj{"isc": isc})
			a.crear(t, tA, "/productos", js(alta)).errores("isc.precioSugerido")
			a.modificar(t, tA, "/productos/"+id, 1, js(sin(alta, "unidades"))).errores("isc.precioSugerido")
		})
	}
	a.desdeEvento(t, antes)
}

// Un producto 03 anterior a T10, sin precio sugerido, se lee, se publica, cambia
// de unidades y de estado; solo al modificar sus datos se le exige (R507).
func TestIscPrecioSugerido_ProductoAnterior(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	id := a.crearOK(t, tA, "/productos", js(m.alta("CER")))
	a.sembrarSQL(t, tA, `UPDATE productos SET isc_sistema = '03', isc_tasa = 10 WHERE id = $1`, id)
	ruta, sinPrecio := "/productos/"+id, js(obj{"sistema": "03", "tasa": "10"})
	antes := len(a.eventos(t))

	if p := a.modificar(t, tA, ruta+"/unidades", 1, js(lista(venta(m.und, "1", true)))).estado(http.StatusOK).json(); js(p["isc"]) != sinPrecio {
		t.Errorf("REST: %v", p["isc"])
	}
	a.accion(t, tA, ruta+"/desactivar").estado(http.StatusNoContent)
	a.accion(t, tA, ruta+"/activar").estado(http.StatusNoContent)
	ctx := a.comoServicio(t.Context(), "svc-migracion")
	if _, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: []string{tA.String()}}); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range a.eventos(t)[antes:] {
		data := any(e.data)
		switch e.tipo {
		case aplicacion.TipoUnidadVentaActualizada:
			continue
		case aplicacion.TipoCatalogoSnapshot:
			data = campo(e.data, "productos", 0)
		}
		n++
		if got := js(campo(data, "isc")); got != sinPrecio {
			t.Errorf("%s: %s", e.tipo, got)
		}
	}
	if n != 4 { // unidades, baja, alta y snapshot
		t.Errorf("%d eventos con el producto", n)
	}
	gql := a.gql(t, a.vendedor(tA), `query($id: ID!) { producto(id: $id) { isc { tasa precioSugerido } } }`, obj{"id": id})
	if js(campo(gql, "producto", "isc")) != js(obj{"tasa": "10", "precioSugerido": nil}) {
		t.Errorf("GraphQL: %v", gql)
	}

	datos := sin(m.alta("CER"), "unidades")
	a.modificar(t, tA, ruta, 4, js(con(datos, obj{"isc": obj{"sistema": "03", "tasa": "10"}}))).errores("isc.precioSugerido")
	a.modificar(t, tA, ruta, 4, js(con(datos, isc03("10", "4.5")))).estado(http.StatusOK)
}
