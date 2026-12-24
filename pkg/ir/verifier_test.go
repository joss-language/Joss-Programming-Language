package ir

import (
	"math"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/typesystem"
)

func TestVerifySparseTemporaryIDs(t *testing.T) {
	p := NewProgram("sparse")
	fn := NewFunction("main", TypeI64)
	first := fn.NewTemp(TypeI64, "first")
	last := fn.NewTemp(TypeI64, "last")
	last.ID = math.MaxInt - 1
	fn.NextTempID = math.MaxInt
	fn.EntryBlock.AddInstruction(&MoveInst{Dest: first, Src: NewConstInt(42, TypeI64)})
	fn.EntryBlock.AddInstruction(&MoveInst{Dest: last, Src: first})
	fn.EntryBlock.SetTerminator(&ReturnTerminator{Val: last})
	p.AddFunction(fn)
	if err := NewVerifier().Verify(p); err != nil {
		t.Fatal(err)
	}
	fn.EntryBlock.AddInstruction(&MoveInst{Dest: last, Src: first})
	if err := NewVerifier().Verify(p); err == nil || !strings.Contains(err.Error(), "duplicada") {
		t.Fatalf("sparse duplicate was not rejected: %v", err)
	}
}

func TestVerifyMalformedIR(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*Program, *Function)
	}{
		{"nil block", "bloque nil", func(_ *Program, f *Function) { f.Blocks = append(f.Blocks, nil) }},
		{"typed nil instruction", "instrucción nil", func(_ *Program, f *Function) { f.EntryBlock.AddInstruction((*StoreInst)(nil)) }},
		{"typed nil operand", "operando nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&StoreInst{Ptr: (*TempValue)(nil), Val: NewConstBool(true)})
		}},
		{"typed nil terminator", "carece de terminador", func(_ *Program, f *Function) { f.EntryBlock.SetTerminator((*ReturnTerminator)(nil)) }},
		{"foreign block", "sucesor", func(_ *Program, f *Function) {
			f.EntryBlock.SetTerminator(&JumpTerminator{Target: NewBasicBlock(0, "entry")})
		}},
		{"cyclic type", "tipo de retorno", func(_ *Program, f *Function) { f.ReturnType = Type{Kind: TypeKindPtr, Elem: &f.ReturnType} }},
		{"duplicate", "duplicada", func(_ *Program, f *Function) {
			tmp := f.NewTemp(TypeBool, "flag")
			for j := 0; j < 2; j++ {
				f.EntryBlock.AddInstruction(&MoveInst{Dest: tmp, Src: NewConstBool(true)})
			}
		}},
		{"early use", "no domina", func(_ *Program, f *Function) {
			tmp := f.NewTemp(TypeBool, "flag")
			f.EntryBlock.AddInstruction(&MoveInst{Dest: tmp, Src: tmp})
		}},
		{"terminator use", "sin definición", func(_ *Program, f *Function) {
			f.ReturnType = TypeBool
			f.EntryBlock.SetTerminator(&ReturnTerminator{Val: f.NewTemp(TypeBool, "flag")})
		}},
		{"forged type", "sin definición", func(_ *Program, f *Function) {
			tmp := f.NewTemp(TypeBool, "flag")
			f.EntryBlock.AddInstruction(&MoveInst{Dest: tmp, Src: NewConstBool(true)})
			f.EntryBlock.AddInstruction(&LoadInst{Dest: f.NewTemp(TypeI64, "read"), Ptr: &TempValue{ID: tmp.ID, ValueType: PtrType(TypeI64)}})
		}},
		{"null address", "puntero", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&LoadInst{Dest: f.NewTemp(TypeI64, "read"), Ptr: NewConstNull(PtrType(TypeI64))})
		}},
		{"invalid store", "store incompatible", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&StoreInst{Ptr: f.AddParam("ptr", PtrType(TypeI64)), Val: NewConstString("x")})
		}},
		{"await missing", "await requiere un Future", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&CallBuiltinInst{BuiltinID: "await"})
		}},
		{"await untyped", "await requiere un Future", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&CallBuiltinInst{BuiltinID: "await", Args: []Value{f.AddParam("value", TypeMixed)}})
		}},
		{"await pointer", "await requiere un Future", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&CallBuiltinInst{BuiltinID: "await", Args: []Value{f.AddParam("ptr", PtrType(TypeI64))}})
		}},
		{"await extra", "await requiere un Future", func(_ *Program, f *Function) {
			task := f.AddParam("task", PtrType(StructType("Future", nil)))
			f.EntryBlock.AddInstruction(&CallBuiltinInst{BuiltinID: "await", Args: []Value{task, task}})
		}},
		{"invalid extern", "firma extern", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&ExternCallInst{Symbol: "x", ArgTypes: []Type{TypeI64}})
		}},
		{"missing argument", "falta argumento", func(_ *Program, f *Function) {
			f.AddParam("x", TypeI64)
			f.EntryBlock.AddInstruction(&CallInst{Callee: f.Name})
		}},
		{"wrong return", "retorno inválido", func(_ *Program, f *Function) {
			f.ReturnType = TypeI64
			f.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstString("x")})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram("bad")
			f := NewFunction("main", TypeVoid)
			p.AddFunction(f)
			f.EntryBlock.SetTerminator(&ReturnTerminator{})
			tc.edit(p, f)
			if err := NewVerifier().Verify(p); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestVerifyClassBounds(t *testing.T) {
	p := NewProgram("layout")
	for _, layout := range []*ClassLayout{
		{AllocSize: math.MaxUint32},
		{AllocSize: 16, FieldOffsets: map[string]int32{"x": -8}},
		{AllocSize: 16, FieldOffsets: map[string]int32{"x": 4}},
		{AllocSize: 16, FieldOffsets: map[string]int32{"x": 16}},
		{AllocSize: 16, FieldOffsets: map[string]int32{"x": 8, "y": 8}},
	} {
		p.ClassLayouts["Sample"] = layout
		if err := NewVerifier().Verify(p); err == nil {
			t.Fatalf("accepted invalid class layout %+v", layout)
		}
	}
}

