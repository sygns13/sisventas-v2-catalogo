# Runbook — catalogo

Operación del servicio `catalogo` (04-catalogo T9). Spec: `.specs/04-catalogo/` (design §3 contratos, §4 eventos, §6
operación). Comandos en PowerShell (Windows) o bash (Linux/CI), desde la raíz de este repo, salvo que se diga otra cosa.
URLs locales: API `https://app.sisventas.localhost/api/catalogo`, Grafana `https://grafana.sisventas.localhost`.
Contenedor: `sisventas-v2-catalogo-1` (distroless, sin shell: solo `/catalogo …`).

- **Códigos de salida:** `task` devuelve 201 cuando falla un comando; `task -x …` devuelve el real (tabla de §2).
- **`<uuid>` de un tenant** (= `empresas.id` de Organización):
  `task -d ../plataforma db:psql SVC=organizacion ROL=plataforma -- -c "select id, ruc, razon_social from empresas order by razon_social"`.
- **SQL de un tenant** (RLS forzada: sin `app.tenant_id` no se ve ninguna fila). Solo lectura; los cambios van por la API:
  `task -d ../plataforma db:psql SVC=catalogo -- -c "select set_config('app.tenant_id','<uuid>',false)" -c "select codigo, nombre, activo, version from productos limit 20"`.

## 1. Levantar el servicio desde cero

Requisitos: Docker, `task` (go-task), `mkcert`, `git`, PowerShell 5.1+ o pwsh, Go 1.26 (para `task build/test/e2e`).

1. Repos hermanos en una misma carpeta (compose y Taskfiles usan rutas `../`):

   ```powershell
   mkdir sisventas-v2; cd sisventas-v2
   foreach ($r in 'plataforma','libs-go','identidad','ping','organizacion','catalogo') {
     git clone "https://github.com/sygns13/sisventas-v2-$r.git" $r
   }
   ```

   `ping` y `organizacion` hacen falta porque `plataforma/compose.servicios.yaml` incluye sus fragmentos. `contratos` solo
   para `task contratos:sync` y `catalogos:sync`.
2. `task -d ../plataforma setup` (una vez): `.env` con contraseñas al azar y certificado mkcert. Nada va a git. En Linux/CI
   basta `task -d ../plataforma env` y `task -d ../plataforma certs`.
3. En una máquina nueva, primero `task -d ../plataforma up` (crea las redes, R256). Luego
   `task -d ../plataforma up:catalogo`: infra, observabilidad, identidad y el servicio (espera `/health/ready`). Las
   migraciones corren al arrancar, con el rol `_owner`. Después de cambiar código: `task up`.
4. Opcional, para tener las réplicas de Organización (§4): `task -d ../plataforma up:organizacion`.
5. Semilla sintética para las e2e (idempotente): `task -d ../identidad k6 -- semilla.js`.
6. Verificar: `docker ps` muestra `sisventas-v2-catalogo-1 (healthy)` y `task e2e -- -run 'TestE2E$|TestE2E_Flujo$'` pasa.

e2e por nombre: `TestE2E` (borde y catálogos SUNAT), `TestE2E_Producto` (alta, CAT-R7 y eventos publicados),
`TestE2E_Flujo` (almacenero: categoría → unidad → producto → código de barras en GraphQL; la que corre la CI) y
`TestE2E_Snapshots` (§2; aprueba sola el *device grant*).

| Síntoma | Causa / solución |
|---|---|
| `falta plataforma/.env` | `task -d ../plataforma setup` (o `env`) |
| `network sv-internal declared as external, but could not be found` | Máquina nueva: `task -d ../plataforma up` y repetir |
| Linux: 404 o `tls: unrecognized name` por Traefik | Permisos del socket de Docker y de la llave TLS (R257): ver `../organizacion/RUNBOOK.md` §1 |
| El servicio no queda *healthy* | `/health/ready` exige BD, NATS y el JWKS del IdP: `task logs`; si falta el realm, `task -d ../identidad import` |
| Reinicia con `SV_INVENTARIO_DOBLE solo se admite con SV_ENV=local` | Fuera de local, dejar `SV_INVENTARIO_DOBLE` vacío (§3) |
| e2e: `falta almacen-b@b.test` | Semilla anterior a T9: repetir el paso 5 |
| e2e: `conectar como catalogo_*` | Puertos de PostgreSQL sin publicar: `SV_PUBLICAR_PUERTOS=1` en `../plataforma/.env` |

