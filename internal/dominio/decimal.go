package dominio

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// Decimal ≥ 0 con hasta 12 enteros y 6 decimales (numeric(18,6), ADR-013),
// guardado en millonésimas: exacto, sin double.
type Decimal int64

// EscalaDecimal: decimales de Decimal.
const EscalaDecimal = 6

// ErrDecimal: el texto no cumple el formato Decimal del contrato.
var ErrDecimal = errors.New("decimal inválido")

var reDecimal = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,6})?$`)

// ParseDecimal lee el formato Decimal del contrato ("10", "0.5").
func ParseDecimal(s string) (Decimal, error) {
	if !reDecimal.MatchString(s) {
		return 0, ErrDecimal
	}
	entero, frac, _ := strings.Cut(s, ".")
	n, err := strconv.ParseInt(entero+frac+strings.Repeat("0", EscalaDecimal-len(frac)), 10, 64)
	if err != nil {
		return 0, ErrDecimal
	}
	return Decimal(n), nil
}

// String: forma canónica, sin ceros a la derecha ("10", "0.5").
func (d Decimal) String() string {
	s := strconv.FormatInt(int64(d), 10)
	if len(s) <= EscalaDecimal {
		s = strings.Repeat("0", EscalaDecimal+1-len(s)) + s
	}
	corte := len(s) - EscalaDecimal
	if frac := strings.TrimRight(s[corte:], "0"); frac != "" {
		return s[:corte] + "." + frac
	}
	return s[:corte]
}
