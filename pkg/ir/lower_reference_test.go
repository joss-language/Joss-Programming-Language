package ir_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestReferenceArgumentAliasesCallerSlot(t *testing.T) {
	for _, tc := range []struct {
		name, source, callee string
		index                int
	}{
		{"function", "public func bump(ref int $n): int { $n = $n + 1; return $n; } int $x = 1; int $y = bump(ref $x);", "bump", 0},
		{"method", "public class C { public func bump(ref int $n): int { $n = $n + 1; return $n; } } var $c = new C(); int $x = 1; int $y = $c->bump(ref $x);", "C_bump", 1},
		{"closure", "var $bump = func(ref int $n): int { $n = $n + 1; return $n; }; int $x = 1; int $y = $bump(ref $x);", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := lowerMemberInferenceSource(t, tc.source+" print($x);")
			if err := ir.NewVerifier().Verify(p); err != nil {
				t.Fatal(err)
			}
			for _, fn := range p.Functions {
				if fn.Name == "main" {
					continue
				}
				if tc.callee == "" {
					tc.callee = fn.Name
				}
			}
			fn := p.Functions[tc.callee]
			if fn == nil {
				t.Fatalf("missing %s", tc.callee)
			}
			param := fn.Params[tc.index]
			if !param.Type().Equal(ir.PtrType(ir.TypeI64)) {
				t.Fatal(param.Type())
			}
			var stored, loaded bool
			for _, inst := range fn.EntryBlock.Instructions {
				switch i := inst.(type) {
				case *ir.StoreInst:
					stored = stored || i.Ptr == param
				case *ir.LoadInst:
					loaded = loaded || i.Ptr == param
				}
			}
			if !stored || !loaded {
				t.Fatalf("expected load and store through %s", param)
			}
			var slot ir.Value
			for _, inst := range p.Functions["main"].EntryBlock.Instructions {
				switch i := inst.(type) {
				case *ir.CallInst:
					if i.Callee == tc.callee {
						slot = i.Args[tc.index]
					}
				case *ir.CallIndirectInst:
					slot = i.Args[tc.index]
				case *ir.LoadInst:
					if slot != nil && i.Ptr == slot {
						return
					}
				}
			}
			t.Fatal("caller did not reload the same slot")
		})
	}
}
