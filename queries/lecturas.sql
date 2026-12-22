-- Lecturas del subgrafo GraphQL (T6, H-CAT-05, H-CAT-06). Corren en datos.InTenantTx: RLS filtra por tenant.
-- Búsqueda: todas las palabras, en cualquier parte, sin distinguir mayúsculas ni tildes. (SELECT patrones_busqueda(…))
-- se evalúa una sola vez por consulta.

-- name: BuscarProductos :one
-- Una sola pasada por los productos del tenant: total e ids de la página, en orden. Orden: código o código de
-- barras exacto, código que empieza igual, nombre que empieza igual y el resto, por nombre. Sin texto, por nombre.
-- El código de barras cuenta entero y solo si su unidad de venta está activa.
WITH q AS MATERIALIZED (
  SELECT normalizar_busqueda(@texto::text) AS texto,
         (SELECT u.producto_id FROM producto_unidades u
           WHERE @texto::text <> '' AND lower(u.codigo_barras) = lower(@texto::text) AND u.activo) AS por_barras
), hallados AS MATERIALIZED (
  SELECT p.id, p.nombre,
         CASE WHEN q.texto = '' THEN 0
              WHEN p.id = q.por_barras OR normalizar_busqueda(p.codigo) = q.texto THEN 0
              WHEN starts_with(p.texto_busqueda, q.texto) THEN 1
              WHEN starts_with(normalizar_busqueda(p.nombre), q.texto) THEN 2
              ELSE 3 END AS rango
    FROM productos p, q
   WHERE (p.texto_busqueda LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
          OR p.id = (SELECT por_barras FROM q))
     AND (sqlc.narg('activo')::boolean IS NULL OR p.activo = sqlc.narg('activo')::boolean)
     AND (sqlc.narg('categoria_id')::uuid IS NULL OR p.categoria_id = sqlc.narg('categoria_id')::uuid)
     AND (sqlc.narg('marca_id')::uuid IS NULL OR p.marca_id = sqlc.narg('marca_id')::uuid)
)
SELECT (SELECT count(*) FROM hallados) AS total,
       ARRAY(SELECT h.id FROM hallados h ORDER BY h.rango, h.nombre, h.id LIMIT @limite::integer OFFSET @desde::bigint)::uuid[] AS ids;

-- name: UnidadesVentaPorIds :many
SELECT pu.producto_id, pu.id, pu.unidad_medida_id, u.nombre, u.abreviatura, u.codigo_sunat, pu.factor,
       pu.es_base, pu.codigo_barras, pu.activo
  FROM producto_unidades pu
  JOIN unidades_medida u ON u.id = pu.unidad_medida_id
 WHERE pu.id = ANY(@ids::uuid[]);

-- name: UnidadVentaPorCodigoBarras :many
-- Lector de código de barras (H-CAT-06): 0 o 1 fila (único por tenant, CAT-R1); solo unidad y producto activos.
SELECT pu.producto_id, pu.id, pu.unidad_medida_id, u.nombre, u.abreviatura, u.codigo_sunat, pu.factor,
       pu.es_base, pu.codigo_barras, pu.activo
  FROM producto_unidades pu
  JOIN unidades_medida u ON u.id = pu.unidad_medida_id
  JOIN productos p ON p.id = pu.producto_id
 WHERE lower(pu.codigo_barras) = lower(@codigo::text) AND pu.activo AND p.activo;

-- name: CategoriasPagina :many
SELECT id, nombre, activo, version
  FROM categorias
 WHERE normalizar_busqueda(nombre) LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
   AND (sqlc.narg('activo')::boolean IS NULL OR activo = sqlc.narg('activo')::boolean)
 ORDER BY nombre, id
 LIMIT @limite OFFSET @desde::bigint;

-- name: ContarCategorias :one
SELECT count(*)
  FROM categorias
 WHERE normalizar_busqueda(nombre) LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
   AND (sqlc.narg('activo')::boolean IS NULL OR activo = sqlc.narg('activo')::boolean);

-- name: CategoriasPorIds :many
SELECT id, nombre, activo, version FROM categorias WHERE id = ANY(@ids::uuid[]);

-- name: MarcasPagina :many
SELECT id, nombre, activo, version
  FROM marcas
 WHERE normalizar_busqueda(nombre) LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
   AND (sqlc.narg('activo')::boolean IS NULL OR activo = sqlc.narg('activo')::boolean)
 ORDER BY nombre, id
 LIMIT @limite OFFSET @desde::bigint;

-- name: ContarMarcas :one
SELECT count(*)
  FROM marcas
 WHERE normalizar_busqueda(nombre) LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
   AND (sqlc.narg('activo')::boolean IS NULL OR activo = sqlc.narg('activo')::boolean);

-- name: MarcasPorIds :many
SELECT id, nombre, activo, version FROM marcas WHERE id = ANY(@ids::uuid[]);

-- name: PresentacionesPagina :many
SELECT id, nombre, activo, version
  FROM presentaciones
 WHERE normalizar_busqueda(nombre) LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
   AND (sqlc.narg('activo')::boolean IS NULL OR activo = sqlc.narg('activo')::boolean)
 ORDER BY nombre, id
 LIMIT @limite OFFSET @desde::bigint;

-- name: ContarPresentaciones :one
SELECT count(*)
  FROM presentaciones
 WHERE normalizar_busqueda(nombre) LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
   AND (sqlc.narg('activo')::boolean IS NULL OR activo = sqlc.narg('activo')::boolean);

-- name: PresentacionesPorIds :many
SELECT id, nombre, activo, version FROM presentaciones WHERE id = ANY(@ids::uuid[]);

-- name: UnidadesMedidaPagina :many
SELECT id, nombre, abreviatura, codigo_sunat, factor_sugerido, activo, version
  FROM unidades_medida
 WHERE normalizar_busqueda(nombre || ' ' || abreviatura) LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
   AND (sqlc.narg('activo')::boolean IS NULL OR activo = sqlc.narg('activo')::boolean)
 ORDER BY nombre, id
 LIMIT @limite OFFSET @desde::bigint;

-- name: ContarUnidadesMedida :one
SELECT count(*)
  FROM unidades_medida
 WHERE normalizar_busqueda(nombre || ' ' || abreviatura) LIKE ALL ((SELECT patrones_busqueda(@palabras::text[]))::text[])
   AND (sqlc.narg('activo')::boolean IS NULL OR activo = sqlc.narg('activo')::boolean);

-- name: UnidadesMedidaPorIds :many
SELECT id, nombre, abreviatura, codigo_sunat, factor_sugerido, activo, version
  FROM unidades_medida
 WHERE id = ANY(@ids::uuid[]);
