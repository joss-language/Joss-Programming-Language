package ir_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func TestSelfHostedProjectModuleParses(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "..", "..", "std", "compiler", "project.joss"))
	if err != nil {
		t.Fatal(err)
	}
	p := parser.NewParser(parser.NewLexer(string(raw)))
	program := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("self-hosted project.joss parser errors: %v", p.Errors())
	}
	if len(program.Statements) != 1 {
		t.Fatalf("expected 1 class in project.joss, got %d", len(program.Statements))
	}
	if !strings.Contains(string(raw), "class CompilerProject") {
		t.Fatalf("self-hosted project.joss missing class CompilerProject")
	}
}
