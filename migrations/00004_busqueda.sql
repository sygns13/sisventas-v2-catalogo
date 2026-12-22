-- Búsqueda de productos (04-catalogo T6, H-CAT-06). Reemplaza la columna tsvector y los índices GIN de
-- 00001: con RLS, PostgreSQL no usa un índice cuyo operador no es leakproof (@@, LIKE y lower() no lo
-- son); primero filtra por tenant y luego recorre sus filas, así que los GIN solo encarecían las escrituras.
-- Con 10 000 productos por tenant el recorrido tarda pocos milisegundos (CAT-NF1, TestGraphQL_P95).

-- +goose Up
ALTER TABLE productos DROP COLUMN busqueda;            -- y con ella productos_busqueda
DROP INDEX productos_nombre_trgm;

-- Minúsculas y sin tildes. La misma función normaliza lo guardado y lo buscado.
-- +goose StatementBegin
CREATE FUNCTION normalizar_busqueda(texto text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
AS $fn$ SELECT lower(public.unaccent_inmutable(texto)) $fn$;
-- +goose StatementEnd

-- Un patrón LIKE "%palabra%" por palabra, con los comodines escapados. Sin palabras: '{}', y LIKE ALL da true.
-- +goose StatementBegin
CREATE FUNCTION patrones_busqueda(palabras text[]) RETURNS text[]
LANGUAGE sql IMMUTABLE PARALLEL SAFE
AS $fn$
  SELECT coalesce(array_agg('%' || regexp_replace(public.normalizar_busqueda(p), '([\\%_])', '\\\1', 'g') || '%'), '{}')
    FROM unnest(palabras) AS p
$fn$;
-- +goose StatementEnd

ALTER TABLE productos ADD COLUMN texto_busqueda text NOT NULL
  GENERATED ALWAYS AS (normalizar_busqueda(codigo || ' ' || nombre)) STORED;

-- +goose Down
ALTER TABLE productos DROP COLUMN texto_busqueda;
DROP FUNCTION patrones_busqueda(text[]);
DROP FUNCTION normalizar_busqueda(text);
ALTER TABLE productos ADD COLUMN busqueda tsvector NOT NULL
  GENERATED ALWAYS AS (to_tsvector('simple'::regconfig, unaccent_inmutable(codigo || ' ' || nombre))) STORED;
CREATE INDEX productos_busqueda ON productos USING gin (busqueda);
CREATE INDEX productos_nombre_trgm ON productos USING gin (nombre gin_trgm_ops);
