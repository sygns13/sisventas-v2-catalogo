-- Versión de la réplica de tasas (04-catalogo T5): TasasImpuestoActualizadas trae todas las tasas del
-- tenant y su aggregateversion; se guarda para descartar un evento antiguo (R82). modulos_tenant ya
-- tiene su versión. 0 = cargada desde OrganizacionSnapshot, que no trae la versión de las tasas:
-- cualquier evento la reemplaza.

-- +goose Up
CREATE TABLE tasas_tenant_version (
  tenant_id uuid PRIMARY KEY,
  version   integer NOT NULL CHECK (version >= 0)
);
SELECT plataforma.habilitar_rls('tasas_tenant_version');

-- +goose Down
DROP TABLE tasas_tenant_version;
