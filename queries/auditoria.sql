-- name: InsertarAuditoria :exec
-- Quién, cuándo, antes y después (R319). La app solo inserta.
INSERT INTO auditoria_catalogo (id, tenant_id, actor, accion, entidad, entidad_id, antes, despues, trace_id)
VALUES (@id, @tenant_id, @actor, @accion, @entidad, @entidad_id, @antes, @despues, @trace_id);
