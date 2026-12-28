// Integración del gRPC interno (04-catalogo T7, design §3.2): bufconn →
// interceptor de libs-go/auth → aplicación → PostgreSQL (RLS), y la
// reconstrucción de una réplica solo con CatalogoSnapshot (outbox → relay →
// NATS → consumidor de libs-go en otra BD).
package integracion_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	grpcapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/grpc"
	pb "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/grpc/pb/sv/catalogo/v1"
	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/permisos"
)

// clienteGRPC levanta el servidor real sobre bufconn, con el mismo
// verificador y política que el servicio.
func clienteGRPC(t *testing.T, a *api) pb.CatalogoServiceClient {
	t.Helper()
	cfg := a.idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	srv := grpcapi.NuevoServidor(v, aplicacion.NuevasReplicas(pg.NuevoRepositorio(a.app)))
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	cc, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return pb.NewCatalogoServiceClient(cc)
}

func (a *api) comoServicio(ctx context.Context, azp string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+a.idp.Firmar(a.idp.Servicio(azp)))
}

func listarGRPC(ctx context.Context, c pb.CatalogoServiceClient, tid uuid.UUID) (out []*pb.Producto, err error) {
	s, err := c.ListarProductosTenant(ctx, &pb.ListarProductosTenantRequest{TenantId: tid.String()})
	if err != nil {
		return nil, err
	}
	for {
		r, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out = append(out, r.GetProducto())
	}
}

func idsPB(ps []*pb.Producto) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.GetId())
	}
	slices.Sort(out)
	return out
}

func TestGRPC_Productos(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	mA, mB := a.maestros(t, tA), a.maestros(t, tB)
	isc := con(mA.alta("P1"), obj{"isc": obj{"sistema": "02", "monto": "0.35"}, "stockMinimo": "2.5"})
	p1, p2 := a.crearOK(t, tA, "/productos", js(isc)), a.crearOK(t, tA, "/productos", js(mA.alta("P2")))
	a.accion(t, tA, "/productos/"+p2+"/desactivar").estado(204)
	pB := a.crearOK(t, tB, "/productos", js(mB.alta("P1")))
	ctx := a.comoServicio(t.Context(), "svc-ventas")

	// Los de otro tenant y los inexistentes se omiten; los inactivos, no.
	res, err := c.ObtenerProductos(ctx, &pb.ObtenerProductosRequest{TenantId: tA.String(), Ids: []string{p1, p2, p1, pB, uuid.NewString()}})
	want := []string{p1, p2}
	slices.Sort(want)
	if err != nil || !slices.Equal(idsPB(res.GetProductos()), want) {
		t.Fatalf("obtener: %v %v", err, res)
	}
	for _, p := range res.GetProductos() {
		if p.GetId() == p1 && (p.GetIsc().GetMonto() != "0.35" || p.GetStockMinimo() != "2.5" || !p.GetActivo() || len(p.GetUnidades()) == 0) {
			t.Errorf("P1: %v", p)
		}
		if p.GetId() == p2 && p.GetActivo() {
			t.Errorf("P2 activo: %v", p)
		}
	}
	for tid, want := range map[uuid.UUID][]string{tA: want, tB: {pB}, uuid.New(): {}} {
		if ps, err := listarGRPC(ctx, c, tid); err != nil || !slices.Equal(idsPB(ps), want) {
			t.Errorf("listar %s: %v %v, se esperaba %v", tid, err, idsPB(ps), want)
		}
	}
}

// Kit de seguridad (02 T5) en cada RPC: cuenta de servicio con permiso
// aceptada; sin él, o token de usuario (aun owner del tenant), rechazados.
func TestGRPC_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA := testkit.TenantA
	a.crearOK(t, tA, "/categorias", nombre("Útiles"))
	snap := func(tenants ...string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: tenants})
			return err
		}
	}
	for rpc, x := range map[string]struct {
		llamar             func(context.Context) error
		valido, sinPermiso string
	}{
		"ObtenerProductos": {func(ctx context.Context) error {
			_, err := c.ObtenerProductos(ctx, &pb.ObtenerProductosRequest{TenantId: tA.String(), Ids: []string{uuid.NewString()}})
			return err
		}, "svc-ventas", "svc-organizacion"},
		"ListarProductosTenant": {func(ctx context.Context) error { _, err := listarGRPC(ctx, c, tA); return err }, "svc-compras", "svc-organizacion"},
		"SolicitarSnapshots":    {snap(tA.String()), "svc-reportes", "svc-organizacion"},
		// Sin tenants (= todos): solo svc-migracion.
		"SolicitarSnapshots_todos": {snap(), "svc-migracion", "svc-facturacion"},
	} {
		t.Run(rpc, func(t *testing.T) {
			authkit.Suite{IdP: a.idp, Llamar: authkit.LlamadaGRPC(x.llamar), Valido: a.idp.Servicio(x.valido), SinPermiso: a.idp.Servicio(x.sinPermiso)}.Ejecutar(t)
			ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+a.idp.Firmar(a.idp.Usuario(tA, "empresa-owner")))
			if err := x.llamar(ctx); status.Code(err) != codes.PermissionDenied {
				t.Errorf("token de usuario: %v, se esperaba PermissionDenied", err)
			}
		})
	}
}

