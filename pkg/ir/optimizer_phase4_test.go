package ir

import (
	"testing"

	"github.com/jossecurity/joss/pkg/typesystem"
)

func verifyPhase4TestProgram(t *testing.T, fn *Function, extra ...func(*Program)) *Program {
	t.Helper()
	prog := NewProgram("phase4_unit")
	prog.AddFunction(fn)
	for _, setup := range extra {
		setup(prog)
	}
	if err := NewVerifier().Verify(prog); err != nil {
		t.Fatalf("pre-optimization verification failed: %v", err)
	}
	return prog
}

func assertVerifiedAfter(t *testing.T, prog *Program) {
	t.Helper()
	if err := NewVerifier().Verify(prog); err != nil {
		t.Fatalf("post-optimization verification failed: %v", err)
	}
}

func TestPhase4_EliminateOverwrittenStores_DSEGuards(t *testing.T) {
	fn := NewFunction("dse_test", TypeI64)
	pArg := fn.AddParam("x", TypeI64)

	localSlot := fn.NewTemp(PtrType(TypeI64), "local")
	keepSlot := fn.NewTemp(PtrType(TypeI64), "keep")
	escSlot := fn.NewTemp(PtrType(TypeI64), "esc")

	fn.EntryBlock.AddInstruction(&AllocaInst{Dest: localSlot, AllocType: TypeI64})
	fn.EntryBlock.AddInstruction(&AllocaInst{Dest: keepSlot, AllocType: TypeI64})
	fn.EntryBlock.AddInstruction(&AllocaInst{Dest: escSlot, AllocType: TypeI64})

	// Dead overwritten store on localSlot (must be eliminated).
	fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(1, TypeI64), Ptr: localSlot})
	fn.EntryBlock.AddInstruction(&StoreInst{Val: pArg, Ptr: localSlot})

	// Store -> Load -> Store on keepSlot (must preserve first store because of intervening load).
	fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(7, TypeI64), Ptr: keepSlot})
	keptVal := fn.NewTemp(TypeI64, "kept")
	fn.EntryBlock.AddInstruction(&LoadInst{Dest: keptVal, Ptr: keepSlot})
	fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(9, TypeI64), Ptr: keepSlot})

	// Store before TryCatchInst must also be preserved.
	tryBody := NewBasicBlock(90, "try_body")
	tryBody.SetTerminator(&ReturnTerminator{Val: pArg})
	catchBody := NewBasicBlock(91, "catch_body")
	catchBody.SetTerminator(&ReturnTerminator{Val: pArg})

	beforeTry := fn.NewTemp(PtrType(TypeI64), "before_try")
	fn.EntryBlock.AddInstruction(&AllocaInst{Dest: beforeTry, AllocType: TypeI64})
	fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(11, TypeI64), Ptr: beforeTry})
	fn.EntryBlock.AddInstruction(&TryCatchInst{
		TryBlocks:   []*BasicBlock{tryBody},
		CatchBlocks: []*BasicBlock{catchBody},
		CatchVar:    "e",
		CatchVarPtr: escSlot, // Also escapes escSlot intentionally.
	})
	fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(12, TypeI64), Ptr: beforeTry})

	// Escaped slot double stores must NOT be deleted because LocalOnlySlots excludes escSlot.
	fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(20, TypeI64), Ptr: escSlot})
	fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(21, TypeI64), Ptr: escSlot})

	fn.Blocks = []*BasicBlock{fn.EntryBlock}
	fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: keptVal})

	helper := NewFunction("may_throw", TypeVoid)
	helper.EntryBlock.SetTerminator(&ReturnTerminator{})

	prog := verifyPhase4TestProgram(t, fn, func(p *Program) { p.AddFunction(helper) })
	EliminateOverwrittenStores(fn)
	assertVerifiedAfter(t, prog)

	storesByPtr := make(map[int]int)
	for _, inst := range fn.EntryBlock.Instructions {
		if st, ok := inst.(*StoreInst); ok {
			if ptr, ok := st.Ptr.(*TempValue); ok {
				storesByPtr[ptr.ID]++
			}
		}
	}
	if storesByPtr[localSlot.ID] != 1 {
		t.Fatalf("expected dead overwritten store on localSlot removed (got %d stores)", storesByPtr[localSlot.ID])
	}
	if storesByPtr[keepSlot.ID] != 2 {
		t.Fatalf("expected store before LoadInst preserved (got %d stores)", storesByPtr[keepSlot.ID])
	}
	if storesByPtr[beforeTry.ID] != 2 {
		t.Fatalf("expected store before TryCatchInst preserved (got %d stores)", storesByPtr[beforeTry.ID])
	}
	if storesByPtr[escSlot.ID] != 2 {
		t.Fatalf("expected escaped slot stores untouched (got %d stores)", storesByPtr[escSlot.ID])
	}
}

