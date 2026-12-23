# sisventas-v2 · catalogo

Servicio Go dueño de qué se vende y en qué unidades (spec `04-catalogo`): productos, unidades de venta, categorías,
marcas, presentaciones, unidades de medida y catálogos SUNAT 03 y 07. Precios: `06`; stock: `07`.
Generado desde `plataforma/templates/go-service`.

```
task -d ../plataforma up:catalogo   # infra + identidad + servicio
task test                           # unitarias
task test:integracion               # esquema, RLS, REST, GraphQL, gRPC, p95 de búsqueda, federación y snapshot (Testcontainers)
task e2e                            # contra el stack (requiere la semilla: task -d ../identidad k6 -- semilla.js)
task snapshots                      # encola CatalogoSnapshot (sesión platform-admin)
task contratos:sync                 # copia de ../contratos: eventos, SDL de GraphQL y proto
task gql:gen / gql:componer         # regenera el subgrafo / compone el supergrafo de prueba
task catalogos:sync                 # copia ../contratos/catalogos y regenera la migración de datos
```

API: `https://app.sisventas.localhost/api/catalogo` (contrato en `contratos/openapi/catalogo.v1.yaml`, T3).
Lecturas: subgrafo GraphQL en `POST /graphql`, solo para el router (`contratos/graphql/catalogo.graphql`).
gRPC interno: `catalogo:9090` en `sv-internal`, solo cuentas de servicio (`contratos/proto/sv/catalogo/v1`): productos y
`CatalogoSnapshot` para reconstruir réplicas.
Operación: [RUNBOOK.md](RUNBOOK.md). Guía de desarrollo: [CLAUDE.md](CLAUDE.md). CI: la e2e con el compose completo corre
solo en `master` (o a mano con *Run workflow*).