## 2. Snapshots (`CatalogoSnapshot`, ADR-015 §7)

Llevan el catálogo completo de un tenant (maestros y productos, en páginas) para que los consumidores reconstruyan su
réplica. Normalmente los piden ellos por gRPC (`SolicitarSnapshots`, `catalogo:9090`, solo cuentas de servicio), y
`migracion-datos` al terminar `task catalogo`. A mano, tras un incidente con un consumidor o una reparación de datos:

```powershell
task snapshots -- -tenant <uuid>       # uno o varios (-tenant repetible)
task snapshots                         # todos los tenants con maestros o con la réplica de módulos
```

Corre dentro del contenedor (`docker exec -it sisventas-v2-catalogo-1 /catalogo snapshots …`; en producción, así). Muestra
una URL y un código: abrirla en el navegador, iniciar sesión como **platform-admin** (TOTP) y aprobar.

| Salida | Significado | Qué hacer |
|---|---|---|
| 0 | `eventos encolados: N` (uno por página) | Nada: los publica el relay |
| 1 | Error (sesión, IdP, BD, argumentos) | Repetir es seguro: los consumidores descartan lo que no avanza de `version` |
| 3 | Un tenant no existe en Catálogo | No se encoló ninguno. Revisar el `<uuid>`; un tenant nuevo aparece al crear su primer maestro o al recibir sus módulos |

Comprobar que salieron (`pendientes` = 0 en segundos):

```powershell
task -d ../plataforma db:psql SVC=catalogo ROL=relay -- -c "select count(*) as pendientes, min(creado_en) as desde from outbox where publicado_en is null"
```

Si no baja: NATS caído o un subject sin stream. Ver `task logs` y `sv_outbox_errores_total{motivo}` (`lote`,
`sin_stream`); los streams se recrean con `task -d ../plataforma nats:streams`. No se pierde nada: el outbox conserva los
eventos y el relay sigue solo.

## 3. Inventario no responde (CAT-R7)

Cambiar "controla lotes", la unidad base o el factor de una unidad pregunta antes a Inventario (`07`). Sin respuesta en
`SV_INVENTARIO_TIMEOUT` (2 s) → **503 y no se guarda nada**; el usuario puede reintentar. El resto de Catálogo sigue
funcionando. Métrica: `catalogo_inventario_consulta_errores_total` (la serie no existe hasta el primer error).

| Configuración | Comportamiento |
|---|---|
| `SV_INVENTARIO_GRPC` + `SV_IDP_TOKEN_URL`, `SV_IDP_CLIENT_ID`, `SV_IDP_CLIENT_SECRET` | Consulta real. La cuenta `svc-catalogo` se crea en `07` T8 (R345) |
| `SV_INVENTARIO_DOBLE` = `sin-movimientos` (por defecto en local), `con-movimientos` o `caido` | Doble, solo con `SV_ENV=local`. Para probar: `$env:SV_INVENTARIO_DOBLE='caido'; task up` |
| Ninguna de las dos | Siempre 503 en esos cambios. Es lo correcto en producción mientras no exista `07` |

## 4. Réplicas de Organización y DLQ

El consumidor `catalogo-organizacion` (stream `ORGANIZACION`) mantiene `modulos_tenant` y `tasas_tenant`. Si un tenant no
tiene réplica o quedó atrasada (un `codigoTasa` válido da 422, por ejemplo):

