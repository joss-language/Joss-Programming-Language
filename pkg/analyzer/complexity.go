package analyzer

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

// withLoopContext returns the restoration action for a loop or callable.
// A closure defined in a loop has its own execution context.
func (a *Analyzer) withLoopContext(outer *scope) func() {
	previous := a.loopOuter
	a.loopOuter = outer
	return func() { a.loopOuter = previous }
}

func (a *Analyzer) checkNestedTernary(node *parser.TernaryExpression) {
	if !isValueTernary(node) {
		return
	}
	for _, part := range [...]parser.Expression{node.Condition, node.True, node.False} {
		inner, ok := part.(*parser.TernaryExpression)
		if ok && isValueTernary(inner) {
			a.complexityWarning(inner, inner.Token, diagnostics.CodeNestedDecision,
				"Nested value ternary makes the evaluation paths harder to follow.",
				"The result depends on multiple decisions within the same expression.",
				"Name the intermediate decision or use an explicit branch that keeps the same evaluation order.")
		}
	}
}

func isValueTernary(node *parser.TernaryExpression) bool {
	_, trueBlock := node.True.(*parser.BlockExpression)
	_, falseBlock := node.False.(*parser.BlockExpression)
	return node.False != nil && !trueBlock && !falseBlock
}

func (a *Analyzer) checkNestedGuard(node *parser.GuardStatement) {
	if node.Body == nil {
		return
	}
	for _, statement := range node.Body.Statements {
		if inner, ok := statement.(*parser.GuardStatement); ok {
			a.complexityWarning(inner, inner.Token, diagnostics.CodeNestedDecision,
				"A guard is nested inside another guard's failure block.",
				"The inner decision runs only when the outer guard fails.",
				"Consider a named check or a separate failure handler that preserves both exits.")
		}
	}
}

func (a *Analyzer) checkRepeatedSearch(call *parser.CallExpression) {
	if len(call.Arguments) != 2 {
		return
	}
	if a.facts.InferredTypes[call.Arguments[1]].Kind != typesystem.Array {
		return
	}
	if literal, ok := call.Arguments[1].(*parser.ArrayLiteral); ok {
		if !slices.ContainsFunc(literal.Elements, func(element parser.Expression) bool {
			_, spread := element.(*parser.SpreadExpression)
			return spread
		}) {
			return // This literal has a fixed upper bound.
		}
	}
	a.complexityWarning(call, tokenOfExpression(call.Function), diagnostics.CodeRepeatedSearch,
		"`in_array` may scan an array on every loop iteration.",
		"For n iterations and an array of m items, repeated scans can require O(n × m) element comparisons.",
		"If the collection is stable, consider building a lookup map once with equivalent keys and equality rules.")
}

func (a *Analyzer) complexityWarning(node parser.Node, token parser.Token, code, message, explanation, suggestion string) {
	if strings.HasPrefix(a.file, "<std/") || strings.HasPrefix(a.file, "<plugin:") ||
		slices.Contains(a.environment.SuppressedComplexityWarnings, code) || a.complexityReported[node] {
		return
	}
	if a.complexityReported == nil {
		a.complexityReported = make(map[parser.Node]bool)
	}
	a.complexityReported[node] = true
	a.diagnostics.Add(diagnostics.Diagnostic{
		Code: code, Severity: diagnostics.SeverityWarning, File: a.file,
		Message: message, Explanation: explanation, Suggestion: suggestion,
		Range: diagnostics.Range{
			Start: diagnostics.Position{Line: token.Line, Column: token.Column},
			End:   diagnostics.Position{Line: token.Line, Column: token.Column + utf8.RuneCountInString(token.Literal)},
		},
	})
}

// A changing offset can force a fresh UTF-8 prefix scan even for a
// one-character result. Ignore literal data and loop-local input.
func (a *Analyzer) checkRepeatedSubstring(call *parser.CallExpression, current *scope) {
	if len(call.Arguments) != 3 {
		return
	}
	source := a.substringOperand(call.Arguments[0], current, typesystem.String)
	if source == "" {
		return
	}
	width, ok := call.Arguments[2].(*parser.IntegerLiteral)
	if !ok || width.Value <= 0 {
		return
	}
	index := a.substringOperand(call.Arguments[1], current, typesystem.Int)
	if index == "" {
		return
	}
	a.complexityWarning(call, tokenOfExpression(call.Function), diagnostics.CodeRepeatedSubstring,
		"substr puede recorrer el prefijo de $"+source+" en cada iteración.",
		"Si $"+index+" avanza con el texto, localizar cada posición Unicode desde el inicio puede costar O(n²).",
		"Reutiliza los fragmentos ya leídos o recorre los caracteres en una sola pasada.")
}

func (a *Analyzer) substringOperand(expr parser.Expression, current *scope, kind typesystem.Kind) string {
	switch n := expr.(type) {
	case *parser.Identifier:
		name := cleanName(n.Value)
		sym, ok := current.resolve(name)
		if !ok || sym.Type.Kind != kind {
			return ""
		}
		if kind == typesystem.Int {
			if sym.Constant {
				return ""
			}
			return name
		}
		outer, ok := a.loopOuter.resolve(name)
		if !ok || outer != sym || sym.Kind == symbolIteration || sym.binary == binaryPayload {
			return ""
		}
		return name
	case *parser.MemberExpression:
		receiver, ok := n.Left.(*parser.Identifier)
		if ok && cleanName(receiver.Value) == "this" && n.Property != nil && a.facts != nil && a.facts.InferredTypes[n].Kind == kind {
			return "this->" + cleanName(n.Property.Value)
		}
	}
	return ""
}

// Calls in the condition can block. Only warn for a literal true or a
// simple flag with no work or exit before the next iteration.
func (a *Analyzer) checkBusyLoop(node parser.Node, token parser.Token, condition parser.Expression, body *parser.BlockStatement) {
	if body == nil {
		return
	}
	switch c := condition.(type) {
	case *parser.Boolean:
		if !c.Value {
			return
		}
	case *parser.Identifier:
	default:
		return
	}
	if len(body.Statements) > 0 {
		if _, ok := body.Statements[0].(*parser.ContinueStatement); !ok {
			return
		}
	}
	a.complexityWarning(node, token, diagnostics.CodeBusyLoop,
		"Possible CPU busy loop without progress.",
		"While the condition remains true, the loop can consume a full core without waiting or changing its state.",
		"Wait for a channel or event, or update the condition before continuing.")
}
