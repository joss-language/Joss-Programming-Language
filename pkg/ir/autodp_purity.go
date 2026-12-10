package ir

// autoDPEligible proves that a function works only on integer arguments and
// scalar locals, and has an execution path with more than one recursive call.
// The second condition avoids instrumenting linear recurrences. Runtime reuse
// still has to be observed because branching recurrences can visit disjoint keys.
func autoDPEligible(fn *Function) bool {
	if fn == nil || fn.ReturnType.Kind != TypeKindI64 || len(fn.Params) == 0 || len(fn.Params) > 2 || fn.EntryBlock == nil {
		return false
	}
	for _, parameter := range fn.Params {
		if parameter.Type().Kind != TypeKindI64 {
			return false
		}
	}
	for _, value := range fn.DefaultArgs {
		if value != nil {
			return false
		}
	}

	locals := make(map[Value]bool)
	for _, block := range fn.Blocks {
		for _, inst := range block.Instructions {
			if local, ok := inst.(*AllocaInst); ok && autoDPScalarType(local.AllocType) {
				locals[local.Dest] = true
			}
		}
	}
	const visiting = -1
	paths := make(map[*BasicBlock]int, len(fn.Blocks))
	var countCalls func(*BasicBlock) (int, bool)
	countCalls = func(block *BasicBlock) (int, bool) {
		if block == nil || block.Terminator == nil {
			return 0, false
		}
		if calls, seen := paths[block]; seen {
			return calls, calls != visiting
		}
		paths[block] = visiting
		calls := 0
		for _, inst := range block.Instructions {
			if !autoDPInstructionPure(inst, fn, locals) {
				return 0, false
			}
			if _, recursive := inst.(*CallInst); recursive {
				calls++
			}
		}
		switch block.Terminator.(type) {
		case *ReturnTerminator, *BranchTerminator, *JumpTerminator, *UnreachableTerminator:
			for _, operand := range block.Terminator.Operands() {
				if !autoDPScalar(operand) {
					return 0, false
				}
			}
		default:
			return 0, false
		}
		longest := 0
		for _, successor := range block.Successors() {
			next, pure := countCalls(successor)
			if !pure {
				return 0, false
			}
			longest = max(longest, next)
		}
		paths[block] = min(calls+longest, 2)
		return paths[block], true
	}
	calls, pure := countCalls(fn.EntryBlock)
	return pure && calls >= 2
}

func autoDPInstructionPure(inst Instruction, fn *Function, locals map[Value]bool) bool {
	switch i := inst.(type) {
	case *AllocaInst:
		return locals[i.Dest]
	case *StoreInst:
		return locals[i.Ptr] && autoDPScalar(i.Val)
	case *LoadInst:
		return locals[i.Ptr] && autoDPScalar(i.Dest)
	case *CallInst:
		if i.Callee != fn.Name || len(i.Args) != len(fn.Params) || i.Dest == nil || i.Dest.Type().Kind != TypeKindI64 {
			return false
		}
	case *MoveInst, *BinaryInst, *UnaryInst, *CompareInst:
		if !autoDPScalar(inst.Result()) {
			return false
		}
	default:
		return false
	}
	for _, operand := range inst.Operands() {
		if !autoDPScalar(operand) {
			return false
		}
	}
	return true
}

func autoDPScalar(value Value) bool {
	switch v := value.(type) {
	case *TempValue:
		return v != nil && autoDPScalarType(v.Type())
	case *ParamValue, *ConstInt, *ConstBool:
		return autoDPScalarType(value.Type())
	default:
		return false
	}
}

func autoDPScalarType(typ Type) bool {
	return typ.Kind == TypeKindI64 || typ.Kind == TypeKindBool
}
