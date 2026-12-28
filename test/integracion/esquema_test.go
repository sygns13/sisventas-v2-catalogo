// Integración con PostgreSQL en Testcontainers (libs-go/testkit): esquema de
// Catálogo, RLS entre tenants, privilegios por rol, catálogos SUNAT,
// restricciones y reversibilidad de las migraciones (04-catalogo T2). Se
// omite con -short.
package integracion_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	"github.com/sygns13/sisventas-v2-catalogo/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-catalogo/migrations"
)

const (
	codFK    = "23503"
	codCheck = "23514"
)

// tablaTenant: tabla de negocio con tenant_id, cómo sembrar una fila y cómo
// modificarla.
type tablaTenant struct {
	nombre     string
	sembrar    string // ver sql()
	actualizar string // SET … (sin WHERE)
	soloAlta   bool   // auditoría: la app no puede UPDATE ni DELETE
}

// En orden de FK. {T} = tenant; {CAT}, {MAR}, {PRE}, {UNI}, {PRO} = ids por tenant.
var tablasTenant = []tablaTenant{
	{nombre: "categorias", actualizar: "nombre = 'X'",
		sembrar: `INSERT INTO categorias (id, tenant_id, nombre) VALUES ('{CAT}', '{T}', 'Útiles')`},
	{nombre: "marcas", actualizar: "nombre = 'X'",
		sembrar: `INSERT INTO marcas (id, tenant_id, nombre) VALUES ('{MAR}', '{T}', 'Atlas')`},
	{nombre: "presentaciones", actualizar: "nombre = 'X'",
		sembrar: `INSERT INTO presentaciones (id, tenant_id, nombre) VALUES ('{PRE}', '{T}', 'Caja')`},
	{nombre: "unidades_medida", actualizar: "nombre = 'X'",
		sembrar: `INSERT INTO unidades_medida (id, tenant_id, nombre, abreviatura, codigo_sunat) VALUES ('{UNI}', '{T}', 'Unidad', 'Und', 'NIU')`},
	{nombre: "productos", actualizar: "nombre = 'X'",
		sembrar: `INSERT INTO productos (id, tenant_id, codigo, nombre, categoria_id, afectacion_igv) VALUES ('{PRO}', '{T}', 'PAP-A4', 'Papel Fotográfico', '{CAT}', '10')`},
	{nombre: "producto_unidades", actualizar: "codigo_barras = 'X'",
		sembrar: `INSERT INTO producto_unidades (id, tenant_id, producto_id, unidad_medida_id, factor, es_base, codigo_barras)
		          VALUES (gen_random_uuid(), '{T}', '{PRO}', '{UNI}', 1, true, 'abc775')`},
	{nombre: "modulos_tenant", actualizar: "inventario = false",
		sembrar: `INSERT INTO modulos_tenant (tenant_id, inventario, version) VALUES ('{T}', true, 1)`},
	{nombre: "tasas_tenant", actualizar: "nombre = 'X'",
		sembrar: `INSERT INTO tasas_tenant (tenant_id, nombre) VALUES ('{T}', 'IGV 18 %')`},
	{nombre: "tasas_tenant_version", actualizar: "version = 9",
		sembrar: `INSERT INTO tasas_tenant_version (tenant_id, version) VALUES ('{T}', 1)`},
	{nombre: "auditoria_catalogo", actualizar: "actor = 'X'", soloAlta: true,
		sembrar: `INSERT INTO auditoria_catalogo (id, tenant_id, actor, accion, entidad, entidad_id) VALUES (gen_random_uuid(), '{T}', 'sub', 'CREAR', 'categoria', '{CAT}')`},
}

// id determinista de una entidad ("CAT", "PRO"…) de un tenant.
func id(t uuid.UUID, entidad string) string { return uuid.NewSHA1(t, []byte(entidad)).String() }

