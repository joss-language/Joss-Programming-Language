package native

import (
	"math"
	"runtime"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestComparisonPlansJIT(t *testing.T) {
	if runtime.GOOS == "windows" && runtime.GOARCH == "arm64" {
		t.Skip("Windows ARM64 JIT is unavailable")
	}
	predicates := []ir.Opcode{ir.OpCmpEq, ir.OpCmpNe, ir.OpCmpLt, ir.OpCmpLe, ir.OpCmpGt, ir.OpCmpGe, ir.OpSpaceship}
	for _, tc := range []struct {
		left, right float64
		want        [7]int
	}{
		{math.NaN(), 1, [7]int{0, 1, 0, 0, 0, 0, 0}},
		{1, math.NaN(), [7]int{0, 1, 0, 0, 0, 0, 0}},
		{math.Copysign(0, -1), 0, [7]int{1, 0, 0, 1, 0, 1, 0}},
		{math.Inf(-1), 1, [7]int{0, 1, 1, 1, 0, 0, -1}},
		{math.Inf(1), 1, [7]int{0, 1, 0, 0, 1, 1, 1}},
	} {
		for i, op := range predicates {
			typ := ir.TypeBool
			if op == ir.OpSpaceship {
				typ = ir.TypeI64
			}
			p := ir.NewProgram("comparison")
			f := ir.NewFunction("main", typ)
			p.AddFunction(f)
			result := f.NewTemp(typ, "result")
			f.EntryBlock.AddInstruction(&ir.CompareInst{Dest: result, Op: op, Left: ir.NewConstFloat(tc.left, ir.TypeF64), Right: ir.NewConstFloat(tc.right, ir.TypeF64)})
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
			if err != nil || got != tc.want[i] {
				t.Errorf("%v %s %v returned %d (%v), want %d", tc.left, op, tc.right, got, err, tc.want[i])
			}
		}
	}
}

func TestComparisonBranchLifetime(t *testing.T) {
	if runtime.GOOS == "windows" && runtime.GOARCH == "arm64" {
		t.Skip("Windows ARM64 JIT is unavailable")
	}
	for _, tc := range []struct {
		op   ir.Opcode
		want int
	}{
		{ir.OpCmpEq, 0}, {ir.OpCmpNe, 1}, {ir.OpCmpLt, 1}, {ir.OpCmpLe, 1}, {ir.OpCmpGt, 0}, {ir.OpCmpGe, 0},
	} {
		for _, reuse := range []bool{false, true} {
			p := ir.NewProgram("branch")
			f := ir.NewFunction("main", ir.TypeBool)
			p.AddFunction(f)
			v := f.NewTemp(ir.TypeBool, "predicate")
			cmp := &ir.CompareInst{Dest: v, Op: tc.op, Left: ir.NewConstInt(-1, ir.TypeI64), Right: ir.NewConstInt(1, ir.TypeI64)}
			f.EntryBlock.AddInstruction(cmp)
			yes, no := f.NewBlock("yes"), f.NewBlock("no")
			yes.Predecessors = []*ir.BasicBlock{f.EntryBlock}
			no.Predecessors = []*ir.BasicBlock{f.EntryBlock}
			f.EntryBlock.SetTerminator(&ir.BranchTerminator{Cond: v, TrueBlock: yes, FalseBlock: no})
			if reuse {
				yes.SetTerminator(&ir.ReturnTerminator{Val: v})
				no.SetTerminator(&ir.ReturnTerminator{Val: v})
			} else {
				yes.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstBool(true)})
				no.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstBool(false)})
			}
			if err := ir.NewVerifier().Verify(p); err != nil {
				t.Fatal(err)
			}
			if got, _ := fusedComparison(f.EntryBlock, 1, map[int]int{v.ID: 1}); got != nil {
				t.Fatal("fused across a try frame")
			}
			if got, _ := fusedComparison(f.EntryBlock, 0, map[int]int{v.ID: 2}); got != nil {
				t.Fatal("fused a reused result")
			}
			if got, _ := fusedComparison(f.EntryBlock, 0, map[int]int{v.ID: 1}); got != cmp {
				t.Fatal("missed single-use branch")
			}
			exe, err := SelectCodeEmitter(HostTarget(), false).CompileInMemory(p)
			if err != nil {
				t.Fatal(err)
			}
			got, err := exe.Execute()
			exe.Free()
			if err != nil || got != tc.want {
				t.Errorf("op=%s reuse=%t got %d (%v), want %d", tc.op, reuse, got, err, tc.want)
			}
		}
	}
}
