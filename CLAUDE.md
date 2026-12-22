# CLAUDE.md — sisventas-v2/catalogo

Guía para Claude Code en este repo. Spec: [`../../.specs/04-catalogo/`](../../.specs/04-catalogo/) (requirements, design, tasks). Reglas generales y ADR: `../../.specs/README.md`, `../../.specs/adr/`. Generado desde `plataforma/templates/go-service` (01-plataforma T7).

## Qué es

Servicio Go `catalogo` de la v2, dueño de productos, unidades de venta, maestros (categorías, marcas, presentaciones, unidades de medida) y de los catálogos SUNAT 03 y 07. REST bajo `/api/catalogo` detrás de Traefik, PostgreSQL propio (database `catalogo`, RLS por tenant), eventos por outbox → NATS (stream `CATALOGO`). No es dueño de precios (`06`) ni de stock (`07`). Estado: T4 (maestros: categorías, marcas, presentaciones y unidades de medida por REST); productos en T5, GraphQL en T6, gRPC en T7.

## Comandos

Requisitos: Go 1.26, Docker, `task`; repos hermanos `../libs-go` (go.mod: `replace`) y `../plataforma` (`.env`, `versions.env`, stack local).

- `task build` — `go build ./...`
- `task test` — unitarias (`go test -short ./...`). **Una sola prueba:** `task test -- -run TestMigracionAlDia ./internal/catalogos` (o `go test -short -run TestRutas ./internal/adaptadores/http`).
- `task test:integracion` — todas, con PostgreSQL en Testcontainers (`test/integracion/esquema_test.go`: RLS A/B en cada tabla con `tenant_id`, privilegios de `_app`, catálogos SUNAT, restricciones CAT-R1/R2/R3/R8, búsqueda, migraciones que bajan y suben; una tabla nueva con `tenant_id` debe agregarse a `tablasTenant`). Una: `go test -count=1 -run TestRLS_AislamientoEntreTenants ./test/integracion`. `task test:race` — con `-race` en contenedor.
- `task catalogos:sync` — copia los catálogos 03 y 07 de `../contratos/catalogos` a `catalogos/` (con su parte del manifiesto) y regenera `migrations/00002_catalogos.sql`. `task catalogos:verificar` — copia contra su manifiesto, migración al día e igual a contratos (si está el repo).
- `task contratos:sync` — copia los JSON Schema de eventos de `../contratos/eventos` a `contratos/eventos/` con manifiesto; `task contratos:verificar` — copia contra su manifiesto e igual a contratos (si está el repo). La integración valida contra esta copia todo evento del outbox.
- `task lint` — golangci-lint en contenedor (`.golangci.yml`); `gofmt -l .`
- `task sqlc` — regenera `internal/adaptadores/pg/sqlc` desde `queries/*.sql` y `migrations/` (versionar el resultado).
- `task -d ../plataforma up:catalogo` — infra + observabilidad + identidad y el servicio sano. `task up` (este repo) solo reconstruye el servicio sobre un stack ya levantado. Logs: `task logs`.
- `task e2e` — por `https://app.sisventas.localhost/api/catalogo`: 401 sin token en el borde, token real (VendA) llega al servicio (404 RFC 9457 en una ruta inexistente; 403 al crear como vendedor) y catálogos cargados en la BD del stack. Requiere la semilla de usuarios (`task k6 -- semilla.js` en `../identidad`). T9 la amplía.
- `gitleaks detect` — escaneo de secretos.

## Arquitectura (hexagonal, 01-plataforma design §6)

