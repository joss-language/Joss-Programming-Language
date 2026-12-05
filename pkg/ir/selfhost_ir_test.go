package ir_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func TestSelfHostedIRModuleHasCanonicalSurface(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "..", "..", "std", "compiler", "ir.joss")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	p := parser.NewParser(parser.NewLexer(string(source)))
	program := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("self-hosted IR parser errors: %v", p.Errors())
	}
	env := analyzer.NewEnvironment()
	env.Builtins["strval"] = analyzer.Callable{Name: "strval", Parameters: []analyzer.Parameter{{Name: "value", Type: typesystem.Type{Kind: typesystem.Mixed}}}, ReturnType: typesystem.Type{Kind: typesystem.String}}
	env.Builtins["array_push"] = analyzer.Callable{Name: "array_push", Parameters: []analyzer.Parameter{{Name: "value", Type: typesystem.Type{Kind: typesystem.Mixed}}, {Name: "item", Type: typesystem.Type{Kind: typesystem.Mixed}}}, ReturnType: typesystem.Type{Kind: typesystem.Mixed}}
	env.Builtins["in_array"] = analyzer.Callable{Name: "in_array", Parameters: []analyzer.Parameter{{Name: "needle", Type: typesystem.Type{Kind: typesystem.Mixed}}, {Name: "haystack", Type: typesystem.Type{Kind: typesystem.Mixed}}}, ReturnType: typesystem.Type{Kind: typesystem.Bool}}
	prepared := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "std/compiler/ir.joss", Program: program}}, env)
	if prepared.HasErrors() {
		t.Fatalf("self-hosted IR semantic errors: %v", prepared.Diagnostics)
	}

	want := []string{"IRInstruction", "IRBlock", "IRFunction", "IRProgram"}
	for _, name := range want {
		if _, ok := prepared.Classes()[name]; !ok {
			t.Fatalf("self-hosted IR is missing class %s", name)
		}
	}

	for _, method := range []string{"dump", "newTemp", "newBlock", "requireRuntime"} {
		if !strings.Contains(string(source), method) {
			t.Fatalf("self-hosted IR is missing method %s", method)
		}
	}
}