func TestVerifyBufferLifetimeFollowsSSACopies(t *testing.T) {
	p := NewProgram("lifetime")
	f := NewFunction("main", TypeI64)
	p.AddFunction(f)
	buf := f.NewTemp(PtrType(StructType("JossBuffer", nil)), "buf")
	alias := f.NewTemp(buf.Type(), "alias")
	size := f.NewTemp(TypeI64, "size")
	f.EntryBlock.AddInstruction(&NewObjectInst{Dest: buf, ClassName: "JossBuffer"})
	f.EntryBlock.AddInstruction(&MoveInst{Dest: alias, Src: buf})
	f.EntryBlock.AddInstruction(&CallInst{Callee: "JossBuffer_free", Args: []Value{alias}})
	next := f.NewBlock("next")
	f.EntryBlock.SetTerminator(&JumpTerminator{Target: next})
	next.AddInstruction(&CallInst{Dest: size, Callee: "JossBuffer_get", Args: []Value{buf, NewConstInt(0, TypeI64)}})
	next.SetTerminator(&ReturnTerminator{Val: size})
	if err := NewVerifier().Verify(p); err == nil || !strings.Contains(err.Error(), "liberado") {
		t.Fatalf("expected lifetime error: %v", err)
	}
}

func TestOptimizePreservesABIReinterpretation(t *testing.T) {
	p := NewProgram("bits")
	f := NewFunction("main", TypeF64)
	p.AddFunction(f)
	bits := f.AddParam("bits", TypeI64)
	decoded := f.NewTemp(TypeF64, "decoded")
	f.EntryBlock.AddInstruction(&MoveInst{Dest: decoded, Src: bits})
	f.EntryBlock.SetTerminator(&ReturnTerminator{Val: decoded})
	if err := OptimizeProgram(p); err != nil {
		t.Fatal(err)
	}
	if err := NewVerifier().Verify(p); err != nil {
		t.Fatal(err)
	}
	if got := f.EntryBlock.Terminator.(*ReturnTerminator).Val; got != decoded {
		t.Errorf("ABI move lost: %v", got)
	}
}

func TestOptimizePreservesAliasedSlot(t *testing.T) {
	p := NewProgram("slot")
	f := NewFunction("main", TypeI64)
	p.AddFunction(f)
	ptr := f.NewTemp(PtrType(TypeI64), "slot")
	copyPtr := f.NewTemp(ptr.Type(), "alias")
	result := f.NewTemp(TypeI64, "result")
	f.EntryBlock.AddInstruction(&AllocaInst{Dest: ptr, AllocType: TypeI64})
	f.EntryBlock.AddInstruction(&StoreInst{Ptr: ptr, Val: NewConstInt(3, TypeI64)})
	f.EntryBlock.AddInstruction(&MoveInst{Dest: copyPtr, Src: ptr})
	f.EntryBlock.AddInstruction(&StoreInst{Ptr: copyPtr, Val: NewConstInt(4, TypeI64)})
	f.EntryBlock.AddInstruction(&LoadInst{Dest: result, Ptr: ptr})
	f.EntryBlock.SetTerminator(&ReturnTerminator{Val: result})
	if err := OptimizeProgram(p); err != nil {
		t.Fatal(err)
	}
	if err := NewVerifier().Verify(p); err != nil {
		t.Fatal(err)
	}
	if got := f.EntryBlock.Terminator.(*ReturnTerminator).Val; got != result {
		t.Errorf("load replaced after indirect mutation: %v", got)
	}
}

func TestOptimizeRejectsBeforeMutation(t *testing.T) {
	p := NewProgram("bad")
	f := NewFunction("main", TypeVoid)
	p.AddFunction(f)
	ptr := f.NewTemp(PtrType(TypeI64), "slot")
	f.EntryBlock.AddInstruction(&AllocaInst{Dest: ptr, AllocType: TypeI64})
	f.EntryBlock.AddInstruction(&StoreInst{Ptr: ptr, Val: f.NewTemp(TypeI64, "uninitialized")})
	f.EntryBlock.SetTerminator(&ReturnTerminator{})
	err, ok := OptimizeProgram(p).(*PipelineError)
	if !ok || err.Stage != "pre-optimization verification" || len(f.EntryBlock.Instructions) != 2 {
		t.Fatalf("invalid store was not rejected before DCE: %v", err)
	}
}

func TestOptimizeRejectsInvalidControlBeforeMutation(t *testing.T) {
	p := NewProgram("bad-control")
	f := NewFunction("main", TypeVoid)
	p.AddFunction(f)
	f.EntryBlock.SetTerminator(&BranchTerminator{
		Cond:       NewConstInt(1, TypeI64),
		TrueBlock:  f.EntryBlock,
		FalseBlock: f.EntryBlock,
	})
	err, ok := OptimizeProgram(p).(*PipelineError)
	if !ok || err.Stage != "pre-optimization verification" || !strings.Contains(err.Error(), "branch") {
		t.Fatalf("invalid branch was not rejected before optimization: %v", err)
	}
}

