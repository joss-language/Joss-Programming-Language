package native

import (
	"bytes"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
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

func TestAllocateRegistersKeepsManagedRootsAcrossSafepoints(t *testing.T) {
	for name, pool := range map[string][]int{"amd64": X86_64CalleeSavedPool, "arm64": ARM64CalleeSavedPool} {
		t.Run(name, func(t *testing.T) {
			fn := ir.NewFunction("roots", ir.TypeMixed)
			block := fn.EntryBlock
			scalar := fn.NewTemp(ir.TypeI64, "scalar")
			arg := fn.NewTemp(ir.TypeString, "argument")
			root := fn.NewTemp(ir.TypeMixed, "root")
			result := fn.NewTemp(ir.TypeMixed, "result")
			block.AddInstruction(&ir.MoveInst{Dest: scalar, Src: ir.NewConstInt(42, ir.TypeI64)})
			block.AddInstruction(&ir.MoveInst{Dest: arg, Src: ir.NewConstString("live")})
			block.AddInstruction(&ir.BoxValueInst{Dest: root, Val: scalar})
			block.AddInstruction(&ir.CallBuiltinInst{BuiltinID: "await", Args: []ir.Value{arg}})
			block.AddInstruction(&ir.CallInst{Callee: "consume", Args: []ir.Value{root, scalar}, Dest: result})
			block.SetTerminator(&ir.ReturnTerminator{Val: result})
			res := AllocateRegisters(fn, pool)
			for _, v := range []*ir.TempValue{root, arg} {
				if _, reg := res.AssignedReg(v.ID); reg || !res.Intervals[v.ID].Spilled {
					t.Fatalf("root %s hidden in register", v)
				}
			}
			for _, v := range []*ir.TempValue{scalar, result} {
				if _, reg := res.AssignedReg(v.ID); !reg {
					t.Fatalf("unnecessary spill for %s", v)
				}
			}
		})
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

func TestAllocateRegistersSavedSlots(t *testing.T) {
	for _, cpu := range []string{"amd64", "arm64"} {
		abi, err := leaf.Stack(cpu)
		if err != nil {
			t.Fatal(err)
		}
		fn := ir.NewFunction("preserve", ir.TypeI64)
		var live []*ir.TempValue
		for i := range 3 {
			tmp := fn.NewTemp(ir.TypeI64, "input")
			live = append(live, tmp)
			fn.EntryBlock.AddInstruction(&ir.MoveInst{Dest: tmp, Src: ir.NewConstInt(int64(i), ir.TypeI64)})
		}
		fn.EntryBlock.AddInstruction(&ir.CallInst{Callee: "consume", Args: []ir.Value{live[0], live[1], live[2]}})
		fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
		alloc := allocateFrameRegisters(fn, abi, map[int]bool{live[1].ID: true}, 7)
		if _, ok := alloc.AssignedReg(live[1].ID); ok || len(alloc.UsedCalleeSaved) != 2 {
			t.Fatalf("%s: saved excluded temporary: %+v", cpu, alloc)
		}
		for _, restore := range []bool{false, true} {
			var got, want bytes.Buffer
			var w registerWriter
			w.saved(&got, abi, alloc, restore)
			order := []int{0, 1}
			if restore {
				order = []int{1, 0}
			}
			for _, i := range order {
				reg, ok := alloc.AssignedReg(live[2*i].ID)
				if !ok {
					t.Fatal("live temporary incorrectly spilled")
				}
				code, n, err := abi.SavedRegister(reg, 7+i, restore)
				if err != nil {
					t.Fatal(err)
				}
				want.Write(code[:n])
			}
			if w.err != nil || !bytes.Equal(got.Bytes(), want.Bytes()) {
				t.Fatalf("%s restore=%v got %x want %x (%v)", cpu, restore, got.Bytes(), want.Bytes(), w.err)
			}
		}
	}
}
