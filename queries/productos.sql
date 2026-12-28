-- Productos y unidades de venta (H-CAT-01, H-CAT-03) y su republicación al cambiar una unidad de medida (R328).
-- Corren en datos.InTenantTx: RLS filtra por tenant.

-- name: ProductosDeUnidadParaActualizar :many
-- Todos los que la usan, también inactivos o con esa unidad de venta desactivada (R334). Bloquea en
-- orden de id: dos unidades que comparten productos no se interbloquean.
SELECT p.id
  FROM productos p
 WHERE EXISTS (SELECT 1 FROM producto_unidades pu WHERE pu.producto_id = p.id AND pu.unidad_medida_id = @unidad_medida_id)
 ORDER BY p.id
   FOR UPDATE;

-- name: SubirVersionProductos :execrows
UPDATE productos
   SET version = version + 1, actualizado_en = now(), actualizado_por = @actor
 WHERE id = ANY(@ids::uuid[]);

-- name: ProductosPorIds :many
SELECT id, codigo, nombre, descripcion, tipo_item, categoria_id, marca_id, presentacion_id, afectacion_igv,
       codigo_tasa, isc_sistema, isc_tasa, isc_monto, isc_precio_sugerido, icbper, codigo_producto_sunat,
       controla_lotes, stock_minimo, ubicacion, activo, version
  FROM productos
 WHERE id = ANY(@ids::uuid[])
 ORDER BY id;

-- name: UnidadesDeProductos :many
SELECT pu.producto_id, pu.id, pu.unidad_medida_id, u.nombre, u.abreviatura, u.codigo_sunat, pu.factor,
       pu.es_base, pu.codigo_barras, pu.activo
  FROM producto_unidades pu
  JOIN unidades_medida u ON u.id = pu.unidad_medida_id
 WHERE pu.producto_id = ANY(@ids::uuid[])
 ORDER BY pu.producto_id, pu.es_base DESC, pu.factor, pu.id;

-- name: BloquearProductosDelTenant :exec
-- Serializa los comandos de producto del tenant (candado de transacción). El código de un producto no
-- puede ser el código de barras de otro (CAT-R1) y ningún índice cubre dos tablas: sin el candado, dos
-- altas a la vez se cruzarían. Se toma antes que cualquier fila.
SELECT pg_advisory_xact_lock(hashtextextended('catalogo.productos:' || CAST(@tenant_id AS uuid)::text, 0));

-- name: ProductoBloqueado :one
SELECT id FROM productos WHERE id = @id FOR UPDATE;

-- name: CodigosEnUso :many
-- CAT-R1: cuáles de los códigos ya usa otro producto, como código o como código de barras, sin distinguir
-- mayúsculas; cuentan los inactivos. producto_id = el propio (uuid nulo en el alta).
SELECT c.codigo::text AS codigo
  FROM unnest(@codigos::text[]) AS c(codigo)
 WHERE EXISTS (SELECT 1 FROM productos p WHERE lower(p.codigo) = lower(c.codigo) AND p.id <> @producto_id)
    OR EXISTS (SELECT 1 FROM producto_unidades u
                WHERE lower(u.codigo_barras) = lower(c.codigo) AND u.producto_id <> @producto_id);

-- name: ExisteCombinacion :one
-- CAT-R2: sin marca o sin presentación también es una combinación.
SELECT EXISTS (
  SELECT 1 FROM productos p
   WHERE lower(p.nombre) = lower(@nombre::text)
     AND p.categoria_id = @categoria_id
     AND p.marca_id IS NOT DISTINCT FROM sqlc.narg('marca_id')::uuid
     AND p.presentacion_id IS NOT DISTINCT FROM sqlc.narg('presentacion_id')::uuid
     AND p.id <> @excluir);

-- name: InsertarProducto :exec
INSERT INTO productos (id, tenant_id, codigo, nombre, descripcion, tipo_item, categoria_id, marca_id, presentacion_id,
                       afectacion_igv, codigo_tasa, isc_sistema, isc_tasa, isc_monto, isc_precio_sugerido, icbper,
                       codigo_producto_sunat, controla_lotes, stock_minimo, ubicacion, activo, version, creado_por, actualizado_por)
VALUES (@id, @tenant_id, @codigo, @nombre, @descripcion, @tipo_item, @categoria_id, @marca_id, @presentacion_id,
        @afectacion_igv, @codigo_tasa, @isc_sistema, @isc_tasa, @isc_monto, @isc_precio_sugerido, @icbper,
        @codigo_producto_sunat, @controla_lotes, @stock_minimo, @ubicacion, @activo, @version, @actor, @actor);

-- name: ActualizarProducto :execrows
UPDATE productos
   SET codigo = @codigo, nombre = @nombre, descripcion = @descripcion, categoria_id = @categoria_id,
       marca_id = @marca_id, presentacion_id = @presentacion_id, afectacion_igv = @afectacion_igv,
       codigo_tasa = @codigo_tasa, isc_sistema = @isc_sistema, isc_tasa = @isc_tasa, isc_monto = @isc_monto,
       isc_precio_sugerido = @isc_precio_sugerido, icbper = @icbper, codigo_producto_sunat = @codigo_producto_sunat, controla_lotes = @controla_lotes,
       stock_minimo = @stock_minimo, ubicacion = @ubicacion, activo = @activo, version = @version,
       actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;

-- name: LiberarUnidadesVenta :exec
-- Primer paso al guardar cambios de unidades: suelta la base y los códigos de barras de las filas que
-- cambian, para poder pasarlos de una a otra (los índices únicos se comprueban fila a fila).
UPDATE producto_unidades SET es_base = false, codigo_barras = NULL WHERE id = ANY(@ids::uuid[]);

-- name: GuardarUnidadVenta :exec
-- Inserta o actualiza una unidad de venta por su id.
INSERT INTO producto_unidades (id, tenant_id, producto_id, unidad_medida_id, factor, es_base, codigo_barras, activo)
VALUES (@id, @tenant_id, @producto_id, @unidad_medida_id, @factor, @es_base, @codigo_barras, @activo)
ON CONFLICT (id) DO UPDATE
   SET factor = EXCLUDED.factor, es_base = EXCLUDED.es_base, codigo_barras = EXCLUDED.codigo_barras,
       activo = EXCLUDED.activo, version = producto_unidades.version + 1;
