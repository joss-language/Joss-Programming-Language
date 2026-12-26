package std_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/formatter"
	"github.com/jossecurity/joss/pkg/linter"
	"github.com/jossecurity/joss/std"
)

// TestStdlib_OfficialLinterAndChecker uses the language's official linter (pkg/linter)
// and official formatter (pkg/formatter) to verify that all code in std/
// strictly complies with Joss canonical syntax, rules, and semantic integrity.
func TestStdlib_OfficialLinterAndChecker(t *testing.T) {
	stdDir, err := filepath.Abs(".")
	if err != nil {
		t.Fatalf("No se pudo obtener la ruta de std: %v", err)
	}

	// 1. Verificación oficial de formateo canónico
	unformatted, err := formatter.FormatDirectory(stdDir, false, true)
	if err != nil {
		t.Fatalf("Error en verificación oficial de formato: %v", err)
	}
	if len(unformatted) > 0 {
		pinnedPrefix := filepath.Join(stdDir, "compiler", "native") + string(filepath.Separator)
		for _, f := range unformatted {
			// Pinned Phase 5.2 bootstrap seed sources cannot be reformatted without breaking JOSS-SEED-002.
			if strings.HasPrefix(f, pinnedPrefix) {
				continue
			}
			t.Errorf("[Oficial Formatter] El archivo %s no cumple con el formato canónico.", f)
		}
	}

	// 2. Verificación oficial con Linter y Análisis Semántico
	l := linter.NewLinter()
	errorCount := 0
	for _, unit := range std.GetStdlibUnits() {
		// Only embedded modules are trusted stdlib, irrespective of the checkout path.
		relative := strings.TrimSuffix(strings.TrimPrefix(unit.Path, "<std/"), ">")
		data, err := os.ReadFile(filepath.Join(stdDir, filepath.FromSlash(relative)))
		if err != nil {
			t.Fatalf("Error leyendo %s: %v", unit.Path, err)
		}
		issues, err := l.LintSource(unit.Path, string(data))
		if err != nil {
			t.Fatalf("Error ejecutando el linter sobre %s: %v", unit.Path, err)
		}
		for _, issue := range issues {
			if issue.Severity == diagnostics.SeverityError {
				t.Errorf("[Oficial Linter] %s", issue.String())
				errorCount++
			}
		}
	}

	if errorCount > 0 {
		t.Fatalf("Se encontraron %d errores reportados por el linter oficial en std/", errorCount)
	}
}

// TestStdlib_AllUnitsSemanticIntegrity verifies that all standard library units
// are loaded, parsed, and semantically verified with zero compiler errors.
func TestStdlib_AllUnitsSemanticIntegrity(t *testing.T) {
	units := std.GetStdlibUnits()
	if len(units) == 0 {
		t.Fatalf("GetStdlibUnits() devolvió 0 unidades")
	}

	for _, u := range units {
		if u.Program == nil {
			t.Errorf("La unidad %s no generó un AST válido", u.Path)
		}
	}
}