- `cmd/catalogo/main.go`: wiring. Config `SV_*` (`config.Load`) y `SV_IDP_*` (`auth.Config`), `obs.Setup`, verificador JWT (`auth.NewVerifier`; `auth.Check` en `/health/ready`), `datos.Migrate` (rol `_owner`; primero las de plataforma de libs-go), pools `_app` (RLS) y `_relay` (outbox), conexión NATS del relay (la segunda, de consumidores, R86, llega en T5), `httpx` + `idem`, `eventos.RunRelay`. `catalogo salud` = healthcheck (distroless, sin shell).
- `internal/dominio`: entidades y reglas puras (sin E/S); `Decimal` = millonésimas en int64 (ADR-013, sin float). `internal/aplicacion`: casos de uso y puertos (`Repositorio.EnTx` → `Tx`), vistas JSON de REST, eventos y auditoría. Cada cambio audita y publica en la misma tx; activar o desactivar sin cambio no hace nada.
- Maestros (H-CAT-02): categoría, marca y presentación comparten caso de uso (`dominio.TipoMaestro`); la unidad de medida tiene el suyo. Al cambiar nombre, abreviatura o código SUNAT de una unidad se republican todos los productos que la usan (R328, R334), en lotes de 500. CAT-R6 en unidades cuenta solo unidades de venta activas (R333). **Orden de bloqueo: maestro antes que producto, productos por id**; T5 debe leer los maestros `FOR SHARE` antes de bloquear o insertar el producto.
- `internal/adaptadores/http` (paquete `httpapi`): rutas chi, errores RFC 9457 (`problem`). Auth (02-identidad T6, ADR-019): `Opciones.Autenticacion` = `auth.HTTPMiddleware` (obligatorio; valida el JWT aunque la petición no venga por Traefik) + `RequiereEmpresa` (platform-admin y cuentas de servicio sin tenant → 403); el tenant sale del token (`tenant.From`), nunca de `X-Tenant-Id`. Permisos por endpoint: `auth.Require("recurso:accion")` con la política de `internal/permisos/politica.yaml` (`catalogo:leer`, `catalogo:editar`). Pruebas: `libs-go/auth/testkit` (IdP falso + `Suite`). `pg`: puertos con `datos.InTenantTx` + sqlc + `eventos.EnqueueLote` en la misma tx; los índices únicos son la segunda barrera (`indicesUnicos` → 422 por campo). `nats`: consumidores (`eventos.Consume`, inbox + efecto en una tx; DLQ `sv.dlq.<durable>`). `grpc`, `graphql`: vacíos hasta que la spec los pida.
- `migrations/*.sql` (goose, embebidas; las de plataforma `outbox`/`inbox`/`idempotencia` vienen de libs-go con historial aparte): `00001_catalogo.sql` = design §2 (`pg_trgm`, `unaccent` envuelta en `unaccent_inmutable()`, `btree_gist`; RLS con `plataforma.habilitar_rls` en toda tabla con `tenant_id`; FK compuestas `(tenant_id, x_id)`: no se referencia una fila de otra empresa; únicos con `lower()` como índices; `auditoria_catalogo` solo alta; `_app` solo lee los catálogos SUNAT). `00002_catalogos.sql` = **generada** por `task catalogos:sync` (no editar); una versión nueva de un catálogo va en una migración nueva. Todas tienen `Down` (`TestMigraciones_Reversibles`).
- `catalogos/`: copia versionada de `contratos/catalogos` (R180): SUNAT 03 (UN/ECE Rec. 20 Rev. 13, 2 117 códigos, 21 activos) y 07 (19 códigos, Anexo 8 del 2026-11-25). La FK a `unidades_sunat` no mira `activo`: que el código esté activo (CAT-R8) lo valida el caso de uso (`ExisteUnidadSunatActiva`, T4). `BX`, `PK` y otros figuran como eliminados en la Rev. 13: probarlos en SUNAT beta antes de producción (P-CAT-05). `internal/catalogos` + `cmd/catalogos`: copia, verificación y generación del SQL.
- `compose.catalogo.yaml`: fragmento incluido por `plataforma/compose.servicios.yaml` (labels de Traefik con `sv-ratelimit@file,sv-forwardauth@file`, en ese orden: `task borde:verificar` en plataforma, R143/R144; redes `sv-edge`/`sv-internal`, DSN y NATS desde `plataforma/.env`, `SV_IDP_ISSUER` público y `SV_IDP_JWKS_URL` interno).
- `Dockerfile`: multi-stage → distroless `nonroot`; libs-go entra como contexto adicional (`--build-context libs-go=../libs-go`).

## Reglas de oro

- No modificar nada fuera de `sisventas-v2/`. El legado (`Angular-Frontend`, `Java-Backend`, `bd`) es solo lectura.
- Sin secretos en git: `.env`, certificados y llaves en `.gitignore`; `gitleaks detect` limpio. No copiar secretos del legado.
- E/S no bloqueante, deadlines y cancelación (ADR-007): todo recibe `ctx` y lo respeta. Multiempresa: tenant del token + RLS (ADR-005); nunca filtrar por un tenant del cuerpo.
- Efectos entre servicios solo por outbox → NATS; consumidores idempotentes (ADR-015).
- Si una decisión no está en la spec o en una ADR aceptada: detenerse y preguntar.
- Rama principal `master`. Una tarea de `tasks.md` = una rama `tarea/<spec>-<Tn>` = un PR. Commits convencionales. Sin merge sin revisión del usuario.
- Al terminar una tarea: marcar la casilla en `.specs/<spec>/tasks.md`, actualizar `trazabilidad.md`/`preguntas.md` si corresponde y este archivo si cambian comandos o convenciones.