func TestPhase4_EliminateDeadInstructions_PreservesTrapsAndEffects(t *testing.T) {
	fn := NewFunction("dce_test", TypeI64)
	x := fn.AddParam("x", TypeI64)

	localSlot := fn.NewTemp(PtrType(TypeI64), "local")
	fn.EntryBlock.AddInstruction(&AllocaInst{Dest: localSlot, AllocType: TypeI64})
	fn.EntryBlock.AddInstruction(&StoreInst{Val: x, Ptr: localSlot})

	deadLoad := fn.NewTemp(TypeI64, "dead_load")
	deadMul := fn.NewTemp(TypeI64, "dead_mul")
	deadMove := fn.NewTemp(TypeI64, "dead_move")
	deadDiv := fn.NewTemp(TypeI64, "dead_div")
	deadDec := fn.NewTemp(TypeDecimal, "dead_dec")
	sideCall := fn.NewTemp(TypeI64, "side_call")
	retVal := fn.NewTemp(TypeI64, "ret")

	fn.EntryBlock.AddInstruction(&LoadInst{Dest: deadLoad, Ptr: localSlot})
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpMul, Dest: deadMul, Left: deadLoad, Right: NewConstInt(3, TypeI64)})
	fn.EntryBlock.AddInstruction(&MoveInst{Dest: deadMove, Src: deadMul})
	// Trapping division and decimal arithmetic must never be deleted.
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpDiv, Dest: deadDiv, Left: x, Right: NewConstInt(0, TypeI64)})
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpAdd, Dest: deadDec, Left: NewConstInt(1, TypeDecimal), Right: NewConstInt(2, TypeDecimal)})
	fn.EntryBlock.AddInstruction(&CallInst{Dest: sideCall, Callee: "effect_fn", Args: []Value{x}})
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpAdd, Dest: retVal, Left: x, Right: NewConstInt(1, TypeI64)})
	fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: retVal})

	effect := NewFunction("effect_fn", TypeI64)
	ep := effect.AddParam("v", TypeI64)
	effect.EntryBlock.SetTerminator(&ReturnTerminator{Val: ep})

	prog := verifyPhase4TestProgram(t, fn, func(p *Program) { p.AddFunction(effect) })
	EliminateDeadInstructions(fn)
	assertVerifiedAfter(t, prog)

	hasDest := func(id int) bool {
		for _, inst := range fn.EntryBlock.Instructions {
			if d := inst.Result(); d != nil && d.ID == id {
				return true
			}
		}
		return false
	}
	if hasDest(deadLoad.ID) || hasDest(deadMul.ID) || hasDest(deadMove.ID) {
		t.Fatalf("expected chained dead pure instructions and dead local load to be removed")
	}
	if !hasDest(deadDiv.ID) || !hasDest(deadDec.ID) || !hasDest(sideCall.ID) {
		t.Fatalf("expected trapping division, decimal arithmetic, and call to be preserved")
	}
}

