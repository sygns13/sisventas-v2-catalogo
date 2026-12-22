package pg

import (
	"fmt"
	"math/big"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/sygns13/sisventas-v2-catalogo/internal/dominio"
)

func texto(s string) pgtype.Text { return pgtype.Text{String: s, Valid: true} }

func aTexto(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return texto(*s)
}

// aBool: nil = NULL (sin filtro).
func aBool(b *bool) pgtype.Bool {
	if b == nil {
		return pgtype.Bool{}
	}
	return pgtype.Bool{Bool: *b, Valid: true}
}

func aUUID(id *uuid.UUID) pgtype.UUID {
	if id == nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: *id, Valid: true}
}

func deTexto(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}

func deUUID(u pgtype.UUID) *uuid.UUID {
	if !u.Valid {
		return nil
	}
	id := uuid.UUID(u.Bytes)
	return &id
}

func aNumeric(d *dominio.Decimal) pgtype.Numeric {
	if d == nil {
		return pgtype.Numeric{}
	}
	return pgtype.Numeric{Int: big.NewInt(int64(*d)), Exp: -dominio.EscalaDecimal, Valid: true}
}

// deNumeric convierte sin pasar por float (ADR-013). Error si el valor no
// cabe en dominio.Decimal (las columnas son numeric con 6 decimales).
func deNumeric(n pgtype.Numeric) (*dominio.Decimal, error) {
	if !n.Valid {
		return nil, nil
	}
	exp := n.Exp + dominio.EscalaDecimal
	if n.NaN || n.InfinityModifier != pgtype.Finite || n.Int == nil || exp < 0 {
		return nil, fmt.Errorf("pg: numeric fuera de rango (exp %d)", n.Exp)
	}
	v := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(exp)), nil)
	if v.Mul(v, n.Int); !v.IsInt64() {
		return nil, fmt.Errorf("pg: numeric fuera de rango: %s", v)
	}
	d := dominio.Decimal(v.Int64())
	return &d, nil
}
