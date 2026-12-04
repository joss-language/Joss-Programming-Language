package native_test

import (
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

func TestDecimalUsesLLVMDoubleAndRuntimeConversion(t *testing.T) {
	if got := backend.MapLLVMType(ir.TypeDecimal); got != "double" {
		t.Fatalf("MapLLVMType(decimal) = %q, want double", got)
	}

	prog := ir.NewProgram("decimal_conversion")
	main := ir.NewFunction("main", ir.TypeI64)
	arg := ir.NewConstString("199.00")
	dest := main.NewTemp(ir.TypeDecimal, "decimal")
	main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{
		BuiltinID: "decimal",
		Args:      []ir.Value{arg},
		Dest:      dest,
	})
	main.EntryBlock.AddInstruction(&ir.CallInst{
		Callee: "print",
		Args:   []ir.Value{dest},
	})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(main)

	ll, err := backend.NewLLVMEmitter().Emit(prog)
	if err != nil {
		t.Fatalf("decimal LLVM emission failed: %v", err)
	}
	if !strings.Contains(ll, "declare double @joss_decimal(i64)") || !strings.Contains(ll, "call double @joss_decimal") {
		t.Fatalf("decimal runtime conversion missing from LLVM IR:\n%s", ll)
	}
}
