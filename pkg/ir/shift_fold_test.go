package ir

import "testing"

func TestArithmeticShiftFolding(t *testing.T) {
	for _, tc := range []struct {
		op         Opcode
		x, n, want int64
	}{
		{OpShl, 3, 64, 3}, {OpShl, 3, 65, 6}, {OpShl, 1, -1, -1 << 63},
		{OpShr, -9, 64, -9}, {OpShr, -9, 65, -5}, {OpShr, -9, -1, -1},
	} {
		f := NewFunction("shift", TypeI64)
		result := f.NewTemp(TypeI64, "result")
		f.EntryBlock.AddInstruction(&BinaryInst{Dest: result, Op: tc.op, Left: NewConstInt(tc.x, TypeI64), Right: NewConstInt(tc.n, TypeI64)})
		f.EntryBlock.SetTerminator(&ReturnTerminator{Val: result})
		FoldConstants(f)
		m, ok := f.EntryBlock.Instructions[0].(*MoveInst)
		if !ok || m.Src.(*ConstInt).Val != tc.want {
			t.Errorf("fold %v: %v", tc, f.EntryBlock.Instructions)
		}
	}
}

func TestArithmeticNotRequiresBoolean(t *testing.T) {
	p := NewProgram("badnot")
	f := NewFunction("main", TypeBool)
	p.AddFunction(f)
	dest := f.NewTemp(TypeBool, "badnot")
	f.EntryBlock.AddInstruction(&UnaryInst{Dest: dest, Op: OpNot, Val: NewConstInt(1, TypeI64)})
	f.EntryBlock.SetTerminator(&ReturnTerminator{Val: dest})
	if err := NewVerifier().Verify(p); err == nil {
		t.Fatal("untyped logical negation accepted")
	}
}
