package dominio

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	msgObligatorio   = "Es obligatorio."
	msgLargo         = "Supera el máximo de caracteres."
	msgCaracteres    = "Tiene caracteres no permitidos."
	msgOpcionVacia   = "No puede estar vacío; omítalo o envíe null."
	msgPositivo      = "Debe ser un número mayor que 0, con hasta 12 enteros y 6 decimales."
	msgNoNegativo    = "Debe ser un número mayor o igual que 0, con hasta 12 enteros y 6 decimales."
	sinLimiteDeLargo = 0
)

// requerido valida un texto obligatorio (ya recortado) de hasta maxRunas.
// Los caracteres de control se rechazan (PostgreSQL no guarda U+0000).
func requerido(errs Errores, campo, v string, maxRunas int) {
	if v == "" {
		errs.Agregar(campo, msgObligatorio)
		return
	}
	formato(errs, campo, v, maxRunas, unicode.IsControl)
}

// formato valida el largo (sinLimiteDeLargo = no se mira) y los caracteres.
func formato(errs Errores, campo, v string, maxRunas int, prohibido func(rune) bool) {
	switch {
	case maxRunas != sinLimiteDeLargo && utf8.RuneCountInString(v) > maxRunas:
		errs.Agregar(campo, msgLargo)
	case strings.ContainsFunc(v, prohibido):
		errs.Agregar(campo, msgCaracteres)
	}
}

// controlSalvoSaltos: caracteres de control que no admite un texto de varias líneas.
func controlSalvoSaltos(r rune) bool {
	return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
}

// recortar un texto opcional.
func recortar(v *string) *string {
	if v == nil {
		return nil
	}
	return new(strings.TrimSpace(*v))
}

// recortarONulo: como recortar, pero vacío = no informado.
func recortarONulo(v *string) *string {
	if v = recortar(v); v != nil && *v == "" {
		return nil
	}
	return v
}

// opcional valida un texto opcional que, si viene, no puede estar vacío.
func opcional(errs Errores, campo string, v *string, maxRunas int) {
	switch {
	case v == nil:
	case *v == "":
		errs.Agregar(campo, msgOpcionVacia)
	default:
		formato(errs, campo, *v, maxRunas, unicode.IsControl)
	}
}
