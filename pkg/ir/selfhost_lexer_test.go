package ir_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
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

func TestSelfHostedLexerMatchesCanonicalTokenTables(t *testing.T) {
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "..", "..", "std", "compiler", "lexer.joss"))
	if err != nil {
		t.Fatal(err)
	}
	source := string(raw)

	extractList := func(varName string) []string {
		re := regexp.MustCompile(`(?m)array<string>\s+\$` + varName + `\s*=\s*\[(.*)\]\s*$`)
		m := re.FindStringSubmatch(source)
		if len(m) != 2 {
			t.Fatalf("could not locate $%s list in std/compiler/lexer.joss", varName)
		}
		itemRe := regexp.MustCompile(`"([^"]*)"`)
		matches := itemRe.FindAllStringSubmatch(m[1], -1)
		out := make([]string, 0, len(matches))
		for _, item := range matches {
			out = append(out, item[1])
		}
		return out
	}

	gotKeywords := extractList("keywords")
	sort.Strings(gotKeywords)
	wantKeywords := parser.KeywordNames()
	if strings.Join(gotKeywords, ",") != strings.Join(wantKeywords, ",") {
		t.Fatalf("selfhost keywords mismatch:\n got: %v\nwant: %v", gotKeywords, wantKeywords)
	}

	gotSymbols := extractList("symbols")
	sort.Strings(gotSymbols)
	defs := parser.SymbolDefinitions()
	wantSymbols := make([]string, 0, len(defs)+1)
	for _, d := range defs {
		wantSymbols = append(wantSymbols, d.Literal)
	}
	wantSymbols = append(wantSymbols, "$")
	sort.Strings(wantSymbols)
	if strings.Join(gotSymbols, ",") != strings.Join(wantSymbols, ",") {
		t.Fatalf("selfhost symbols mismatch:\n got: %v\nwant: %v", gotSymbols, wantSymbols)
	}
}