func TestOptimizeDoesNotForwardAcrossPointerEscape(t *testing.T) {
	p := NewProgram("escape")
	f := NewFunction("main", TypeI64)
	p.AddFunction(f)
	slot := f.NewTemp(PtrType(TypeI64), "slot")
	result := f.NewTemp(TypeI64, "result")
	f.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: TypeI64})
	f.EntryBlock.AddInstruction(&StoreInst{Ptr: slot, Val: NewConstInt(3, TypeI64)})
	// The unknown callee may mutate the escaped slot. Forwarding the first
	// store across it would change observable memory semantics.
	f.EntryBlock.AddInstruction(&CallInst{Callee: "opaque_mutator", Args: []Value{slot}})
	f.EntryBlock.AddInstruction(&LoadInst{Dest: result, Ptr: slot})
	f.EntryBlock.SetTerminator(&ReturnTerminator{Val: result})
	if err := OptimizeProgram(p); err != nil {
		t.Fatal(err)
	}
	for _, inst := range f.EntryBlock.Instructions {
		if load, ok := inst.(*LoadInst); ok && load.Dest == result {
			return
		}
	}
	t.Fatal("load was forwarded across a pointer escape")
}

func TestVerifyExceptionRegionDominance(t *testing.T) {
	p := NewProgram("region")
	f := NewFunction("main", TypeBool)
	p.AddFunction(f)
	before := f.NewTemp(TypeBool, "before")
	nested := f.NewTemp(TypeBool, "nested")
	body, handler := NewBasicBlock(1, "try"), NewBasicBlock(2, "catch")
	f.EntryBlock.AddInstruction(&MoveInst{Dest: before, Src: NewConstBool(true)})
	body.AddInstruction(&MoveInst{Dest: nested, Src: before})
	f.EntryBlock.AddInstruction(&TryCatchInst{CatchVar: "e", TryBlocks: []*BasicBlock{body}, CatchBlocks: []*BasicBlock{handler}})
	f.EntryBlock.SetTerminator(&ReturnTerminator{Val: before})
	v := NewVerifier()
	if err := v.Verify(p); err != nil {
		t.Fatal(err)
	}
	f.EntryBlock.SetTerminator(&ReturnTerminator{Val: nested})
	if err := v.Verify(p); err == nil || !strings.Contains(err.Error(), "no domina") {
		t.Fatalf("exception bypasses definition: %v", err)
	}
	handler.AddInstruction(&MoveInst{Dest: f.NewTemp(TypeBool, "catch"), Src: nil})
	if err := v.Verify(p); err == nil || !strings.Contains(err.Error(), "operando nil") {
		t.Fatalf("handler should be verified: %v", err)
	}
}

func TestVerifyInlinedAllocaPreservesPointer(t *testing.T) {
	p := NewProgram("inline")
	leaf := NewFunction("leaf", TypeI64)
	p.AddFunction(leaf)
	ptr := leaf.NewTemp(PtrType(TypeI64), "slot")
	val := leaf.NewTemp(TypeI64, "val")
	leaf.EntryBlock.AddInstruction(&AllocaInst{Dest: ptr, AllocType: TypeI64})
	leaf.EntryBlock.AddInstruction(&StoreInst{Ptr: ptr, Val: NewConstInt(7, TypeI64)})
	leaf.EntryBlock.AddInstruction(&LoadInst{Dest: val, Ptr: ptr})
	leaf.EntryBlock.SetTerminator(&ReturnTerminator{Val: val})
	main := NewFunction("main", TypeI64)
	p.AddFunction(main)
	result := main.NewTemp(TypeI64, "result")
	main.EntryBlock.AddInstruction(&CallInst{Callee: "leaf", Dest: result})
	main.EntryBlock.SetTerminator(&ReturnTerminator{Val: result})
	v := NewVerifier()
	if err := v.Verify(p); err != nil {
		t.Fatal(err)
	}
	InlineLeafFunctions(p)
	if _, ok := main.EntryBlock.Instructions[0].(*AllocaInst); !ok {
		t.Fatal("leaf not inlined")
	}
	if err := v.Verify(p); err != nil {
		t.Fatal(err)
	}
}

func TestBufferLifetimeAtJoin(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		rightFree, reinit, invalid bool
	}{
		{"one branch", false, false, false}, {"both branches", true, false, true}, {"reinitialized", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram("lifetime")
			f := NewFunction("access", TypeVoid)
			p.AddFunction(f)
			buf := f.AddParam("buffer", PtrType(StructType("JossBuffer", nil)))
			cond := f.AddParam("condition", TypeBool)
			alias := f.NewTemp(buf.Type(), "alias")
			f.EntryBlock.AddInstruction(&MoveInst{Dest: alias, Src: buf})
			join, left, right := f.NewBlock("join"), f.NewBlock("left"), f.NewBlock("right")
			f.EntryBlock.SetTerminator(&BranchTerminator{Cond: cond, TrueBlock: left, FalseBlock: right})
			left.AddInstruction(&CallInst{Callee: "JossBuffer_free", Args: []Value{alias}})
			if tc.rightFree {
				right.AddInstruction(&CallInst{Callee: "JossBuffer_free", Args: []Value{buf}})
			}
			left.SetTerminator(&JumpTerminator{Target: join})
			right.SetTerminator(&JumpTerminator{Target: join})
			if tc.reinit {
				join.AddInstruction(&CallInst{Callee: "JossBuffer_Init", Args: []Value{buf, NewConstInt(64, TypeI64)}})
			}
			join.AddInstruction(&CallInst{Callee: "JossBuffer_appendByte", Args: []Value{alias, NewConstInt(2, TypeI64)}})
			join.SetTerminator(&ReturnTerminator{})
			err := NewVerifier().Verify(p)
			if (err != nil) != tc.invalid || err != nil && !strings.Contains(err.Error(), "liberado") {
				t.Fatalf("invalid=%v err=%v", tc.invalid, err)
			}
		})
	}
}