func TestPhase4_ReduceArithmeticStrength_IntOnlyStrictFloat(t *testing.T) {
	fn := NewFunction("strength_test", TypeF64)
	xi := fn.AddParam("xi", TypeI64)
	xf := fn.AddParam("xf", TypeF64)

	mul8 := fn.NewTemp(TypeI64, "mul8")
	add0 := fn.NewTemp(TypeI64, "add0")
	subSelf := fn.NewTemp(TypeI64, "sub_self")
	mulZero := fn.NewTemp(TypeI64, "mul0")
	divPow2 := fn.NewTemp(TypeI64, "div4")
	fMulZero := fn.NewTemp(TypeF64, "f_mul0")
	fAddZero := fn.NewTemp(TypeF64, "f_add0")
	sink := NewFunction("consume_i", TypeVoid)
	sink.AddParam("v", TypeI64)
	sink.EntryBlock.SetTerminator(&ReturnTerminator{})

	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpMul, Dest: mul8, Left: xi, Right: NewConstInt(8, TypeI64)})
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpAdd, Dest: add0, Left: mul8, Right: NewConstInt(0, TypeI64)})
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpSub, Dest: subSelf, Left: xi, Right: xi})
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpMul, Dest: mulZero, Left: NewConstInt(0, TypeI64), Right: xi})
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpDiv, Dest: divPow2, Left: xi, Right: NewConstInt(4, TypeI64)})
	fn.EntryBlock.AddInstruction(&CallInst{Callee: "consume_i", Args: []Value{add0}})
	fn.EntryBlock.AddInstruction(&CallInst{Callee: "consume_i", Args: []Value{subSelf}})
	fn.EntryBlock.AddInstruction(&CallInst{Callee: "consume_i", Args: []Value{mulZero}})
	fn.EntryBlock.AddInstruction(&CallInst{Callee: "consume_i", Args: []Value{divPow2}})
	// Floating point identities must NEVER be folded (-0.0, NaN safety).
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpMul, Dest: fMulZero, Left: xf, Right: NewConstFloat(0.0, TypeF64)})
	fn.EntryBlock.AddInstruction(&BinaryInst{Op: OpAdd, Dest: fAddZero, Left: fMulZero, Right: NewConstFloat(0.0, TypeF64)})
	fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: fAddZero})

	prog := verifyPhase4TestProgram(t, fn, func(p *Program) { p.AddFunction(sink) })
	ReduceArithmeticStrength(fn)
	assertVerifiedAfter(t, prog)

	var gotMul8, gotAdd0, gotSubSelf, gotMulZero, gotDiv, gotFMul, gotFAdd Instruction
	for _, inst := range fn.EntryBlock.Instructions {
		switch d := inst.Result(); {
		case d == mul8:
			gotMul8 = inst
		case d == add0:
			gotAdd0 = inst
		case d == subSelf:
			gotSubSelf = inst
		case d == mulZero:
			gotMulZero = inst
		case d == divPow2:
			gotDiv = inst
		case d == fMulZero:
			gotFMul = inst
		case d == fAddZero:
			gotFAdd = inst
		}
	}
	shl, ok := gotMul8.(*BinaryInst)
	if !ok || shl.Op != OpShl || shl.Right.(*ConstInt).Val != 3 {
		t.Fatalf("expected x * 8 -> shl x, 3, got %T (%v)", gotMul8, gotMul8)
	}
	if mv, ok := gotAdd0.(*MoveInst); !ok || mv.Src != mul8 {
		t.Fatalf("expected add 0 -> move, got %v", gotAdd0)
	}
	if mv, ok := gotSubSelf.(*MoveInst); !ok || mv.Src.(*ConstInt).Val != 0 {
		t.Fatalf("expected x - x -> 0, got %v", gotSubSelf)
	}
	if mv, ok := gotMulZero.(*MoveInst); !ok || mv.Src.(*ConstInt).Val != 0 {
		t.Fatalf("expected 0 * x -> 0, got %v", gotMulZero)
	}
	if b, ok := gotDiv.(*BinaryInst); !ok || b.Op != OpDiv {
		t.Fatalf("expected OpDiv preserved, got %v", gotDiv)
	}
	if b, ok := gotFMul.(*BinaryInst); !ok || b.Op != OpMul {
		t.Fatalf("expected float mul 0.0 untouched, got %v", gotFMul)
	}
	if b, ok := gotFAdd.(*BinaryInst); !ok || b.Op != OpAdd {
		t.Fatalf("expected float add 0.0 untouched, got %v", gotFAdd)
	}
}

