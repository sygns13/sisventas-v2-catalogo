package inventario

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	pb "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/grpc/pb/sv/inventario/v1"
)

// servidor falso de 07: exige una cuenta de servicio, como lo hará el real.
type servidor struct {
	pb.UnimplementedInventarioServiceServer
	fn func(ctx context.Context, r *pb.ExistenciasYMovimientosRequest) (*pb.ExistenciasYMovimientosResponse, error)
}

func (s *servidor) ExistenciasYMovimientos(ctx context.Context, r *pb.ExistenciasYMovimientosRequest) (*pb.ExistenciasYMovimientosResponse, error) {
	if p, ok := auth.FromContext(ctx); !ok || p.TenantID != uuid.Nil {
		return nil, status.Error(codes.PermissionDenied, "se esperaba una cuenta de servicio")
	}
	return s.fn(ctx, r)
}

// clienteDe conecta el cliente real, con token del IdP falso, a s sobre bufconn.
func clienteDe(t *testing.T, s *servidor, f auth.FuenteToken, idp *authkit.IdP) *cliente {
	t.Helper()
	v, err := auth.NewVerifier(t.Context(), idp.Config())
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 16)
	srv := grpc.NewServer(grpc.UnaryInterceptor(auth.UnaryServerInterceptor(v)))
	pb.RegisterInventarioServiceServer(srv, s)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	c, err := nuevoCliente("passthrough:///bufnet", f, grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.conn.Close() })
	return c
}

type token string

func (f token) Token(context.Context) (string, error) { return string(f), nil }

func TestCliente(t *testing.T) {
	idp := authkit.NuevoIdP(t)
	s := &servidor{}
	c := consulta{timeout: 300 * time.Millisecond, fn: clienteDe(t, s, token(idp.Firmar(idp.Servicio("svc-catalogo"))), idp).consultar}
	producto, unidad := uuid.New(), uuid.New()
	ctx := tenant.With(t.Context(), testkit.TenantA)
	responder := func(r *pb.ExistenciasYMovimientosResponse, err error) {
		s.fn = func(_ context.Context, req *pb.ExistenciasYMovimientosRequest) (*pb.ExistenciasYMovimientosResponse, error) {
			if req.GetTenantId() != testkit.TenantA.String() || req.GetProductoId() != producto.String() {
				return nil, status.Error(codes.InvalidArgument, "petición inesperada")
			}
			return r, err
		}
	}

	responder(&pb.ExistenciasYMovimientosResponse{
		FisicoTotal: "12.5", TieneMovimientos: true, TieneReservas: true, ProductoUnidadIdsConMovimientos: []string{unidad.String()},
	}, nil)
	ex, err := c.ExistenciasYMovimientos(ctx, producto)
	if err != nil || ex.Fisico.String() != "12.5" || !ex.Movimientos || !ex.Reservas || !slices.Equal(ex.UnidadesConMovs, []uuid.UUID{unidad}) {
		t.Fatalf("%+v %v", ex, err)
	}

	// Todo lo que no sea una respuesta válida es un error (fallar cerrado).
	for nombre, r := range map[string]struct {
		r   *pb.ExistenciasYMovimientosResponse
		err error
	}{
		"no disponible":     {nil, status.Error(codes.Unavailable, "x")},
		"sin fisico_total":  {&pb.ExistenciasYMovimientosResponse{}, nil},
		"fisico_total roto": {&pb.ExistenciasYMovimientosResponse{FisicoTotal: "-1"}, nil},
		"id de unidad roto": {&pb.ExistenciasYMovimientosResponse{FisicoTotal: "0", ProductoUnidadIdsConMovimientos: []string{"7"}}, nil},
	} {
		responder(r.r, r.err)
		if _, err := c.ExistenciasYMovimientos(ctx, producto); err == nil {
			t.Errorf("%s: se esperaba error", nombre)
		}
	}
	s.fn = func(ctx context.Context, _ *pb.ExistenciasYMovimientosRequest) (*pb.ExistenciasYMovimientosResponse, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	inicio := time.Now()
	if _, err := c.ExistenciasYMovimientos(ctx, producto); status.Code(errors.Unwrap(err)) != codes.DeadlineExceeded || time.Since(inicio) > 5*time.Second {
		t.Errorf("%v en %s", err, time.Since(inicio))
	}
	if _, err := c.ExistenciasYMovimientos(t.Context(), producto); !errors.Is(err, datos.ErrSinTenant) {
		t.Error(err)
	}
}

// El token de un usuario no sirve: la llamada va con la cuenta de servicio.
func TestCliente_TokenDeUsuario(t *testing.T) {
	idp := authkit.NuevoIdP(t)
	c := clienteDe(t, &servidor{}, token(idp.Firmar(idp.Usuario(testkit.TenantA, "almacenero"))), idp)
	if _, err := c.consultar(tenant.With(t.Context(), testkit.TenantA), uuid.New()); status.Code(errors.Unwrap(err)) != codes.PermissionDenied {
		t.Fatal(err)
	}
}

func TestNuevo(t *testing.T) {
	fuente := func() (auth.FuenteToken, error) { return token("x"), nil }
	sinCuenta := errors.New("sin cuenta de servicio")
	for _, c := range []struct {
		nombre, entorno string
		cfg             Config
		fuente          func() (auth.FuenteToken, error)
		falla           bool
	}{
		{"doble en local", "local", Config{Doble: DobleSinMovimientos}, nil, false},
		{"doble en producción", "prod", Config{Doble: DobleSinMovimientos}, nil, true},
		{"doble desconocido", "local", Config{Doble: "x"}, nil, true},
		{"los dos", "local", Config{Doble: DobleCaido, GRPC: "inventario:9090"}, fuente, true},
		{"gRPC", "prod", Config{GRPC: "inventario:9090"}, fuente, false},
		{"gRPC sin cuenta de servicio", "prod", Config{GRPC: "inventario:9090"}, func() (auth.FuenteToken, error) { return nil, sinCuenta }, true},
		{"gRPC con destino inválido", "prod", Config{GRPC: "\x7f:"}, fuente, true},
		{"sin configurar", "prod", Config{}, nil, false},
	} {
		_, cerrar, err := Nuevo(c.cfg, c.entorno, c.fuente)
		if (err != nil) != c.falla {
			t.Errorf("%s: %v", c.nombre, err)
		}
		if err := cerrar(); err != nil {
			t.Errorf("%s: cerrar: %v", c.nombre, err)
		}
	}

	for tipo, want := range map[string]struct{ movs, err bool }{
		DobleSinMovimientos: {false, false}, DobleConMovimientos: {true, false}, DobleCaido: {false, true}, "": {false, true},
	} {
		inv, _, err := Nuevo(Config{Doble: tipo, Timeout: time.Second}, "local", nil)
		if err != nil {
			t.Fatal(err)
		}
		ex, err := inv.ExistenciasYMovimientos(t.Context(), uuid.New())
		if ex.Movimientos != want.movs || (err != nil) != want.err || (tipo == "" && !errors.Is(err, ErrSinConfigurar)) {
			t.Errorf("%q: %+v %v", tipo, ex, err)
		}
	}
}