func TestBufferSlotIdentity(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		replace, escape, invalid bool
	}{
		{"same value across branches", false, false, true}, {"new value on one branch", true, false, false}, {"address escapes", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram("slot")
			f := NewFunction("test", TypeVoid)
			p.AddFunction(f)
			typ := PtrType(StructType("JossBuffer", nil))
			original := f.AddParam("first", typ)
			other := f.AddParam("other", typ)
			cond := f.AddParam("cond", TypeBool)
			slot := f.NewTemp(PtrType(typ), "slot")
			f.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: typ})
			f.EntryBlock.AddInstruction(&StoreInst{Ptr: slot, Val: original})
			first := f.NewTemp(typ, "first")
			f.EntryBlock.AddInstruction(&LoadInst{Ptr: slot, Dest: first})
			f.EntryBlock.AddInstruction(&CallInst{Callee: "JossBuffer_free", Args: []Value{first}})
			left, right, join := f.NewBlock("left"), f.NewBlock("right"), f.NewBlock("join")
			f.EntryBlock.SetTerminator(&BranchTerminator{Cond: cond, TrueBlock: left, FalseBlock: right})
			if tc.replace {
				left.AddInstruction(&StoreInst{Ptr: slot, Val: other})
			}
			if tc.escape {
				alias := f.NewTemp(slot.Type(), "escaped")
				left.AddInstruction(&MoveInst{Dest: alias, Src: slot})
				left.AddInstruction(&StoreInst{Ptr: alias, Val: other})
			}
			left.SetTerminator(&JumpTerminator{Target: join})
			right.SetTerminator(&JumpTerminator{Target: join})
			last := f.NewTemp(typ, "last")
			join.AddInstruction(&LoadInst{Ptr: slot, Dest: last})
			join.AddInstruction(&CallInst{Callee: "JossBuffer_appendByte", Args: []Value{last, NewConstInt(1, TypeI64)}})
			join.SetTerminator(&ReturnTerminator{})
			err := NewVerifier().Verify(p)
			if (err != nil) != tc.invalid || err != nil && !strings.Contains(err.Error(), "liberado") {
				t.Fatalf("invalid=%v err=%v", tc.invalid, err)
			}
		})
	}
}

func TestReleasedBufferHandlerScope(t *testing.T) {
	for _, place := range []string{"try", "catch", "after"} {
		t.Run(place, func(t *testing.T) {
			p := NewProgram("scope")
			f := NewFunction("test", TypeVoid)
			p.AddFunction(f)
			buf := f.AddParam("buf", PtrType(StructType("JossBuffer", nil)))
			f.EntryBlock.AddInstruction(&CallInst{Callee: "JossBuffer_free", Args: []Value{buf}})
			body, handler := NewBasicBlock(1, "try"), NewBasicBlock(2, "catch")
			f.EntryBlock.AddInstruction(&TryCatchInst{CatchVar: "e", TryBlocks: []*BasicBlock{body}, CatchBlocks: []*BasicBlock{handler}})
			target := map[string]*BasicBlock{"try": body, "catch": handler, "after": f.EntryBlock}[place]
			target.AddInstruction(&CallInst{Callee: "JossBuffer_appendByte", Args: []Value{buf, NewConstInt(1, TypeI64)}})
			f.EntryBlock.SetTerminator(&ReturnTerminator{})
			err := NewVerifier().Verify(p)
			if (err != nil) != (place != "try") || err != nil && !strings.Contains(err.Error(), "liberado") {
				t.Fatal(place, err)
			}
		})
	}
}

