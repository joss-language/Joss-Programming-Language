package ir

import (
	"testing"
)

func TestOptimizerPreservesExternalPointerStoresAndLoads(t *testing.T) {
	prog := NewProgram("raw_pointer_effects")
	fn := NewFunction("main", TypeI64)
	address := fn.AddParam("address", TypeI64)
	raw := fn.NewTemp(PtrType(TypeI64), "raw")
	fn.EntryBlock.AddInstruction(&CastInst{Dest: raw, Val: address, TargetType: PtrType(TypeI64)})
	fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(42, TypeI64), Ptr: raw})
	loaded := fn.NewTemp(TypeI64, "loaded")
	fn.EntryBlock.AddInstruction(&LoadInst{Dest: loaded, Ptr: raw})
	fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: loaded})
	prog.AddFunction(fn)

	OptimizeProgram(prog)

	var haveStore, haveLoad bool
	for _, inst := range fn.EntryBlock.Instructions {
		switch i := inst.(type) {
		case *StoreInst:
			haveStore = i.Ptr == raw
		case *LoadInst:
			haveLoad = i.Ptr == raw
		}
	}
	if !haveStore || !haveLoad {
		t.Fatalf("external pointer effects were optimized away:\n%s", prog.Dump())
	}
	if err := NewVerifier().Verify(prog); err != nil {
		t.Fatalf("optimized raw-pointer IR is invalid: %v\n%s", err, prog.Dump())
	}
}

func TestEliminateDeadFunctionsPreservesPureJossMemoryCallbacks(t *testing.T) {
	prog := NewProgram("memory_callbacks")
	mainFn := NewFunction("main", TypeI64)
	mainFn.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	prog.AddFunction(mainFn)

	for _, name := range []string{
		"__joss_gc_should_manage",
		"__joss_gc_allocate",
		"__joss_gc_scan_range",
		"__joss_gc_scan_roots",
		"__joss_gc_trace",
		"__joss_gc_sweep",
		"__joss_arena_create",
		"__joss_arena_destroy",
		"__joss_owned_scope_create",
		"__joss_owned_scope_destroy",
		"__joss_buffer_create",
		"__joss_buffer_grow",
		"__joss_buffer_destroy",
	} {
		fn := NewFunction(name, TypeI64)
		fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
		prog.AddFunction(fn)
	}

	EliminateDeadFunctions(prog)
	for _, name := range []string{
		"__joss_gc_should_manage",
		"__joss_gc_allocate",
		"__joss_gc_scan_range",
		"__joss_gc_scan_roots",
		"__joss_gc_trace",
		"__joss_gc_sweep",
		"__joss_arena_create",
		"__joss_arena_destroy",
		"__joss_owned_scope_create",
		"__joss_owned_scope_destroy",
	} {
		if prog.Functions[name] == nil {
			t.Fatalf("optimizer removed callback-only memory function %s", name)
		}
	}
	// Buffer operations are ordinary Joss calls after the runtime migration.
	// They must disappear when no reachable function uses a buffer.
	for _, name := range []string{"__joss_buffer_create", "__joss_buffer_grow", "__joss_buffer_destroy"} {
		if prog.Functions[name] != nil {
			t.Fatalf("optimizer retained unused buffer function %s", name)
		}
	}
}

