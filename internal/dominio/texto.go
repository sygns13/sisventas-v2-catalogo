package dominio

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// requerido valida un texto obligatorio (ya recortado) de hasta maxRunas.
// Los caracteres de control se rechazan (PostgreSQL no guarda U+0000).
func requerido(errs Errores, campo, v string, maxRunas int) {
	switch {
	case v == "":
		errs.Agregar(campo, "Es obligatorio.")
	case utf8.RuneCountInString(v) > maxRunas:
		errs.Agregar(campo, "Supera el máximo de caracteres.")
	case strings.ContainsFunc(v, unicode.IsControl):
		errs.Agregar(campo, "Tiene caracteres no permitidos.")
	}
}
