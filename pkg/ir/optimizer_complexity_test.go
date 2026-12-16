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

func TestPruneUnreachableBlocksBeforeInlining(t *testing.T) {
	p := NewProgram("pure_leaf")
	leaf := NewFunction("shift", TypeI64)
	leaf.Attributes["visibility"] = "private"
	x := leaf.AddParam("x", TypeI64)
	out := leaf.NewTemp(TypeI64, "out")
	leaf.EntryBlock.AddInstruction(&BinaryInst{Dest: out, Op: OpShr, Left: x, Right: NewConstInt(1, TypeI64)})
	leaf.EntryBlock.SetTerminator(&ReturnTerminator{Val: out})
	dead := leaf.NewBlock("dead")
	dead.AddInstruction(&CallRuntimeInst{Func: "never_called"})
	dead.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	p.AddFunction(leaf)
	main := NewFunction("main", TypeI64)
	result := main.NewTemp(TypeI64, "result")
	main.EntryBlock.AddInstruction(&CallInst{Dest: result, Callee: "shift", Args: []Value{NewConstInt(42, TypeI64)}})
	main.EntryBlock.SetTerminator(&ReturnTerminator{Val: result})
	p.AddFunction(main)
	if err := verifyAndOptimize(p, true, true); err != nil {
		t.Fatal(err)
	}
	if p.Functions["shift"] != nil || len(leaf.Blocks) != 1 {
		t.Fatalf("dead tail kept leaf alive: %s", p.Dump())
	}
}
