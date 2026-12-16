package ir

import "testing"

func TestAnalyzeStorageMixedAndCallEscape(t *testing.T) {
	point := PtrType(StructType("Point", nil))
	for _, mode := range []string{"boxed", "unboxed", "unknown_free", "publish_free", "local"} {
		t.Run(mode, func(t *testing.T) {
			prog := NewProgram("escape")
			fn := NewFunction("example", TypeVoid)
			prog.AddFunction(fn)
			obj := fn.NewTemp(point, "obj")
			fn.EntryBlock.AddInstruction(&NewObjectInst{Dest: obj, ClassName: "Point"})
			box := fn.NewTemp(TypeMixed, "box")
			fn.EntryBlock.AddInstruction(&BoxValueInst{Dest: box, Val: obj})
			value := fn.NewTemp(point, "value")
			fn.EntryBlock.AddInstruction(&UnboxValueInst{Dest: value, Val: box})
			ret := &ReturnTerminator{}
			switch mode {
			case "boxed":
				fn.ReturnType, ret.Val = TypeMixed, box
			case "unboxed":
				fn.ReturnType, ret.Val = point, value
			case "publish_free", "unknown_free":
				if mode == "publish_free" {
					callee := NewFunction(mode, TypeVoid)
					p := callee.AddParam("p", point)
					callee.EntryBlock.AddInstruction(&CallInst{Callee: "publish", Args: []Value{p}})
					callee.EntryBlock.SetTerminator(&ReturnTerminator{})
					prog.AddFunction(callee)
				}
				fn.EntryBlock.AddInstruction(&CallInst{Callee: mode, Args: []Value{obj}})
			}
			fn.EntryBlock.SetTerminator(ret)
			report := AnalyzeStorage(prog, fn)
			want := StorageGC
			if mode == "local" {
				want = StorageStack
			}
			if got := report.ClassOf(obj); got != want {
				t.Fatalf("original object classified as %s, want %s", got, want)
			}
		})
	}
}

func TestAnalyzeStorageSelectionAndEscape(t *testing.T) {
	prog := NewProgram("escape_test")

	// Owned class with deterministic free destructor.
	destructor := NewFunction("Resource_free", TypeVoid)
	destructor.AddParam("this", PtrType(StructType("Resource", nil)))
	destructor.EntryBlock.SetTerminator(&ReturnTerminator{})
	prog.AddFunction(destructor)

	// 1. Register scalar + Stack local alloca + Stack non-escaping Point + Arena + Owned Resource
	localFn := NewFunction("local_storage", TypeI64)
	prog.AddFunction(localFn)

	x := localFn.AddParam("x", TypeI64)
	sum := localFn.NewTemp(TypeI64, "sum")
	localFn.EntryBlock.AddInstruction(&BinaryInst{Op: OpAdd, Dest: sum, Left: x, Right: NewConstInt(1, TypeI64)})

	slot := localFn.NewTemp(PtrType(TypeI64), "slot")
	localFn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: TypeI64})
	localFn.EntryBlock.AddInstruction(&StoreInst{Ptr: slot, Val: sum})

	pt := localFn.NewTemp(PtrType(StructType("Point", nil)), "pt")
	localFn.EntryBlock.AddInstruction(&NewObjectInst{Dest: pt, ClassName: "Point"})
	localFn.EntryBlock.AddInstruction(&StoreFieldInst{Obj: pt, FieldName: "x", Val: sum})

	arenaHandle := localFn.NewTemp(PtrType(StructType("ArenaHandle", nil)), "arena_h")
	localFn.EntryBlock.AddInstruction(&CallInst{Dest: arenaHandle, Callee: "JossRegion_allocChecked", Args: []Value{NewConstInt(64, TypeI64)}})

	res := localFn.NewTemp(PtrType(StructType("Resource", nil)), "res")
	localFn.EntryBlock.AddInstruction(&NewObjectInst{Dest: res, ClassName: "Resource"})
	localFn.EntryBlock.AddInstruction(&CallInst{Callee: "Resource_free", Args: []Value{res}})

	localFn.EntryBlock.SetTerminator(&ReturnTerminator{Val: sum})

	rep := AnalyzeStorage(prog, localFn)
	if rep.ClassOf(x) != StorageRegister || rep.ClassOf(sum) != StorageRegister {
		t.Fatalf("expected scalar values in register, got x=%s sum=%s", rep.ClassOf(x), rep.ClassOf(sum))
	}
	if rep.ClassOf(slot) != StorageStack {
		t.Fatalf("expected local alloca in stack, got %s", rep.ClassOf(slot))
	}
	if rep.ClassOf(pt) != StorageStack {
		t.Fatalf("expected non-escaping Point struct on stack, got %s", rep.ClassOf(pt))
	}
	if rep.ClassOf(arenaHandle) != StorageArena {
		t.Fatalf("expected JossRegion allocation in arena, got %s", rep.ClassOf(arenaHandle))
	}
	if rep.ClassOf(res) != StorageOwned {
		t.Fatalf("expected non-escaping Resource in owned storage, got %s", rep.ClassOf(res))
	}

	// 2. Escaping struct via return -> StorageGC; alias propagation via MoveInst -> StorageGC.
	escFn := NewFunction("escaping_storage", PtrType(StructType("Point", nil)))
	prog.AddFunction(escFn)

	p0 := escFn.NewTemp(PtrType(StructType("Point", nil)), "p0")
	escFn.EntryBlock.AddInstruction(&NewObjectInst{Dest: p0, ClassName: "Point"})
	p1 := escFn.NewTemp(PtrType(StructType("Point", nil)), "p1")
	escFn.EntryBlock.AddInstruction(&MoveInst{Dest: p1, Src: p0})
	escFn.EntryBlock.SetTerminator(&ReturnTerminator{Val: p1})

	escRep := AnalyzeStorage(prog, escFn)
	if escRep.ClassOf(p0) != StorageGC || escRep.ClassOf(p1) != StorageGC {
		t.Fatalf("expected returned/aliased Point to promote to gc, got p0=%s p1=%s", escRep.ClassOf(p0), escRep.ClassOf(p1))
	}

	// 3. Global store escape -> StorageGC.
	globFn := NewFunction("global_escape", TypeVoid)
	prog.Globals["g_pt"] = &GlobalVar{Name: "g_pt", Type: PtrType(StructType("Point", nil))}
	prog.AddFunction(globFn)

	gp := globFn.NewTemp(PtrType(StructType("Point", nil)), "gp")
	globFn.EntryBlock.AddInstruction(&NewObjectInst{Dest: gp, ClassName: "Point"})
	globFn.EntryBlock.AddInstruction(&GlobalStoreInst{GlobalName: "g_pt", Val: gp})
	globFn.EntryBlock.SetTerminator(&ReturnTerminator{})

	globRep := AnalyzeStorage(prog, globFn)
	if globRep.ClassOf(gp) != StorageGC {
		t.Fatalf("expected globally stored Point in gc, got %s", globRep.ClassOf(gp))
	}
}
