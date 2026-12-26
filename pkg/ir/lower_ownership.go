package ir

import (
	"fmt"
	"maps"
	"strings"

	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

// Scalar owners participate in move checking but have no destructor.
func resourceClass(literal string) string {
	if !strings.Contains(literal, "own<") {
		return ""
	}
	t := typesystem.Parse(literal)
	if t.Kind == typesystem.Own && t.Element != nil && t.Element.Kind == typesystem.Class {
		return t.Element.Name
	}
	return ""
}

// Only explicit calls on the region binding use its storage. Neither entering
// the block nor leaving it changes the allocator used by ordinary objects.
func (l *Lowerer) lowerRegion(s *parser.RegionStatement) error {
	if s.Name == nil || s.Body == nil {
		return fmt.Errorf("lowering: incomplete region")
	}
	name := cleanVarName(s.Name.Value)
	used := false
	walkASTNode(s.Body, true, func(node parser.Node) {
		if id, ok := node.(*parser.Identifier); ok && cleanVarName(id.Value) == name {
			used = true
		}
	})
	previous := l.varLocals
	l.varLocals = maps.Clone(previous)
	defer func() { l.varLocals = previous }()
	if !used {
		// Existing lexical regions still evaluate capacity exactly once.
		if s.Capacity != nil {
			if _, err := l.lowerExpression(s.Capacity); err != nil {
				return err
			}
		}
		return l.lowerBlock(s.Body)
	}
	expr := &parser.NewExpression{Token: s.Token, Class: &parser.Identifier{Value: "JossRegion"}}
	if s.Capacity != nil {
		expr.Arguments = []parser.Expression{s.Capacity}
	}
	owner, err := l.lowerExpression(expr)
	if err != nil {
		return err
	}
	slot := l.currentFn.NewTemp(PtrType(owner.Type()), "region")
	l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: owner.Type()})
	l.currBlock.AddInstruction(&StoreInst{Ptr: slot, Val: owner})
	l.varLocals[name] = slot
	return l.lowerResource("JossRegion", name, s.Body.Statements, nil)
}

func (l *Lowerer) disarmMovedOwner(move *parser.MoveExpression) {
	if id, ok := move.Target.(*parser.Identifier); ok {
		slot := l.varLocals[cleanVarName(id.Value)]
		if l.deferred.owners[slot] {
			l.currBlock.AddInstruction(&StoreInst{Ptr: slot, Val: NewConstNull(slot.Type().ElemType())})
		}
	}
}

// Collect caller-owned slots moved directly inside a go task closure (without
// descending into nested closures or shadowing declarations). Disarming must
// happen only after async(...) succeeds so NativeTaskStartError preserves ownership.
func (l *Lowerer) collectGoMovedOwnerSlots(fn *parser.FunctionLiteral) []Value {
	if fn == nil || fn.Body == nil || len(l.deferred.owners) == 0 {
		return nil
	}
	bound := make(map[string]bool)
	for _, p := range fn.Parameters {
		if p != nil && p.Name != nil {
			bound[cleanVarName(p.Name.Value)] = true
		}
	}
	seen := make(map[Value]bool)
	var slots []Value
	var walk func(node parser.Node)
	walk = func(node parser.Node) {
		if node == nil {
			return
		}
		switch n := node.(type) {
		case *parser.FunctionLiteral:
			return
		case *parser.LetStatement:
			if n.Value != nil {
				walk(n.Value)
			}
			if n.Name != nil {
				bound[cleanVarName(n.Name.Value)] = true
			}
		case *parser.MultiLetStatement:
			for _, d := range n.Declarations {
				if d.Value != nil {
					walk(d.Value)
				}
				if d.Name != nil {
					bound[cleanVarName(d.Name.Value)] = true
				}
			}
		case *parser.BlockStatement:
			saved := maps.Clone(bound)
			for _, stmt := range n.Statements {
				walk(stmt)
			}
			bound = saved
		case *parser.ForeachStatement:
			walk(n.Iterable)
			saved := maps.Clone(bound)
			if n.Key != "" {
				bound[cleanVarName(n.Key)] = true
			}
			if n.Value != "" {
				bound[cleanVarName(n.Value)] = true
			}
			walk(n.Body)
			bound = saved
		case *parser.TryCatchStatement:
			walk(n.TryBlock)
			saved := maps.Clone(bound)
			if n.CatchVar != "" {
				bound[cleanVarName(n.CatchVar)] = true
			}
			walk(n.CatchBlock)
			bound = saved
		case *parser.MoveExpression:
			if id, ok := n.Target.(*parser.Identifier); ok {
				name := cleanVarName(id.Value)
				if !bound[name] {
					if slot := l.varLocals[name]; slot != nil && l.deferred.owners[slot] && !seen[slot] {
						seen[slot] = true
						slots = append(slots, slot)
					}
				}
			}
			walk(n.Target)
		default:
			parser.WalkBodyChildren(node, true, walk)
		}
	}
	walk(fn.Body)
	return slots
}

