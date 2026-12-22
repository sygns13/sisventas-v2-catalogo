-- Categorías, marcas y presentaciones (H-CAT-02): mismas columnas, una consulta por tabla (sqlc no
-- parametriza tablas). Corren en datos.InTenantTx: RLS filtra por tenant.
-- XParaActualizar bloquea la fila (FOR UPDATE). XCompartida (al usarla en un producto) la lee con
-- FOR SHARE, antes de bloquear el producto; así no se cruza con su desactivación (CAT-R6).

-- name: CategoriaParaActualizar :one
SELECT id, nombre, activo, version FROM categorias WHERE id = @id FOR UPDATE;

-- name: ExisteCategoriaConNombre :one
-- L3: única sin distinguir mayúsculas; cuentan las inactivas. excluir = id propio al modificar.
SELECT EXISTS (SELECT 1 FROM categorias m WHERE lower(m.nombre) = lower(@nombre::text) AND m.id <> @excluir);

-- name: InsertarCategoria :exec
INSERT INTO categorias (id, tenant_id, nombre, activo, version, creado_por, actualizado_por)
VALUES (@id, @tenant_id, @nombre, @activo, @version, @actor, @actor);

-- name: ActualizarCategoria :execrows
UPDATE categorias
   SET nombre = @nombre, activo = @activo, version = @version, actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;

-- name: ContarProductosActivosDeCategoria :one
SELECT count(*) FROM productos WHERE categoria_id = @id AND activo;

-- name: MarcaParaActualizar :one
SELECT id, nombre, activo, version FROM marcas WHERE id = @id FOR UPDATE;

-- name: ExisteMarcaConNombre :one
-- L3: única sin distinguir mayúsculas; cuentan las inactivas. excluir = id propio al modificar.
SELECT EXISTS (SELECT 1 FROM marcas m WHERE lower(m.nombre) = lower(@nombre::text) AND m.id <> @excluir);

-- name: InsertarMarca :exec
INSERT INTO marcas (id, tenant_id, nombre, activo, version, creado_por, actualizado_por)
VALUES (@id, @tenant_id, @nombre, @activo, @version, @actor, @actor);

-- name: ActualizarMarca :execrows
UPDATE marcas
   SET nombre = @nombre, activo = @activo, version = @version, actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;

-- name: ContarProductosActivosDeMarca :one
SELECT count(*) FROM productos WHERE marca_id = @id AND activo;

-- name: PresentacionParaActualizar :one
SELECT id, nombre, activo, version FROM presentaciones WHERE id = @id FOR UPDATE;

-- name: ExistePresentacionConNombre :one
-- L3: única sin distinguir mayúsculas; cuentan las inactivas. excluir = id propio al modificar.
SELECT EXISTS (SELECT 1 FROM presentaciones m WHERE lower(m.nombre) = lower(@nombre::text) AND m.id <> @excluir);

-- name: InsertarPresentacion :exec
INSERT INTO presentaciones (id, tenant_id, nombre, activo, version, creado_por, actualizado_por)
VALUES (@id, @tenant_id, @nombre, @activo, @version, @actor, @actor);

-- name: ActualizarPresentacion :execrows
UPDATE presentaciones
   SET nombre = @nombre, activo = @activo, version = @version, actualizado_en = now(), actualizado_por = @actor
 WHERE id = @id;

-- name: ContarProductosActivosDePresentacion :one
SELECT count(*) FROM productos WHERE presentacion_id = @id AND activo;

-- name: CategoriaCompartida :one
SELECT activo FROM categorias WHERE id = @id FOR SHARE;

-- name: MarcaCompartida :one
SELECT activo FROM marcas WHERE id = @id FOR SHARE;

-- name: PresentacionCompartida :one
SELECT activo FROM presentaciones WHERE id = @id FOR SHARE;
