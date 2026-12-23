//go:build e2e

package e2e_test

// Flujo funcional de punta a punta (04-catalogo T9) con el token real del
// almacenero de B (semilla): login → crear categoría, unidad y producto (REST
// por Traefik) → buscarlo por código de barras en GraphQL. El subgrafo no
// tiene ruta en Traefik (solo lo consume el router, 13): la lectura va a
// http://catalogo:8080/graphql desde un contenedor en sv-internal, con el
// mismo token (R252), hasta 13 T3. Borra lo que crea (limpiarFlujoE2E). Lee
// además SV_IMG_BUSYBOX (versions.env) y SV_PG_CATALOGO_OWNER_PASSWORD.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"
)

// prefijoFlujo de los códigos y nombres que crea esta prueba.
const prefijoFlujo = "E2E-FLUJO-"

// graphql hace la consulta al subgrafo por la red interna (busybox wget en
// sv-internal; un estado distinto de 200 sale como error de wget). El token y
// la consulta van por el entorno, no en argv.
func graphql(t *testing.T, tok, consulta string, variables map[string]any, v any) {
	t.Helper()
	cuerpo, err := json.Marshal(map[string]any{"query": consulta, "variables": variables})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "--network", "sv-internal", "-e", "TOK", "-e", "Q",
		env(t, "SV_IMG_BUSYBOX", ""), "sh", "-c",
		`wget -q -O - -T 15 --header "Authorization: Bearer $TOK" --header "Content-Type: application/json" `+
			`--post-data "$Q" http://catalogo:8080/graphql`)
	cmd.Env = append(os.Environ(), "TOK="+tok, "Q="+string(cuerpo))
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("graphql: %v: %s", err, errb.String())
	}
	var res struct {
		Data   json.RawMessage   `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || len(res.Errors) > 0 {
		t.Fatalf("graphql: %s", out.String())
	}
	if err := json.Unmarshal(res.Data, v); err != nil {
		t.Fatalf("graphql: %v: %s", err, out.String())
	}
}

// enTenantB corre fn con el rol _owner y el tenant B fijado (RLS forzada
// también para el owner).
func enTenantB(ctx context.Context, t *testing.T, fn func(pgx.Tx) error) {
	t.Helper()
	tx, err := conectar(t, "owner").Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", kc.TenantB.String()); err != nil {
		t.Fatal(err)
	}
	if err := fn(tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

// limpiarFlujoE2E borra de B los productos, unidades y categorías con
// prefijoFlujo, también los de corridas abortadas. La auditoría y el outbox
// se quedan.
func limpiarFlujoE2E(ctx context.Context, t *testing.T) {
	t.Helper()
	enTenantB(ctx, t, func(tx pgx.Tx) error {
		for _, q := range []string{
			`DELETE FROM producto_unidades WHERE tenant_id = $1 AND producto_id IN
			   (SELECT id FROM productos WHERE tenant_id = $1 AND starts_with(codigo, $2))`,
			"DELETE FROM productos WHERE tenant_id = $1 AND starts_with(codigo, $2)",
			"DELETE FROM unidades_medida WHERE tenant_id = $1 AND starts_with(nombre, $2)",
			"DELETE FROM categorias WHERE tenant_id = $1 AND starts_with(nombre, $2)",
		} {
			if _, err := tx.Exec(ctx, q, kc.TenantB, prefijoFlujo); err != nil {
				return err
			}
		}
		return nil
	})
}

func TestE2E_Flujo(t *testing.T) {
	dominio := env(t, "SV_DOMINIO", "sisventas.localhost")
	base := "https://app." + dominio + "/api/" + svc
	c := cliente(t)
	limpiarFlujoE2E(t.Context(), t)
	// defer: en t.Cleanup el contexto de la prueba ya está cancelado.
	defer limpiarFlujoE2E(context.WithoutCancel(t.Context()), t)

	// 1. Login real (PKCE) del almacenero de B.
	tok := kc.Nuevo(t, "https://auth."+dominio+"/realms/sisventas", c).Token(t, kc.AlmacenB)
	type obj = map[string]any
	enviar := func(ruta string, cuerpo any, estado int) string {
		t.Helper()
		b := []byte{}
		if cuerpo != nil {
			var err error
			if b, err = json.Marshal(cuerpo); err != nil {
				t.Fatal(err)
			}
		}
		r := pedir(t, c, http.MethodPost, base+ruta, map[string]string{
			"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": uuid.NewString(),
		}, string(b))
		if r.estado != estado {
			t.Fatalf("POST %s = %d %s, se esperaba %d", ruta, r.estado, r.cuerpo, estado)
		}
		var m struct{ ID string }
		if len(r.cuerpo) > 0 {
			if err := json.Unmarshal(r.cuerpo, &m); err != nil {
				t.Fatal(err)
			}
		}
		return m.ID
	}

	// 2. Categoría, unidad de medida y producto por REST.
	sufijo := uuid.NewString()[:8]
	marca, barras := prefijoFlujo+sufijo, "775"+sufijo
	cat := enviar("/categorias", obj{"nombre": marca}, http.StatusCreated)
	und := enviar("/unidades-medida", obj{"nombre": marca, "abreviatura": "E" + sufijo, "codigoSunat": "NIU"}, http.StatusCreated)
	prod := enviar("/productos", obj{
		"codigo": marca, "nombre": "Producto " + marca, "categoriaId": cat, "afectacionIgv": "10",
		"unidades": []obj{{"unidadMedidaId": und, "factor": "1", "esBase": true, "codigoBarras": barras}},
	}, http.StatusCreated)

	// 3. El lector de código de barras (H-CAT-06), por GraphQL.
	const consulta = `query($codigo: String!, $otro: String!) {
	  hallado: productoPorCodigoBarras(codigo: $codigo) {
	    esBase codigoBarras unidadMedida { id codigoSunat }
	    producto { id codigo nombre activo categoria { id nombre } afectacionIgv { codigo } }
	  }
	  nadie: productoPorCodigoBarras(codigo: $otro) { id }
	}`
	type ref struct{ ID, Codigo, Nombre, CodigoSunat string }
	type unidad struct {
		EsBase       bool
		CodigoBarras string
		UnidadMedida ref
		Producto     struct {
			ID, Codigo, Nombre       string
			Activo                   bool
			Categoria, AfectacionIgv ref
		}
	}
	var leido struct{ Hallado, Nadie *unidad }
	graphql(t, tok, consulta, obj{"codigo": barras, "otro": barras + "0"}, &leido)
	quiero := unidad{EsBase: true, CodigoBarras: barras, UnidadMedida: ref{ID: und, CodigoSunat: "NIU"}}
	quiero.Producto.ID, quiero.Producto.Codigo, quiero.Producto.Nombre = prod, marca, "Producto "+marca
	quiero.Producto.Activo, quiero.Producto.Categoria = true, ref{ID: cat, Nombre: marca}
	quiero.Producto.AfectacionIgv = ref{Codigo: "10"}
	if leido.Hallado == nil || *leido.Hallado != quiero {
		t.Errorf("productoPorCodigoBarras = %+v, se esperaba %+v", leido.Hallado, quiero)
	}
	if leido.Nadie != nil {
		t.Errorf("un código que no existe devolvió %+v", leido.Nadie)
	}

	// 4. Dado de baja ya no se encuentra (y las réplicas de otros servicios quedan inactivas).
	for _, r := range []string{"/productos/" + prod, "/unidades-medida/" + und, "/categorias/" + cat} {
		enviar(r+"/desactivar", nil, http.StatusNoContent)
	}
	graphql(t, tok, consulta, obj{"codigo": barras, "otro": barras + "0"}, &leido)
	if leido.Hallado != nil {
		t.Errorf("un producto inactivo se encuentra por código de barras: %+v", leido.Hallado)
	}
}
