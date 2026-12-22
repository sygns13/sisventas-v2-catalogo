-- Esquema de Catálogo (04-catalogo design §2; ADR-005, ADR-012, ADR-013).
-- Las tablas de plataforma (outbox, inbox, idempotencia, plataforma.habilitar_rls) las
-- aplica antes datos.Migrate desde libs-go (historial aparte).
-- El rol _app recibe DML en todas las tablas por los privilegios por defecto del owner:
-- al final se recortan los catálogos SUNAT (solo lectura) y la auditoría (solo alta).
-- Las FK entre tablas del tenant incluyen tenant_id: no se puede referenciar una fila de
-- otra empresa (como 03-organizacion R182).

-- +goose Up

-- Extensiones "trusted": las crea el owner de la database.
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS unaccent;
CREATE EXTENSION IF NOT EXISTS btree_gist;

-- unaccent() es STABLE (depende del diccionario): con el diccionario fijo se puede usar en
-- la columna generada productos.busqueda.
-- +goose StatementBegin
CREATE FUNCTION unaccent_inmutable(texto text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
AS $fn$ SELECT public.unaccent('public.unaccent'::regdictionary, texto) $fn$;
-- +goose StatementEnd

-- ---------------------------------------------------------------- catálogos SUNAT globales
-- Sin tenant_id ni RLS. Datos: contratos/catalogos (copia en catalogos/), migración 00002.
CREATE TABLE unidades_sunat (                               -- catálogo 03 (UN/ECE Rec. 20 Rev. 13)
  codigo        text PRIMARY KEY CHECK (codigo ~ '^[0-9A-Z]{2,3}$'),
  descripcion   text NOT NULL,
  nombre_fuente text,                                       -- NULL si solo está en la guía SUNAT
  estado_fuente text CHECK (estado_fuente IN ('+', 'D', 'X')),   -- literal; NULL = vigente
  origen        text NOT NULL CHECK (origen IN ('REC20', 'GUIA_SUNAT')),
  activo        boolean NOT NULL                            -- los que se ofrecen (CAT-R8)
);
CREATE TABLE afectaciones_igv (                             -- catálogo 07
  codigo           text PRIMARY KEY CHECK (codigo ~ '^[0-9]{2}$'),
  descripcion      text NOT NULL,
  tributo          text NOT NULL,                           -- catálogo 05; el oneroso si admite dos
  tributo_gratuito text,                                    -- 17 y 40: 9996 si la operación es gratuita
  gratuita         boolean NOT NULL                         -- siempre gratuita
);

-- ---------------------------------------------------------------- maestros
CREATE TABLE categorias (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL,
  nombre          text NOT NULL,
  activo          boolean NOT NULL DEFAULT true,
  version         integer NOT NULL DEFAULT 1,               -- concurrencia optimista (ETag)
  legacy_id       integer,
  creado_en       timestamptz NOT NULL DEFAULT now(),
  actualizado_en  timestamptz NOT NULL DEFAULT now(),
  creado_por      text,
  actualizado_por text,
  UNIQUE (tenant_id, id),                                   -- destino de FK compuestas
  UNIQUE (tenant_id, legacy_id)
);
CREATE UNIQUE INDEX categorias_nombre ON categorias (tenant_id, lower(nombre));                 -- L3
SELECT plataforma.habilitar_rls('categorias');

CREATE TABLE marcas (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL,
  nombre          text NOT NULL,
  activo          boolean NOT NULL DEFAULT true,
  version         integer NOT NULL DEFAULT 1,
  legacy_id       integer,
  creado_en       timestamptz NOT NULL DEFAULT now(),
  actualizado_en  timestamptz NOT NULL DEFAULT now(),
  creado_por      text,
  actualizado_por text,
  UNIQUE (tenant_id, id),
  UNIQUE (tenant_id, legacy_id)
);
CREATE UNIQUE INDEX marcas_nombre ON marcas (tenant_id, lower(nombre));                         -- L3
SELECT plataforma.habilitar_rls('marcas');

CREATE TABLE presentaciones (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL,
  nombre          text NOT NULL,
  activo          boolean NOT NULL DEFAULT true,
  version         integer NOT NULL DEFAULT 1,
  legacy_id       integer,
  creado_en       timestamptz NOT NULL DEFAULT now(),
  actualizado_en  timestamptz NOT NULL DEFAULT now(),
  creado_por      text,
  actualizado_por text,
  UNIQUE (tenant_id, id),
  UNIQUE (tenant_id, legacy_id)
);
CREATE UNIQUE INDEX presentaciones_nombre ON presentaciones (tenant_id, lower(nombre));         -- L3
SELECT plataforma.habilitar_rls('presentaciones');

CREATE TABLE unidades_medida (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL,
  nombre          text NOT NULL,
  abreviatura     text NOT NULL,
  codigo_sunat    text NOT NULL REFERENCES unidades_sunat (codigo),   -- CAT-R8 (que esté activo: T4)
  factor_sugerido numeric(18,6) CHECK (factor_sugerido > 0),
  activo          boolean NOT NULL DEFAULT true,
  version         integer NOT NULL DEFAULT 1,
  legacy_id       integer,
  creado_en       timestamptz NOT NULL DEFAULT now(),
  actualizado_en  timestamptz NOT NULL DEFAULT now(),
  creado_por      text,
  actualizado_por text,
  UNIQUE (tenant_id, id),
  UNIQUE (tenant_id, legacy_id)
);
CREATE UNIQUE INDEX unidades_medida_nombre ON unidades_medida (tenant_id, lower(nombre));       -- L3
CREATE UNIQUE INDEX unidades_medida_abreviatura ON unidades_medida (tenant_id, lower(abreviatura));
SELECT plataforma.habilitar_rls('unidades_medida');

-- ---------------------------------------------------------------- productos
CREATE TABLE productos (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL,
  codigo                text NOT NULL,
  nombre                text NOT NULL,
  descripcion           text,
  tipo_item             text NOT NULL DEFAULT 'BIEN' CHECK (tipo_item IN ('BIEN', 'SERVICIO')),   -- CAT-R9
  categoria_id          uuid NOT NULL,
  marca_id              uuid,
  presentacion_id       uuid,
  afectacion_igv        text NOT NULL REFERENCES afectaciones_igv (codigo),                       -- CAT-R8
  codigo_tasa           text,                               -- P-IGV-01 (NULL = predeterminada)
  isc_sistema           text,                               -- P-SUN-22
  isc_tasa              numeric(9,6),
  isc_monto             numeric(18,6),
  icbper                boolean NOT NULL DEFAULT false,
  codigo_producto_sunat text,                               -- catálogo 25 (opcional)
  controla_lotes        boolean NOT NULL DEFAULT false,
  stock_minimo          numeric(18,6),                      -- se publica para Inventario
  ubicacion             text,                               -- ídem
  activo                boolean NOT NULL DEFAULT true,
  version               integer NOT NULL DEFAULT 1,
  legacy_id             integer,
  creado_en             timestamptz NOT NULL DEFAULT now(),
  actualizado_en        timestamptz NOT NULL DEFAULT now(),
  creado_por            text,
  actualizado_por       text,
  busqueda              tsvector NOT NULL
    GENERATED ALWAYS AS (to_tsvector('simple'::regconfig, unaccent_inmutable(codigo || ' ' || nombre))) STORED,
  UNIQUE (tenant_id, id),
  UNIQUE (tenant_id, legacy_id),
  FOREIGN KEY (tenant_id, categoria_id) REFERENCES categorias (tenant_id, id),
  FOREIGN KEY (tenant_id, marca_id) REFERENCES marcas (tenant_id, id),
  FOREIGN KEY (tenant_id, presentacion_id) REFERENCES presentaciones (tenant_id, id)
);
CREATE UNIQUE INDEX productos_codigo ON productos (tenant_id, lower(codigo));                   -- CAT-R1
CREATE UNIQUE INDEX productos_combinacion
  ON productos (tenant_id, lower(nombre), categoria_id, marca_id, presentacion_id) NULLS NOT DISTINCT;   -- CAT-R2
CREATE INDEX productos_categoria ON productos (tenant_id, categoria_id);                        -- FK y CAT-R6
CREATE INDEX productos_marca ON productos (tenant_id, marca_id);
CREATE INDEX productos_presentacion ON productos (tenant_id, presentacion_id);
CREATE INDEX productos_busqueda ON productos USING gin (busqueda);
CREATE INDEX productos_nombre_trgm ON productos USING gin (nombre gin_trgm_ops);
SELECT plataforma.habilitar_rls('productos');

CREATE TABLE producto_unidades (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL,
  producto_id      uuid NOT NULL,
  unidad_medida_id uuid NOT NULL,
  factor           numeric(18,6) NOT NULL CHECK (factor > 0),
  es_base          boolean NOT NULL DEFAULT false,
  codigo_barras    text,
  activo           boolean NOT NULL DEFAULT true,
  version          integer NOT NULL DEFAULT 1,
  legacy_id        integer,
  UNIQUE (producto_id, unidad_medida_id),
  UNIQUE (tenant_id, legacy_id),
  CHECK (NOT es_base OR factor = 1),
  FOREIGN KEY (tenant_id, producto_id) REFERENCES productos (tenant_id, id),
  FOREIGN KEY (tenant_id, unidad_medida_id) REFERENCES unidades_medida (tenant_id, id)
);
CREATE UNIQUE INDEX una_base_por_producto ON producto_unidades (producto_id) WHERE es_base;     -- CAT-R3
CREATE UNIQUE INDEX codigo_barras_tenant ON producto_unidades (tenant_id, lower(codigo_barras))
  WHERE codigo_barras IS NOT NULL;                                                              -- CAT-R1
CREATE INDEX producto_unidades_unidad ON producto_unidades (tenant_id, unidad_medida_id);       -- FK y CAT-R6
SELECT plataforma.habilitar_rls('producto_unidades');

-- ---------------------------------------------------------------- réplicas de Organización (T5)
CREATE TABLE modulos_tenant (
  tenant_id  uuid PRIMARY KEY,
  inventario boolean NOT NULL,
  version    integer NOT NULL
);
SELECT plataforma.habilitar_rls('modulos_tenant');

CREATE TABLE tasas_tenant (
  tenant_id uuid NOT NULL,
  nombre    text NOT NULL,
  PRIMARY KEY (tenant_id, nombre)
);
SELECT plataforma.habilitar_rls('tasas_tenant');

-- ---------------------------------------------------------------- auditoría (design §5.1): solo alta
CREATE TABLE auditoria_catalogo (
  id         uuid PRIMARY KEY,
  tenant_id  uuid NOT NULL,
  actor      text NOT NULL,
  accion     text NOT NULL,
  entidad    text NOT NULL,
  entidad_id text NOT NULL,
  antes      jsonb,
  despues    jsonb,
  trace_id   text,
  creado_en  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX auditoria_catalogo_entidad ON auditoria_catalogo (tenant_id, entidad, entidad_id, creado_en);
SELECT plataforma.habilitar_rls('auditoria_catalogo');

-- ---------------------------------------------------------------- privilegios
-- +goose StatementBegin
DO $$
DECLARE
  app text := current_database() || '_app';
BEGIN
  EXECUTE format('REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON unidades_sunat, afectaciones_igv FROM %I', app);
  EXECUTE format('REVOKE UPDATE, DELETE, TRUNCATE ON auditoria_catalogo FROM %I', app);
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE auditoria_catalogo;
DROP TABLE tasas_tenant;
DROP TABLE modulos_tenant;
DROP TABLE producto_unidades;
DROP TABLE productos;
DROP TABLE unidades_medida;
DROP TABLE presentaciones;
DROP TABLE marcas;
DROP TABLE categorias;
DROP TABLE afectaciones_igv;
DROP TABLE unidades_sunat;
DROP FUNCTION unaccent_inmutable(text);
DROP EXTENSION IF EXISTS btree_gist;
DROP EXTENSION IF EXISTS unaccent;
DROP EXTENSION IF EXISTS pg_trgm;
