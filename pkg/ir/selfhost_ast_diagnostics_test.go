package ir_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func TestSelfHostedASTAndDiagnosticsModulesParse(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		file    string
		classes []string
	}{
		{"diagnostics.joss", []string{"CompilerDiagnostic", "DiagnosticBag"}},
		{"ast.joss", []string{"ASTParam", "ASTNode", "ASTExpr", "ASTStmt", "ASTFuncDecl", "ASTClassDecl", "ASTProgram"}},
		{"typesystem.joss", []string{"CompilerTypeSystem"}},
		{"analyzer.joss", []string{"PreparedSymbol", "PreparedProgram", "CompilerAnalyzer"}},
	}
	for _, tc := range cases {
		raw, readErr := os.ReadFile(filepath.Join(root, "..", "..", "std", "compiler", tc.file))
		if readErr != nil {
			t.Fatal(readErr)
		}
		p := parser.NewParser(parser.NewLexer(string(raw)))
		program := p.ParseProgram()
		if len(p.Errors()) > 0 {
			t.Fatalf("self-hosted %s parser errors: %v", tc.file, p.Errors())
		}
		if len(program.Statements) != len(tc.classes) {
			t.Fatalf("expected %d classes in %s, got %d", len(tc.classes), tc.file, len(program.Statements))
		}
		text := string(raw)
		for _, cls := range tc.classes {
			if !strings.Contains(text, "class "+cls) {
				t.Fatalf("self-hosted %s missing class %s", tc.file, cls)
			}
		}
	}
}
