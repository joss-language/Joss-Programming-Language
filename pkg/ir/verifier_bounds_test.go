package ir

import "testing"

func TestBoundsProofDistinguishesStringLengths(t *testing.T) {
	// Ordinary text has a byte length but its binary header lookup returns -1.
	fn := NewFunction("text_bounds", TypeBool)
	word := fn.AddParam("word", TypeI64)
	idx := fn.AddParam("idx", TypeI64)
	upper, read, fail := fn.NewBlock("upper"), fn.NewBlock("read"), fn.NewBlock("fail")
	ge := fn.NewTemp(TypeBool, "ge")
	fn.EntryBlock.AddInstruction(&CompareInst{Op: OpCmpGe, Dest: ge, Left: idx, Right: NewConstInt(0, TypeI64)})
	fn.EntryBlock.SetTerminator(&BranchTerminator{Cond: ge, TrueBlock: upper, FalseBlock: fail})
	check := func(block *BasicBlock, name string) Value {
		n, ok := fn.NewTemp(TypeI64, "n"), fn.NewTemp(TypeBool, "ok")
		block.AddInstruction(&CallRuntimeInst{Dest: n, Func: name, Args: []Value{word}})
		block.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: ok, Left: idx, Right: n})
		return ok
	}
	upper.SetTerminator(&BranchTerminator{Cond: check(upper, "__joss_managed_string_length"), TrueBlock: read, FalseBlock: fail})
	read.SetTerminator(&ReturnTerminator{Val: check(read, "__joss_managed_string_binary_length")})
	fail.SetTerminator(&ReturnTerminator{Val: NewConstBool(false)})
	prog := verifyPhase4TestProgram(t, fn)
	EliminateRedundantBoundsChecks(fn)
	assertVerifiedAfter(t, prog)
	if _, ok := read.Instructions[1].(*CompareInst); !ok {
		t.Fatal("text length cannot prove a binary header exists")
	}
}

func TestBoundsProofRequiresCurrentLength(t *testing.T) {
	for _, tc := range []struct {
		name              string
		entry, exit, fold bool
	}{
		{"unchanged", true, true, true},
		{"same successor", false, false, false},
		{"mutation after comparison", false, false, false},
		{"mutation before check", false, false, false},
		{"mutation through alias", true, false, false},
		{"array pop through alias", true, false, false},
		{"fresh length after mutation", true, true, true},
		{"mutation on one path", false, false, false},
		{"mutation on one checked path", false, false, false},
		{"previous length after growth", true, true, false},
	} {
		scenario := tc.name
		t.Run(scenario, func(t *testing.T) {
			fn := NewFunction("bounds", TypeBool)
			collectionType := PtrType(StructType("map", nil))
			if scenario == "previous length after growth" || scenario == "array pop through alias" {
				collectionType = ArrayType(TypeI64)
			}
			collection := fn.AddParam("collection", collectionType)
			idx := fn.AddParam("idx", TypeI64)
			lower := fn.NewBlock("lower")
			upper := fn.NewBlock("upper")
			read := fn.NewBlock("read")
			fail := fn.NewBlock("fail")
			length := func(b *BasicBlock) Value {
				n := fn.NewTemp(TypeI64, "length")
				b.AddInstruction(&CallBuiltinInst{Dest: n, BuiltinID: "count", Args: []Value{collection}})
				return n
			}
			mutate := func(b *BasicBlock, target Value) {
				if scenario != "array pop through alias" {
					b.AddInstruction(&MapDeleteInst{Map: target, Key: NewConstString("second")})
					return
				}
				// The current runtime only reads the last item. Keep the
				// conservative call barrier even for an aliased argument.
				b.AddInstruction(&CallBuiltinInst{BuiltinID: "array_pop", Args: []Value{target}})
			}
			old := length(fn.EntryBlock)
			if scenario == "mutation before check" || scenario == "fresh length after mutation" {
				mutate(fn.EntryBlock, collection)
			}
			if scenario == "previous length after growth" {
				fn.EntryBlock.AddInstruction(&CallBuiltinInst{BuiltinID: "array_push", Args: []Value{collection, NewConstInt(9, TypeI64)}})
			}
			branchMutation := func(from, to *BasicBlock) {
				flag := fn.AddParam("flag", TypeBool)
				change := fn.NewBlock("change")
				from.SetTerminator(&BranchTerminator{Cond: flag, TrueBlock: change, FalseBlock: to})
				mutate(change, collection)
				change.SetTerminator(&JumpTerminator{Target: to})
			}
			if scenario == "mutation on one path" {
				branchMutation(fn.EntryBlock, lower)
			} else {
				fn.EntryBlock.SetTerminator(&JumpTerminator{Target: lower})
			}
			ge := fn.NewTemp(TypeBool, "ge")
			lower.AddInstruction(&CompareInst{Op: OpCmpGe, Dest: ge, Left: idx, Right: NewConstInt(0, TypeI64)})
			lower.SetTerminator(&BranchTerminator{Cond: ge, TrueBlock: upper, FalseBlock: fail})
			n := old
			if scenario == "fresh length after mutation" || scenario == "previous length after growth" {
				n = length(upper)
			}
			lt := fn.NewTemp(TypeBool, "lt")
			upper.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: lt, Left: idx, Right: n})
			if scenario == "mutation after comparison" {
				mutate(upper, collection)
			}
			reject := fail
			if scenario == "same successor" {
				reject = read
			}
			accept := read
			if scenario == "mutation on one checked path" {
				accept = fn.NewBlock("checked")
				branchMutation(accept, read)
			}
			upper.SetTerminator(&BranchTerminator{Cond: lt, TrueBlock: accept, FalseBlock: reject})
			fail.SetTerminator(&ReturnTerminator{Val: NewConstBool(false)})
			if scenario == "mutation through alias" || scenario == "array pop through alias" {
				alias := fn.NewTemp(collection.Type(), "alias")
				read.AddInstruction(&MoveInst{Dest: alias, Src: collection})
				mutate(read, alias)
			}
			current := length(read)
			if scenario == "previous length after growth" {
				current = old
			}
			check := fn.NewTemp(TypeBool, "check")
			read.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: check, Left: idx, Right: current})
			after := fn.NewBlock("after")
			read.SetTerminator(&JumpTerminator{Target: after})
			after.SetTerminator(&ReturnTerminator{Val: check})
			prog := NewProgram("bounds")
			prog.AddFunction(fn)
			if err := NewVerifier().Verify(prog); err != nil {
				t.Fatal(err)
			}
			proofs := ComputeBoundsProofs(fn)
			if got := proofs.HasProof(read, collection, idx); got != tc.entry {
				t.Errorf("proof at block entry = %v, want %v", got, tc.entry)
			}

			if got := proofs.HasProof(after, collection, idx); got != tc.exit {
				t.Errorf("proof after block = %v, want %v", got, tc.exit)
			}
			EliminateRedundantBoundsChecks(fn)
			if err := NewVerifier().Verify(prog); err != nil {
				t.Fatal(err)
			}
			last := read.Instructions[len(read.Instructions)-1]
			if tc.fold {
				mv, ok := last.(*MoveInst)
				if !ok {
					t.Fatalf("expected folded comparison, got %T", last)
				}
				if b, ok := mv.Src.(*ConstBool); !ok || !b.Val {
					t.Errorf("expected true, got %v", mv.Src)
				}
			} else if _, ok := last.(*CompareInst); !ok {
				t.Errorf("expected comparison, got %T", last)
			}
		})
	}
}
