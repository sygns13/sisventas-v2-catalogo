// Package sintetico genera catálogos de prueba grandes (CAT-NF1: 10 000
// productos por tenant). Los datos son deterministas: el mismo n da los
// mismos textos y códigos.
package sintetico

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Tamaños fijos de los maestros.
const (
	Categorias     = 40
	Marcas         = 60
	Presentaciones = 12
	Unidades       = 3 // Unidad (base), Caja y Paquete
)

// Inactivos: los productos múltiplos de 21 están inactivos. Es primo relativo
// de la cantidad de palabras: ninguna queda solo en productos inactivos.
const Inactivos = 21

// Codigo del producto i (1…n).
func Codigo(i int) string { return fmt.Sprintf("SKU-%05d", i) }

// CodigoBarras de la unidad base del producto i.
func CodigoBarras(i int) string { return fmt.Sprintf("775%010d", i) }

// Palabras que aparecen en los nombres, con tildes y eñes.
var Palabras = []string{
	"Papel", "Lápiz", "Cuaderno", "Jabón", "Aceite", "Arroz", "Azúcar", "Café", "Leche", "Galleta",
	"Champú", "Detergente", "Pañal", "Atún", "Fideo", "Lejía", "Cartón", "Tijera", "Regla", "Plumón",
}

var calidades = []string{"clásico", "premium", "económico", "familiar", "escolar", "industrial", "orgánico"}

// Cargar inserta n productos con sus maestros en el tenant de la
// transacción (datos.InTenantTx, rol de la app). Todos tienen unidad base con
// código de barras; dos de cada tres, además, una caja; uno de cada tres, un
// paquete. Uno de cada Inactivos está inactivo, uno de cada 5 no tiene marca y uno de
// cada 4 no tiene presentación.
func Cargar(ctx context.Context, tx pgx.Tx, tenant uuid.UUID, n int) error {
	for _, s := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO categorias (id, tenant_id, nombre) SELECT gen_random_uuid(), $1, 'Categoría ' || lpad(g::text, 2, '0') FROM generate_series(1, $2::int) g`, []any{tenant, Categorias}},
		{`INSERT INTO marcas (id, tenant_id, nombre) SELECT gen_random_uuid(), $1, 'Marca ' || lpad(g::text, 2, '0') FROM generate_series(1, $2::int) g`, []any{tenant, Marcas}},
		{`INSERT INTO presentaciones (id, tenant_id, nombre) SELECT gen_random_uuid(), $1, 'Presentación ' || lpad(g::text, 2, '0') FROM generate_series(1, $2::int) g`, []any{tenant, Presentaciones}},
		{`INSERT INTO unidades_medida (id, tenant_id, nombre, abreviatura, codigo_sunat, factor_sugerido)
		  VALUES (gen_random_uuid(), $1, 'Unidad', 'UND', 'NIU', 1), (gen_random_uuid(), $1, 'Caja', 'CJ', 'BX', 12), (gen_random_uuid(), $1, 'Paquete', 'PQ', 'PK', 6)`, []any{tenant}},
		{`WITH c AS (SELECT array_agg(id ORDER BY nombre) ids FROM categorias),
		       m AS (SELECT array_agg(id ORDER BY nombre) ids FROM marcas),
		       p AS (SELECT array_agg(id ORDER BY nombre) ids FROM presentaciones)
		  INSERT INTO productos (id, tenant_id, codigo, nombre, categoria_id, marca_id, presentacion_id, afectacion_igv, stock_minimo, activo)
		  SELECT gen_random_uuid(), $1, 'SKU-' || lpad(g::text, 5, '0'),
		         ($3::text[])[1 + g % cardinality($3::text[])] || ' ' || ($4::text[])[1 + g % cardinality($4::text[])] || ' ' ||
		         (50 * (1 + g % 13)) || ' g lote ' || md5(g::text)::varchar(6),
		         c.ids[1 + g % cardinality(c.ids)],
		         CASE WHEN g % 5 <> 0 THEN m.ids[1 + g % cardinality(m.ids)] END,
		         CASE WHEN g % 4 <> 0 THEN p.ids[1 + g % cardinality(p.ids)] END,
		         (ARRAY['10', '20', '30'])[1 + g % 3], g % 50, g % $5::int <> 0
		    FROM generate_series(1, $2::int) g, c, m, p`, []any{tenant, n, Palabras, calidades, Inactivos}},
		{`INSERT INTO producto_unidades (id, tenant_id, producto_id, unidad_medida_id, factor, es_base, codigo_barras)
		  SELECT gen_random_uuid(), $1, p.id, u.id, u.factor_sugerido, u.abreviatura = 'UND',
		         CASE u.abreviatura WHEN 'UND' THEN '775' WHEN 'CJ' THEN '776' ELSE '777' END || lpad(right(p.codigo, 5), 10, '0')
		    FROM productos p JOIN unidades_medida u
		      ON u.abreviatura = 'UND' OR (u.abreviatura = 'CJ' AND right(p.codigo, 5)::int % 3 <> 0)
		         OR (u.abreviatura = 'PQ' AND right(p.codigo, 5)::int % 3 = 0)`, []any{tenant}},
	} {
		if _, err := tx.Exec(ctx, s.sql, s.args...); err != nil {
			return fmt.Errorf("sintetico: %w", err)
		}
	}
	return nil
}