func (l *Lowerer) disarmMovedSlots(slots []Value) {
	for _, slot := range slots {
		l.currBlock.AddInstruction(&StoreInst{Ptr: slot, Val: NewConstNull(slot.Type().ElemType())})
	}
}

// Until all arguments have been evaluated the callee has not taken ownership.
// Protect each completed owner against a later argument throwing. Only the
// exceptional edge releases it. On success the callee owns it, including
// when the callee itself throws. Nested arguments unwind in reverse order.
func (l *Lowerer) lowerArguments(expressions []parser.Expression, async bool) ([]Value, error) {
	return l.lowerArgumentTail(expressions, async, nil, nil)
}

// Evaluate constructor defaults while all previously transferred arguments
// are still protected. Defaults may read the preceding formal parameters.
func (l *Lowerer) lowerArgumentTail(expressions []parser.Expression, async bool, prefix []Value, defaults func([]Value) ([]Value, error)) ([]Value, error) {
	var values []Value
	for index, expr := range expressions {
		var value Value
		var err error
		argument := expr
		if named, ok := expr.(*parser.NamedArgument); ok {
			argument = named.Value
		}
		if ref, ok := argument.(*parser.ReferenceExpression); ok {
			id, valid := ref.Target.(*parser.Identifier)
			if async || !valid || l.varLocals[cleanVarName(id.Value)] == nil {
				return nil, fmt.Errorf("lowering: ref requires a local variable in a synchronous call")
			}
			value = l.varLocals[cleanVarName(id.Value)]
		} else if closure, ok := expr.(*parser.FunctionLiteral); ok && async {
			value, err = l.lowerFunctionLiteral(closure, TypeMixed, false)
		} else {
			value, err = l.lowerExpression(expr)
		}
		if err != nil {
			return nil, err
		}
		values = append(values, value)
		if (index == len(expressions)-1 && defaults == nil) || l.prep == nil || l.prep.Facts == nil {
			continue
		}
		class := l.prep.Facts.OwnerDestinations[expr]
		if class == "" {
			continue
		}
		target, _, _, found := l.resolveClassMethod(class, "free")
		if !found {
			return nil, fmt.Errorf("lowering: missing destructor for own<%s>", class)
		}
		fn, outer := l.currentFn, l.currBlock
		start := len(fn.Blocks)
		l.currBlock = fn.NewBlock("owner_arguments")
		tail, err := l.lowerArgumentTail(expressions[index+1:], async, append(prefix, values...), defaults)
		if err != nil {
			return nil, err
		}
		var slots []*TempValue
		for _, next := range tail {
			slot := fn.NewTemp(PtrType(next.Type()), "argument_slot")
			fn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: next.Type()})
			l.currBlock.AddInstruction(&StoreInst{Ptr: slot, Val: next})
			slots = append(slots, slot)
		}
		body := l.finishTryCatchRegion(start, "arguments_done")
		fn.Blocks = fn.Blocks[:start]
		caught := fn.NewTemp(PtrType(TypeMixed), "argument_exception")
		fn.EntryBlock.AddInstruction(&AllocaInst{Dest: caught, AllocType: TypeMixed})
		catch := fn.NewBlock("argument_failed")
		fn.Blocks = fn.Blocks[:start]
		message := fn.NewTemp(TypeMixed, "argument_error")
		catch.AddInstruction(&LoadInst{Dest: message, Ptr: caught})
		catch.AddInstruction(&CallInst{Callee: target, Args: []Value{value}})
		catch.AddInstruction(&ThrowInst{Val: message})
		catch.SetTerminator(&UnreachableTerminator{})
		outer.AddInstruction(&TryCatchInst{ID: l.tryCatchCount, TryBlocks: body, CatchBlocks: []*BasicBlock{catch}, CatchVar: "argument_error", CatchVarPtr: caught})
		l.tryCatchCount++
		l.currBlock = outer
		for _, slot := range slots {
			next := fn.NewTemp(slot.Type().ElemType(), "argument")
			outer.AddInstruction(&LoadInst{Dest: next, Ptr: slot})
			values = append(values, next)
		}
		return values, nil
	}
	if defaults != nil {
		extra, err := defaults(append(prefix, values...))
		if err != nil {
			return nil, err
		}
		values = append(values, extra...)
	}
	return values, nil
}

