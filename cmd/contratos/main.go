// Comando contratos: copia los JSON Schema de eventos de Catálogo del repo
// contratos a este repo, con manifiesto SHA-256 (task contratos:sync).
//
//	go run ./cmd/contratos [-origen ../contratos/eventos] [-destino contratos/eventos]
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/sygns13/sisventas-v2-catalogo/internal/contratos"
)

func main() {
	origen := flag.String("origen", "../contratos/eventos", "esquemas de eventos del repo contratos")
	destino := flag.String("destino", "contratos/eventos", "copia versionada en este repo")
	flag.Parse()

	if err := contratos.Copiar(*origen, *destino); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	archivos, _ := contratos.Archivos(*destino)
	fmt.Printf("✔ copiados %d archivos de %s a %s\n", len(archivos), *origen, *destino)
}
