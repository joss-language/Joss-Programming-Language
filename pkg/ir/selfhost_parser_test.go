package ir_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func TestSelfHostedParserModuleParses(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(filepath.Join(root, "..", "..", "std", "compiler", "parser.joss"))
	if err != nil {
		t.Fatal(err)
	}
	p := parser.NewParser(parser.NewLexer(string(source)))
	program := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("self-hosted parser parser errors: %v", p.Errors())
	}
	if len(program.Statements) != 4 {
		t.Fatalf("expected 4 classes in parser.joss, got %d statements", len(program.Statements))
	}
	text := string(source)
	for _, name := range []string{"CompilerExpressionOp", "CompilerParsedFunc", "CompilerParsedClass", "CompilerParser"} {
		if !strings.Contains(text, "class "+name) {
			t.Fatalf("self-hosted parser is missing class %s", name)
		}
	}
}