func TestPhase4_EliminateRedundantBoundsChecks_RespectsMutations(t *testing.T) {
	fn := NewFunction("bounds_elim", TypeI64)
	arr := fn.AddParam("arr", ArrayType(TypeI64))
	idx := fn.AddParam("idx", TypeI64)

	bUpper := fn.NewBlock("check_upper")
	bSafe := fn.NewBlock("safe_use")
	bAfterMut := fn.NewBlock("after_mut")
	bOut := fn.NewBlock("out_val")
	bOob := fn.NewBlock("oob")

	// Entry: if idx >= 0 -> bUpper else bOob
	cGe0 := fn.NewTemp(TypeBool, "ge0")
	fn.EntryBlock.AddInstruction(&CompareInst{Op: OpCmpGe, Dest: cGe0, Left: idx, Right: NewConstInt(0, TypeI64)})
	fn.EntryBlock.SetTerminator(&BranchTerminator{Cond: cGe0, TrueBlock: bUpper, FalseBlock: bOob})

	// check_upper: if idx < len(arr) -> bSafe else bOob
	arrLen := fn.NewTemp(TypeI64, "len1")
	cLtLen := fn.NewTemp(TypeBool, "lt1")
	bUpper.AddInstruction(&CallBuiltinInst{Dest: arrLen, BuiltinID: "count", Args: []Value{arr}})
	bUpper.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: cLtLen, Left: idx, Right: arrLen})
	bUpper.SetTerminator(&BranchTerminator{Cond: cLtLen, TrueBlock: bSafe, FalseBlock: bOob})

	// safe_use: redundant bounds checks before mutation must be folded, then mutate arr.
	redGe0 := fn.NewTemp(TypeBool, "red_ge0")
	redLen := fn.NewTemp(TypeI64, "len2")
	redLtLen := fn.NewTemp(TypeBool, "red_lt")
	bSafe.AddInstruction(&CompareInst{Op: OpCmpGe, Dest: redGe0, Left: idx, Right: NewConstInt(0, TypeI64)})
	bSafe.AddInstruction(&CallBuiltinInst{Dest: redLen, BuiltinID: "count", Args: []Value{arr}})
	bSafe.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: redLtLen, Left: idx, Right: redLen})
	// Mutate arr after the safe comparisons.
	bSafe.AddInstruction(&ArraySetInst{Array: arr, Index: idx, Val: NewConstInt(42, TypeI64)})
	// Post-mutation check in same block must NOT be folded!
	postLen := fn.NewTemp(TypeI64, "len3")
	postLtLen := fn.NewTemp(TypeBool, "post_lt")
	bSafe.AddInstruction(&CallBuiltinInst{Dest: postLen, BuiltinID: "count", Args: []Value{arr}})
	bSafe.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: postLtLen, Left: idx, Right: postLen})
	bSafe.SetTerminator(&BranchTerminator{Cond: redLtLen, TrueBlock: bAfterMut, FalseBlock: bOob})

	bAfterMut.AddInstruction(&ArrayGetInst{Dest: fn.NewTemp(TypeI64, "elem"), Array: arr, Index: idx})
	bAfterMut.SetTerminator(&BranchTerminator{Cond: postLtLen, TrueBlock: bOut, FalseBlock: bOob})

	bOut.SetTerminator(&ReturnTerminator{Val: idx})
	bOob.SetTerminator(&ReturnTerminator{Val: NewConstInt(-1, TypeI64)})

	prog := verifyPhase4TestProgram(t, fn)
	EliminateRedundantBoundsChecks(fn)
	assertVerifiedAfter(t, prog)

	isConstBoolMove := func(inst Instruction, want bool) bool {
		mv, ok := inst.(*MoveInst)
		if !ok {
			return false
		}
		cb, ok := mv.Src.(*ConstBool)
		return ok && cb.Val == want
	}

	var sawPostCmp bool
	var foldedGe0, foldedLtLen bool
	for _, inst := range bSafe.Instructions {
		if d := inst.Result(); d != nil {
			switch d.ID {
			case redGe0.ID:
				foldedGe0 = isConstBoolMove(inst, true)
			case redLtLen.ID:
				foldedLtLen = isConstBoolMove(inst, true)
			case postLtLen.ID:
				_, sawPostCmp = inst.(*CompareInst)
			}
		}
	}
	if !foldedGe0 || !foldedLtLen {
		t.Fatalf("expected dominated bounds checks in bSafe to fold to MoveInst(true)")
	}
	if !sawPostCmp {
		t.Fatalf("expected bounds check after ArraySetInst mutation to remain a CompareInst")
	}

	// Also ensure PropagateCopies + simplifyConstantBranches folds the redundant branch to JumpTerminator.
	PropagateCopies(fn)
	FoldConstants(fn)
	simplifyConstantBranches(fn)
	assertVerifiedAfter(t, prog)
	if _, isJump := bSafe.Terminator.(*JumpTerminator); !isJump {
		t.Fatalf("expected bSafe redundant branch to collapse to JumpTerminator, got %T", bSafe.Terminator)
	}
}

