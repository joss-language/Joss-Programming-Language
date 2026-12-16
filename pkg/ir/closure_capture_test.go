package ir

import (
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
)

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