func TestVerifyInstructionOperandsAndTypes(t *testing.T) {
	cyclic := Type{Kind: TypeKindPtr}
	cyclic.Elem = &cyclic

	for _, tc := range []struct {
		name, want string
		edit       func(*Program, *Function)
	}{
		{"move incompatible", "move incompatible", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&MoveInst{Dest: f.NewTemp(TypeI64, "dst"), Src: NewConstString("bad")})
		}},
		{"move void", "move con tipo inválido", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&MoveInst{Dest: f.NewTemp(TypeVoid, "dst"), Src: NewConstInt(1, TypeI64)})
		}},
		{"box nil dest", "destino nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&BoxValueInst{Dest: nil, Val: NewConstInt(1, TypeI64)})
		}},
		{"box void val", "box_value con operandos o tipos inválidos", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&BoxValueInst{Dest: f.NewTemp(TypeMixed, "dst"), Val: f.AddParam("v", TypeVoid)})
		}},
		{"unbox nil val", "operando nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&UnboxValueInst{Dest: f.NewTemp(TypeI64, "dst"), Val: nil})
		}},
		{"unbox void dest", "unbox_value con operandos o tipos inválidos", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&UnboxValueInst{Dest: f.NewTemp(TypeVoid, "dst"), Val: f.AddParam("m", TypeMixed)})
		}},
		{"new_array nil dest", "destino nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&NewArrayInst{Dest: nil, ElemType: TypeI64})
		}},
		{"new_array cyclic elemType", "new_array con destino o tipo de elemento inválido", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&NewArrayInst{Dest: f.NewTemp(ArrayType(TypeI64), "arr"), ElemType: cyclic})
		}},
		{"new_array void element", "new_array con elemento inválido", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&NewArrayInst{Dest: f.NewTemp(ArrayType(TypeI64), "arr"), ElemType: TypeI64, Elements: []Value{f.AddParam("v", TypeVoid)}})
		}},
		{"array_get nil index", "operando nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&ArrayGetInst{Dest: f.NewTemp(TypeI64, "dst"), Array: f.AddParam("arr", ArrayType(TypeI64)), Index: nil})
		}},
		{"array_get void array", "array_get con operandos o tipos inválidos", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&ArrayGetInst{Dest: f.NewTemp(TypeI64, "dst"), Array: f.AddParam("v", TypeVoid), Index: NewConstInt(0, TypeI64)})
		}},
		{"array_set nil val", "operando nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&ArraySetInst{Val: nil, Array: f.AddParam("arr", ArrayType(TypeI64)), Index: NewConstInt(0, TypeI64)})
		}},
		{"array_set void val", "array_set con operandos o tipos inválidos", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&ArraySetInst{Val: f.AddParam("v", TypeVoid), Array: f.AddParam("arr", ArrayType(TypeI64)), Index: NewConstInt(0, TypeI64)})
		}},
		{"new_map nil key", "operando nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&NewMapInst{Dest: f.NewTemp(TypeMixed, "m"), Pairs: [][2]Value{{nil, NewConstInt(1, TypeI64)}}})
		}},
		{"new_map void value", "new_map con par clave/valor inválido", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&NewMapInst{Dest: f.NewTemp(TypeMixed, "m"), Pairs: [][2]Value{{NewConstString("k"), f.AddParam("v", TypeVoid)}}})
		}},
		{"map_get nil map", "operando nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&MapGetInst{Dest: f.NewTemp(TypeMixed, "dst"), Map: nil, Key: NewConstString("k")})
		}},
		{"map_get void key", "map_get con operandos o tipos inválidos", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&MapGetInst{Dest: f.NewTemp(TypeMixed, "dst"), Map: f.AddParam("m", TypeMixed), Key: f.AddParam("v", TypeVoid)})
		}},
		{"map_set nil key", "operando nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&MapSetInst{Val: NewConstInt(1, TypeI64), Map: f.AddParam("m", TypeMixed), Key: nil})
		}},
		{"map_set void val", "map_set con operandos o tipos inválidos", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&MapSetInst{Val: f.AddParam("v", TypeVoid), Map: f.AddParam("m", TypeMixed), Key: NewConstString("k")})
		}},
		{"map_delete nil map", "operando nil", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&MapDeleteInst{Map: nil, Key: NewConstString("k")})
		}},
		{"map_delete void key", "map_delete con operandos o tipos inválidos", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&MapDeleteInst{Map: f.AddParam("m", TypeMixed), Key: f.AddParam("v", TypeVoid)})
		}},
		{"binary struct add", "tipo incompatible", func(_ *Program, f *Function) {
			st := StructType("Pair", nil)
			f.EntryBlock.AddInstruction(&BinaryInst{Op: OpAdd, Dest: f.NewTemp(TypeI64, "dst"), Left: f.AddParam("a", st), Right: NewConstInt(1, TypeI64)})
		}},
		{"binary float shift", "tipo incompatible", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&BinaryInst{Op: OpShl, Dest: f.NewTemp(TypeF64, "dst"), Left: NewConstFloat(1.5, TypeF64), Right: NewConstInt(1, TypeI64)})
		}},
		{"binary string sub", "tipo incompatible", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&BinaryInst{Op: OpSub, Dest: f.NewTemp(TypeString, "dst"), Left: NewConstString("a"), Right: NewConstString("b")})
		}},
		{"binary bool mul", "tipo incompatible", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&BinaryInst{Op: OpMul, Dest: f.NewTemp(TypeBool, "dst"), Left: NewConstBool(true), Right: NewConstBool(false)})
		}},
		{"binary void dest", "tipo incompatible", func(_ *Program, f *Function) {
			f.EntryBlock.AddInstruction(&BinaryInst{Op: OpAdd, Dest: f.NewTemp(TypeVoid, "dst"), Left: NewConstInt(1, TypeI64), Right: NewConstInt(2, TypeI64)})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram("bad-inst")
			f := NewFunction("main", TypeVoid)
			p.AddFunction(f)
			f.EntryBlock.SetTerminator(&ReturnTerminator{})
			tc.edit(p, f)
			if err := NewVerifier().Verify(p); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestVerifyAccessPointerProvenance(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		edit       func(*Function)
	}{
		{"load from moved null", "origen constante", func(f *Function) {
			ptr := f.NewTemp(PtrType(TypeI64), "ptr")
			f.EntryBlock.AddInstruction(&MoveInst{Dest: ptr, Src: NewConstNull(PtrType(TypeI64))})
			f.EntryBlock.AddInstruction(&LoadInst{Dest: f.NewTemp(TypeI64, "v"), Ptr: ptr})
		}},
		{"store to cast const int", "origen constante", func(f *Function) {
			ptr := f.NewTemp(PtrType(TypeI64), "ptr")
			f.EntryBlock.AddInstruction(&CastInst{Dest: ptr, Val: NewConstInt(0, TypeI64), TargetType: PtrType(TypeI64)})
			f.EntryBlock.AddInstruction(&StoreInst{Ptr: ptr, Val: NewConstInt(1, TypeI64)})
		}},
		{"load from cast bool", "no-puntero", func(f *Function) {
			b := f.AddParam("b", TypeBool)
			ptr := f.NewTemp(PtrType(TypeI64), "ptr")
			f.EntryBlock.AddInstruction(&CastInst{Dest: ptr, Val: b, TargetType: PtrType(TypeI64)})
			f.EntryBlock.AddInstruction(&LoadInst{Dest: f.NewTemp(TypeI64, "v"), Ptr: ptr})
		}},
		{"store to cast float", "no-puntero", func(f *Function) {
			x := f.AddParam("x", TypeF64)
			ptr := f.NewTemp(PtrType(TypeI64), "ptr")
			f.EntryBlock.AddInstruction(&CastInst{Dest: ptr, Val: x, TargetType: PtrType(TypeI64)})
			f.EntryBlock.AddInstruction(&StoreInst{Ptr: ptr, Val: NewConstInt(1, TypeI64)})
		}},
		{"load void dest", "tipo válidos", func(f *Function) {
			ptr := f.AddParam("p", PtrType(TypeI64))
			f.EntryBlock.AddInstruction(&LoadInst{Dest: f.NewTemp(TypeVoid, "v"), Ptr: ptr})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram("provenance")
			f := NewFunction("main", TypeVoid)
			p.AddFunction(f)
			f.EntryBlock.SetTerminator(&ReturnTerminator{})
			tc.edit(f)
			if err := NewVerifier().Verify(p); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestVerifyClassLayoutOverflow(t *testing.T) {
	p := NewProgram("overflow")
	for _, layout := range []*ClassLayout{
		{
			Name:         "MaxEdge",
			AllocSize:    math.MaxInt32 - 7,
			FieldOffsets: map[string]int32{"x": math.MaxInt32 - 7},
		},
		{
			Name:         "StructOverflow",
			IsStruct:     true,
			AllocSize:    math.MaxInt32 - 7,
			FieldOffsets: map[string]int32{"__joss_cls": 0, "x": math.MaxInt32 - 7},
			FieldTypes:   map[string]typesystem.Type{"x": typesystem.Parse("int")},
		},
	} {
		p.ClassLayouts[layout.Name] = layout
		if err := NewVerifier().Verify(p); err == nil {
			t.Fatalf("accepted overflowing class layout %+v", layout)
		}
		delete(p.ClassLayouts, layout.Name)
	}
}

func TestVerifyPointerOriginThroughSlots(t *testing.T) {
	for _, tc := range []struct {
		name               string
		overwrite, invalid bool
	}{
		{"stored null", false, true}, {"overwritten with live parameter", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram("pointer_slot")
			f := NewFunction("main", TypeVoid)
			p.AddFunction(f)
			typ := PtrType(TypeI64)
			live := f.AddParam("live", typ)
			slot := f.NewTemp(PtrType(typ), "slot")
			f.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: typ})
			f.EntryBlock.AddInstruction(&StoreInst{Ptr: slot, Val: NewConstNull(typ)})
			if tc.overwrite {
				f.EntryBlock.AddInstruction(&StoreInst{Ptr: slot, Val: live})
			}
			next := f.NewBlock("use")
			f.EntryBlock.SetTerminator(&JumpTerminator{Target: next})
			loaded := f.NewTemp(typ, "loaded")
			next.AddInstruction(&LoadInst{Dest: loaded, Ptr: slot})
			next.AddInstruction(&StoreInst{Ptr: loaded, Val: NewConstInt(1, TypeI64)})
			next.SetTerminator(&ReturnTerminator{})
			err := NewVerifier().Verify(p)
			if (err != nil) != tc.invalid || err != nil && !strings.Contains(err.Error(), "origen constante") {
				t.Fatalf("want invalid=%v, got %v", tc.invalid, err)
			}
		})
	}
}

func TestVerifyUninitializedLocalSlot(t *testing.T) {
	t.Run("rejects guaranteed uninitialized local read", func(t *testing.T) {
		p := NewProgram("uninit_slot")
		f := NewFunction("main", TypeI64)
		p.AddFunction(f)
		slot := f.NewTemp(PtrType(TypeI64), "slot")
		f.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: TypeI64})
		val := f.NewTemp(TypeI64, "val")
		f.EntryBlock.AddInstruction(&LoadInst{Dest: val, Ptr: slot})
		f.EntryBlock.SetTerminator(&ReturnTerminator{Val: val})
		if err := NewVerifier().Verify(p); err == nil || !strings.Contains(err.Error(), "sin inicializar") {
			t.Fatalf("expected uninitialized slot error, got %v", err)
		}
	})

	t.Run("allows slot initialized before load", func(t *testing.T) {
		p := NewProgram("init_slot")
		f := NewFunction("main", TypeI64)
		p.AddFunction(f)
		slot := f.NewTemp(PtrType(TypeI64), "slot")
		f.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: TypeI64})
		f.EntryBlock.AddInstruction(&StoreInst{Ptr: slot, Val: NewConstInt(9, TypeI64)})
		val := f.NewTemp(TypeI64, "val")
		f.EntryBlock.AddInstruction(&LoadInst{Dest: val, Ptr: slot})
		f.EntryBlock.SetTerminator(&ReturnTerminator{Val: val})
		if err := NewVerifier().Verify(p); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}

