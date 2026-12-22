-- Productos. T4: solo lo necesario para republicarlos al cambiar una unidad de medida (R328).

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
       codigo_tasa, isc_sistema, isc_tasa, isc_monto, icbper, codigo_producto_sunat, controla_lotes,
       stock_minimo, ubicacion, activo, version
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
