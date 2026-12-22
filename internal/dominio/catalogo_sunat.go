package dominio

// UnidadSunat: código del catálogo 03. Activo = se ofrece (R314).
type UnidadSunat struct {
	Codigo      string
	Descripcion string
	Activo      bool
}

// AfectacionIgv: código del catálogo 07. Tributo es el oneroso si admite dos
// (R317).
type AfectacionIgv struct {
	Codigo          string
	Descripcion     string
	Tributo         string
	TributoGratuito *string
	Gratuita        bool
}
