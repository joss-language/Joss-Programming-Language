package ir_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func TestSelfHostedFrontendModuleParses(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(root, "..", "..", "std", "compiler", "frontend.joss"))
	if err != nil {
		t.Fatal(err)
	}
	p := parser.NewParser(parser.NewLexer(string(source)))
	program := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("self-hosted frontend parser errors: %v", p.Errors())
	}
	if len(program.Statements) != 1 {
		t.Fatalf("expected one frontend class, got %d statements", len(program.Statements))
	}
}
