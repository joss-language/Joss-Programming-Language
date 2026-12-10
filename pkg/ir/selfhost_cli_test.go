package ir_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func TestSelfHostedCLIAndRegallocModulesParse(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		file  string
		class string
		count int
	}{
		{"regalloc.joss", "RegisterAllocator", 2},
		{"cli.joss", "SelfHostedCLI", 1},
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
		if len(program.Statements) != tc.count {
			t.Fatalf("expected %d class(es) in %s, got %d", tc.count, tc.file, len(program.Statements))
		}
		if !strings.Contains(string(raw), "class "+tc.class) {
			t.Fatalf("self-hosted %s missing class %s", tc.file, tc.class)
		}
	}
}