func TestVerifyPointerOriginRejectsComparisonAndFloat(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		build      func(*Function) Value
	}{
		{
			name: "comparison result cast to pointer",
			want: "origen constante o no-puntero",
			build: func(f *Function) Value {
				a := f.AddParam("a", TypeI64)
				b := f.AddParam("b", TypeI64)
				cmp := f.NewTemp(TypeBool, "cmp")
				f.EntryBlock.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: cmp, Left: a, Right: b})
				ptr := f.NewTemp(PtrType(TypeI64), "ptr")
				f.EntryBlock.AddInstruction(&CastInst{Dest: ptr, Val: cmp, TargetType: PtrType(TypeI64)})
				return ptr
			},
		},
		{
			name: "float arithmetic result cast to pointer",
			want: "origen constante o no-puntero",
			build: func(f *Function) Value {
				x := f.AddParam("x", TypeF64)
				sum := f.NewTemp(TypeF64, "sum")
				f.EntryBlock.AddInstruction(&BinaryInst{Op: OpAdd, Dest: sum, Left: x, Right: x})
				ptr := f.NewTemp(PtrType(TypeI64), "ptr")
				f.EntryBlock.AddInstruction(&CastInst{Dest: ptr, Val: sum, TargetType: PtrType(TypeI64)})
				return ptr
			},
		},
		{
			name: "boxed value moved into pointer via mixed intermediate",
			want: "valor encapsulado",
			build: func(f *Function) Value {
				x := f.AddParam("x", TypeI64)
				boxed := f.NewTemp(TypeMixed, "boxed")
				f.EntryBlock.AddInstruction(&BoxValueInst{Dest: boxed, Val: x})
				ptr := f.NewTemp(PtrType(TypeI64), "ptr")
				f.EntryBlock.AddInstruction(&CastInst{Dest: ptr, Val: boxed, TargetType: PtrType(TypeI64)})
				return ptr
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram("bad_ptr_origin")
			f := NewFunction("main", TypeI64)
			p.AddFunction(f)
			ptr := tc.build(f)
			loaded := f.NewTemp(TypeI64, "loaded")
			f.EntryBlock.AddInstruction(&LoadInst{Dest: loaded, Ptr: ptr})
			f.EntryBlock.SetTerminator(&ReturnTerminator{Val: loaded})
			err := NewVerifier().Verify(p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
		})
	}
}

