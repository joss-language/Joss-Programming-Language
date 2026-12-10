package ir_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func TestSelfHostedNativeModuleParses(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(root, "..", "..", "std", "compiler", "native.joss"))
	if err != nil {
		t.Fatal(err)
	}
	p := parser.NewParser(parser.NewLexer(string(source)))
	program := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("self-hosted native parser errors: %v", p.Errors())
	}
	if len(program.Statements) != 5 {
		t.Fatalf("expected native image, codegen and three container classes, got %d statements", len(program.Statements))
	}
}
