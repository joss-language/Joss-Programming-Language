package native

import (
	"errors"

	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestManagedBoxSelection(t *testing.T) {
	for _, tc := range []struct {
		src, dst ir.Type
		tag      int64
	}{
		{ir.PtrType(ir.TypeVoid), ir.TypeMixed, 0},
		{ir.TypeI64, ir.TypeMixed, 1},
		{ir.TypeF64, ir.TypeMixed, 2},
		{ir.TypeBool, ir.TypeMixed, 3},
		{ir.TypeString, ir.TypeMixed, 4},
		{ir.PtrType(ir.TypeI64), ir.TypeMixed, 5},
		{ir.PtrType(ir.StructType("JossDecimalParts", nil)), ir.TypeDecimal, 10},
	} {
		val := &ir.TempValue{ID: 1, ValueType: tc.src}
		dest := &ir.TempValue{ID: 2, ValueType: tc.dst}
		orig := &ir.BoxValueInst{Dest: dest, Val: val}
		got, err := selectWordInstruction(orig)
		call, ok := got.(*ir.CallRuntimeInst)
		if err != nil || !ok || call.Func != "joss_box_value" || call.Dest != dest || len(call.Args) != 2 || call.Args[1] != val || call.Args[0].(*ir.ConstInt).Val != tc.tag || orig.Val != val || orig.Dest != dest {
			t.Fatalf("%+v: %v %v", tc, got, err)
		}
		unbox := &ir.UnboxValueInst{Val: dest, Dest: val}
		got, err = selectWordInstruction(unbox)
		call, ok = got.(*ir.CallRuntimeInst)
		if err != nil || !ok || call.Func != "joss_unbox_value" || call.Dest != val || len(call.Args) != 1 || call.Args[0] != dest || !maySafepoint(unbox) {
			t.Fatal(got, err)
		}
	}
}

func TestWordSelectionRejectsUnsupportedRepresentations(t *testing.T) {
	array := ir.Type{Kind: ir.TypeKindArray, Elem: &ir.TypeI64}
	val := &ir.TempValue{ValueType: array}
	for _, inst := range []ir.Instruction{
		&ir.BoxValueInst{Val: val, Dest: &ir.TempValue{ValueType: ir.TypeMixed}},
		&ir.CastInst{Val: val, TargetType: array},
		&ir.CastInst{Val: ir.NewConstBool(true), TargetType: ir.TypeString},
	} {
		if _, err := selectWordInstruction(inst); err == nil {
			t.Errorf("accepted %T", inst)
		}
	}
	if _, err := selectWordInstruction(&ir.CastInst{Val: val, TargetType: ir.Type{Kind: ir.TypeKindArray}}); err != nil {
		t.Fatal(err)
	}
}

func TestCollectionCallSequence(t *testing.T) {
	f := ir.NewFunction("collections", ir.TypeVoid)
	receiver := f.NewTemp(ir.TypeMixed, "object")
	key := ir.NewConstString("a")
	n := ir.NewConstInt(23, ir.TypeI64)
	text := ir.NewConstString("text")
	dest := f.NewTemp(ir.TypeString, "result")
	var calls []*ir.CallRuntimeInst
	capture := func(inst ir.Instruction) error {
		calls = append(calls, inst.(*ir.CallRuntimeInst))
		return nil
	}
	object := &ir.NewMapInst{Dest: receiver, Pairs: [][2]ir.Value{{key, n}, {key, text}}}
	for _, inst := range []ir.Instruction{object, &ir.MapGetInst{Dest: dest, Map: receiver, Key: key}, &ir.MapDeleteInst{Map: receiver, Key: key}} {
		if err := emitCollectionCalls(inst, capture); err != nil {
			t.Fatal(err)
		}
	}
	expected := []string{"joss_map_new", "joss_map_set_i64", "joss_map_set_str", "joss_map_get_str", "joss_map_delete_i64"}
	if len(calls) != len(expected) {
		t.Fatal(calls)
	}
	for idx, name := range expected {
		c := calls[idx]
		if c.Func != name || idx == 0 && (c.Dest != receiver || len(c.Args) != 0) || idx != 0 && (c.Args[0] != receiver || c.Args[1] != key) {
			t.Fatalf("call %d: %+v", idx, c)
		}
	}
	if calls[1].Args[2] != n || calls[2].Args[2] != text || calls[3].Dest != dest {
		t.Fatal("map values lost")
	}
	calls = nil
	arr := &ir.NewArrayInst{Dest: receiver, Elements: []ir.Value{n, text}}
	if err := emitCollectionCalls(arr, capture); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || calls[0].Func != "joss_arr_new" || calls[0].Args[0].(*ir.ConstInt).Val != 2 || calls[1].Args[1] != n || calls[2].Args[1] != text {
		t.Fatal("array order or capacity lost")
	}
	count := 0
	stop := errors.New("stop")
	if err := emitCollectionCalls(arr, func(ir.Instruction) error { count++; return stop }); err != stop || count != 1 {
		t.Fatal("failed allocation must stop expansion")
	}
	if err := emitCollectionCalls(&ir.MoveInst{}, capture); err == nil {
		t.Fatal("unexpected instruction accepted")
	}
}
