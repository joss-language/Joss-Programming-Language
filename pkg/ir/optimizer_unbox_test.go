package ir

import "testing"

func TestOptimizerEliminatesRedundantBoxUnbox(t *testing.T) {
	fn := NewFunction("box_unbox_test", TypeI64)
	bb := fn.NewBlock("entry")

	orig := fn.NewTemp(TypeI64, "orig")
	boxed := fn.NewTemp(TypeMixed, "boxed")
	unboxed := fn.NewTemp(TypeI64, "unboxed")

	bb.AddInstruction(&MoveInst{Dest: orig, Src: &ConstInt{Val: 77, ValueType: TypeI64}})
	bb.AddInstruction(&BoxValueInst{Dest: boxed, Val: orig})
	bb.AddInstruction(&UnboxValueInst{Dest: unboxed, Val: boxed})
	bb.Terminator = &ReturnTerminator{Val: unboxed}

	EliminateRedundantBoxing(fn)

	mv, ok := bb.Instructions[2].(*MoveInst)
	if !ok {
		t.Fatalf("expected UnboxValueInst to be replaced with MoveInst, got %T", bb.Instructions[2])
	}
	if mv.Dest != unboxed || mv.Src != orig {
		t.Fatalf("unexpected MoveInst: dest=%v src=%v", mv.Dest, mv.Src)
	}
}
