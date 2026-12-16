package ir

import (
	"fmt"
	"maps"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

const mathSource = "<std/math/math.joss>"

func (l *Lowerer) lowerScalarMath(name string, args []Value) (Value, error) {
	if len(args) == 0 {
		if name == "round" {
			return NewConstFloat(0, TypeF64), nil
		}
		if name == "abs" || name == "floor" || name == "ceil" {
			return NewConstInt(0, TypeI64), nil
		}
		return NewConstNull(TypeMixed), nil
	}
	emit := func(owner string, result Type, values ...Value) Value {
		dest := l.currentFn.NewTemp(result, name)
		l.currBlock.AddInstruction(&CallInst{Dest: dest, Callee: owner, Args: values})
		return dest
	}
	first := args[0]
	if name == "floor" || name == "ceil" {
		if first.Type().Equal(TypeI64) {
			return first, nil
		}
		return emit("__joss_round_integer", TypeI64, l.boxIfMixed(first, TypeMixed), NewConstBool(name == "ceil")), nil
	}
	if name == "round" {
		if len(args) == 1 && first.Type().Equal(TypeF64) {
			return emit("__joss_host_Math_round", TypeF64, first), nil
		}
		var places Value = NewConstNull(TypeMixed)
		if len(args) > 1 {
			places = l.boxIfMixed(args[1], TypeMixed)
		}
		return emit("__joss_round_precision", TypeF64, l.boxIfMixed(first, TypeMixed), places), nil
	}
	if name == "abs" {
		switch {
		case first.Type().IsInteger():
			return emit("__joss_abs_int", TypeI64, first), nil
		case first.Type().IsFloat():
			return emit("__joss_host_Math_abs", TypeF64, first), nil
		default:
			return emit("__joss_abs_mixed", TypeMixed, l.boxIfMixed(first, TypeMixed)), nil
		}
	}
	typ := first.Type()
	maximum := NewConstBool(name == "max")
	if len(args) == 1 {
		if typ.Kind == TypeKindArray && typ.Elem != nil {
			switch typ.Elem.Kind {
			case TypeKindI64:
				return emit("__joss_extreme_int", TypeMixed, first, maximum), nil
			case TypeKindF64:
				return emit("__joss_extreme_float", TypeMixed, first, maximum), nil
			case TypeKindBool:
				return emit("__joss_extreme_bool", TypeMixed, first, maximum), nil
			}
		}
		if typ.Kind != TypeKindArray && typ.Kind != TypeKindMixed {
			return first, nil
		}
		return emit("__joss_extreme", TypeMixed, first, maximum), nil
	}
	homogeneous := typ.Equal(TypeI64) || typ.Equal(TypeF64)
	for _, next := range args[1:] {
		homogeneous = homogeneous && next.Type().Equal(typ)
	}
	if homogeneous {
		owner := "__joss_" + name + "_int"
		if typ.IsFloat() {
			owner = "__joss_" + name + "_float"
		}
		for _, next := range args[1:] {
			first = emit(owner, typ, first, next)
		}
		return first, nil
	}
	values := make([]Value, len(args))
	for i, v := range args {
		values[i] = l.boxIfMixed(v, TypeMixed)
	}
	items := l.currentFn.NewTemp(ArrayType(TypeMixed), "extrema")
	l.currBlock.AddInstruction(&NewArrayInst{Dest: items, ElemType: TypeMixed, Elements: values})
	return emit("__joss_extreme", TypeMixed, items, maximum), nil
}

var scalarLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	for name, kind := range map[string]typesystem.Kind{"intval": typesystem.Int, "floatval": typesystem.Float, "is_int": typesystem.Bool, "is_float": typesystem.Bool} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
	}
	return prepareEmbeddedLibrary("scalar math", map[string]bool{mathSource: true}, env)
})

type scalarABI struct {
	typ    Type
	params []Type
}

var scalarMathABI = map[string]scalarABI{
	"__joss_host_Math_round": {TypeF64, []Type{TypeF64}},
	"__joss_host_Math_floor": {TypeF64, []Type{TypeF64}},
	"__joss_host_Math_ceil":  {TypeF64, []Type{TypeF64}},
	"__joss_round_integer":   {TypeI64, []Type{TypeMixed, TypeBool}},
	"__joss_round_precision": {TypeF64, []Type{TypeMixed, TypeMixed}},
	"__joss_abs_int":         {TypeI64, []Type{TypeI64}},
	"__joss_abs_mixed":       {TypeMixed, []Type{TypeMixed}},
	"__joss_host_Math_abs":   {TypeF64, []Type{TypeF64}},
	"__joss_min_int":         {TypeI64, []Type{TypeI64, TypeI64}},
	"__joss_max_int":         {TypeI64, []Type{TypeI64, TypeI64}},
	"__joss_min_float":       {TypeF64, []Type{TypeF64, TypeF64}},
	"__joss_max_float":       {TypeF64, []Type{TypeF64, TypeF64}},
}