func TestPhase4_ScalarReplaceNonEscapingStructs_LoopAndEscape(t *testing.T) {
	structLayout := &ClassLayout{
		Name:         "Vec2",
		IsStruct:     true,
		AllocSize:    typesystem.ObjectAllocationBytes(3),
		FieldOffsets: map[string]int32{"__joss_cls": 0, "x": 8, "y": 16},
		FieldTypes:   map[string]typesystem.Type{"x": typesystem.Parse("int"), "y": typesystem.Parse("int")},
	}

	t.Run("NonEscapingLoopStructZeroInit", func(t *testing.T) {
		fn := NewFunction("sroa_loop", TypeI64)
		n := fn.AddParam("n", TypeI64)
		sumSlot := fn.NewTemp(PtrType(TypeI64), "sum_slot")
		iSlot := fn.NewTemp(PtrType(TypeI64), "i_slot")
		fn.EntryBlock.AddInstruction(&AllocaInst{Dest: sumSlot, AllocType: TypeI64})
		fn.EntryBlock.AddInstruction(&AllocaInst{Dest: iSlot, AllocType: TypeI64})
		fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(0, TypeI64), Ptr: sumSlot})
		fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstInt(0, TypeI64), Ptr: iSlot})

		loopCond := fn.NewBlock("loop_cond")
		loopBody := fn.NewBlock("loop_body")
		loopExit := fn.NewBlock("loop_exit")
		fn.EntryBlock.SetTerminator(&JumpTerminator{Target: loopCond})

		iCur := fn.NewTemp(TypeI64, "i_cur")
		cond := fn.NewTemp(TypeBool, "cond")
		loopCond.AddInstruction(&LoadInst{Dest: iCur, Ptr: iSlot})
		loopCond.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: cond, Left: iCur, Right: n})
		loopCond.SetTerminator(&BranchTerminator{Cond: cond, TrueBlock: loopBody, FalseBlock: loopExit})

		vecType := PtrType(StructType("Vec2", nil))
		vObj := fn.NewTemp(vecType, "vec")
		loopBody.AddInstruction(&NewObjectInst{Dest: vObj, ClassName: "Vec2"})
		iVal := fn.NewTemp(TypeI64, "i_body")
		loopBody.AddInstruction(&LoadInst{Dest: iVal, Ptr: iSlot})
		loopBody.AddInstruction(&StoreFieldInst{Obj: vObj, FieldName: "x", Val: iVal})
		lx := fn.NewTemp(TypeI64, "vx")
		ly := fn.NewTemp(TypeI64, "vy")
		loopBody.AddInstruction(&LoadFieldInst{Dest: lx, Obj: vObj, FieldName: "x"})
		// Field y is not written on every iteration; SROA must zero-init it at NewObjectInst site!
		loopBody.AddInstruction(&LoadFieldInst{Dest: ly, Obj: vObj, FieldName: "y"})
		addXY := fn.NewTemp(TypeI64, "xy")
		sOld := fn.NewTemp(TypeI64, "s_old")
		sNew := fn.NewTemp(TypeI64, "s_new")
		iNext := fn.NewTemp(TypeI64, "i_next")
		loopBody.AddInstruction(&BinaryInst{Op: OpAdd, Dest: addXY, Left: lx, Right: ly})
		loopBody.AddInstruction(&LoadInst{Dest: sOld, Ptr: sumSlot})
		loopBody.AddInstruction(&BinaryInst{Op: OpAdd, Dest: sNew, Left: sOld, Right: addXY})
		loopBody.AddInstruction(&StoreInst{Val: sNew, Ptr: sumSlot})
		loopBody.AddInstruction(&BinaryInst{Op: OpAdd, Dest: iNext, Left: iVal, Right: NewConstInt(1, TypeI64)})
		loopBody.AddInstruction(&StoreInst{Val: iNext, Ptr: iSlot})
		loopBody.SetTerminator(&JumpTerminator{Target: loopCond})

		retSum := fn.NewTemp(TypeI64, "ret_sum")
		loopExit.AddInstruction(&LoadInst{Dest: retSum, Ptr: sumSlot})
		loopExit.SetTerminator(&ReturnTerminator{Val: retSum})

		prog := verifyPhase4TestProgram(t, fn, func(p *Program) { p.ClassLayouts["Vec2"] = structLayout })
		sroaSlots := ScalarReplaceNonEscapingStructs(prog, fn)
		if len(sroaSlots) != 2 {
			t.Fatalf("expected 2 SROA stack slots for Vec2, got %d", len(sroaSlots))
		}
		assertVerifiedAfter(t, prog)

		zeroStoresInLoop := 0
		for _, inst := range loopBody.Instructions {
			if st, ok := inst.(*StoreInst); ok {
				if c, isConst := st.Val.(*ConstInt); isConst && c.Val == 0 {
					zeroStoresInLoop++
				}
			}
		}
		if zeroStoresInLoop != 2 {
			t.Fatalf("expected loop_body to re-zero both struct fields at allocation site, got %d", zeroStoresInLoop)
		}

		if err := OptimizeProgram(prog); err != nil {
			t.Fatalf("OptimizeProgram failed: %v", err)
		}

		for _, blk := range fn.Blocks {
			for _, inst := range blk.Instructions {
				switch inst.(type) {
				case *NewObjectInst, *LoadFieldInst, *StoreFieldInst:
					t.Fatalf("expected non-escaping struct allocation/field accesses eliminated in %s, still saw %T (%v)", blk.Label, inst, inst)
				}
				if al, ok := inst.(*AllocaInst); ok && al.Dest != nil && sroaSlots[al.Dest.ID] {
					t.Fatalf("expected OptimizeProgram to promote SROA slots into SSA registers cleanly, still saw %v", al)
				}
			}
		}
	})

	t.Run("EscapingStructPreserved", func(t *testing.T) {
		fn := NewFunction("escaping_struct", PtrType(StructType("Vec2", nil)))
		vObj := fn.NewTemp(PtrType(StructType("Vec2", nil)), "vec")
		fn.EntryBlock.AddInstruction(&NewObjectInst{Dest: vObj, ClassName: "Vec2"})
		fn.EntryBlock.AddInstruction(&StoreFieldInst{Obj: vObj, FieldName: "x", Val: NewConstInt(5, TypeI64)})
		fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: vObj})

		prog := verifyPhase4TestProgram(t, fn, func(p *Program) { p.ClassLayouts["Vec2"] = structLayout })
		ScalarReplaceNonEscapingStructs(prog, fn)
		assertVerifiedAfter(t, prog)

		var sawNew bool
		for _, inst := range fn.EntryBlock.Instructions {
			if _, ok := inst.(*NewObjectInst); ok {
				sawNew = true
			}
		}
		if !sawNew {
			t.Fatalf("expected escaping struct allocation to be preserved")
		}
	})
}
