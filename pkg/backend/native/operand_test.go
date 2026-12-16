package native

import (
	"math"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

func TestScalarOperandResolution(t *testing.T) {
	f := ir.NewFunction("operands", ir.TypeI64)
	tmp := f.NewTemp(ir.TypeI64, "tmp")
	arg := f.AddParam("value", ir.TypeI64)
	frame := operandLocations{slots: map[int]int32{tmp.ID: -16}, parameters: map[string]int32{"value": 32}}
	for _, tc := range []struct {
		value ir.Value
		want  nativeOperand
	}{
		{tmp, nativeOperand{kind: operandLoad, slot: -16}},
		{arg, nativeOperand{kind: operandLoad, slot: 32}},
		{ir.NewConstNull(ir.TypeMixed), nativeOperand{}},
		{ir.NewConstInt(-1, ir.TypeI64), nativeOperand{bits: math.MaxUint64}},
		{ir.NewConstBool(true), nativeOperand{bits: 1}},
		{ir.NewConstFloat(math.Copysign(0, -1), ir.TypeF64), nativeOperand{bits: 1 << 63, mode: leaf.FloatBits}},
		{ir.NewConstString(""), nativeOperand{kind: operandString}},
		{ir.NewConstFnPtr("worker", ir.TypeUnknown), nativeOperand{kind: operandCode, name: "fn_worker"}},
		{ir.NewConstFnPtr("fn_worker", ir.TypeUnknown), nativeOperand{kind: operandCode, name: "fn_worker"}},
	} {
		if got, err := frame.resolve(tc.value); err != nil || got != tc.want {
			t.Errorf("%T: %+v, %v want %+v", tc.value, got, err, tc.want)
		}
	}
	frame.addresses = map[int]bool{tmp.ID: true}
	if op, err := frame.resolve(tmp); err != nil || op.kind != operandAddress || op.slot != -16 {
		t.Fatal(op, err)
	}
	if slot, err := frame.addressSlot(tmp); err != nil || slot != -16 {
		t.Fatal(slot, err)
	}
	frame.slots = nil
	frame.parameters = nil
	for _, value := range []ir.Value{nil, tmp, arg, ir.NewConstFnPtr("", ir.TypeUnknown), &ir.GlobalValue{}} {
		if _, err := frame.resolve(value); err == nil {
			t.Errorf("accepted unresolved %T", value)
		}
	}
}

func TestScalarOperandLiveRegisterAndSpill(t *testing.T) {
	tmp := &ir.TempValue{ID: 7, ValueType: ir.TypeI64}
	iv := &LiveInterval{TempID: 7, Reg: 12}
	f := operandLocations{slots: map[int]int32{7: 64}, allocation: &RegAllocResult{Intervals: map[int]*LiveInterval{7: iv}}}
	for _, spilled := range []bool{false, true} {
		iv.Spilled = spilled
		read, err := f.resolve(tmp)
		write, writeErr := f.destination(tmp)
		if err != nil || writeErr != nil || read != write {
			t.Fatalf("inconsistent operands: %+v %+v %v %v", read, write, err, writeErr)
		}
		if spilled && (read.kind != operandLoad || read.slot != 64) || !spilled && (read.kind != operandRegister || read.reg != 12) {
			t.Fatalf("wrong location %+v", read)
		}
	}
	f.addresses = map[int]bool{7: true}
	if _, err := f.destination(tmp); err == nil {
		t.Fatal("accepted alloca as a result location")
	}
	f.slots = nil
	if _, err := f.destination(tmp); err == nil {
		t.Fatal("accepted missing result slot")
	}
}
