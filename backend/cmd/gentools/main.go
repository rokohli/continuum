package main

import (
	"fmt"
	"os"
	"path/filepath"

	"continuum/internal/tools"
)

func main() {
	outPath := filepath.Join("..", "frontend", "app", "tool-specs.generated.ts")
	if err := os.WriteFile(outPath, []byte(tools.RenderTypeScriptSpec()), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "write %s: %v\n", outPath, err)
		os.Exit(1)
	}
}
