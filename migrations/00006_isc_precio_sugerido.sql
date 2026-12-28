-- Precio de venta al público sugerido (04-catalogo T10; R504, R506): base del ISC del sistema 03, en soles por
-- unidad base, con ISC e IGV incluidos. NULL en el 03 = registrado antes de este campo: al crear y al modificar
-- lo exige el caso de uso (R507).

-- +goose Up
ALTER TABLE productos
  ADD COLUMN isc_precio_sugerido numeric(18,6),
  ADD CONSTRAINT productos_isc_precio_sugerido
    CHECK (isc_precio_sugerido IS NULL OR (isc_precio_sugerido > 0 AND isc_sistema IS NOT DISTINCT FROM '03'));

-- +goose Down
ALTER TABLE productos DROP COLUMN isc_precio_sugerido;