func (a scalarABI) valid(name string, f *Function) bool {
	if f == nil || f.Name != name || f.SourceFile != mathSource || !f.ReturnType.Equal(a.typ) || len(f.Params) != len(a.params) {
		return false
	}
	for i, p := range f.Params {
		if p == nil || !p.Type().Equal(a.params[i]) {
			return false
		}
	}
	return true
}

// Raw IR bypasses lowerScalarMath. In particular, the historical short
// names retain their original input and output types.
func checkScalarCalls(blocks []*BasicBlock, signatures map[string]scalarABI) error {
	for _, block := range blocks {
		for _, inst := range block.Instructions {
			var name string
			switch call := inst.(type) {
			case *CallInst:
				name = call.Callee
			case *CallBuiltinInst:
				name = call.BuiltinID
			case *CallRuntimeInst:
				name = call.Func
			case *TryCatchInst:
				if err := checkScalarCalls(call.TryBlocks, signatures); err != nil {
					return err
				}
				if err := checkScalarCalls(call.CatchBlocks, signatures); err != nil {
					return err
				}
				continue
			default:
				continue
			}
			if len(name) > 3 && name[:3] == "fn_" {
				name = name[3:]
			}
			abi, ok := signatures[name]
			if !ok {
				continue
			}
			args, dest := inst.Operands(), inst.Result()
			if len(args) != len(abi.params) || (dest != nil && !dest.Type().Equal(abi.typ)) {
				return fmt.Errorf("invalid math call ABI for %s", name)
			}
			for i, arg := range args {
				if arg == nil || !arg.Type().Equal(abi.params[i]) {
					return fmt.Errorf("invalid math argument ABI for %s", name)
				}
			}
		}
	}
	return nil
}

// Direct IR can omit the standard library. Resolve the original scalar
// aliases and typed owners from the same source used by the CLI.
func LinkScalarMath(prog *Program, needs func(...string) bool) (*Program, error) {
	if prog == nil || prog.Functions == nil {
		return nil, fmt.Errorf("missing program for scalar math")
	}
	required := map[string]scalarABI{}
	aliases := map[string]string{}
	for op, owner := range map[string]string{"abs": "__joss_abs_int", "min": "__joss_min_int", "max": "__joss_max_int", "ceil": "__joss_host_Math_ceil", "round": "__joss_host_Math_round", "floor": "__joss_host_Math_floor"} {
		if !needs("fn_" + op) {
			continue
		}
		if f := prog.Functions[op]; f != nil && f.SourceFile != mathSource {
			continue // A user function shadows the builtin.
		}

		aliases[op] = owner
		required[op] = scalarMathABI[owner]
		required[owner] = scalarMathABI[owner]
	}
	for name, abi := range scalarMathABI {
		if needs("fn_" + name) {
			required[name] = abi
		}
	}
	if _, ok := required["__joss_round_integer"]; ok {
		for _, name := range []string{"__joss_host_Math_floor", "__joss_host_Math_ceil"} {
			required[name] = scalarMathABI[name]
		}
	}
	if _, ok := required["__joss_round_precision"]; ok {
		required["__joss_host_Math_round"] = scalarMathABI["__joss_host_Math_round"]
	}
	if _, ok := required["__joss_abs_mixed"]; ok {
		for _, name := range []string{"__joss_abs_int", "__joss_host_Math_abs"} {
			required[name] = scalarMathABI[name]
		}
	}
	if len(required) == 0 {
		return prog, nil
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[mathSource] = true
	for name, abi := range required {
		if prog.Functions["fn_"+name] != nil {
			return nil, fmt.Errorf("reserved math alias fn_%s", name)
		}
		if f := prog.Functions[name]; f != nil {
			if !abi.valid(name, f) {
				return nil, fmt.Errorf("invalid math owner or ABI for %s", name)
			}
		} else if aliases[name] == "" {
			graph.LiveFunctions[name] = true
		}
	}
	for _, f := range prog.Functions {
		if err := checkScalarCalls(f.Blocks, required); err != nil {
			return nil, err
		}
	}
	if len(graph.LiveFunctions) == 0 && len(aliases) == 0 {
		return prog, nil
	}
	linked := *prog
	linked.Functions = maps.Clone(prog.Functions)
	if len(graph.LiveFunctions) != 0 {
		prepared, err := scalarLibrary()
		if err != nil {
			return nil, err
		}
		lib, err := LowerAndVerify(prepared, "scalar_math", graph)
		if err != nil {
			return nil, err
		}
		for name := range graph.LiveFunctions {
			f := lib.Functions[name]
			if !scalarMathABI[name].valid(name, f) {
				return nil, fmt.Errorf("missing or invalid math owner %s", name)
			}
			linked.Functions[name] = f
		}
	}
	for alias, name := range aliases {
		if linked.Functions[alias] == nil {
			f := *linked.Functions[name]
			f.Name = alias
			linked.Functions[alias] = &f
		}
	}
	return &linked, nil
}
