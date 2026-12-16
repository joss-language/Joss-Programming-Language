package ir

import (
	"maps"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestClosureCapturesRespectLexicalBindings(t *testing.T) {
	l := NewLowerer(nil, nil)
	locals := map[string]Value{"x": NewConstInt(1, TypeI64), "base": NewConstInt(2, TypeI64)}
	for _, tc := range []struct {
		body string
		want map[string]bool
	}{
		{"var $x = $base + 1; return $x", map[string]bool{"base": true}},
		{"var $x = $x + 1; return $x", map[string]bool{"x": true}},
		{"return func(int $x): int { return $x + $base }", map[string]bool{"base": true}},
		{"var $x = 1; return func(): int { return $x + $base }", map[string]bool{"base": true}},
		{"(true) ? { var $x = 1; return $x }; return $x", map[string]bool{"x": true}},
		{"foreach ([1] as $x) { print($x) } return $base", map[string]bool{"base": true}},
		{"try { return $base } catch ($x) { print($x) }", map[string]bool{"base": true}},
	} {
		t.Run(tc.body, func(t *testing.T) {
			p := parser.NewParser(parser.NewLexer("var $f = func() { " + tc.body + " }"))
			prog := p.ParseProgram()
			if len(p.Errors()) != 0 {
				t.Fatal(p.Errors())
			}
			fn := prog.Statements[0].(*parser.LetStatement).Value.(*parser.FunctionLiteral)
			if got := l.closureCaptures(fn, locals, nil); !maps.Equal(got, tc.want) {
				t.Fatalf("captures = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestClosureCapturesDistinguishCallTargets(t *testing.T) {
	target := &parser.Identifier{Value: "response"}
	call := &parser.CallExpression{Function: target}
	fn := &parser.FunctionLiteral{Body: &parser.BlockStatement{Statements: []parser.Statement{&parser.ReturnStatement{ReturnValue: call}}}}
	resolved := map[*parser.CallExpression]analyzer.ResolvedCallFact{}
	l := NewLowerer(&analyzer.PreparedProgram{Facts: &analyzer.AnalysisFacts{ResolvedCalls: resolved}}, nil)
	locals := map[string]Value{"response": NewConstInt(1, TypeI64)}
	for _, kind := range []analyzer.CallKind{analyzer.CallKindBuiltin, analyzer.CallKindFunction, analyzer.CallKindPrimitive, analyzer.CallKindClosure, analyzer.CallKindIndirect} {
		resolved[call] = analyzer.ResolvedCallFact{Kind: kind}
		call.Arguments = nil
		got := l.closureCaptures(fn, locals, nil)
		variable := kind == analyzer.CallKindClosure || kind == analyzer.CallKindIndirect
		if (len(got) != 0) != variable {
			t.Errorf("%s: unexpected capture set %v", kind, got)
		}
		call.Arguments = []parser.Expression{&parser.Identifier{Value: "response"}}
		if got := l.closureCaptures(fn, locals, nil); len(got) != 1 || !got["response"] {
			t.Fatalf("%s: argument capture lost: %v", kind, got)
		}
	}
}