func TestGRPC_Snapshots(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA, tB, soloModulos := testkit.TenantA, testkit.TenantB, uuid.New()
	m := a.maestros(t, tA)
	a.crearOK(t, tA, "/productos", js(m.alta("P1")))
	a.crearOK(t, tB, "/marcas", nombre("Atlas"))
	a.sembrarSQL(t, soloModulos, `INSERT INTO modulos_tenant (tenant_id, inventario, version) VALUES ('{T}', true, 1)`)
	antes := len(a.eventos(t))
	ctx := a.comoServicio(t.Context(), "svc-migracion")

	if _, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: []string{tA.String(), uuid.NewString()}}); status.Code(err) != codes.NotFound {
		t.Fatalf("desconocido: %v", err)
	}
	if n := len(a.eventos(t)); n != antes {
		t.Fatalf("un tenant desconocido encoló %d eventos", n-antes)
	}
	res, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{})
	if err != nil || res.GetEventosEncolados() != 3 {
		t.Fatalf("todos: %v %v", err, res)
	}
	productos := map[uuid.UUID]int{}
	for _, e := range a.eventos(t)[antes:] {
		if e.tipo != aplicacion.TipoCatalogoSnapshot || e.agregado != e.data["snapshotId"] || e.version != 1 || e.data["totalPaginas"] != 1.0 {
			t.Fatalf("sobre: %s", e.payload)
		}
		productos[e.tenant] = len(e.data["productos"].([]any))
	}
	if !reflect.DeepEqual(productos, map[uuid.UUID]int{tA: 1, tB: 0, soloModulos: 0}) {
		t.Fatalf("productos por tenant: %v", productos)
	}

	// Solo _app ejecuta la función que ve todos los tenants.
	if _, err := a.relay.Exec(t.Context(), "SELECT catalogo_tenants()"); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
		t.Fatalf("relay ejecuta catalogo_tenants(): %v", err)
	}
}

// Con productos grandes la página se corta por tamaño: el mensaje tal como lo
// publica el relay (jsonb como texto) cabe en el máximo de NATS (1 MB, con
// margen para las cabeceras).
func TestGRPC_SnapshotCortaPorTamano(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA := testkit.TenantA
	a.cargarSintetico(t, 1200, tA)
	a.sembrarSQL(t, tA, `UPDATE productos SET descripcion = repeat('ñ', 500), ubicacion = repeat('á', 100)`)
	res, err := c.SolicitarSnapshots(a.comoServicio(t.Context(), "svc-ventas"), &pb.SolicitarSnapshotsRequest{TenantIds: []string{tA.String()}})
	if err != nil || res.GetEventosEncolados() < 4 { // por cantidad serían 3
		t.Fatalf("%v %v", err, res)
	}
	var mayor, productos int
	if err := a.relay.QueryRow(t.Context(), `SELECT max(octet_length(payload::text)), sum(jsonb_array_length(payload->'data'->'productos')) FROM outbox`).
		Scan(&mayor, &productos); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d páginas; la mayor, %d bytes", res.GetEventosEncolados(), mayor)
	if productos != 1200 || mayor < 750_000 || mayor > 1<<20-16<<10 {
		t.Fatalf("%d productos; la página mayor tiene %d bytes", productos, mayor)
	}
}

