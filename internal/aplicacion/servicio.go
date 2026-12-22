package aplicacion

import (
	"fmt"

	"github.com/google/uuid"
)

// Servicio implementa los casos de uso de Catálogo. El tenant sale siempre
// del contexto (token, CAT-R4): lo aplica Repositorio.EnTx. actor es el sub
// del token (auditoría).
type Servicio struct {
	repo       Repositorio
	inventario Inventario
	nuevoID    func() (uuid.UUID, error)
}

// NuevoServicio crea el servicio.
func NuevoServicio(repo Repositorio, inventario Inventario) *Servicio {
	return &Servicio{repo: repo, inventario: inventario, nuevoID: uuid.NewV7}
}

func (s *Servicio) id() (uuid.UUID, error) {
	id, err := s.nuevoID()
	if err != nil {
		return uuid.Nil, fmt.Errorf("aplicacion: generar id: %w", err)
	}
	return id, nil
}

func accionEstado(activo bool) string {
	if activo {
		return AccionActivar
	}
	return AccionDesactivar
}
