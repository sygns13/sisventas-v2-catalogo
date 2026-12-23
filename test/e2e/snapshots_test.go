//go:build e2e

package e2e_test

// catalogo snapshots (04-catalogo T9, P-CAT-09) dentro del contenedor del
// servicio, con la sesión platform-admin por device grant (sv-orgctl) que la
// prueba aprueba como un navegador: encola el CatalogoSnapshot de la empresa B
// y el relay lo publica. Un usuario de empresa sale con 1 y un tenant
// inexistente con 3. Requiere la imagen del servicio al día (`task up`).

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

func TestE2E_Snapshots(t *testing.T) {
	dominio := env(t, "SV_DOMINIO", "sisventas.localhost")
	c := cliente(t)
	idp := kc.Nuevo(t, "https://auth."+dominio+"/realms/sisventas", c)

	// B necesita algún maestro para ser un tenant de Catálogo (201 o, si ya está, 422).
	if r := pedir(t, c, http.MethodPost, "https://app."+dominio+"/api/"+svc+"/categorias", map[string]string{
		"Authorization": "Bearer " + idp.Token(t, kc.AdminB), "Content-Type": "application/json", "Idempotency-Key": uuid.NewString(),
	}, `{"nombre": "e2e snapshots"}`); r.estado != http.StatusCreated && r.estado != http.StatusUnprocessableEntity {
		t.Fatalf("POST /categorias = %d %s", r.estado, r.cuerpo)
	}
	contar := func() (total, pendientes int) {
		t.Helper()
		enTenantB(t.Context(), t, func(tx pgx.Tx) error {
			return tx.QueryRow(t.Context(), `SELECT count(*), count(*) FILTER (WHERE publicado_en IS NULL)
			    FROM outbox WHERE tenant_id = $1 AND tipo LIKE '%.CatalogoSnapshot.v1'`, kc.TenantB).Scan(&total, &pendientes)
		})
		return total, pendientes
	}
	comando := func(email, pass string, secreto *string, tenant string) (int, string) {
		t.Helper()
		return kc.EjecutarConDispositivo(t, idp.AprobarDispositivo(t, email, pass, secreto),
			"docker", "exec", "sisventas-v2-"+svc+"-1", "/"+svc, "snapshots", "-tenant", tenant)
	}
	antes, _ := contar()

	// Un usuario de empresa no puede.
	var sinUso, secreto string
	if codigo, out := comando(kc.AdminB, idp.Preparar(t, kc.AdminB), &sinUso, kc.TenantB.String()); codigo != 1 ||
		!strings.Contains(out, "platform-admin") {
		t.Fatalf("usuario de empresa: código %d\n%s", codigo, out)
	}
	if n, _ := contar(); n != antes {
		t.Fatalf("sin sesión de plataforma se encolaron %d eventos", n-antes)
	}

	pass := idp.Preparar(t, kc.Plataforma)
	codigo, out := comando(kc.Plataforma, pass, &secreto, kc.TenantB.String())
	if codigo != 0 || !strings.Contains(out, "eventos encolados: 1") {
		t.Fatalf("snapshots: código %d\n%s", codigo, out)
	}
	var total, pendientes int
	for range 40 {
		if total, pendientes = contar(); total == antes+1 && pendientes == 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if total != antes+1 || pendientes != 0 {
		t.Fatalf("CatalogoSnapshot de B: %d nuevos (quiero 1), %d sin publicar", total-antes, pendientes)
	}

	kc.EsperarOtroTOTP()
	if codigo, out := comando(kc.Plataforma, pass, &secreto, uuid.NewString()); codigo != 3 {
		t.Fatalf("tenant inexistente: código %d\n%s", codigo, out)
	}
}
