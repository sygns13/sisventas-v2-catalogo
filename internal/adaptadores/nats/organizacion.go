package nats

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/sygns13/sisventas-v2-libs-go/eventos"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg/sqlc"
)

const (
	// StreamOrganizacion de JetStream (plataforma/nats/streams/ORGANIZACION.json).
	StreamOrganizacion = "ORGANIZACION"
	// DurableOrganizacion: consumidor de las réplicas (inbox y sv.dlq.<durable>).
	DurableOrganizacion = "catalogo-organizacion"

	// TipoModulos, TipoTasas y TipoSnapshot: eventos de Organización que se
	// consumen (03-organizacion design §5).
	TipoModulos  = "pe.sisventas.organizacion.ModulosEmpresaActualizados.v1"
	TipoTasas    = "pe.sisventas.organizacion.TasasImpuestoActualizadas.v1"
	TipoSnapshot = "pe.sisventas.organizacion.OrganizacionSnapshot.v1"
)

// modulos y tasa: lo que Catálogo guarda de cada uno. Punteros: distinguir
// "falta" de false o 0.
type modulos struct {
	Inventario *bool  `json:"inventario"`
	Version    *int32 `json:"version"`
}

type tasa struct {
	Nombre string `json:"nombre"`
}

// datosOrganizacion: data de los tres eventos; el snapshot trae ambos campos.
type datosOrganizacion struct {
	Modulos *modulos `json:"modulos"`
	Tasas   *[]tasa  `json:"tasas"`
}

// Replicas guarda los módulos (CAT-R7) y los nombres de las tasas (codigoTasa)
// del tenant. Descarta lo que no es más nuevo que lo guardado (R82).
func Replicas(ctx context.Context, tx pgx.Tx, e eventos.Event) error {
	var d datosOrganizacion
	if err := e.Decode(&d); err != nil {
		return eventos.Permanente(fmt.Errorf("data de %s: %w", e.Type, err))
	}
	q := sqlc.New(tx)
	switch e.Type {
	case TipoModulos:
		return guardarModulos(ctx, q, e, d.Modulos)
	case TipoTasas:
		if e.AggregateVersion < 1 || e.AggregateVersion > math.MaxInt32 {
			return eventos.Permanente(fmt.Errorf("aggregateversion %d de %s", e.AggregateVersion, e.Type))
		}
		return guardarTasas(ctx, q, e, d.Tasas, int32(e.AggregateVersion))
	case TipoSnapshot:
		// El snapshot no trae la versión de las tasas: 0 = solo si aún no hay
		// una réplica hecha por eventos.
		if err := guardarModulos(ctx, q, e, d.Modulos); err != nil {
			return err
		}
		return guardarTasas(ctx, q, e, d.Tasas, 0)
	}
	return eventos.Permanente(fmt.Errorf("tipo inesperado %s", e.Type))
}

func guardarModulos(ctx context.Context, q *sqlc.Queries, e eventos.Event, m *modulos) error {
	if m == nil || m.Inventario == nil || m.Version == nil {
		return eventos.Permanente(fmt.Errorf("%s sin modulos.inventario o modulos.version", e.Type))
	}
	_, err := q.GuardarModulos(ctx, sqlc.GuardarModulosParams{TenantID: e.TenantID, Inventario: *m.Inventario, Version: *m.Version})
	return err
}

func guardarTasas(ctx context.Context, q *sqlc.Queries, e eventos.Event, tasas *[]tasa, version int32) error {
	if tasas == nil {
		return eventos.Permanente(fmt.Errorf("%s sin tasas", e.Type))
	}
	nombres := make([]string, 0, len(*tasas))
	for _, t := range *tasas {
		if t.Nombre == "" {
			return eventos.Permanente(errors.New("tasa sin nombre en " + e.Type))
		}
		nombres = append(nombres, t.Nombre)
	}
	n, err := q.AvanzarVersionTasas(ctx, sqlc.AvanzarVersionTasasParams{TenantID: e.TenantID, Version: version})
	if err != nil || n == 0 {
		return err
	}
	if err := q.BorrarTasas(ctx); err != nil {
		return err
	}
	return q.InsertarTasas(ctx, sqlc.InsertarTasasParams{TenantID: e.TenantID, Nombres: nombres})
}

// ConsumirOrganizacion mantiene las réplicas hasta que ctx termine. pool es
// el del rol catalogo_app; js, el de la conexión NATS de consumidores (R86).
func ConsumirOrganizacion(ctx context.Context, js jetstream.JetStream, pool *pgxpool.Pool) error {
	var subjects []string
	for _, tipo := range []string{TipoModulos, TipoTasas, TipoSnapshot} {
		s, err := eventos.SubjectNATS(tipo)
		if err != nil {
			return err
		}
		subjects = append(subjects, s)
	}
	return eventos.Consume(ctx, js, eventos.ConsumerSpec{
		Pool: pool, Stream: StreamOrganizacion, Durable: DurableOrganizacion, Subjects: subjects,
	}, Replicas)
}
