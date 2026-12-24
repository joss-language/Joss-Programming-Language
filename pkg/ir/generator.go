package ir

import (
	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
)

// This parameter has no source spelling. It cannot shadow a user binding or
// escape into a nested closure through lexical name resolution.
const generatorParameter = "@yield"

func generatorType() Type {
	return PtrType(StructType("JossGenerator", nil))
}

func (l *Lowerer) usesGenerators() bool {
	return l.reachGraph != nil && l.reachGraph.LiveFunctions["__joss_generator_create"]
}

func (l *Lowerer) generatorBody(body *parser.BlockStatement) bool {
	return l.usesGenerators() && analyzer.HasYield(body)
}

// The factory only captures the lexical environment. Scheduling, backpressure,
// cancellation and key assignment belong to std/system/generator.joss.
func (l *Lowerer) lowerCallableBody(body *parser.BlockStatement, params []*parser.Parameter, producer bool) error {
	if !producer && l.generatorBody(body) {
		literal := &parser.FunctionLiteral{
			Parameters: []*parser.Parameter{{
				Name: &parser.Identifier{Value: generatorParameter},
				Type: parser.Token{Literal: "JossGenerator"},
			}},
			Body:       body,
			ReturnType: parser.Token{Literal: "mixed"},
		}
		closure, err := l.lowerClosureBody(literal, TypeMixed, true, "", true)
		if err != nil {
			return err
		}
		result := l.currentFn.NewTemp(generatorType(), "generator")
		l.currBlock.AddInstruction(&CallInst{Dest: result, Callee: "__joss_generator_create", Args: []Value{closure}})
		l.currBlock.SetTerminator(&ReturnTerminator{Val: result})
		return nil
	}
	return l.lowerStatements(body.Statements, params)
}

func (l *Lowerer) lowerYield(e *parser.YieldExpression) (Value, error) {
	slot := l.varLocals[generatorParameter]
	if slot == nil {
		return nil, &UnsupportedCapabilityError{Feature: describeUnsupportedExpression(e)}
	}
	owner := l.currentFn.NewTemp(generatorType(), "yield_owner")
	l.currBlock.AddInstruction(&LoadInst{Dest: owner, Ptr: slot})
	lowerItem := func(expr parser.Expression) (Value, error) {
		if expr == nil {
			return NewConstNull(TypeMixed), nil
		}
		value, err := l.lowerExpression(expr)
		if err != nil {
			return nil, err
		}
		return l.boxIfMixed(value, TypeMixed), nil
	}
	key, err := lowerItem(e.Key)
	if err != nil {
		return nil, err
	}
	item, err := lowerItem(e.Value)
	if err != nil {
		return nil, err
	}
	resume := l.currentFn.NewTemp(TypeBool, "yield_resume")
	l.currBlock.AddInstruction(&CallInst{Dest: resume, Callee: "__joss_generator_emit", Args: []Value{owner, NewConstBool(e.Key != nil), key, item}})
	stop := l.currentFn.NewBlock("yield_closed")
	next := l.currentFn.NewBlock("yield_continue")
	l.currBlock.SetTerminator(&BranchTerminator{Cond: resume, TrueBlock: next, FalseBlock: stop})
	stop.SetTerminator(&ReturnTerminator{Val: NewConstNull(TypeMixed)})
	l.currBlock = next
	return item, nil
}

// A mixed receiver is validated by the library before accessing any fields.
func (l *Lowerer) lowerGeneratorMethod(receiver Value, method string) (Value, bool) {
	if !l.usesGenerators() || receiver.Type().Kind != TypeKindMixed {
		return nil, false
	}
	typ := TypeMixed
	target := method
	switch method {
	case "valid":
		typ = TypeBool
	case "next":
		target = "advance"
		typ = TypeBool
	case "current", "key":
	case "close":
		typ = TypeVoid
	default:
		return nil, false
	}
	var dst *TempValue
	if typ.Kind != TypeKindVoid {
		dst = l.currentFn.NewTemp(typ, "generator_"+target)
	}
	l.currBlock.AddInstruction(&CallInst{Dest: dst, Callee: "__joss_generator_" + target, Args: []Value{receiver}})
	if method == "next" || method == "close" {
		return NewConstNull(TypeMixed), true
	}
	return dst, true
}

func (l *Lowerer) lowerGeneratorForeach(s *parser.ForeachStatement, iterable Value) error {
	test := l.currentFn.NewTemp(TypeBool, "foreach_is_generator")
	l.currBlock.AddInstruction(&CallInst{Dest: test, Callee: "__joss_generator_iterable", Args: []Value{iterable}})
	return l.lowerWithCleanup(func() error {
		return l.lowerForeachValue(s, iterable, test)
	}, func() error {
		release := l.currentFn.NewBlock("foreach_release_generator")
		done := l.currentFn.NewBlock("foreach_released")
		l.currBlock.SetTerminator(&BranchTerminator{Cond: test, TrueBlock: release, FalseBlock: done})
		release.AddInstruction(&CallInst{Callee: "__joss_generator_close", Args: []Value{iterable}})
		release.SetTerminator(&JumpTerminator{Target: done})
		l.currBlock = done
		return nil
	})
}

func (l *Lowerer) lowerGeneratorStep(test, iterable, valuePtr, keyPtr Value, body, exit *BasicBlock) {
	advance := l.currentFn.NewBlock("foreach_generator_advance")
	bind := l.currentFn.NewBlock("foreach_generator_bind")
	other := l.currentFn.NewBlock("foreach_other")
	l.currBlock.SetTerminator(&BranchTerminator{Cond: test, TrueBlock: advance, FalseBlock: other})
	valid := l.currentFn.NewTemp(TypeBool, "foreach_generator_valid")
	advance.AddInstruction(&CallInst{Dest: valid, Callee: "__joss_generator_advance", Args: []Value{iterable}})
	advance.SetTerminator(&BranchTerminator{Cond: valid, TrueBlock: bind, FalseBlock: exit})
	l.currBlock = bind
	store := func(name string, ptr Value) {
		v := l.currentFn.NewTemp(TypeMixed, "foreach_generator_"+name)
		l.currBlock.AddInstruction(&CallInst{Dest: v, Callee: "__joss_generator_" + name, Args: []Value{iterable}})
		l.currBlock.AddInstruction(&StoreInst{Ptr: ptr, Val: l.unboxIfTyped(v, ptr.Type().ElemType())})
	}
	if keyPtr != nil {
		store("key", keyPtr)
	}
	store("current", valuePtr)
	l.currBlock.SetTerminator(&JumpTerminator{Target: body})
	l.currBlock = other
}