// sql reemplaza los marcadores con los ids del tenant (constantes de prueba).
func sql(tid uuid.UUID, s string) string {
	r := []string{"{T}", tid.String()}
	for _, e := range []string{"CAT", "MAR", "PRE", "UNI", "PRO"} {
		r = append(r, "{"+e+"}", id(tid, e))
	}
	return strings.NewReplacer(r...).Replace(s)
}

type entorno struct {
	bd  *testkit.BD
	app *pgxpool.Pool
}

func nuevoEntorno(t *testing.T) entorno {
	t.Helper()
	bd := testkit.Postgres(t).BD(t)
	bd.Migrar(t, migrations.FS)
	return entorno{bd: bd, app: testkit.Pool(t, bd.App)}
}

// enTenant ejecuta fn con la app (catalogo_app) en una tx del tenant.
func (e entorno) enTenant(ctx context.Context, tid uuid.UUID, fn func(tx pgx.Tx) error) error {
	return datos.InTenantTx(tenant.With(ctx, tid), e.app, fn)
}

// exec ejecuta una sentencia (con marcadores del tenant) y devuelve las filas afectadas.
func (e entorno) exec(ctx context.Context, tid uuid.UUID, s string, args ...any) (n int64, err error) {
	err = e.enTenant(ctx, tid, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sql(tid, s), args...)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// sembrar crea una fila por tabla para cada tenant, con el rol de la app.
func (e entorno) sembrar(t *testing.T, tenants ...uuid.UUID) {
	t.Helper()
	for _, tid := range tenants {
		for _, tb := range tablasTenant {
			if _, err := e.exec(t.Context(), tid, tb.sembrar); err != nil {
				t.Fatalf("sembrar %s (%s): %v", tb.nombre, tid, err)
			}
		}
	}
}

func esRLS(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == datos.CodigoSinPrivilegio && strings.Contains(pg.Message, "row-level security")
}

// RLS: el tenant A no ve ni modifica filas del tenant B en ninguna tabla.
func TestRLS_AislamientoEntreTenants(t *testing.T) {
	e := nuevoEntorno(t)
	tA, tB, tC := testkit.TenantA, testkit.TenantB, uuid.Must(uuid.NewV7())
	e.sembrar(t, tA, tB)
	ctx := t.Context()

	// contar devuelve el total visible para tid y cuántas no son suyas.
	contar := func(t *testing.T, tid uuid.UUID, tabla string) (total, ajenas int) {
		t.Helper()
		err := e.enTenant(ctx, tid, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*), count(*) FILTER (WHERE tenant_id <> $1) FROM "+tabla, tid).Scan(&total, &ajenas)
		})
		if err != nil {
			t.Fatal(err)
		}
		return total, ajenas
	}

	for _, tb := range tablasTenant {
		t.Run(tb.nombre, func(t *testing.T) {
			if total, ajenas := contar(t, tA, tb.nombre); total != 1 || ajenas != 0 {
				t.Fatalf("A ve %d filas (%d ajenas)", total, ajenas)
			}
			// Sin tenant en la sesión: cero filas.
			var n int
			if err := e.app.QueryRow(ctx, "SELECT count(*) FROM "+tb.nombre).Scan(&n); err != nil || n != 0 {
				t.Fatalf("sin tenant ve %d filas, err=%v", n, err)
			}
			// UPDATE y DELETE sobre las de B: 0 filas (o sin privilegio en la auditoría).
			for _, s := range []string{
				fmt.Sprintf("UPDATE %s SET %s WHERE tenant_id = $1", tb.nombre, tb.actualizar),
				fmt.Sprintf("DELETE FROM %s WHERE tenant_id = $1", tb.nombre),
			} {
				n, err := e.exec(ctx, tA, s, tB)
				if tb.soloAlta {
					if !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
						t.Fatalf("%s: se esperaba sin privilegio, fue %v", s, err)
					}
				} else if err != nil || n != 0 {
					t.Fatalf("%s: A modificó %d filas de B, err=%v", s, n, err)
				}
			}
			// INSERT con otro tenant_id: lo rechaza la política (WITH CHECK). Tenant C, sin
			// filas, para que no choque antes con un índice único.
			err := e.enTenant(ctx, tA, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, sql(tC, tb.sembrar))
				return err
			})
			if !esRLS(err) {
				t.Fatalf("INSERT con otro tenant: se esperaba violación de RLS, fue %v", err)
			}
			// La fila de B sigue ahí.
			if total, _ := contar(t, tB, tb.nombre); total != 1 {
				t.Fatalf("B tiene %d filas", total)
			}
		})
	}
}

