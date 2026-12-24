package parser

// WalkBodyChildren visits the immediate children of an executable statement
// or expression. Callers walking a single callable skip nested closure bodies.
// An optional expression can be nil, so recursive visitors must handle nil.
func WalkBodyChildren(node Node, skipClosures bool, walk func(Node)) {
	switch v := node.(type) {
	case *BlockStatement:
		if v == nil {
			return
		}
		for _, s := range v.Statements {
			walk(s)
		}
	case *UnsafeBlockStatement:
		walk(v.Body)
	case *RegionStatement:
		walk(v.Capacity)
		if v.Body != nil {
			walk(v.Body)
		}
	case *DeferStatement:
		walk(v.Body)
	case *ExpressionStatement:
		walk(v.Expression)
	case *YieldExpression:
		walk(v.Key)
		walk(v.Value)
	case *ReturnStatement:
		walk(v.ReturnValue)
	case *LetStatement:
		walk(v.Value)
	case *DestructureStatement:
		walk(v.Value)
	case *MultiLetStatement:
		for _, d := range v.Declarations {
			walk(d.Value)
		}
	case *EchoStatement:
		walk(v.Value)
	case *ThrowStatement:
		walk(v.Value)
	case *GuardStatement:
		walk(v.Condition)
		walk(v.Body)
	case *AssignExpression:
		walk(v.Left)
		walk(v.Value)
	case *InfixExpression:
		walk(v.Left)
		walk(v.Right)
	case *PrefixExpression:
		walk(v.Right)
	case *PostfixExpression:
		walk(v.Left)
	case *BlockExpression:
		walk(v.Block)
	case *TernaryExpression:
		walk(v.Condition)
		walk(v.True)
		walk(v.False)
	case *CallExpression:
		walk(v.Function)
		for _, a := range v.Arguments {
			walk(a)
		}
	case *NewExpression:
		for _, a := range v.Arguments {
			walk(a)
		}
	case *IssetExpression:
		for _, a := range v.Arguments {
			walk(a)
		}
	case *EmptyExpression:
		walk(v.Argument)
	case *IsExpression:
		walk(v.Left)
	case *MatchExpression:
		walk(v.Subject)
		for _, arm := range v.Arms {
			for _, k := range arm.Keys {
				walk(k)
			}
			walk(arm.Value)
		}
	case *MemberExpression:
		walk(v.Left)
	case *IndexExpression:
		walk(v.Left)
		walk(v.Index)
	case *SpreadExpression:
		walk(v.Expression)
	case *NamedArgument:
		walk(v.Value)
	case *MoveExpression:
		walk(v.Target)
	case *AddrOfExpression:
		walk(v.Target)
	case *DerefExpression:
		walk(v.Target)
	case *ReferenceExpression:
		walk(v.Target)
	case *ArrayLiteral:
		for _, el := range v.Elements {
			walk(el)
		}
	case *MapLiteral:
		for k, val := range v.Pairs {
			walk(k)
			walk(val)
		}
	case *WhileStatement:
		walk(v.Condition)
		walk(v.Body)
	case *DoWhileStatement:
		walk(v.Body)
		walk(v.Condition)
	case *ForeachStatement:
		walk(v.Iterable)
		walk(v.Body)
	case *SelectStatement:
		for _, arm := range v.Cases {
			walk(arm.Comm)
			walk(arm.Body)
		}
	case *TryCatchStatement:
		walk(v.TryBlock)
		walk(v.CatchBlock)
	case *FunctionLiteral:
		if !skipClosures && v.Body != nil {
			walk(v.Body)
		}
	}
}
