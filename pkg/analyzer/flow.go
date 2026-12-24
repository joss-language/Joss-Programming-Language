package analyzer

import "github.com/jossecurity/joss/pkg/parser"

// expressionTerminatesCallable is a side-effect-free control-flow query. It
// complements semantic inference without emitting duplicate diagnostics.
func expressionTerminatesCallable(expression parser.Expression) bool {
	switch node := expression.(type) {
	case *parser.BlockExpression:
		return blockTerminatesCallable(node.Block)
	case *parser.TernaryExpression:
		return node.True != nil && node.False != nil &&
			expressionTerminatesCallable(node.True) && expressionTerminatesCallable(node.False)
	case *parser.MatchExpression:
		if len(node.Arms) == 0 {
			return false
		}
		hasDefault := false
		for _, arm := range node.Arms {
			hasDefault = hasDefault || arm.IsDefault
			if !expressionTerminatesCallable(arm.Value) {
				return false
			}
		}
		return hasDefault
	default:
		return false
	}
}

func statementTerminatesCallable(statement parser.Statement) bool {
	switch node := statement.(type) {
	case *parser.ReturnStatement, *parser.ThrowStatement:
		return true
	case *parser.ExpressionStatement:
		return expressionTerminatesCallable(node.Expression)
	case *parser.TryCatchStatement:
		return node.TryBlock != nil && node.CatchBlock != nil &&
			blockTerminatesCallable(node.TryBlock) && blockTerminatesCallable(node.CatchBlock)
	default:
		return false
	}
}

// HasYield reports whether this callable suspends. A nested function
// literal belongs to its own callable, never to the enclosing producer.
func HasYield(body *parser.BlockStatement) bool {
	return body != nil && hasYield(body)
}

func hasYield(node parser.Node) bool {
	if node == nil {
		return false
	}
	if _, ok := node.(*parser.YieldExpression); ok {
		return true
	}
	found := false
	parser.WalkBodyChildren(node, true, func(child parser.Node) {
		found = found || hasYield(child)
	})
	return found
}

func blockTerminatesCallable(block *parser.BlockStatement) bool {
	if block == nil {
		return false
	}
	if hasYield(block) {
		return true
	}
	for _, statement := range block.Statements {
		if statementTerminatesCallable(statement) {
			return true
		}
	}
	return false
}
