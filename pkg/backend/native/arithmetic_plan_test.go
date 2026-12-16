package native

import (
	"github.com/jossecurity/joss/pkg/ir"
	"runtime"
	"testing"
)

func TestArithmeticPlansJIT(t *testing.T) {
	if runtime.GOOS == "windows" && runtime.GOARCH == "arm64" {
		t.Skip("Windows ARM64 JIT is unavailable")
	}
	for _, tc := range []struct {
		op   ir.Opcode
		x, y int64
		want int
	}{
		{ir.OpAdd, 3, 1, 4}, {ir.OpSub, 3, -1, 4}, {ir.OpMul, -3, 129, -387}, {ir.OpDiv, -11, 3, -3}, {ir.OpMod, -11, 3, -2}, {ir.OpMod, -1 << 63, -1, 0}, {ir.OpDiv, -11, -1, 11},
		{ir.OpAnd, 11, 6, 2}, {ir.OpOr, 11, 6, 15}, {ir.OpXor, 11, 6, 13}, {ir.OpShl, 3, 65, 6}, {ir.OpShr, -9, 65, -5},
		{ir.OpAdd, -1 << 32, 1 << 32, 0}, {ir.OpShr, -9, -1, -1},
	} {
		p := ir.NewProgram("arithmetic")
		f := ir.NewFunction("main", ir.TypeI64)
		p.AddFunction(f)
		result := f.NewTemp(ir.TypeI64, "result")
		f.EntryBlock.AddInstruction(&ir.BinaryInst{Dest: result, Op: tc.op, Left: ir.NewConstInt(tc.x, ir.TypeI64), Right: ir.NewConstInt(tc.y, ir.TypeI64)})
		f.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
		if err := ir.NewVerifier().Verify(p); err != nil {
			t.Fatal(err)
		}
		exe, err := SelectCodeEmitter(HostTarget(), false).CompileInMemory(p)
		if err != nil {
			t.Fatal(err)
		}
		got, err := exe.Execute()
		exe.Free()
		if err != nil || got != tc.want {
			t.Errorf("%v: %d %v", tc, got, err)
		}
	}
}