// Toda tabla de public con tenant_id tiene RLS habilitada y forzada, y está
// en tablasTenant (o es de plataforma): una tabla nueva obliga a probarla.
func TestRLS_TodasLasTablasConTenant(t *testing.T) {
	e := nuevoEntorno(t)
	rows, err := e.app.Query(t.Context(), `
		SELECT c.relname::text, c.relrowsecurity AND c.relforcerowsecurity
		  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = 'public' AND c.relkind = 'r'
		   AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped)`)
	if err != nil {
		t.Fatal(err)
	}
	pendientes := map[string]bool{"outbox": true, "inbox": true, "idempotencia": true}
	for _, tb := range tablasTenant {
		pendientes[tb.nombre] = true
	}
	var nombre string
	var rls bool
	if _, err := pgx.ForEachRow(rows, []any{&nombre, &rls}, func() error {
		if !rls {
			t.Errorf("%s: sin RLS forzada", nombre)
		}
		if !pendientes[nombre] {
			t.Errorf("%s: tiene tenant_id y no está en tablasTenant", nombre)
		}
		delete(pendientes, nombre)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for n := range pendientes {
		t.Errorf("%s no aparece como tabla con tenant_id", n)
	}
}

// Catálogos SUNAT: contenido esperado; la app los lee pero no los escribe.
func TestCatalogosSunat(t *testing.T) {
	e := nuevoEntorno(t)
	ctx := t.Context()
	for tabla, esperado := range map[string]int{"unidades_sunat": 2117, "afectaciones_igv": 19} {
		var n int
		if err := e.app.QueryRow(ctx, "SELECT count(*) FROM "+tabla).Scan(&n); err != nil || n != esperado {
			t.Errorf("%s: %d filas (se esperan %d), err=%v", tabla, n, esperado, err)
		}
	}

	q := sqlc.New(e.app)
	activas, err := q.ListarUnidadesSunat(ctx, pgtype.Bool{Bool: true, Valid: true})
	if err != nil || len(activas) != 21 {
		t.Fatalf("unidades activas: %d, err=%v", len(activas), err)
	}
	for cod, want := range map[string]bool{"NIU": true, "BX": true, "PK": true, "KGM": true, "ZZ": true, "C62": false, "XXX": false} {
		if ok, err := q.ExisteUnidadSunatActiva(ctx, cod); err != nil || ok != want {
			t.Errorf("unidad %s activa = %v, err=%v", cod, ok, err)
		}
	}
	afectaciones, err := q.ListarAfectacionesIgv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var codigos []string
	for _, a := range afectaciones {
		codigos = append(codigos, a.Codigo)
		if a.Gratuita != (a.Tributo == "9996") {
			t.Errorf("%s: gratuita=%v con tributo %s", a.Codigo, a.Gratuita, a.Tributo)
		}
	}
	if want := strings.Fields("10 11 12 13 14 15 16 17 20 21 30 31 32 33 34 35 36 37 40"); !slices.Equal(codigos, want) {
		t.Errorf("catálogo 07 = %v", codigos)
	}
	if ok, err := q.ExisteAfectacionIgv(ctx, "18"); err != nil || ok {
		t.Errorf("afectación 18 existe=%v, err=%v", ok, err)
	}

	for _, tabla := range []string{"unidades_sunat", "afectaciones_igv"} {
		for _, s := range []string{
			"INSERT INTO " + tabla + " SELECT * FROM " + tabla + " LIMIT 1",
			"UPDATE " + tabla + " SET descripcion = descripcion",
			"DELETE FROM " + tabla,
			"TRUNCATE " + tabla + " CASCADE",
		} {
			if _, err := e.app.Exec(ctx, s); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
				t.Errorf("%s: se esperaba sin privilegio, fue %v", s, err)
			}
		}
	}
	if _, err := e.app.Exec(ctx, "ALTER TABLE productos ADD COLUMN x int"); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
		t.Errorf("app con DDL: %v", err)
	}
}