func TestVerifyCastGlobalAndCallValidation(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		build      func(*Program, *Function)
	}{
		{
			name: "struct to scalar cast rejected",
			want: "cast inválido entre struct",
			build: func(_ *Program, f *Function) {
				s := f.AddParam("s", StructType("Item", []Type{TypeI64}))
				dst := f.NewTemp(TypeI64, "dst")
				f.EntryBlock.AddInstruction(&CastInst{Dest: dst, Val: s, TargetType: TypeI64})
			},
		},
		{
			name: "alloca void rejected",
			want: "alloca incompatible",
			build: func(_ *Program, f *Function) {
				p := f.NewTemp(PtrType(TypeVoid), "p")
				f.EntryBlock.AddInstruction(&AllocaInst{Dest: p, AllocType: TypeVoid})
			},
		},
		{
			name: "unary neg on bool rejected",
			want: "negación aritmética",
			build: func(_ *Program, f *Function) {
				b := f.AddParam("b", TypeBool)
				dst := f.NewTemp(TypeI64, "dst")
				f.EntryBlock.AddInstruction(&UnaryInst{Op: OpNeg, Dest: dst, Val: b})
			},
		},
		{
			name: "incompatible global load rejected",
			want: "global_load @g con tipo incompatible",
			build: func(p *Program, f *Function) {
				p.Globals["g"] = &GlobalVar{Name: "g", Type: TypeF64}
				dst := f.NewTemp(TypeString, "dst")
				f.EntryBlock.AddInstruction(&GlobalLoadInst{Dest: dst, GlobalName: "g"})
			},
		},
		{
			name: "incompatible global store rejected",
			want: "global_store @g con tipo incompatible",
			build: func(p *Program, f *Function) {
				p.Globals["g"] = &GlobalVar{Name: "g", Type: TypeI64}
				s := f.AddParam("s", TypeString)
				f.EntryBlock.AddInstruction(&GlobalStoreInst{GlobalName: "g", Val: s})
			},
		},
		{
			name: "float call_indirect callee rejected",
			want: "call_indirect con callee inválido",
			build: func(_ *Program, f *Function) {
				x := f.AddParam("x", TypeF64)
				f.EntryBlock.AddInstruction(&CallIndirectInst{CalleeVal: x})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProgram("inst_checks")
			f := NewFunction("main", TypeVoid)
			p.AddFunction(f)
			tc.build(p, f)
			f.EntryBlock.SetTerminator(&ReturnTerminator{})
			if err := NewVerifier().Verify(p); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestVerifyBoundsDominance(t *testing.T) {
	f := NewFunction("check", TypeI64)
	arr := f.AddParam("arr", ArrayType(TypeI64))
	idx := f.AddParam("idx", TypeI64)

	checkUpper := f.NewBlock("check_upper")
	guardedRead := f.NewBlock("guarded_read")
	afterMut := f.NewBlock("after_mut")
	oob := f.NewBlock("oob")

	c0 := f.NewTemp(TypeBool, "ge0")
	f.EntryBlock.AddInstruction(&CompareInst{Op: OpCmpGe, Dest: c0, Left: idx, Right: NewConstInt(0, TypeI64)})
	f.EntryBlock.SetTerminator(&BranchTerminator{Cond: c0, TrueBlock: checkUpper, FalseBlock: oob})

	n := f.NewTemp(TypeI64, "len")
	checkUpper.AddInstruction(&CallBuiltinInst{Dest: n, BuiltinID: "count", Args: []Value{arr}})
	c1 := f.NewTemp(TypeBool, "lt_len")
	checkUpper.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: c1, Left: idx, Right: n})
	checkUpper.SetTerminator(&BranchTerminator{Cond: c1, TrueBlock: guardedRead, FalseBlock: oob})

	el := f.NewTemp(TypeI64, "el")
	guardedRead.AddInstruction(&ArrayGetInst{Dest: el, Array: arr, Index: idx})
	guardedRead.AddInstruction(&CallBuiltinInst{BuiltinID: "array_pop", Args: []Value{arr}})
	guardedRead.SetTerminator(&JumpTerminator{Target: afterMut})

	afterMut.SetTerminator(&ReturnTerminator{Val: el})
	oob.SetTerminator(&ReturnTerminator{Val: NewConstInt(-1, TypeI64)})

	v := NewVerifier()
	if !v.VerifyBoundsDominance(f, guardedRead, arr, idx) {
		t.Fatal("expected dominating bounds proof in guarded_read block")
	}
	if v.VerifyBoundsDominance(f, oob, arr, idx) {
		t.Fatal("unexpected bounds proof in oob block")
	}
	if v.VerifyBoundsDominance(f, afterMut, arr, idx) {
		t.Fatal("bounds proof must be invalidated after mutating array_pop")
	}
}

func TestPhase3_ByteViewBoundsProofRejectedOnUncheckedBranch(t *testing.T) {
	f := NewFunction("join_bounds", TypeI64)
	viewType := PtrType(StructType("JossByteView", nil))
	view := f.AddParam("view", viewType)
	other := f.AddParam("other", viewType)
	idx := f.AddParam("idx", TypeI64)
	flag := f.AddParam("flag", TypeBool)

	checkedLower := f.NewBlock("checked_lower")
	checkedBoth := f.NewBlock("checked_both")
	uncheckedPath := f.NewBlock("unchecked_path")
	joinRead := f.NewBlock("join_read")
	oob := f.NewBlock("oob")

	f.EntryBlock.SetTerminator(&BranchTerminator{Cond: flag, TrueBlock: checkedLower, FalseBlock: uncheckedPath})

	c0 := f.NewTemp(TypeBool, "ge0")
	checkedLower.AddInstruction(&CompareInst{Op: OpCmpGe, Dest: c0, Left: idx, Right: NewConstInt(0, TypeI64)})
	checkedLower.SetTerminator(&BranchTerminator{Cond: c0, TrueBlock: checkedBoth, FalseBlock: oob})

	n := f.NewTemp(TypeI64, "len")
	checkedBoth.AddInstruction(&CallInst{Dest: n, Callee: "JossByteView_len", Args: []Value{view}})
	c1 := f.NewTemp(TypeBool, "lt_len")
	checkedBoth.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: c1, Left: idx, Right: n})
	checkedBoth.SetTerminator(&BranchTerminator{Cond: c1, TrueBlock: joinRead, FalseBlock: oob})

	uncheckedPath.SetTerminator(&JumpTerminator{Target: joinRead})
	oob.SetTerminator(&ReturnTerminator{Val: NewConstInt(-1, TypeI64)})
	joinRead.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})

	v := NewVerifier()
	if v.VerifyBoundsDominance(f, joinRead, view, idx) {
		t.Fatal("bounds proof must not hold at join block when one incoming path lacks bounds checks")
	}
	// Once uncheckedPath flows directly into oob instead, both incoming paths (only checkedBoth) dominate joinRead.
	uncheckedPath.SetTerminator(&JumpTerminator{Target: oob})
	if !v.VerifyBoundsDominance(f, joinRead, view, idx) {
		t.Fatal("expected bounds proof when all live incoming branches establish bounds")
	}
	if v.VerifyBoundsDominance(f, joinRead, other, idx) {
		t.Fatal("bounds checked on one byte view must not authorize reads from another")
	}
}

func TestVerifyLocalSlotAcrossWords(t *testing.T) {
	p := NewProgram("wide_slots")
	f := NewFunction("main", TypeI64)
	p.AddFunction(f)
	next := f.NewBlock("read")
	f.EntryBlock.SetTerminator(&JumpTerminator{Target: next})
	var last *TempValue
	for i := 0; i < 137; i++ {
		slot := f.NewTemp(PtrType(TypeI64), "slot")
		f.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: TypeI64})
		f.EntryBlock.AddInstruction(&StoreInst{Ptr: slot, Val: NewConstInt(int64(i), TypeI64)})
		last = f.NewTemp(TypeI64, "read")
		next.AddInstruction(&LoadInst{Dest: last, Ptr: slot})
	}
	next.SetTerminator(&ReturnTerminator{Val: last})
	if err := NewVerifier().Verify(p); err != nil {
		t.Fatal(err)
	}
	code := f.EntryBlock.Instructions
	f.EntryBlock.Instructions = code[:len(code)-1]
	next.AddInstruction(code[len(code)-1])
	if err := NewVerifier().Verify(p); err == nil || !strings.Contains(err.Error(), "sin inicializar") {
		t.Fatalf("late store accepted: %v", err)
	}
}
