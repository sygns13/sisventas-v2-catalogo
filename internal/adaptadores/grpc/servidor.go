// Package grpcapi expone el gRPC interno de Catálogo (design §3.2;
// contratos/proto/sv/catalogo/v1, stubs en pb/) para reconstruir réplicas,
// solo a cuentas de servicio autorizadas (02 design §2; ADR-019). No pasa por
// Traefik: escucha en la red interna (sv-internal) sin TLS ni puerto
// publicado (ADR-019 punto 4).
package grpcapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/sygns13/sisventas-v2-libs-go/auth"

	pb "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/grpc/pb/sv/catalogo/v1"
	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
	"github.com/sygns13/sisventas-v2-catalogo/internal/permisos"
)

// Replicas: casos de uso que expone el gRPC (aplicacion.Replicas).
type Replicas interface {
	ObtenerProductos(ctx context.Context, ids []uuid.UUID) ([]aplicacion.ProductoVista, error)
	ListarProductos(ctx context.Context, enviar func(aplicacion.ProductoVista) error) error
	SolicitarSnapshots(ctx context.Context, tenants []uuid.UUID) (int, error)
}

// NuevoServidor crea el servidor gRPC con el interceptor de libs-go/auth (JWT
// obligatorio en el metadato authorization) y trazas y métricas OTel, y
// registra CatalogoService.
func NuevoServidor(v auth.Verifier, r Replicas, opts ...grpc.ServerOption) *grpc.Server {
	opts = append([]grpc.ServerOption{
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(auth.UnaryServerInterceptor(v)),
		grpc.ChainStreamInterceptor(auth.StreamServerInterceptor(v)),
	}, opts...)
	s := grpc.NewServer(opts...)
	pb.RegisterCatalogoServiceServer(s, &servicio{r: r})
	return s
}

type servicio struct {
	pb.UnimplementedCatalogoServiceServer
	r Replicas
}

// autorizar: solo cuentas de servicio (un token de usuario nunca elige el
// tenant, IDN-R2) con los permisos de su azp (politica.yaml).
func autorizar(ctx context.Context, perms ...string) error {
	if p, ok := auth.FromContext(ctx); !ok || !p.Servicio {
		return status.Error(codes.PermissionDenied, "solo cuentas de servicio")
	}
	return auth.AutorizarGRPC(ctx, perms...)
}

// lectura autoriza y fija el tenant de la petición.
func lectura(ctx context.Context, tenantID string) (context.Context, error) {
	if err := autorizar(ctx, permisos.LeerProductos); err != nil {
		return nil, err
	}
	tid, err := aUUID("tenant_id", tenantID)
	if err != nil {
		return nil, err
	}
	ctx, err = auth.ConTenantDeServicio(ctx, tid)
	if err != nil {
		return nil, auth.StatusGRPC(err)
	}
	return ctx, nil
}

func (s *servicio) ObtenerProductos(ctx context.Context, req *pb.ObtenerProductosRequest) (*pb.ObtenerProductosResponse, error) {
	ctx, err := lectura(ctx, req.GetTenantId())
	if err != nil {
		return nil, err
	}
	if n := len(req.GetIds()); n < 1 || n > aplicacion.MaxProductosLote {
		return nil, status.Errorf(codes.InvalidArgument, "ids: de 1 a %d", aplicacion.MaxProductosLote)
	}
	ids, err := aUUIDs("ids", req.GetIds())
	if err != nil {
		return nil, err
	}
	ps, err := s.r.ObtenerProductos(ctx, ids)
	if err != nil {
		return nil, estado(ctx, err)
	}
	res := &pb.ObtenerProductosResponse{Productos: make([]*pb.Producto, 0, len(ps))}
	for _, p := range ps {
		res.Productos = append(res.Productos, aProto(p))
	}
	return res, nil
}

func (s *servicio) ListarProductosTenant(req *pb.ListarProductosTenantRequest, stream grpc.ServerStreamingServer[pb.ListarProductosTenantResponse]) error {
	ctx, err := lectura(stream.Context(), req.GetTenantId())
	if err != nil {
		return err
	}
	if err := s.r.ListarProductos(ctx, func(p aplicacion.ProductoVista) error {
		return stream.Send(&pb.ListarProductosTenantResponse{Producto: aProto(p)})
	}); err != nil {
		return estado(ctx, err)
	}
	return nil
}

func (s *servicio) SolicitarSnapshots(ctx context.Context, req *pb.SolicitarSnapshotsRequest) (*pb.SolicitarSnapshotsResponse, error) {
	perms := []string{permisos.Snapshots}
	if len(req.GetTenantIds()) == 0 {
		perms = append(perms, permisos.SnapshotsTodos)
	}
	if err := autorizar(ctx, perms...); err != nil {
		return nil, err
	}
	ids, err := aUUIDs("tenant_ids", req.GetTenantIds())
	if err != nil {
		return nil, err
	}
	n, err := s.r.SolicitarSnapshots(ctx, ids)
	if err != nil {
		return nil, estado(ctx, err)
	}
	return &pb.SolicitarSnapshotsResponse{EventosEncolados: int32(n)}, nil //nolint:gosec // G115: páginas << 2^31
}

func aUUID(campo, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, fmt.Sprintf("%s: debe ser un UUID", campo))
	}
	return id, nil
}

func aUUIDs(campo string, ss []string) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(ss))
	for _, s := range ss {
		id, err := aUUID(campo, s)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

// estado traduce un error del caso de uso a un status de gRPC. Si el contexto
// terminó, manda su motivo: pgx y stream.Send lo envuelven de varias formas.
func estado(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, dominio.ErrNoEncontrado):
		return status.Error(codes.NotFound, "tenant no encontrado")
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "plazo vencido")
	case errors.Is(err, context.Canceled), errors.Is(ctx.Err(), context.Canceled):
		return status.Error(codes.Canceled, "cancelado")
	}
	slog.ErrorContext(ctx, "error en el gRPC", slog.Any("error", err))
	return status.Error(codes.Internal, "error interno")
}
