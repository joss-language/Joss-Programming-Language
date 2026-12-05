package ir_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func TestSelfHostedLexerModuleParses(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"token.joss", "lexer.joss"} {
		source, readErr := os.ReadFile(filepath.Join(root, "..", "..", "std", "compiler", name))
		if readErr != nil {
			t.Fatal(readErr)
		}
		p := parser.NewParser(parser.NewLexer(string(source)))
		program := p.ParseProgram()
		if len(p.Errors()) > 0 {
			t.Fatalf("self-hosted %s parser errors: %v", name, p.Errors())
		}
		if len(program.Statements) == 0 {
			t.Fatalf("self-hosted %s has no declarations", name)
		}
	}
}
