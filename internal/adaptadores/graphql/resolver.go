package graphqlapi

import "github.com/sygns13/sisventas-v2-catalogo/internal/aplicacion"

// Resolver raíz del subgrafo (fuera de catalogo.resolvers.go: gqlgen
// reescribe ese archivo). Cada consulta y cada entidad verifica
// catalogo:leer (requirements §5.1); los campos cuelgan de ellas.
type Resolver struct {
	c *aplicacion.Consultas
}