// Enclose the remaining statements after each successful acquisition.
// Nested regions naturally unwind in reverse registration order. A failed
// initializer cannot register its own cleanup or skip earlier registrations.
func (l *Lowerer) lowerStatements(stmts []parser.Statement, params []*parser.Parameter) error {
	for index, p := range params {
		if class := resourceClass(p.Type.Literal); class != "" {
			return l.lowerResource(class, cleanVarName(p.Name.Value), stmts, params[index+1:])
		}
	}
	lexical := l.deferred.lexical
	for index, stmt := range stmts {
		switch decl := stmt.(type) {
		case *parser.LetStatement:
			if resourceClass(decl.Token.Literal) != "" {
				lexical = true
			}
		case *parser.MultiLetStatement:
			if resourceClass(decl.TypeToken.Literal) == "" {
				continue
			}
			// Register each binding before evaluating the next initializer,
			// without mutating the analyzed AST shared with other passes.
			expanded := make([]parser.Statement, 0, len(stmts)+len(decl.Declarations))
			expanded = append(expanded, stmts[:index]...)
			for _, binding := range decl.Declarations {
				expanded = append(expanded, &parser.LetStatement{Token: decl.TypeToken, Name: binding.Name, Value: binding.Value})
			}
			return l.lowerStatements(append(expanded, stmts[index+1:]...), nil)
		}
	}
	for index, stmt := range stmts {
		if d, ok := stmt.(*parser.DeferStatement); ok && lexical {
			locals := maps.Clone(l.varLocals)
			return l.lowerCleanupScope(stmts[index+1:], nil, func() error {
				saved := l.varLocals
				l.varLocals = locals
				defer func() { l.varLocals = saved }()
				return l.lowerStatement(d.Body)
			})
		}
		if err := l.lowerStatement(stmt); err != nil {
			return err
		}
		if decl, ok := stmt.(*parser.LetStatement); ok {
			if class := resourceClass(decl.Token.Literal); class != "" {
				return l.lowerResource(class, cleanVarName(decl.Name.Value), stmts[index+1:], nil)
			}
		}
	}
	return nil
}

func (l *Lowerer) lowerResource(class, name string, stmts []parser.Statement, params []*parser.Parameter) error {
	slot := l.varLocals[name]
	target, _, method, found := l.resolveClassMethod(class, "free")
	if slot == nil || !found || method == nil || method.IsStatic || len(method.Parameters) != 0 || l.inferMethodReturnType(method).Kind != TypeKindVoid {
		return fmt.Errorf("lowering: own<%s> requires public func free(): void", class)
	}
	if l.deferred.owners == nil {
		l.deferred.owners = make(map[Value]bool)
	}
	l.deferred.owners[slot] = true
	defer delete(l.deferred.owners, slot)
	return l.lowerCleanupScope(stmts, params, func() error {
		fn := l.currentFn
		value := fn.NewTemp(slot.Type().ElemType(), "owner")
		active := fn.NewTemp(TypeBool, "owner_active")
		drop, done := fn.NewBlock("owner_free"), fn.NewBlock("owner_done")
		null := NewConstNull(value.Type())
		l.currBlock.AddInstruction(&LoadInst{Dest: value, Ptr: slot})
		l.currBlock.AddInstruction(&CompareInst{Dest: active, Op: OpCmpNe, Left: value, Right: null})
		l.currBlock.SetTerminator(&BranchTerminator{Cond: active, TrueBlock: drop, FalseBlock: done})
		// Disarm first, including when the destructor itself throws.
		drop.AddInstruction(&StoreInst{Ptr: slot, Val: null})
		drop.AddInstruction(&CallInst{Callee: target, Args: []Value{value}})
		drop.SetTerminator(&JumpTerminator{Target: done})
		l.currBlock = done
		return nil
	})
}

// The native exception handler catches both explicit throws and failures in
// callees. Save the pending transfer, leave the handler, perform the cleanup
// once and resume the saved transfer. A throwing cleanup reaches its parent.
func (l *Lowerer) lowerCleanupScope(stmts []parser.Statement, params []*parser.Parameter, cleanup func() error) error {
	return l.lowerWithCleanup(func() error { return l.lowerStatements(stmts, params) }, cleanup)
}