1. Pedir su estado completo a Organización: `task -d ../organizacion snapshots -- -tenant <uuid>`.
2. Comprobar: SQL del tenant (arriba) sobre `modulos_tenant` y `tasas_tenant`. Las réplicas solo avanzan de `version`.

Un evento que falla 5 veces va a `sv.dlq.catalogo-organizacion` (stream `DLQ`, 90 días) y dispara la alerta "Eventos en la
DLQ". Para verlo, en `../plataforma` (bash; usa el usuario `admin` de NATS):

```bash
nats() { docker compose --env-file versions.env --env-file .env --profile infra --profile nats-init run --rm --no-deps -T --entrypoint nats nats-init "$@"; }
nats consumer info ORGANIZACION catalogo-organizacion        # pendientes y reentregas
nats stream get DLQ -S sv.dlq.catalogo-organizacion          # último mensaje; Sv-Dlq-Motivo dice por qué falló
```

Corregida la causa (normalmente, desplegar un arreglo), no hace falta reenviar el mensaje: el paso 1 deja la réplica al
día. Los eventos de Catálogo que fallan en otro servicio están en la DLQ de ese servicio y se reparan con §2.

## 5. Catálogos SUNAT 03 y 07

Los carga una migración y `_app` solo los lee: no se editan en la BD. Para una versión nueva: actualizar
`../contratos/catalogos` (fuente y fecha citadas), `task catalogos:sync` y pasar el cambio a una **migración nueva** (las
ya aplicadas no se modifican), con `task catalogos:verificar`. Si un código deja de estar activo, las unidades de medida
que ya lo usan no cambian; hay que asignarles otro por la API, lo que republica sus productos (R328).

`BX` y `PK` figuran como eliminados en la Rev. 13 de la Rec. 20: probarlos en SUNAT beta antes de producción (P-CAT-05).

## 6. Recargar la migración del legado (solo local, R18)

Desde `../migracion-datos` (detalle en su README): `task organizacion`, revisar `mapeos/unidades-sunat.csv` y
`task catalogo -- --verificar`. Es idempotente. Si cambiaron los `tenant_id` (tras su `task test:integracion`):
`task catalogo:vaciar` lista lo que borraría y `task catalogo:vaciar -- --si` lo borra. Borra el catálogo **completo** de
los tenants migrados, también lo creado a mano (R364).

## 7. Diagnóstico rápido

- Logs: `task logs` (los sigue) o `docker logs --since 5m sisventas-v2-catalogo-1`. JSON; con el `trace_id` se busca la
  traza en Grafana → Tempo.
- Salud: `docker inspect --format '{{.State.Health.Status}}' sisventas-v2-catalogo-1`.
- Quién cambió qué: tabla `auditoria_catalogo` (SQL del tenant): `actor`, `accion`, `entidad`, `antes`, `despues`.
- Métricas (Grafana → Explore → Prometheus, `service_name="catalogo"`):

| Métrica | Para qué |
|---|---|
| `catalogo_busqueda_duracion_seconds_*` (`tipo` = `texto`, `codigo_barras`) | CAT-NF1: p95 < 150 ms y < 30 ms con 10 000 productos. La búsqueda recorre los productos del tenant: medir de nuevo si uno pasa de 10 000 (design §7) |
| `sv_outbox_latencia_seconds_*` | CAT-NF3: evento publicado < 2 s p95 |
| `sv_outbox_errores_total`, `sv_eventos_dlq_total` | §2 y §4 |
| `catalogo_inventario_consulta_errores_total` | §3 |
| `http_server_request_duration_seconds_*`, `rpc_server_call_duration_seconds_*` | REST, GraphQL y gRPC |

- Errores esperables de la API: 412 (`If-Match` viejo: volver a leer), 422 (validación por campo; CAT-R6 dice cuántos
  productos usan el maestro), 503 (§3).
- GraphQL (sin ruta en Traefik hasta `13` T3): `POST http://catalogo:8080/graphql` desde `sv-internal` con un token de
  usuario, como `TestE2E_Flujo`.
