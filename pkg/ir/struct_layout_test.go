package ir

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/typesystem"
)

func TestVerifyStructLayoutRejectsPaddingAndMissingFields(t *testing.T) {
	p := NewProgram("layout")
	layout := &ClassLayout{Name: "Pair", IsStruct: true, AllocSize: 32, FieldOffsets: map[string]int32{"__joss_cls": 0, "x": 8, "y": 16}, FieldTypes: map[string]typesystem.Type{"x": typesystem.Parse("int"), "y": typesystem.Parse("int")}}
	p.ClassLayouts["Pair"] = layout
	f := NewFunction("main", TypeVoid)
	p.AddFunction(f)
	obj := f.NewTemp(PtrType(StructType("Pair", nil)), "obj")
	f.EntryBlock.AddInstruction(&NewObjectInst{Dest: obj, ClassName: "Pair"})
	store := &StoreFieldInst{Obj: obj, FieldName: "y", Val: NewConstInt(1, TypeI64)}
	f.EntryBlock.AddInstruction(store)
	f.EntryBlock.SetTerminator(&ReturnTerminator{})
	if err := NewVerifier().Verify(p); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"__joss_cls", "unknown"} {
		store.FieldName = field
		if err := NewVerifier().Verify(p); err == nil {
			t.Errorf("accepted %s", field)
		}
	}
	store.FieldName = "y"
	layout.FieldOffsets["y"] = 24
	if err := NewVerifier().Verify(p); err == nil {
		t.Fatal("accepted field in padding")
	}
}

func structAccessProgram() (*Program, *Function, Type) {
	p := NewProgram("guard")
	p.ClassLayouts["Pair"] = &ClassLayout{Name: "Pair", IsStruct: true, AllocSize: 32, FieldOffsets: map[string]int32{"__joss_cls": 0, "x": 8, "y": 16}, FieldTypes: map[string]typesystem.Type{"x": typesystem.Parse("int"), "y": typesystem.Parse("int")}}
	f := NewFunction("access", TypeVoid)
	p.AddFunction(f)
	f.EntryBlock.SetTerminator(&ReturnTerminator{})
	return p, f, PtrType(StructType("Pair", nil))
}

func TestVerifyStructReceiverOrigin(t *testing.T) {
	for _, src := range []string{"literal", "move", "cast", "wrong allocation", "fresh"} {
		for _, write := range []bool{false, true} {
			p, f, typ := structAccessProgram()
			var obj Value = NewConstNull(typ)
			switch src {
			case "move", "cast":
				temp := f.NewTemp(typ, "copy")
				if src == "move" {
					f.EntryBlock.AddInstruction(&MoveInst{Dest: temp, Src: obj})
				} else {
					f.EntryBlock.AddInstruction(&CastInst{Dest: temp, Val: NewConstInt(0, TypeI64), TargetType: typ})
				}
				alias := f.NewTemp(typ, "alias")
				f.EntryBlock.AddInstruction(&MoveInst{Dest: alias, Src: temp})
				obj = alias
			case "fresh", "wrong allocation":
				name := "Pair"
				if src != "fresh" {
					name = "Other"
				}
				tmp := f.NewTemp(typ, "new")
				f.EntryBlock.AddInstruction(&NewObjectInst{Dest: tmp, ClassName: name})
				obj = tmp
			}
			if write {
				f.EntryBlock.AddInstruction(&StoreFieldInst{Obj: obj, FieldName: "y", Val: NewConstInt(1, TypeI64)})
			} else {
				f.EntryBlock.AddInstruction(&LoadFieldInst{Obj: obj, FieldName: "x", Dest: f.NewTemp(TypeI64, "x")})
			}
			err := NewVerifier().Verify(p)
			if src == "fresh" {
				if err != nil {
					t.Fatal(err)
				}
				if got, e := GuardStructAccesses(p); e != nil || got != p {
					t.Fatalf("fresh allocation was rewritten: %v", e)
				}
			} else if err == nil || !strings.Contains(err.Error(), "receptor") {
				t.Fatalf("%s write=%v: %v", src, write, err)
			}
		}
	}
}

func TestStructGuardPreservesRegionsAndInput(t *testing.T) {
	p, f, typ := structAccessProgram()
	obj := f.AddParam("pair", typ)
	entry := f.EntryBlock
	end := f.NewBlock("end")
	body, handler := NewBasicBlock(2, "try"), NewBasicBlock(3, "catch")
	body.AddInstruction(&StoreFieldInst{Obj: obj, FieldName: "x", Val: NewConstInt(7, TypeI64)})
	body.SetTerminator(&JumpTerminator{Target: end})
	handler.SetTerminator(&JumpTerminator{Target: end})
	tc := &TryCatchInst{CatchVar: "error", TryBlocks: []*BasicBlock{body}, CatchBlocks: []*BasicBlock{handler}}
	entry.AddInstruction(tc)
	entry.SetTerminator(&JumpTerminator{Target: end})
	end.AddInstruction(&LoadFieldInst{Obj: obj, FieldName: "x", Dest: f.NewTemp(TypeI64, "x")})
	end.SetTerminator(&ReturnTerminator{})
	if err := NewVerifier().Verify(p); err != nil {
		t.Fatal(err)
	}
	result, err := GuardStructAccesses(p)
	if err != nil {
		t.Fatal(err)
	}
	g := result.Functions[f.Name]
	if g == f || len(g.Blocks) != 6 || len(f.Blocks) != 2 || len(tc.TryBlocks) != 1 || len(body.Instructions) != 1 || len(end.Instructions) != 1 {
		t.Fatal("guard missing or original modified")
	}
	guarded := g.EntryBlock.Instructions[0].(*TryCatchInst)
	if len(guarded.TryBlocks) != 5 || guarded.TryBlocks[4].Terminator.(*JumpTerminator).Target != g.Blocks[1] {
		t.Fatal("wrong try continuation")
	}
	for _, region := range [][]*BasicBlock{guarded.TryBlocks, g.Blocks[1:]} {
		nullBr := region[0].Terminator.(*BranchTerminator)
		if nullBr.TrueBlock != region[2] || nullBr.FalseBlock != region[1] {
			t.Fatal("field access not dominated by null guard")
		}
		if _, ok := nullBr.FalseBlock.Instructions[0].(*ThrowInst); !ok {
			t.Fatal("missing null address failure")
		}
		alignBr := region[2].Terminator.(*BranchTerminator)
		if alignBr.TrueBlock != region[4] || alignBr.FalseBlock != region[3] {
			t.Fatal("field access not dominated by alignment guard")
		}
		if _, ok := alignBr.FalseBlock.Instructions[0].(*ThrowInst); !ok {
			t.Fatal("missing alignment address failure")
		}
	}
}
