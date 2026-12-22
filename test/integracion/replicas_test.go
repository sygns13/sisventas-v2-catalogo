// Réplicas de Organización (04-catalogo T5): NATS → inbox → modulos_tenant y
// tasas_tenant, con el consumidor real.
package integracion_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	natsapi "github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/nats"
	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

func TestReplicas(t *testing.T) {
	a := nuevaAPI(t)
	nats := testkit.NATS(t)
	_, jsPub := nats.Conectar(t)
	_, jsCons := nats.Conectar(t)
	testkit.CrearStreams(t, jsPub, "organizacion")
	ctx, cancel := context.WithCancel(t.Context())
	fin := make(chan error, 1)
	go func() { fin <- natsapi.ConsumirOrganizacion(ctx, jsCons, a.app) }()
	t.Cleanup(func() {
		cancel()
		if err := <-fin; err != nil {
			t.Errorf("consumidor: %v", err)
		}
	})

	tA, tB := testkit.TenantA, testkit.TenantB
	publicar := func(tid uuid.UUID, tipo string, version int64, data any) uuid.UUID {
		t.Helper()
		e, err := eventos.Nuevo(tipo, tid, version, data)
		if err != nil {
			t.Fatal(err)
		}
		e.ID, e.Source, e.Time, e.TenantID = uuid.Must(uuid.NewV7()), "/sisventas/organizacion", time.Now().UTC(), tid
		e.CorrelationID, e.TraceParent = e.ID, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		subj, err := eventos.SubjectNATS(tipo)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := jsPub.Publish(t.Context(), subj, b, jetstream.WithMsgID(e.ID.String())); err != nil {
			t.Fatal(err)
		}
		return e.ID
	}
	// esperar a que la inbox registre el evento.
	esperar := func(id uuid.UUID, tid uuid.UUID) {
		t.Helper()
		for lim := time.Now().Add(15 * time.Second); time.Now().Before(lim); time.Sleep(20 * time.Millisecond) {
			var hay bool
			if err := a.enTenant(t.Context(), tid, func(tx pgx.Tx) error {
				return tx.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM inbox i WHERE to_jsonb(i)::text LIKE '%' || $1::text || '%')`, id.String()).Scan(&hay)
			}); err != nil {
				t.Fatal(err)
			}
			if hay {
				return
			}
		}
		t.Fatalf("evento %s sin procesar", id)
	}
	tasas := func(nombres ...string) obj {
		ts := []obj{}
		for i, n := range nombres {
			ts = append(ts, obj{"nombre": n, "porcentaje": "18", "vigenteDesde": fmt.Sprintf("202%d-01-01", i), "vigenteHasta": nil})
		}
		return obj{"tasas": ts}
	}
	modulos := func(inv bool, version int) obj {
		return obj{"modulos": obj{"inventario": inv, "contabilidad": false, "version": version}}
	}
	estado := func(tid uuid.UUID) (inv string, nombres []string) {
		t.Helper()
		if err := a.enTenant(t.Context(), tid, func(tx pgx.Tx) error {
			return tx.QueryRow(t.Context(), `SELECT COALESCE((SELECT inventario || '/' || version FROM modulos_tenant), ''),
				ARRAY(SELECT nombre FROM tasas_tenant ORDER BY nombre)`).Scan(&inv, &nombres)
		}); err != nil {
			t.Fatal(err)
		}
		return inv, nombres
	}
	comprobar := func(tid uuid.UUID, inv string, nombres ...string) {
		t.Helper()
		if i, n := estado(tid); i != inv || !slices.Equal(n, nombres) {
			t.Fatalf("módulos %q tasas %v, se esperaban %q %v", i, n, inv, nombres)
		}
	}

	// Snapshot sin réplica previa: la carga; un segundo snapshot la actualiza.
	esperar(publicar(tA, natsapi.TipoSnapshot, 4, con(modulos(true, 1), tasas("IGV 10 %"))), tA)
	comprobar(tA, "true/1", "IGV 10 %")
	esperar(publicar(tA, natsapi.TipoSnapshot, 5, con(modulos(true, 1), tasas("IGV 18 %"))), tA)
	comprobar(tA, "true/1", "IGV 18 %")

	// Evento: dos vigencias de la misma tasa son un nombre.
	esperar(publicar(tA, natsapi.TipoTasas, 3, tasas("IGV 18 %", "IGV 18 %", "IVAP 4 %")), tA)
	comprobar(tA, "true/1", "IGV 18 %", "IVAP 4 %")
	// Uno más antiguo y un snapshot no retroceden (R82).
	esperar(publicar(tA, natsapi.TipoTasas, 2, tasas("Vieja")), tA)
	esperar(publicar(tA, natsapi.TipoSnapshot, 6, con(modulos(false, 2), tasas("Vieja"))), tA)
	comprobar(tA, "false/2", "IGV 18 %", "IVAP 4 %")
	esperar(publicar(tA, natsapi.TipoModulos, 1, modulos(true, 1)), tA)
	comprobar(tA, "false/2", "IGV 18 %", "IVAP 4 %")
	esperar(publicar(tA, natsapi.TipoModulos, 3, modulos(true, 3)), tA)
	comprobar(tA, "true/3", "IGV 18 %", "IVAP 4 %")
	comprobar(tB, "") // B, intacto

	// Datos inválidos: a la DLQ sin reintentos, y el consumidor sigue.
	dlq := func() uint64 {
		s, err := jsPub.Stream(t.Context(), "DLQ")
		if err != nil {
			t.Fatal(err)
		}
		i, err := s.Info(t.Context(), jetstream.WithSubjectFilter(eventos.SubjectDLQ(natsapi.DurableOrganizacion)))
		if err != nil {
			t.Fatal(err)
		}
		return i.State.Subjects[eventos.SubjectDLQ(natsapi.DurableOrganizacion)]
	}
	antes := dlq()
	malos := []obj{{"modulos": obj{"version": 9}}, {"modulos": "x"}, {}}
	for _, d := range malos {
		publicar(tA, natsapi.TipoModulos, 9, d)
	}
	publicar(tA, natsapi.TipoTasas, 9, obj{})
	publicar(tA, natsapi.TipoTasas, 9, obj{"tasas": []obj{{"porcentaje": "18"}}})
	esperar(publicar(tB, natsapi.TipoTasas, 1, tasas("IGV 18 %")), tB)
	for lim := time.Now().Add(30 * time.Second); dlq() != antes+5; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(lim) {
			t.Fatalf("DLQ: %d mensajes, se esperaban 5", dlq()-antes)
		}
	}
	comprobar(tA, "true/3", "IGV 18 %", "IVAP 4 %")
	comprobar(tB, "", "IGV 18 %")

	// Efecto en los productos: codigoTasa y CAT-R7 con el módulo apagado.
	m := a.maestros(t, tA)
	id := a.crearOK(t, tA, "/productos", js(con(m.alta("P1"), obj{"codigoTasa": "IVAP 4 %", "afectacionIgv": "17"})))
	a.crear(t, tA, "/productos", js(con(m.alta("P2"), obj{"codigoTasa": "Vieja"}))).errores("codigoTasa")
	a.inv.responder(dominio.Existencias{Fisico: 1}, nil)
	lotes := js(con(sin(m.alta("P1"), "unidades"), obj{"controlaLotes": true}))
	a.modificar(t, tA, "/productos/"+id, 1, lotes).errores("controlaLotes")
	esperar(publicar(tA, natsapi.TipoModulos, 4, modulos(false, 4)), tA)
	a.modificar(t, tA, "/productos/"+id, 1, lotes).estado(200)
}