func TestHoistLoopInvariantLoads(t *testing.T) {
	fn := NewFunction("test_loop", TypeI64)
	p0 := fn.AddParam("high", TypeI64)

	entry := fn.EntryBlock
	highPtr := fn.NewTemp(PtrType(TypeI64), "high_ptr")
	entry.AddInstruction(&AllocaInst{Dest: highPtr, AllocType: TypeI64})
	entry.AddInstruction(&StoreInst{Val: p0, Ptr: highPtr})

	jPtr := fn.NewTemp(PtrType(TypeI64), "j_ptr")
	entry.AddInstruction(&AllocaInst{Dest: jPtr, AllocType: TypeI64})
	entry.AddInstruction(&StoreInst{Val: NewConstInt(0, TypeI64), Ptr: jPtr})

	condBlock := fn.NewBlock("cond")
	bodyBlock := fn.NewBlock("body")
	exitBlock := fn.NewBlock("exit")

	entry.SetTerminator(&JumpTerminator{Target: condBlock})

	// In condBlock: load j, load high, cmp, branch
	jVal := fn.NewTemp(TypeI64, "j_val")
	condBlock.AddInstruction(&LoadInst{Dest: jVal, Ptr: jPtr})
	highVal := fn.NewTemp(TypeI64, "high_val")
	condBlock.AddInstruction(&LoadInst{Dest: highVal, Ptr: highPtr})
	cmpVal := fn.NewTemp(TypeBool, "cmp")
	condBlock.AddInstruction(&CompareInst{Dest: cmpVal, Op: OpCmpLt, Left: jVal, Right: highVal})
	condBlock.SetTerminator(&BranchTerminator{Cond: cmpVal, TrueBlock: bodyBlock, FalseBlock: exitBlock})

	// In bodyBlock: j = j + 1, jump cond
	newJ := fn.NewTemp(TypeI64, "new_j")
	bodyBlock.AddInstruction(&BinaryInst{Dest: newJ, Op: OpAdd, Left: jVal, Right: NewConstInt(1, TypeI64)})
	bodyBlock.AddInstruction(&StoreInst{Val: newJ, Ptr: jPtr})
	bodyBlock.SetTerminator(&JumpTerminator{Target: condBlock})

	exitBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})

	t.Logf("Before Hoist:")
	for _, b := range fn.Blocks {
		t.Logf("Block %s: %d insts", b.Label, len(b.Instructions))
		for _, i := range b.Instructions {
			t.Logf("   %s", i.String())
		}
	}

	HoistLoopInvariantLoads(fn)

	t.Logf("After Hoist:")
	for _, b := range fn.Blocks {
		t.Logf("Block %s: %d insts", b.Label, len(b.Instructions))
		for _, i := range b.Instructions {
			t.Logf("   %s", i.String())
		}
	}

	// Verify that highVal load was hoisted to entry
	foundInEntry := false
	for _, i := range entry.Instructions {
		if load, ok := i.(*LoadInst); ok && load.Dest.ID == highVal.ID {
			foundInEntry = true
		}
	}
	if !foundInEntry {
		t.Errorf("Expected high_val load to be hoisted to entry block!")
	}
}

func TestOptimizerPropagatesCopiesIntoGlobalStores(t *testing.T) {
	prog := NewProgram("global_store_copies")
	global := prog.AddGlobal("state", TypeI64, nil, false)
	fn := NewFunction("main", TypeI64)
	value := fn.AddParam("value", TypeI64)
	slot := fn.NewTemp(PtrType(TypeI64), "slot")
	copy := fn.NewTemp(TypeI64, "copy")
	fn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: TypeI64})
	fn.EntryBlock.AddInstruction(&StoreInst{Val: value, Ptr: slot})
	fn.EntryBlock.AddInstruction(&LoadInst{Dest: copy, Ptr: slot})
	store := &GlobalStoreInst{GlobalName: global.Name, Val: copy}
	fn.EntryBlock.AddInstruction(store)
	fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	prog.AddFunction(fn)

	OptimizeProgram(prog)

	if store.Val != value {
		t.Fatalf("global store operand = %v, want %v", store.Val, value)
	}
	if err := NewVerifier().Verify(prog); err != nil {
		t.Fatalf("optimized global store IR is invalid: %v\n%s", err, prog.Dump())
	}
}

func TestHoistRequiresUniquePreheader(t *testing.T) {
	fn := NewFunction("split_loop", TypeI64)
	cond := fn.AddParam("cond", TypeBool)
	slot := fn.NewTemp(PtrType(TypeI64), "slot")
	fn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: TypeI64})
	left, right, head, exit := fn.NewBlock("left"), fn.NewBlock("right"), fn.NewBlock("head"), fn.NewBlock("exit")
	fn.EntryBlock.SetTerminator(&BranchTerminator{Cond: cond, TrueBlock: left, FalseBlock: right})
	for i, arm := range []*BasicBlock{left, right} {
		arm.AddInstruction(&StoreInst{Ptr: slot, Val: NewConstInt(int64(i), TypeI64)})
		arm.SetTerminator(&JumpTerminator{Target: head})
	}
	v := fn.NewTemp(TypeI64, "result")
	load := &LoadInst{Dest: v, Ptr: slot}
	head.AddInstruction(load)
	head.SetTerminator(&BranchTerminator{Cond: cond, TrueBlock: head, FalseBlock: exit})
	exit.SetTerminator(&ReturnTerminator{Val: v})
	HoistLoopInvariantLoads(fn)
	if len(head.Instructions) != 1 || head.Instructions[0] != load {
		t.Fatal("a load from only one arm cannot dominate the loop")
	}
}
