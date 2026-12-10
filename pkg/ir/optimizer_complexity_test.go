package ir

import "testing"

func TestComplexityIRSkipsEmptyJumpsAndRetainsEffects(t *testing.T) {
	fn := NewFunction("branches", TypeI64)
	guard := fn.NewBlock("guard")
	empty := fn.NewBlock("empty")
	effect := fn.NewBlock("effect")
	dead := fn.NewBlock("dead")
	fn.EntryBlock.SetTerminator(&JumpTerminator{Target: guard})
	guard.SetTerminator(&BranchTerminator{Cond: NewConstBool(true), TrueBlock: empty, FalseBlock: dead})
	empty.SetTerminator(&JumpTerminator{Target: effect})
	effect.AddInstruction(&CallRuntimeInst{Func: "observed_effect"})
	effect.SetTerminator(&ReturnTerminator{Val: NewConstInt(1, TypeI64)})
	dead.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})

	simplifyConstantBranches(fn)
	if len(fn.Blocks) != 2 || fn.EntryBlock.Successors()[0] != effect || len(effect.Instructions) != 1 {
		t.Fatalf("expected a direct jump to the original effect block, got %v", fn.Blocks)
	}

	loop := NewFunction("loop", TypeVoid)
	left, right := loop.NewBlock("left"), loop.NewBlock("right")
	done := loop.NewBlock("done")
	loop.EntryBlock.SetTerminator(&BranchTerminator{Cond: NewConstBool(true), TrueBlock: left, FalseBlock: done})
	left.SetTerminator(&JumpTerminator{Target: right})
	right.SetTerminator(&JumpTerminator{Target: left})
	done.SetTerminator(&ReturnTerminator{})
	simplifyConstantBranches(loop)
	if len(loop.Blocks) != 3 || left.Successors()[0] != right || right.Successors()[0] != left {
		t.Fatal("the surviving empty loop must still cycle")
	}
}
