// Package inventario consulta a Inventario (07) las existencias y los
// movimientos de un producto (CAT-R7, 04-catalogo design §1): por gRPC
// (contratos/proto/sv/inventario/v1) o, en local mientras no exista 07, con un
// doble. Sin configurar, toda consulta falla: el cambio se rechaza con 503.
package inventario

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"

	"github.com/sygns13/sisventas-v2-libs-go/auth"

	"github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

// Config del cliente (prefijo SV). GRPC y Doble se excluyen.
type Config struct {
	GRPC    string        `env:"INVENTARIO_GRPC"`                 // host:puerto; exige la cuenta de servicio (SV_IDP_CLIENT_*)
	Doble   string        `env:"INVENTARIO_DOBLE"`                // solo con SV_ENV=local: sin-movimientos, con-movimientos o caido
	Timeout time.Duration `env:"INVENTARIO_TIMEOUT" default:"2s"` // design §1
}

// Valores de Config.Doble.
const (
	DobleSinMovimientos = "sin-movimientos"
	DobleConMovimientos = "con-movimientos"
	DobleCaido          = "caido"
)

// ErrSinConfigurar: ni GRPC ni Doble.
var ErrSinConfigurar = errors.New("inventario: sin SV_INVENTARIO_GRPC")

var mErrores, _ = otel.Meter("github.com/sygns13/sisventas-v2-catalogo/inventario").Int64Counter(
	"catalogo.inventario.consulta.errores",
	metric.WithDescription("Consultas a Inventario sin respuesta: el cambio se rechazó con 503 (CAT-R7)"))

// Nuevo arma la consulta según cfg. entorno es SV_ENV. fuente da el token de
// la cuenta de servicio y solo se llama con cfg.GRPC. Llamar a cerrar al terminar.
func Nuevo(cfg Config, entorno string, fuente func() (auth.FuenteToken, error)) (_ aplicacion.Inventario, cerrar func() error, _ error) {
	nada := func() error { return nil }
	c := consulta{timeout: cfg.Timeout}
	switch {
	case cfg.GRPC != "" && cfg.Doble != "":
		return nil, nada, errors.New("inventario: SV_INVENTARIO_GRPC y SV_INVENTARIO_DOBLE se excluyen")
	case cfg.GRPC != "":
		f, err := fuente()
		if err != nil {
			return nil, nada, err
		}
		cli, err := nuevoCliente(cfg.GRPC, f)
		if err != nil {
			return nil, nada, err
		}
		c.fn = cli.consultar
		return c, cli.conn.Close, nil
	case cfg.Doble != "" && entorno != "local":
		return nil, nada, fmt.Errorf("inventario: SV_INVENTARIO_DOBLE solo se admite con SV_ENV=local, no %q", entorno)
	case cfg.Doble != "":
		fn, err := doble(cfg.Doble)
		c.fn = fn
		return c, nada, err
	}
	c.fn = func(context.Context, uuid.UUID) (dominio.Existencias, error) {
		return dominio.Existencias{}, ErrSinConfigurar
	}
	return c, nada, nil
}

// doble responde siempre lo mismo, sin red.
func doble(tipo string) (func(context.Context, uuid.UUID) (dominio.Existencias, error), error) {
	var ex dominio.Existencias
	var err error
	switch tipo {
	case DobleSinMovimientos:
	case DobleConMovimientos:
		ex.Movimientos = true
	case DobleCaido:
		err = errors.New("inventario: doble caído")
	default:
		return nil, fmt.Errorf("inventario: SV_INVENTARIO_DOBLE %q desconocido", tipo)
	}
	return func(context.Context, uuid.UUID) (dominio.Existencias, error) { return ex, err }, nil
}

// consulta aplica el plazo y cuenta los fallos.
type consulta struct {
	timeout time.Duration
	fn      func(context.Context, uuid.UUID) (dominio.Existencias, error)
}

func (c consulta) ExistenciasYMovimientos(ctx context.Context, producto uuid.UUID) (dominio.Existencias, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	ex, err := c.fn(ctx, producto)
	if err != nil {
		mErrores.Add(ctx, 1)
		slog.WarnContext(ctx, "Inventario no respondió la consulta de CAT-R7",
			slog.String("producto_id", producto.String()), slog.Any("error", err))
	}
	return ex, err
}
