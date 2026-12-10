package native

import (
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func assertNoOverlappingRegisters(t *testing.T, res *RegAllocResult) {
	t.Helper()
	var allocated []*LiveInterval
	for _, iv := range res.Intervals {
		if !iv.Spilled && iv.Reg >= 0 {
			allocated = append(allocated, iv)
		}
	}
	for i := 0; i < len(allocated); i++ {
		for j := i + 1; j < len(allocated); j++ {
			a, b := allocated[i], allocated[j]
			if a.Reg != b.Reg {
				continue
			}
			if a.Start <= b.End && b.Start <= a.End {
				t.Fatalf("overlapping intervals share register %d: %+v vs %+v", a.Reg, a, b)
			}
		}
	}
}

func TestAllocateRegisters_NonOverlappingReuseAndSpill(t *testing.T) {
	fn := ir.NewFunction("regalloc_test", ir.TypeI64)
	bb := fn.NewBlock("entry")

	// Sequential non-overlapping temps should reuse registers cleanly.
	t1 := fn.NewTemp(ir.TypeI64, "t1")
	t2 := fn.NewTemp(ir.TypeI64, "t2")
	bb.AddInstruction(&ir.MoveInst{Dest: t1, Src: &ir.ConstInt{Val: 1, ValueType: ir.TypeI64}})
	bb.AddInstruction(&ir.MoveInst{Dest: t2, Src: &ir.ConstInt{Val: 2, ValueType: ir.TypeI64}})

	// Create 8 simultaneously live temps to force spilling on x86_64 (5 regs) while fitting ARM64 (10 regs).
	live := make([]*ir.TempValue, 8)
	for i := 0; i < 8; i++ {
		live[i] = fn.NewTemp(ir.TypeI64, "live")
		bb.AddInstruction(&ir.MoveInst{Dest: live[i], Src: &ir.ConstInt{Val: int64(i + 10), ValueType: ir.TypeI64}})
	}
	acc := fn.NewTemp(ir.TypeI64, "acc")
	bb.AddInstruction(&ir.MoveInst{Dest: acc, Src: live[0]})
	for i := 1; i < 8; i++ {
		next := fn.NewTemp(ir.TypeI64, "sum")
		bb.AddInstruction(&ir.BinaryInst{Dest: next, Op: ir.OpAdd, Left: acc, Right: live[i]})
		acc = next
	}
	bb.Terminator = &ir.ReturnTerminator{Val: acc}

	x64Res := AllocateRegisters(fn, X86_64CalleeSavedPool)
	assertNoOverlappingRegisters(t, x64Res)
	spilled := 0
	for _, tv := range live {
		if _, ok := x64Res.AssignedReg(tv.ID); !ok {
			spilled++
		}
	}
	if spilled == 0 {
		t.Fatalf("expected at least 3 spills when 8 temps are live on x86_64 5-reg pool")
	}

	armRes := AllocateRegisters(fn, ARM64CalleeSavedPool)
	assertNoOverlappingRegisters(t, armRes)
	for _, tv := range live {
		if _, ok := armRes.AssignedReg(tv.ID); !ok {
			t.Fatalf("expected all 8 live temps to fit in ARM64 10-reg pool without spilling")
		}
	}
}

func TestAllocateRegisters_LoopBackEdgeExtendsLiveness(t *testing.T) {
	fn := ir.NewFunction("loop_test", ir.TypeI64)
	entry := fn.NewBlock("entry")
	loop := fn.NewBlock("loop")
	exit := fn.NewBlock("exit")

	outer := fn.NewTemp(ir.TypeI64, "outer")
	entry.AddInstruction(&ir.MoveInst{Dest: outer, Src: &ir.ConstInt{Val: 42, ValueType: ir.TypeI64}})
	entry.Terminator = &ir.JumpTerminator{Target: loop}

	inner := fn.NewTemp(ir.TypeI64, "inner")
	loop.AddInstruction(&ir.BinaryInst{Dest: inner, Op: ir.OpAdd, Left: outer, Right: &ir.ConstInt{Val: 1, ValueType: ir.TypeI64}})
	cond := fn.NewTemp(ir.TypeBool, "cond")
	loop.AddInstruction(&ir.CompareInst{Dest: cond, Op: ir.OpCmpLt, Left: inner, Right: &ir.ConstInt{Val: 100, ValueType: ir.TypeI64}})
	loop.Terminator = &ir.BranchTerminator{Cond: cond, TrueBlock: loop, FalseBlock: exit}

	exit.Terminator = &ir.ReturnTerminator{Val: inner}

	res := AllocateRegisters(fn, X86_64CalleeSavedPool)
	assertNoOverlappingRegisters(t, res)
	rOuter, okO := res.AssignedReg(outer.ID)
	rInner, okI := res.AssignedReg(inner.ID)
	if !okO || !okI {
		t.Fatalf("expected both outer and inner to get registers")
	}
	if rOuter == rInner {
		t.Fatalf("loop-carried outer (%d) and inner (%d) must not share register %d", outer.ID, inner.ID, rOuter)
	}
}
