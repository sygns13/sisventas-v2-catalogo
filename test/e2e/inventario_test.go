//go:build e2e

package e2e_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

// CAT-R7 con el gRPC real de Inventario (07-inventario T8): cuenta svc-catalogo
// → inventario:9090. Sin movimientos, el producto cambia; tras un ingreso, no.
// La semilla tiene el módulo apagado en B: se enciende en la base de Inventario
// mientras dura la prueba. Deja el producto sin stock y desactivado.
func TestE2E_CATR7_InventarioReal(t *testing.T) {
	dominio := env(t, "SV_DOMINIO", "sisventas.localhost")
	c := cliente(t)
	token := kc.Nuevo(t, "https://auth."+dominio+"/realms/sisventas", c).Token(t, kc.AdminB)
	type obj = map[string]any
	llamar := func(metodo, ruta, version string, cuerpo any, estado int) (m obj) {
		t.Helper()
		cab := map[string]string{"Authorization": "Bearer " + token, "Content-Type": "application/json", "Idempotency-Key": uuid.NewString()}
		if version != "" {
			cab["If-Match"] = `"` + version + `"`
		}
		b, err := json.Marshal(cuerpo)
		if err != nil {
			t.Fatal(err)
		}
		r := pedir(t, c, metodo, "https://app."+dominio+"/api"+ruta, cab, string(b))
		if r.estado != estado {
			t.Fatalf("%s %s = %d %s, se esperaba %d", metodo, ruta, r.estado, r.cuerpo, estado)
		}
		if len(r.cuerpo) > 0 {
			if err := json.Unmarshal(r.cuerpo, &m); err != nil {
				t.Fatal(err)
			}
		}
		return m
	}

	sufijo := uuid.NewString()[:8]
	cat := llamar("POST", "/catalogo/categorias", "", obj{"nombre": "e2e " + sufijo}, http.StatusCreated)["id"].(string)
	und := llamar("POST", "/catalogo/unidades-medida", "", obj{"nombre": "e2e " + sufijo, "abreviatura": sufijo, "codigoSunat": "NIU"}, http.StatusCreated)["id"].(string)
	datos := obj{"codigo": "E2E-" + sufijo, "nombre": "e2e " + sufijo, "categoriaId": cat, "afectacionIgv": "10"}
	alta := obj{"unidades": []obj{{"unidadMedidaId": und, "factor": "1", "esBase": true}}}
	for k, v := range datos {
		alta[k] = v
	}
	p := llamar("POST", "/catalogo/productos", "", alta, http.StatusCreated)
	id, ruta := p["id"].(string), "/catalogo/productos/"+p["id"].(string)
	unidad := p["unidades"].([]any)[0].(obj)["id"].(string)

	// Sin movimientos: Inventario responde y el cambio se guarda.
	datos["controlaLotes"] = true
	llamar("PUT", ruta, "1", datos, http.StatusOK)
	datos["controlaLotes"] = false
	llamar("PUT", ruta, "2", datos, http.StatusOK)

	est := encenderInventario(t)
	for lim := time.Now().Add(20 * time.Second); !enInventario[bool](t, "SELECT EXISTS (SELECT 1 FROM r_productos WHERE id = $1 AND version = 3)", id); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(lim) {
			t.Fatal("el producto no llegó a la réplica de Inventario")
		}
	}
	mover := func(tipo, motivo string) {
		t.Helper()
		llamar("POST", "/inventario/movimientos", "", obj{
			"tipo": tipo, "establecimientoId": est, "motivoCodigo": motivo,
			"lineas": []obj{{"productoId": id, "productoUnidadId": unidad, "cantidad": "5"}},
		}, http.StatusCreated)
	}
	mover("INGRESO_LIBRE", "STOCK_INICIAL")

	datos["controlaLotes"] = true
	err := llamar("PUT", ruta, "3", datos, http.StatusUnprocessableEntity)
	if b, _ := json.Marshal(err); !strings.Contains(string(b), "existencias o movimientos en Inventario") {
		t.Errorf("rechazo = %s", b)
	}
	// Sin stock, pero con historia: tampoco.
	mover("RETIRO", "MERMA")
	llamar("PUT", ruta, "3", datos, http.StatusUnprocessableEntity)

	for _, r := range []string{ruta, "/catalogo/categorias/" + cat, "/catalogo/unidades-medida/" + und} {
		llamar("POST", r+"/desactivar", "", nil, http.StatusNoContent)
	}
}

// encenderInventario deja ACTIVO el inventario de B, lo restaura al terminar y
// devuelve un establecimiento activo.
func encenderInventario(t *testing.T) string {
	t.Helper()
	on, estado := enInventario[bool](t, "SELECT modulo_on FROM estado_tenant"), enInventario[string](t, "SELECT estado FROM estado_tenant")
	poner := func(on bool, estado string) {
		enInventario[bool](t, "UPDATE estado_tenant SET modulo_on = $1, estado = $2 RETURNING true", on, estado)
	}
	poner(true, "ACTIVO")
	t.Cleanup(func() { poner(on, estado) })
	return enInventario[string](t, "SELECT id::text FROM r_establecimientos WHERE activo ORDER BY id LIMIT 1")
}

// enInventario corre una consulta de una fila en la base de Inventario, con la
// empresa B fijada (RLS).
func enInventario[T any](t *testing.T, consulta string, args ...any) (v T) {
	t.Helper()
	u, err := url.Parse(dsn(t, "app"))
	if err != nil {
		t.Fatal(err)
	}
	u.User, u.Path = url.UserPassword("inventario_app", env(t, "SV_PG_INVENTARIO_APP_PASSWORD", "")), "inventario"
	// Sin el contexto de la prueba: la limpieza conecta cuando ya terminó.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", kc.TenantB.String()); err != nil {
			return err
		}
		return tx.QueryRow(ctx, consulta, args...).Scan(&v)
	}); err != nil {
		t.Fatalf("inventario: %v", err)
	}
	return v
}
