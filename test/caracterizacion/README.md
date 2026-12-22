# Caracterización

Pruebas que comparan la v2 con los archivos dorados del legado (ADR-016), generados en el repo
`caracterizacion`. Se agregan en la tarea de caracterización de la spec del servicio.

- `golden/productos-venta-forma.json`: copia de `caracterizacion/golden/catalogo/` (escenario 10 de `04-catalogo` T1).
  La usa `test/integracion/venta_test.go`: `BuscarParaVenta` debe traer la misma información; lo que queda fuera está en
  su tabla `excluidos`, con el motivo. `TestDorados_IgualesACaracterizacion` la compara con el original si el repo está al lado.