func (l *Lowerer) lowerWithCleanup(lowerBody, cleanup func() error) error {
	fn, outer := l.currentFn, l.currBlock
	slot := func(t Type, name string) *TempValue {
		ptr := fn.NewTemp(PtrType(t), name)
		fn.EntryBlock.AddInstruction(&AllocaInst{Dest: ptr, AllocType: t})
		return ptr
	}
	reason := slot(TypeI64, "cleanup_reason")
	exception := slot(TypeMixed, "cleanup_exception")
	var result *TempValue
	outer.AddInstruction(&StoreInst{Ptr: reason, Val: NewConstInt(0, TypeI64)})
	start := len(fn.Blocks)
	l.currBlock = fn.NewBlock("cleanup_body")
	previous := l.deferred.lexical
	l.deferred.lexical = true
	err := lowerBody()
	l.deferred.lexical = previous
	if err != nil {
		return err
	}
	end := fn.NewBlock("cleanup_exit")
	if l.currBlock.Terminator == nil {
		l.currBlock.SetTerminator(&JumpTerminator{Target: end})
	}
	body := fn.Blocks[start:]
	var loop loopContext
	if n := len(l.loopStack); n > 0 {
		loop = l.loopStack[n-1]
	}
	const (
		rethrow = 1 + iota
		returning
		breaking
		continuing
	)
	exits := map[int]bool{rethrow: true}
	var rewrite func([]*BasicBlock)
	rewrite = func(blocks []*BasicBlock) {
		for _, block := range blocks {
			for _, inst := range block.Instructions {
				if tc, ok := inst.(*TryCatchInst); ok {
					rewrite(tc.TryBlocks)
					rewrite(tc.CatchBlocks)
				}
			}
			var action int
			switch term := block.Terminator.(type) {
			case *ReturnTerminator:
				action = returning
				if term.Val != nil {
					if result == nil {
						result = slot(fn.ReturnType, "cleanup_result")
					}
					block.AddInstruction(&StoreInst{Ptr: result, Val: term.Val})
				}
			case *JumpTerminator:
				switch term.Target {
				case loop.breakBlock:
					action = breaking
				case loop.continueBlock:
					action = continuing
				}
			}
			if action == 0 {
				continue
			}
			exits[action] = true
			block.AddInstruction(&StoreInst{Ptr: reason, Val: NewConstInt(int64(action), TypeI64)})
			block.SetTerminator(&JumpTerminator{Target: end})
		}
	}
	rewrite(body)
	handler := fn.NewBlock("cleanup_catch")
	handler.AddInstruction(&StoreInst{Ptr: reason, Val: NewConstInt(rethrow, TypeI64)})
	fn.Blocks = fn.Blocks[:start]
	// Detach from the backing slice before the outer CFG appends blocks.
	body = append([]*BasicBlock(nil), body...)
	outer.AddInstruction(&TryCatchInst{ID: l.tryCatchCount, TryBlocks: body, CatchVar: "cleanup_exception", CatchVarPtr: exception, CatchBlocks: []*BasicBlock{handler}})
	l.tryCatchCount++
	l.currBlock = outer
	if err := cleanup(); err != nil {
		return err
	}
	if l.currBlock.Terminator != nil {
		return nil
	}
	action := fn.NewTemp(TypeI64, "cleanup_action")
	l.currBlock.AddInstruction(&LoadInst{Dest: action, Ptr: reason})
	for code := rethrow; code <= continuing; code++ {
		if !exits[code] {
			continue
		}
		run, next := fn.NewBlock("cleanup_resume"), fn.NewBlock("cleanup_next")
		match := fn.NewTemp(TypeBool, "cleanup_matches")
		l.currBlock.AddInstruction(&CompareInst{Dest: match, Op: OpCmpEq, Left: action, Right: NewConstInt(int64(code), TypeI64)})
		l.currBlock.SetTerminator(&BranchTerminator{Cond: match, TrueBlock: run, FalseBlock: next})
		switch code {
		case rethrow:
			message := fn.NewTemp(TypeMixed, "cleanup_error")
			run.AddInstruction(&LoadInst{Dest: message, Ptr: exception})
			run.AddInstruction(&ThrowInst{Val: message})
			run.SetTerminator(&UnreachableTerminator{})
		case returning:
			ret := &ReturnTerminator{}
			if result != nil {
				value := fn.NewTemp(fn.ReturnType, "cleanup_return")
				run.AddInstruction(&LoadInst{Dest: value, Ptr: result})
				ret.Val = value
			}
			run.SetTerminator(ret)
		case breaking:
			run.SetTerminator(&JumpTerminator{Target: loop.breakBlock})
		case continuing:
			run.SetTerminator(&JumpTerminator{Target: loop.continueBlock})
		}
		l.currBlock = next
	}
	return nil
}

func parameterABI(param *parser.Parameter, typ Type) Type {
	if param.ByReference {
		return PtrType(typ)
	}
	return typ
}

// A ref parameter already points at the caller's slot. Reuse that address
// for loads, stores and forwarding to another synchronous call.
func (l *Lowerer) bindParameter(param *parser.Parameter, typ Type) {
	name := cleanVarName(param.Name.Value)
	value := l.currentFn.AddParam(param.Name.Value, parameterABI(param, typ))
	if param.ByReference {
		l.varLocals[name] = value
		return
	}
	slot := l.currentFn.NewTemp(PtrType(typ), param.Name.Value+"_ptr")
	l.currBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: typ})
	l.currBlock.AddInstruction(&StoreInst{Val: value, Ptr: slot})
	l.varLocals[name] = slot
}
