-- gRPC interno y CatalogoSnapshot (H-CAT-07, design §3.2 y §4). Corren en una transacción REPEATABLE READ
-- del tenant (RLS filtra), salvo Tenants.

-- name: Tenants :many
-- Todos los tenants con catálogo o con la réplica de módulos (función SECURITY DEFINER, 00005).
SELECT catalogo_tenants()::uuid AS id;

-- name: TodasLasCategorias :many
SELECT id, nombre, activo, version FROM categorias ORDER BY id;

-- name: TodasLasMarcas :many
SELECT id, nombre, activo, version FROM marcas ORDER BY id;

-- name: TodasLasPresentaciones :many
SELECT id, nombre, activo, version FROM presentaciones ORDER BY id;

-- name: TodasLasUnidadesMedida :many
SELECT id, nombre, abreviatura, codigo_sunat, factor_sugerido, activo, version FROM unidades_medida ORDER BY id;

-- name: IdsDeProductosDesde :many
-- Página por clave: los que siguen a desde (uuid nulo = desde el principio), activos o no.
SELECT id FROM productos WHERE id > @desde ORDER BY id LIMIT @limite;
