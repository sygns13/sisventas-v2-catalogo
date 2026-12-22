-- Réplicas de Organización (H-CAT-04, CAT-R7): módulos y nombres de tasas del tenant. Las escriben los
-- consumidores (internal/adaptadores/nats) en la transacción de la inbox; solo avanzan de versión (R82).

-- name: InventarioEncendido :one
-- Sin réplica del tenant = encendido (el valor más estricto para CAT-R7).
SELECT COALESCE((SELECT m.inventario FROM modulos_tenant m), true)::boolean AS encendido;

-- name: ExisteTasa :one
SELECT EXISTS (SELECT 1 FROM tasas_tenant WHERE nombre = @nombre);

-- name: GuardarModulos :execrows
INSERT INTO modulos_tenant (tenant_id, inventario, version)
VALUES (@tenant_id, @inventario, @version)
ON CONFLICT (tenant_id) DO UPDATE
   SET inventario = EXCLUDED.inventario, version = EXCLUDED.version
 WHERE modulos_tenant.version < EXCLUDED.version;

-- name: AvanzarVersionTasas :execrows
-- 0 filas = lo guardado es igual o más nuevo: no se tocan las tasas. La versión 0 (snapshot) solo
-- reemplaza a otra 0.
INSERT INTO tasas_tenant_version (tenant_id, version)
VALUES (@tenant_id, @version)
ON CONFLICT (tenant_id) DO UPDATE
   SET version = EXCLUDED.version
 WHERE tasas_tenant_version.version < EXCLUDED.version
    OR (EXCLUDED.version = 0 AND tasas_tenant_version.version = 0);

-- name: BorrarTasas :exec
DELETE FROM tasas_tenant;

-- name: InsertarTasas :exec
INSERT INTO tasas_tenant (tenant_id, nombre)
SELECT @tenant_id::uuid, n FROM unnest(@nombres::text[]) AS n GROUP BY n;