// Todas las páginas ven el mismo estado aunque el catálogo cambie mientras se
// arma el snapshot.
func TestInstantanea_Consistente(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	m := a.maestros(t, tA)
	id := a.crearOK(t, tA, "/productos", js(m.alta("P1")))
	cambiar := func() {
		a.crearOK(t, tA, "/productos", js(m.alta("P2")))
		a.accion(t, tA, "/productos/"+id+"/desactivar").estado(204)
	}
	ctx := tenant.With(t.Context(), tA)
	if err := pg.NuevoRepositorio(a.app).EnInstantanea(ctx, func(tx aplicacion.TxInstantanea) error {
		antes, err := tx.ProductosDesde(ctx, uuid.Nil, 10)
		if err != nil {
			return err
		}
		cambiar()
		despues, err := tx.ProductosDesde(ctx, uuid.Nil, 10)
		if err == nil && (len(antes) != 1 || !reflect.DeepEqual(antes, despues)) {
			t.Errorf("la instantánea cambió: %v → %v", antes, despues)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := pg.NuevoRepositorio(a.app).EnInstantanea(t.Context(), nil); !errors.Is(err, datos.ErrSinTenant) {
		t.Fatalf("sin tenant: %v", err)
	}
}

// --- Consumidor de prueba: réplica reconstruida solo con el snapshot ---

// replicaSQL: lo que tendría otro servicio (ADR-015): estado completo por id
// y su versión.
const replicaSQL = `-- +goose Up
CREATE TABLE replica (tenant_id uuid NOT NULL, tipo text NOT NULL, id uuid NOT NULL, version int NOT NULL, data jsonb NOT NULL,
  PRIMARY KEY (tenant_id, tipo, id));
SELECT plataforma.habilitar_rls('replica');
-- +goose Down
DROP TABLE replica;
`

// aplicarSnapshot guarda una página; solo avanza de versión.
func aplicarSnapshot(ctx context.Context, tx pgx.Tx, e eventos.Event) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO replica (tenant_id, tipo, id, version, data)
		SELECT $1, x.tipo, (x.d->>'id')::uuid, (x.d->>'version')::int, x.d
		  FROM (SELECT d->>'tipo' AS tipo, d FROM jsonb_array_elements($2::jsonb->'referencias') d
		        UNION ALL SELECT 'PRODUCTO', d FROM jsonb_array_elements($2::jsonb->'productos') d) x
		ON CONFLICT (tenant_id, tipo, id) DO UPDATE SET version = EXCLUDED.version, data = EXCLUDED.data
		 WHERE replica.version < EXCLUDED.version`, e.TenantID, string(e.Data))
	return err
}

// Terminado cuando (T7): un consumidor reconstruye la réplica de un tenant de
// 10 000 productos en < 30 s, solo con el snapshot. Secuencial (levantarAPI):
// mide tiempo.
func TestGRPC_SnapshotReconstruyeDiezMil(t *testing.T) {
	const n, plazo = 10_000, 30 * time.Second
	a := levantarAPI(t)
	c := clienteGRPC(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	a.cargarSintetico(t, n, tA)
	a.cargarSintetico(t, 10, tB)

	otra := testkit.Postgres(t).BD(t)
	otra.Migrar(t, fstest.MapFS{"00001_replica.sql": {Data: []byte(replicaSQL)}})
	replica := testkit.Pool(t, otra.App)
	nats := testkit.NATS(t)
	_, jsRelay := nats.Conectar(t)
	_, jsCons := nats.Conectar(t)
	testkit.CrearStreams(t, jsRelay, "catalogo")
	ctx, cancel := context.WithCancel(t.Context())
	fin := make(chan error, 2)
	go func() { fin <- eventos.RunRelay(ctx, a.relay, jsRelay, eventos.RelayOpts{}) }()
	go func() {
		fin <- eventos.Consume(ctx, jsCons, eventos.ConsumerSpec{Pool: replica, Stream: "CATALOGO", Durable: "replica-prueba",
			Subjects: []string{"sv.catalogo.catalogo_snapshot.v1"}}, aplicarSnapshot)
	}()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if err := <-fin; err != nil {
				t.Error(err)
			}
		}
	})
	enReplica := func(tid uuid.UUID, fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := datos.InTenantTx(tenant.With(t.Context(), tid), replica, fn); err != nil {
			t.Fatal(err)
		}
	}

	inicio := time.Now()
	res, err := c.SolicitarSnapshots(a.comoServicio(t.Context(), "svc-ventas"), &pb.SolicitarSnapshotsRequest{TenantIds: []string{tA.String()}})
	if err != nil {
		t.Fatal(err)
	}
	encolado := time.Since(inicio)
	for paginas := int32(0); paginas != res.GetEventosEncolados(); time.Sleep(20 * time.Millisecond) {
		if time.Since(inicio) > plazo {
			t.Fatalf("%d de %d páginas en %s", paginas, res.GetEventosEncolados(), plazo)
		}
		enReplica(tA, func(tx pgx.Tx) error {
			return tx.QueryRow(t.Context(), "SELECT count(*) FROM inbox").Scan(&paginas)
		})
	}
	t.Logf("%d productos en %d páginas: encolar %s, réplica completa %s (máximo %s)",
		n, res.GetEventosEncolados(), encolado.Round(time.Millisecond), time.Since(inicio).Round(time.Millisecond), plazo)

	// La réplica es igual a lo que devuelve el gRPC, y a los maestros de la BD.
	ps, err := listarGRPC(a.comoServicio(t.Context(), "svc-ventas"), c, tA)
	if err != nil || len(ps) != n {
		t.Fatalf("gRPC: %d productos, %v", len(ps), err)
	}
	got := map[string]map[string]any{}
	conteo := map[string]int{}
	enReplica(tA, func(tx pgx.Tx) error {
		filas, err := tx.Query(t.Context(), "SELECT tipo, id::text, data FROM replica")
		if err != nil {
			return err
		}
		var tipo, id string
		var data []byte
		_, err = pgx.ForEachRow(filas, []any{&tipo, &id, &data}, func() error {
			conteo[tipo]++
			if tipo != "PRODUCTO" {
				return nil
			}
			var m map[string]any
			err := json.Unmarshal(data, &m)
			got[id] = m
			return err
		})
		return err
	})
	if want := map[string]int{"PRODUCTO": n, "CATEGORIA": 40, "MARCA": 60, "PRESENTACION": 12, "UNIDAD": 3}; !reflect.DeepEqual(conteo, want) {
		t.Fatalf("réplica: %v, se esperaba %v", conteo, want)
	}
	for _, p := range ps {
		if want := comoJSON(p); !reflect.DeepEqual(got[p.GetId()], want) {
			t.Fatalf("producto %s\nréplica %v\ngRPC    %v", p.GetId(), got[p.GetId()], want)
		}
	}
	enReplica(tB, func(tx pgx.Tx) error {
		var hay int
		err := tx.QueryRow(t.Context(), "SELECT count(*) FROM replica").Scan(&hay)
		if hay != 0 {
			err = fmt.Errorf("B tiene %d filas y no se pidió su snapshot", hay)
		}
		return err
	})
}

// comoJSON: el producto del gRPC con la forma del evento.
func comoJSON(p *pb.Producto) map[string]any {
	op := func(s *string) any {
		if s == nil {
			return nil
		}
		return *s
	}
	us := []any{}
	for _, u := range p.GetUnidades() {
		us = append(us, map[string]any{"id": u.GetId(), "unidadMedidaId": u.GetUnidadMedidaId(), "nombre": u.GetNombre(), "abreviatura": u.GetAbreviatura(),
			"codigoUnidadSunat": u.GetCodigoUnidadSunat(), "factor": u.GetFactor(), "esBase": u.GetEsBase(), "codigoBarras": op(u.CodigoBarras), "activo": u.GetActivo()})
	}
	var isc any
	if i := p.GetIsc(); i != nil {
		m := map[string]any{"sistema": i.GetSistema()}
		if i.GetTasa() != "" {
			m["tasa"] = i.GetTasa()
		} else {
			m["monto"] = i.GetMonto()
		}
		if i.PrecioSugerido != nil {
			m["precioSugerido"] = i.GetPrecioSugerido()
		}
		isc = m
	}
	return map[string]any{"id": p.GetId(), "codigo": p.GetCodigo(), "nombre": p.GetNombre(), "descripcion": op(p.Descripcion),
		"tipoItem": strings.TrimPrefix(p.GetTipoItem().String(), "TIPO_ITEM_"), "categoriaId": p.GetCategoriaId(), "marcaId": op(p.MarcaId),
		"presentacionId": op(p.PresentacionId), "afectacionIgv": p.GetAfectacionIgv(), "codigoTasa": op(p.CodigoTasa), "isc": isc,
		"icbper": p.GetIcbper(), "codigoProductoSunat": op(p.CodigoProductoSunat), "controlaLotes": p.GetControlaLotes(),
		"stockMinimo": op(p.StockMinimo), "ubicacion": op(p.Ubicacion), "activo": p.GetActivo(), "version": float64(p.GetVersion()), "unidades": us}
}
