# sisventas-v2 · catalogo

Servicio Go dueño de qué se vende y en qué unidades (spec `04-catalogo`): productos, unidades de venta, categorías,
marcas, presentaciones, unidades de medida y catálogos SUNAT 03 y 07. Precios: `06`; stock: `07`.
Generado desde `plataforma/templates/go-service`.

```
task -d ../plataforma up:catalogo   # infra + identidad + servicio
task test                           # unitarias
task test:integracion               # esquema, RLS, REST, GraphQL, p95 de búsqueda y federación (Testcontainers)
task e2e                            # borde (401), token real → servicio, catálogos cargados
task contratos:sync                 # copia de ../contratos: eventos, SDL de GraphQL y proto
task gql:gen / gql:componer         # regenera el subgrafo / compone el supergrafo de prueba
task catalogos:sync                 # copia ../contratos/catalogos y regenera la migración de datos
```

API: `https://app.sisventas.localhost/api/catalogo` (contrato en `contratos/openapi/catalogo.v1.yaml`, T3).
Lecturas: subgrafo GraphQL en `POST /graphql`, solo para el router (`contratos/graphql/catalogo.graphql`).
Guía de desarrollo: [CLAUDE.md](CLAUDE.md).
