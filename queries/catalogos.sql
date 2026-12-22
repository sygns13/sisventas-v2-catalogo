-- Catálogos SUNAT globales (sin RLS; la app solo lee). Los usan las validaciones (T4, T5) y el subgrafo (T6).

-- name: ListarUnidadesSunat :many
-- activo NULL = todas.
SELECT codigo, descripcion, activo
  FROM unidades_sunat
 WHERE sqlc.narg('activo')::boolean IS NULL OR activo = sqlc.narg('activo')::boolean
 ORDER BY codigo;

-- name: ExisteUnidadSunatActiva :one
SELECT EXISTS (SELECT 1 FROM unidades_sunat WHERE codigo = $1 AND activo);

-- name: ListarAfectacionesIgv :many
SELECT codigo, descripcion, tributo, tributo_gratuito, gratuita FROM afectaciones_igv ORDER BY codigo;

-- name: ExisteAfectacionIgv :one
SELECT EXISTS (SELECT 1 FROM afectaciones_igv WHERE codigo = $1);