// Restricciones del modelo (segunda barrera de CAT-R1, R2, R3, R8, L3) y FK
// que no cruzan de empresa.
func TestRestricciones(t *testing.T) {
	e := nuevoEntorno(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	e.sembrar(t, tA, tB)
	ctx := t.Context()

	producto := `INSERT INTO productos (id, tenant_id, codigo, nombre, categoria_id, marca_id, afectacion_igv) VALUES (gen_random_uuid(), '{T}', %s)`
	unidad := `INSERT INTO producto_unidades (id, tenant_id, producto_id, unidad_medida_id, factor, es_base, codigo_barras) VALUES (gen_random_uuid(), '{T}', '{PRO}', %s)`
	medida := `INSERT INTO unidades_medida (id, tenant_id, nombre, abreviatura, codigo_sunat, factor_sugerido) VALUES (gen_random_uuid(), '{T}', %s)`
	if _, err := e.exec(ctx, tA, `INSERT INTO unidades_medida (id, tenant_id, nombre, abreviatura, codigo_sunat) VALUES ('{MAR}', '{T}', 'Caja', 'Cja', 'BX')`); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct{ nombre, sql, codigo string }{
		{"CAT-R1 código repetido (mayúsculas)", fmt.Sprintf(producto, `'pap-a4', 'Otro', '{CAT}', NULL, '10'`), datos.CodigoUnico},
		{"CAT-R1 código de barras repetido (mayúsculas)", fmt.Sprintf(unidad, `'{MAR}', 6, false, 'ABC775'`), datos.CodigoUnico},
		{"CAT-R2 misma combinación con marca y presentación NULL", fmt.Sprintf(producto, `'P2', 'PAPEL FOTOGRÁFICO', '{CAT}', NULL, '10'`), datos.CodigoUnico},
		{"CAT-R3 dos unidades base", fmt.Sprintf(unidad, `'{MAR}', 1, true, NULL`), datos.CodigoUnico},
		{"CAT-R3 base con factor distinto de 1", `UPDATE producto_unidades SET factor = 2`, codCheck},
		{"unidad repetida en el producto", fmt.Sprintf(unidad, `'{UNI}', 6, false, NULL`), datos.CodigoUnico},
		{"factor cero", fmt.Sprintf(unidad, `'{MAR}', 0, false, NULL`), codCheck},
		{"factor sugerido negativo", fmt.Sprintf(medida, `'Docena', 'Doc', 'NIU', -1`), codCheck},
		{"CAT-R8 unidad fuera del catálogo 03", fmt.Sprintf(medida, `'Docena', 'Doc', 'XXX', 12`), codFK},
		{"CAT-R8 afectación fuera del catálogo 07", fmt.Sprintf(producto, `'P3', 'Otro', '{CAT}', NULL, '18'`), codFK},
		{"precio sugerido sin ISC", `UPDATE productos SET isc_precio_sugerido = 4.5`, codCheck},
		{"precio sugerido en el sistema 01", `UPDATE productos SET isc_sistema = '01', isc_tasa = 10, isc_precio_sugerido = 4.5`, codCheck},
		{"precio sugerido 0", `UPDATE productos SET isc_sistema = '03', isc_tasa = 10, isc_precio_sugerido = 0`, codCheck},
		{"tipo de ítem desconocido", `UPDATE productos SET tipo_item = 'KIT'`, codCheck},
		{"L3 categoría repetida", `INSERT INTO categorias (id, tenant_id, nombre) VALUES (gen_random_uuid(), '{T}', 'ÚTILES')`, datos.CodigoUnico},
		{"L3 abreviatura repetida", fmt.Sprintf(medida, `'Otra', 'UND', 'NIU', NULL`), datos.CodigoUnico},
		{"categoría de otra empresa", fmt.Sprintf(producto, `'P4', 'Otro', '`+id(tB, "CAT")+`', NULL, '10'`), codFK},
		{"marca de otra empresa", fmt.Sprintf(producto, `'P5', 'Otro', '{CAT}', '`+id(tB, "MAR")+`', '10'`), codFK},
		{"unidad de medida de otra empresa", fmt.Sprintf(unidad, `'`+id(tB, "UNI")+`', 6, false, NULL`), codFK},
	} {
		t.Run(c.nombre, func(t *testing.T) {
			if _, err := e.exec(ctx, tA, c.sql); !datos.EsCodigo(err, c.codigo) {
				t.Fatalf("se esperaba %s, fue %v", c.codigo, err)
			}
		})
	}

	// Lo que sí se permite: mismo nombre con otra marca y varias unidades sin código de barras.
	for _, s := range []string{
		fmt.Sprintf(producto, `'P6', 'Papel Fotográfico', '{CAT}', '{MAR}', '10'`),
		fmt.Sprintf(unidad, `'{MAR}', 0.000001, false, NULL`),
	} {
		if _, err := e.exec(ctx, tA, s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

// La columna de búsqueda ignora tildes y mayúsculas, e incluye el código; los
// comodines de LIKE se buscan literales.
func TestBusqueda_ColumnaGenerada(t *testing.T) {
	e := nuevoEntorno(t)
	e.sembrar(t, testkit.TenantA)
	for consulta, want := range map[string]int{"fotografico": 1, "FOTOGRÁFICO": 1, "pap-a4": 1, "grafi": 1, "lapicero": 0, "%": 0, "_": 0, `\`: 0} {
		var n int
		err := e.enTenant(t.Context(), testkit.TenantA, func(tx pgx.Tx) error {
			return tx.QueryRow(t.Context(),
				"SELECT count(*) FROM productos WHERE texto_busqueda LIKE ALL ((SELECT patrones_busqueda(ARRAY[$1::text]))::text[])", consulta).Scan(&n)
		})
		if err != nil || n != want {
			t.Errorf("%q: %d productos (se esperan %d), err=%v", consulta, n, want, err)
		}
	}
}

// Las migraciones del servicio bajan hasta 0 y vuelven a subir (desarrollo),
// sin tocar las de plataforma.
func TestMigraciones_Reversibles(t *testing.T) {
	e := nuevoEntorno(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	if _, err := proveedor(t, e.bd.Owner).DownTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var propias, plataforma int
	if err := e.app.QueryRow(ctx, `SELECT count(*) FILTER (WHERE tablename NOT IN ('outbox', 'inbox', 'idempotencia')),
		count(*) FILTER (WHERE tablename = 'outbox') FROM pg_tables WHERE schemaname = 'public'`).Scan(&propias, &plataforma); err != nil ||
		propias != 0 || plataforma != 1 {
		t.Fatalf("tras bajar: %d tablas propias, outbox=%d, err=%v", propias, plataforma, err)
	}
	if err := datos.Migrate(ctx, e.bd.Owner, migrations.FS); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.app.QueryRow(ctx, "SELECT count(*) FROM unidades_sunat").Scan(&n); err != nil || n != 2117 {
		t.Fatalf("tras subir: %d unidades, err=%v", n, err)
	}
	// Los privilegios se restablecen al subir.
	if _, err := e.app.Exec(ctx, "DELETE FROM unidades_sunat"); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
		t.Fatalf("app borra catálogos tras re-migrar: %v", err)
	}
}

func proveedor(t *testing.T, dsn string) *goose.Provider {
	t.Helper()
	cc, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*cc)
	t.Cleanup(func() { _ = db.Close() })
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS,
		goose.WithTableName(datos.Esquema+".goose_db_version"), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
