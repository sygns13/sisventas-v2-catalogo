-- Lista de tenants para SolicitarSnapshots "todos" y para saber si uno existe (04-catalogo T7, design §3.2).
-- Catálogo no tiene tabla de empresas: un tenant es quien tiene maestros o la réplica de módulos. Los que
-- tienen productos también tienen categorías (categoria_id es obligatoria). RLS deja ver a catalogo_app
-- solo el tenant fijado: catalogo_tenants() corre como el owner (SECURITY DEFINER) y devuelve solo los ids.
-- EXECUTE solo para _app.

-- +goose Up

-- RLS está forzada también para el owner (00001): esta política le deja leer esas tablas (como dueño ya
-- podía desactivar RLS: no gana privilegios).
-- +goose StatementBegin
DO $$
DECLARE tabla text;
BEGIN
  FOREACH tabla IN ARRAY ARRAY['categorias', 'marcas', 'presentaciones', 'unidades_medida', 'modulos_tenant'] LOOP
    EXECUTE format('CREATE POLICY lectura_owner ON %I FOR SELECT TO %I USING (true)', tabla, current_user);
  END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION catalogo_tenants() RETURNS SETOF uuid
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, public
AS $fn$
  SELECT tenant_id FROM public.categorias
  UNION SELECT tenant_id FROM public.marcas
  UNION SELECT tenant_id FROM public.presentaciones
  UNION SELECT tenant_id FROM public.unidades_medida
  UNION SELECT tenant_id FROM public.modulos_tenant
  ORDER BY 1
$fn$;
-- +goose StatementEnd
REVOKE ALL ON FUNCTION catalogo_tenants() FROM PUBLIC;

-- +goose StatementBegin
DO $$
BEGIN
  EXECUTE format('GRANT EXECUTE ON FUNCTION catalogo_tenants() TO %I', current_database() || '_app');
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP FUNCTION catalogo_tenants();
DROP POLICY lectura_owner ON categorias;
DROP POLICY lectura_owner ON marcas;
DROP POLICY lectura_owner ON presentaciones;
DROP POLICY lectura_owner ON unidades_medida;
DROP POLICY lectura_owner ON modulos_tenant;
