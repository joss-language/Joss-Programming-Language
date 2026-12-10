package analyzer

import (
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func analyzeStructSource(t *testing.T, source string) []string {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(source))
	program := p.ParseProgram()
	if errs := p.Errors(); len(errs) != 0 {
		t.Fatalf("parse errors: %v", errs)
	}
	diagnostics := Analyze([]SourceUnit{{Path: "struct_test.joss", Program: program}}, Environment{})
	codes := make([]string, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		codes = append(codes, diagnostic.Code)
	}
	return codes
}

func TestStructPointerFieldsRequireUnsafe(t *testing.T) {
	codes := analyzeStructSource(t, `struct Nodo { int valor, Nodo* siguiente }`)
	if !containsDiagnosticCode(codes, "JOSS-MEM-004") {
		t.Fatalf("expected JOSS-MEM-004, got %v", codes)
	}
}

func TestUnsafeStructAllowsPointerFields(t *testing.T) {
	codes := analyzeStructSource(t, `unsafe { struct Nodo { int valor, Nodo* siguiente } }`)
	if containsDiagnosticCode(codes, "JOSS-MEM-004") {
		t.Fatalf("unsafe struct unexpectedly rejected: %v", codes)
	}
}

func TestStructPointerFieldUseRequiresUnsafe(t *testing.T) {
	codes := analyzeStructSource(t, `
unsafe { struct Nodo { int valor, Nodo* siguiente } }
Nodo $n = new Nodo(1, null)
var $siguiente = $n->siguiente
`)
	if !containsDiagnosticCode(codes, "JOSS-MEM-004") {
		t.Fatalf("expected pointer field access to require unsafe, got %v", codes)
	}
}

func TestStructPointerFieldUseInsideUnsafe(t *testing.T) {
	codes := analyzeStructSource(t, `
unsafe { struct Nodo { int valor, Nodo* siguiente } }
unsafe {
    Nodo $n = new Nodo(1, null)
    var $siguiente = $n->siguiente
}
`)
	if containsDiagnosticCode(codes, "JOSS-MEM-004") {
		t.Fatalf("pointer field access inside unsafe was rejected: %v", codes)
	}
}

func TestStructRejectsRemovedDoubleAlias(t *testing.T) {
	codes := analyzeStructSource(t, `struct Producto { string nombre, double precio }`)
	if !containsDiagnosticCode(codes, "JOSS-TYPE-009") {
		t.Fatalf("expected JOSS-TYPE-009, got %v", codes)
	}
}

func containsDiagnosticCode(codes []string, want string) bool {
	for _, code := range codes {
		if code == want {
			return true
		}
	}
	return false
}
