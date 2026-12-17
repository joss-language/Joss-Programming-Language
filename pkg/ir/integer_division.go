package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

const (
	integerRatio      = "__joss_integer_ratio"
	truncateRatio     = "__joss_truncate_ratio"
	checkedQuotient   = "__joss_checked_quotient"
	checkedRemainder  = "__joss_checked_remainder"
	checkedTruncation = "__joss_checked_truncation"
	divisionSource    = "<std/math/integer_division.joss>"
)

var divisionLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	env.Builtins["floatval"] = analyzer.Callable{Name: "floatval", ReturnType: typesystem.Type{Kind: typesystem.Float}, Variadic: true}
	env.Builtins["intval"] = analyzer.Callable{Name: "intval", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	return prepareEmbeddedLibrary("integer division", map[string]bool{divisionSource: true}, env)
})

// Select a checked Joss call before register selection. A nonzero constant
// other than -1 cannot trigger either signed hardware exception.
func CheckedIntegerInstruction(fn *Function, inst Instruction) Instruction {
	// Only the validated conversion inside the owner uses raw CPU truncation.
	var name string
	switch call := inst.(type) {
	case *CallBuiltinInst:
		name = call.BuiltinID
	case *CallInst:
		name = call.Callee
	}
	if name == "intval" && (fn.Name != checkedTruncation || fn.SourceFile != divisionSource) {
		args := inst.Operands()
		if len(args) == 1 && args[0].Type().Equal(TypeF64) {
			return &CallInst{Dest: inst.Result(), Callee: checkedTruncation, Args: args}
		}
	}
	op, ok := inst.(*BinaryInst)
	if !ok || (op.Op != OpDiv && op.Op != OpMod) || !op.Left.Type().Equal(TypeI64) || !op.Right.Type().Equal(TypeI64) {
		return inst
	}
	if c, ok := op.Right.(*ConstInt); ok && c.Val != 0 && c.Val != -1 {
		return inst
	}
	owner := checkedQuotient
	if op.Op == OpMod {
		owner = checkedRemainder
	}
	if fn.Name == owner && fn.SourceFile == divisionSource {
		return inst
	}
	return &CallInst{Dest: op.Dest, Callee: owner, Args: []Value{op.Left, op.Right}}
}

// Emit only the owners required by the already selected operations.
func EmitCheckedDivision(prog *Program, needs func(...string) bool, emit func(*Function) error) error {
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[divisionSource] = true
	names := []string{checkedQuotient, checkedRemainder, checkedTruncation}
	for _, name := range names {
		if prog.Functions[name] != nil || prog.Functions["fn_"+name] != nil {
			return fmt.Errorf("reserved division owner %s", name)
		}
		if needs("fn_" + name) {
			graph.LiveFunctions[name] = true
		}
	}
	if len(graph.LiveFunctions) == 0 {
		return nil
	}
	prep, err := divisionLibrary()
	if err != nil {
		return err
	}
	lib, err := LowerAndVerify(prep, "integer_division", graph)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !graph.LiveFunctions[name] {
			continue
		}
		f := lib.Functions[name]
		params := []Type{TypeI64, TypeI64}
		if name == checkedTruncation {
			params = []Type{TypeF64}
		}
		if f == nil || f.SourceFile != divisionSource || len(f.Params) != len(params) || !f.ReturnType.Equal(TypeI64) {
			return fmt.Errorf("invalid integer owner %s", name)
		}
		for i, typ := range params {
			if !f.Params[i].Type().Equal(typ) {
				return fmt.Errorf("invalid integer owner parameter %s[%d]", name, i)
			}
		}
		if err := emit(f); err != nil {
			return err
		}
	}
	return nil
}

// LinkIntegerRatio serves partial projects that omit the math module.
func LinkIntegerRatio(prog *Program, truncate bool) (*Program, error) {
	linked, err := linkRuntimeFunction(prog, integerRatio, divisionSource, divisionLibrary, TypeF64, TypeI64, TypeI64)
	if err != nil || !truncate {
		return linked, err
	}
	return linkRuntimeFunction(linked, truncateRatio, divisionSource, divisionLibrary, TypeI64, TypeF64)
}
