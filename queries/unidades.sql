-- Unidades de medida (H-CAT-02, CAT-R8). Corren en datos.InTenantTx: RLS filtra por tenant.

-- name: UnidadParaActualizar :one
SELECT id, nombre, abreviatura, codigo_sunat, factor_sugerido, activo, version
  FROM unidades_medida
 WHERE id = @id
   FOR UPDATE;

-- name: UnidadesDuplicadas :one
-- L3: sin distinguir mayúsculas; cuentan las inactivas. excluir = id propio al modificar.
SELECT EXISTS (SELECT 1 FROM unidades_medida u WHERE lower(u.nombre) = lower(@nombre::text) AND u.id <> @excluir) AS nombre,
       EXISTS (SELECT 1 FROM unidades_medida u WHERE lower(u.abreviatura) = lower(@abreviatura::text) AND u.id <> @excluir) AS abreviatura;

-- name: InsertarUnidad :exec
INSERT INTO unidades_medida (id, tenant_id, nombre, abreviatura, codigo_sunat, factor_sugerido, activo, version,
                             creado_por, actualizado_por)
VALUES (@id, @tenant_id, @nombre, @abreviatura, @codigo_sunat, @factor_sugerido, @activo, @version, @actor, @actor);

-- name: ActualizarUnidad :execrows
UPDATE unidades_medida
   SET nombre = @nombre, abreviatura = @abreviatura, codigo_sunat = @codigo_sunat, factor_sugerido = @factor_sugerido,
       activo = @activo, version = @version, actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;

-- name: ContarProductosActivosDeUnidad :one
-- CAT-R6: solo cuentan las unidades de venta activas de productos activos (R333).
SELECT count(*)
  FROM producto_unidades pu
  JOIN productos p ON p.id = pu.producto_id
 WHERE pu.unidad_medida_id = @id AND pu.activo AND p.activo;

-- name: UnidadesCompartidas :many
-- Unidades de medida de un producto, FOR SHARE y en orden de id (ver maestros.sql).
SELECT id, nombre, abreviatura, codigo_sunat, activo
  FROM unidades_medida
 WHERE id = ANY(@ids::uuid[])
 ORDER BY id
   FOR SHARE;
