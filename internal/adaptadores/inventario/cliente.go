package inventario

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	pb "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/grpc/pb/sv/inventario/v1"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

type cliente struct {
	conn *grpc.ClientConn
	pb   pb.InventarioServiceClient
}

// nuevoCliente no conecta todavía. Sin TLS: red interna de Docker, con el
// token de la cuenta de servicio en cada llamada (ADR-019 punto 4).
func nuevoCliente(destino string, f auth.FuenteToken, opts ...grpc.DialOption) (*cliente, error) {
	conn, err := grpc.NewClient(destino, append([]grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(auth.CredencialesRPC(f, true)),
		grpc.WithStatsHandler(otelgrpc.NewClientHandler()),
	}, opts...)...)
	if err != nil {
		return nil, fmt.Errorf("inventario: %w", err)
	}
	return &cliente{conn: conn, pb: pb.NewInventarioServiceClient(conn)}, nil
}

// consultar traduce la respuesta. Una respuesta que no cumple el contrato es
// un error: no se decide CAT-R7 con datos dudosos.
func (c *cliente) consultar(ctx context.Context, producto uuid.UUID) (dominio.Existencias, error) {
	var ex dominio.Existencias
	tid, ok := tenant.From(ctx)
	if !ok {
		return ex, datos.ErrSinTenant
	}
	r, err := c.pb.ExistenciasYMovimientos(ctx, &pb.ExistenciasYMovimientosRequest{TenantId: tid.String(), ProductoId: producto.String()})
	if err != nil {
		return ex, fmt.Errorf("inventario: %w", err)
	}
	if ex.Fisico, err = dominio.ParseDecimal(r.GetFisicoTotal()); err != nil {
		return ex, fmt.Errorf("inventario: fisico_total %q: %w", r.GetFisicoTotal(), err)
	}
	ex.Movimientos, ex.Reservas = r.GetTieneMovimientos(), r.GetTieneReservas()
	for _, s := range r.GetProductoUnidadIdsConMovimientos() {
		id, err := uuid.Parse(s)
		if err != nil {
			return ex, fmt.Errorf("inventario: producto_unidad_id %q: %w", s, err)
		}
		ex.UnidadesConMovs = append(ex.UnidadesConMovs, id)
	}
	return ex, nil
}
