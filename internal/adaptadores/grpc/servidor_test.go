package grpcapi

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	pb "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/grpc/pb/sv/catalogo/v1"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
	"github.com/sygns13/sisventas-v2-catalogo/internal/permisos"
)

// doble de los casos de uso.
type doble struct {
	err     error
	tenant  uuid.UUID
	ids     []uuid.UUID
	tenants []uuid.UUID
	vistas  []aplicacion.ProductoVista
}

func (d *doble) ObtenerProductos(ctx context.Context, ids []uuid.UUID) ([]aplicacion.ProductoVista, error) {
	d.tenant, _ = tenant.From(ctx)
	d.ids = ids
	return d.vistas, d.err
}

func (d *doble) ListarProductos(ctx context.Context, enviar func(aplicacion.ProductoVista) error) error {
	d.tenant, _ = tenant.From(ctx)
	for _, v := range d.vistas {
		if err := enviar(v); err != nil {
			return err
		}
	}
	return d.err
}

func (d *doble) SolicitarSnapshots(_ context.Context, ts []uuid.UUID) (int, error) {
	d.tenants = ts
	return 7, d.err
}

// cliente devuelve también un contexto con el token de svc-migracion.
func cliente(t *testing.T, r Replicas) (pb.CatalogoServiceClient, context.Context) {
	t.Helper()
	idp := authkit.NuevoIdP(t)
	cfg := idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	s := NuevoServidor(v, r)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	cc, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return pb.NewCatalogoServiceClient(cc),
		metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+idp.Firmar(idp.Servicio("svc-migracion")))
}

func listar(ctx context.Context, c pb.CatalogoServiceClient, tid string) (out []*pb.Producto, err error) {
	s, err := c.ListarProductosTenant(ctx, &pb.ListarProductosTenantRequest{TenantId: tid})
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

func TestProductos(t *testing.T) {
	tid, marca := uuid.New(), uuid.New()
	d := &doble{vistas: []aplicacion.ProductoVista{
		{ID: uuid.New(), Codigo: "A", TipoItem: "BIEN", MarcaID: &marca, Isc: &aplicacion.IscVista{Sistema: "03", Tasa: new("10"), PrecioSugerido: new("4.5")}, StockMinimo: new("2.5"), Version: 3,
			Unidades: []aplicacion.ProductoUnidadVista{{ID: uuid.New(), Factor: "1", EsBase: true, CodigoUnidadSunat: "NIU", CodigoBarras: new("775")}}},
		{ID: uuid.New(), Codigo: "B", TipoItem: "SERVICIO", Isc: &aplicacion.IscVista{Sistema: "02", Monto: new("0.5")}},
	}}
	c, ctx := cliente(t, d)
	res, err := c.ObtenerProductos(ctx, &pb.ObtenerProductosRequest{TenantId: tid.String(), Ids: []string{d.vistas[0].ID.String()}})
	if err != nil || d.tenant != tid || len(d.ids) != 1 || d.ids[0] != d.vistas[0].ID {
		t.Fatalf("%v tenant %s ids %v", err, d.tenant, d.ids)
	}
	d.tenant = uuid.Nil
	lista, err := listar(ctx, c, tid.String())
	if err != nil || d.tenant != tid || len(lista) != 2 {
		t.Fatalf("listar: %v tenant %s, %d", err, d.tenant, len(lista))
	}
	for _, ps := range [][]*pb.Producto{res.GetProductos(), lista} {
		a, b := ps[0], ps[1]
		if a.GetTipoItem() != pb.TipoItem_TIPO_ITEM_BIEN || a.GetMarcaId() != marca.String() || a.PresentacionId != nil || a.GetIsc().GetTasa() != "10" || a.GetIsc().GetPrecioSugerido() != "4.5" ||
			a.GetStockMinimo() != "2.5" || a.GetVersion() != 3 || !a.GetUnidades()[0].GetEsBase() || a.GetUnidades()[0].GetCodigoBarras() != "775" {
			t.Fatalf("A: %v", a)
		}
		if b.GetTipoItem() != pb.TipoItem_TIPO_ITEM_SERVICIO || b.GetIsc().GetMonto() != "0.5" || b.GetIsc().GetTasa() != "" || b.GetIsc().PrecioSugerido != nil || b.StockMinimo != nil {
			t.Fatalf("B: %v", b)
		}
	}
	if tipoItem("X") != pb.TipoItem_TIPO_ITEM_UNSPECIFIED {
		t.Fatal("un tipo desconocido → UNSPECIFIED")
	}
}

func TestSolicitarSnapshots(t *testing.T) {
	d := &doble{}
	c, ctx := cliente(t, d)
	a, b := uuid.New(), uuid.New()
	res, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: []string{a.String(), b.String()}})
	if err != nil || res.GetEventosEncolados() != 7 || len(d.tenants) != 2 || d.tenants[0] != a || d.tenants[1] != b {
		t.Fatalf("%v %v %v", err, res, d.tenants)
	}
}

func TestArgumentosInvalidos(t *testing.T) {
	c, ctx := cliente(t, &doble{})
	tid, id := uuid.NewString(), uuid.NewString()
	muchos := make([]string, 501)
	for i := range muchos {
		muchos[i] = id
	}
	obtener := func(tid string, ids ...string) error {
		_, err := c.ObtenerProductos(ctx, &pb.ObtenerProductosRequest{TenantId: tid, Ids: ids})
		return err
	}
	snap := func(ids ...string) error {
		_, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: ids})
		return err
	}
	_, errListar := listar(ctx, c, "x")
	for nombre, err := range map[string]error{
		"tenant vacío": obtener("", id), "tenant nulo": obtener(uuid.Nil.String(), id), "sin ids": obtener(tid), "501 ids": obtener(tid, muchos...),
		"id inválido": obtener(tid, id, "x"), "listar": errListar, "snapshot": snap("x"), "snapshot nulo": snap(tid, uuid.Nil.String()),
	} {
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", nombre, err)
		}
	}
	if err := obtener(tid, muchos[:500]...); err != nil {
		t.Errorf("500 ids: %v", err)
	}
}

func TestErrores(t *testing.T) {
	d := &doble{}
	c, ctx := cliente(t, d)
	tid := uuid.NewString()
	for err, code := range map[error]codes.Code{
		dominio.ErrNoEncontrado:  codes.NotFound,
		context.DeadlineExceeded: codes.DeadlineExceeded,
		context.Canceled:         codes.Canceled,
		errors.New("BD caída"):   codes.Internal,
	} {
		d.err = err
		_, e1 := c.ObtenerProductos(ctx, &pb.ObtenerProductosRequest{TenantId: tid, Ids: []string{tid}})
		_, e2 := listar(ctx, c, tid)
		_, e3 := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: []string{tid}})
		for _, got := range []error{e1, e2, e3} {
			if status.Code(got) != code {
				t.Errorf("%v → %v, se esperaba %v", err, got, code)
			}
		}
	}
}
