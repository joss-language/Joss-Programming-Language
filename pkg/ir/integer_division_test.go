package ir

import "testing"

func TestCheckedTruncationSelection(t *testing.T) {
	fn := NewFunction("convert", TypeI64)
	x := fn.AddParam("x", TypeF64)
	dest := fn.NewTemp(TypeI64, "result")
	for _, inst := range []Instruction{
		&CallBuiltinInst{Dest: dest, BuiltinID: "intval", Args: []Value{x}},
		&CallInst{Dest: dest, Callee: "intval", Args: []Value{x}},
	} {
		got, ok := CheckedIntegerInstruction(fn, inst).(*CallInst)
		if !ok || got.Callee != checkedTruncation || got.Dest != dest || got.Args[0] != x {
			t.Fatalf("wrong truncation selection: %v", got)
		}
		owner := NewFunction(checkedTruncation, TypeI64)
		owner.SourceFile = divisionSource
		if CheckedIntegerInstruction(owner, inst) != inst {
			t.Fatal("recursive truncation")
		}
	}
}

func TestCheckedDivisionSelection(t *testing.T) {
	fn := NewFunction("operations", TypeI64)
	x := fn.AddParam("x", TypeI64)
	y := fn.AddParam("y", TypeI64)
	for _, tc := range []struct {
		op      Opcode
		divisor Value
		owner   string
	}{
		{OpDiv, y, checkedQuotient}, {OpMod, y, checkedRemainder},
		{OpDiv, NewConstInt(0, TypeI64), checkedQuotient}, {OpMod, NewConstInt(-1, TypeI64), checkedRemainder},
		{OpDiv, NewConstInt(-2, TypeI64), ""}, {OpMod, NewConstInt(5, TypeI64), ""}, {OpAdd, y, ""},
	} {
		inst := &BinaryInst{Op: tc.op, Left: x, Right: tc.divisor, Dest: fn.NewTemp(TypeI64, "result")}
		got := CheckedIntegerInstruction(fn, inst)
		if tc.owner == "" {
			if got != inst {
				t.Fatalf("unexpected call for %v", tc)
			}
			continue
		}
		call, ok := got.(*CallInst)
		if !ok || call.Callee != tc.owner || call.Dest != inst.Dest || len(call.Args) != 2 || call.Args[0] != x || call.Args[1] != tc.divisor {
			t.Fatalf("incorrect division ABI for %v", tc)
		}
	}
}

func TestCheckedDivisionOwnerAndFolding(t *testing.T) {
	for _, op := range []Opcode{OpDiv, OpMod} {
		p := NewProgram("trap")
		f := NewFunction("main", TypeI64)
		p.AddFunction(f)
		result := f.NewTemp(TypeI64, "result")
		rhs := int64(0)
		if op == OpDiv {
			rhs = -1
		}
		f.EntryBlock.AddInstruction(&BinaryInst{Dest: result, Op: op, Left: NewConstInt(-1<<63, TypeI64), Right: NewConstInt(rhs, TypeI64)})
		f.EntryBlock.SetTerminator(&ReturnTerminator{Val: result})
		if err := OptimizeProgram(p); err != nil {
			t.Fatal(err)
		}
		if len(f.EntryBlock.Instructions) != 1 {
			t.Fatal("folded a fault into a constant")
		}
		if _, ok := f.EntryBlock.Instructions[0].(*BinaryInst); !ok {
			t.Fatal("lost checked operation")
		}
	}
	p := NewProgram("reserved")
	p.AddFunction(NewFunction("fn_"+checkedRemainder, TypeI64))
	if err := EmitCheckedDivision(p, func(...string) bool { return true }, func(*Function) error { t.Fatal("emission before reservation check"); return nil }); err == nil {
		t.Fatal("accepted a reserved alias")
	}
}

func TestPartialIntegerRatioLinkage(t *testing.T) {
	for _, truncate := range []bool{false, true} {
		p := NewProgram("partial")
		linked, err := LinkIntegerRatio(p, truncate)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Functions) != 0 || linked.Functions[integerRatio] == nil || linked.Functions["__joss_exact_division_operand"] == nil || (linked.Functions[truncateRatio] != nil) != truncate {
			t.Fatal("incorrect division dependency closure")
		}
		if err := NewVerifier().Verify(linked); err != nil {
			t.Fatal(err)
		}
		if again, err := LinkIntegerRatio(linked, truncate); err != nil || again != linked {
			t.Fatalf("repeat link: %v", err)
		}
		linked.Functions[integerRatio].SourceFile = "user.joss"
		if _, err := LinkIntegerRatio(linked, truncate); err == nil {
			t.Fatal("accepted foreign ratio owner")
		}
	}
}
