// Package nats tiene los consumidores de eventos del servicio (ADR-015): cada
// uno es un eventos.Handler que corre en la transacción de la inbox, con el
// tenant del evento fijado (RLS).
package nats
