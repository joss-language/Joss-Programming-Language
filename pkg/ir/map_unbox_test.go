package ir_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestMapOrderUsesNumericPayloads(t *testing.T) {
	prepared := preparedForPipeline(t, `
public func compareInt(map<string, int> $values): bool {
    return $values["left"] > $values["right"]
}
public func compareFloat(map<string, float> $values): bool {
    return $values["left"] <= $values["right"]
}
public func main(): int {
    map<string, int> $ints = {"left": 2, "right": 1}
    map<string, float> $floats = {"left": -1.5, "right": 0.5}
    return (compareInt($ints) && compareFloat($floats)) ? 0 : 1
}
`)
	if prepared.HasErrors() {
		t.Fatal(prepared.Diagnostics)
	}
	prog, err := ir.LowerAndVerify(prepared, "ordered_map", nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, typ := range map[string]ir.Type{"compareInt": ir.TypeI64, "compareFloat": ir.TypeF64} {
		found := false
		fn := prog.Functions[name]
		if fn == nil {
			t.Fatalf("missing function %s", name)
		}
		for _, block := range fn.Blocks {
			for _, inst := range block.Instructions {
				if cmp, ok := inst.(*ir.CompareInst); ok && cmp.Left.Type().Equal(typ) && cmp.Right.Type().Equal(typ) {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("%s missing comparison of %s operands", name, typ)
		}
	}
}

func TestMapScalarBooleanLookupUsesMixedAndIsTruthy(t *testing.T) {
	prepared := preparedForPipeline(t, `
public func probeBool(bool $flag): int {
    map<string, bool> $m = {}
    $m["k"] = $flag
    ($m["k"]) ? {
        return 1
    }
    return 0
}

public func main(): int {
    return probeBool(false)
}
`)
	if prepared.HasErrors() {
		t.Fatalf("analysis errors: %v", prepared.Diagnostics)
	}
	prog, err := ir.LowerAndVerify(prepared, "map_bool_unbox", nil)
	if err != nil {
		t.Fatalf("LowerAndVerify failed: %v", err)
	}
	fn := prog.Functions["probeBool"]
	if fn == nil {
		t.Fatalf("missing probeBool in IR")
	}

	var mapGetDest *ir.TempValue
	sawTruthyOnMapGet := false
	for _, blk := range fn.Blocks {
		for _, inst := range blk.Instructions {
			if mg, ok := inst.(*ir.MapGetInst); ok {
				mapGetDest = mg.Dest
				if mg.Dest.Type().Kind != ir.TypeKindMixed {
					t.Fatalf("expected MapGetInst dest type mixed for map<string, bool>, got %s", mg.Dest.Type().String())
				}
			}
			if rt, ok := inst.(*ir.CallRuntimeInst); ok && rt.Func == "is_truthy" && len(rt.Args) == 1 {
				if mapGetDest != nil && rt.Args[0] == mapGetDest {
					sawTruthyOnMapGet = true
				}
			}
		}
	}
	if mapGetDest == nil || !sawTruthyOnMapGet {
		t.Fatalf("expected is_truthy over mixed MapGetInst result in probeBool IR:\n%s", fn.Dump())
	}
}

func TestMapScalarIntLookupUnboxesForCallCtorFieldAndGlobal(t *testing.T) {
	prepared := preparedForPipeline(t, `
public class Holder {
    public static int $s = 0
    public int $x = 0

    Init(int $v) {
        ($v >= 0) ? {
            $this->x = $v
        } : {
            $this->x = 0
        }
    }
}

public func addOne(int $v): int {
    ($v > 0) ? {
        return $v + 1
    }
    return 0
}

public func exercise(int $seed): int {
    map<string, int> $m = {}
    $m["k"] = $seed
    Holder $obj = new Holder($m["k"])
    $obj->x = $m["k"]
    Holder::$s = $m["k"]
    return addOne($m["k"]) + $obj->x + Holder::$s
}

public func main(): int {
    return exercise(7)
}
`)
	if prepared.HasErrors() {
		t.Fatalf("analysis errors: %v", prepared.Diagnostics)
	}
	prog, err := ir.LowerAndVerify(prepared, "map_int_unbox", nil)
	if err != nil {
		t.Fatalf("LowerAndVerify failed: %v", err)
	}
	fn := prog.Functions["exercise"]
	if fn == nil {
		t.Fatalf("missing exercise in IR")
	}

	unboxedTemps := make(map[int]bool)
	sawCtorCall := false
	sawFuncCall := false
	sawFieldStore := false
	sawGlobalStore := false

	for _, blk := range fn.Blocks {
		for _, inst := range blk.Instructions {
			switch i := inst.(type) {
			case *ir.UnboxValueInst:
				if i.Dest != nil && i.Dest.Type().Kind == ir.TypeKindI64 {
					unboxedTemps[i.Dest.ID] = true
				}
			case *ir.CallInst:
				switch i.Callee {
				case "Holder_Init":
					sawCtorCall = true
					if len(i.Args) != 2 {
						t.Fatalf("unexpected Holder_Init args: %+v", i.Args)
					}
					tv, ok := i.Args[1].(*ir.TempValue)
					if !ok || tv.Type().Kind != ir.TypeKindI64 || !unboxedTemps[tv.ID] {
						t.Fatalf("Holder_Init arg not unboxed i64: %v (type=%s)", i.Args[1], i.Args[1].Type().String())
					}
				case "addOne":
					sawFuncCall = true
					if len(i.Args) != 1 {
						t.Fatalf("unexpected addOne args: %+v", i.Args)
					}
					tv, ok := i.Args[0].(*ir.TempValue)
					if !ok || tv.Type().Kind != ir.TypeKindI64 || !unboxedTemps[tv.ID] {
						t.Fatalf("addOne arg not unboxed i64: %v (type=%s)", i.Args[0], i.Args[0].Type().String())
					}
				}
			case *ir.StoreFieldInst:
				if i.FieldName == "x" {
					sawFieldStore = true
					tv, ok := i.Val.(*ir.TempValue)
					if !ok || tv.Type().Kind != ir.TypeKindI64 || !unboxedTemps[tv.ID] {
						t.Fatalf("StoreFieldInst x val not unboxed i64: %v (type=%s)", i.Val, i.Val.Type().String())
					}
				}
			case *ir.GlobalStoreInst:
				if i.GlobalName == "Holder::$s" {
					sawGlobalStore = true
					tv, ok := i.Val.(*ir.TempValue)
					if !ok || tv.Type().Kind != ir.TypeKindI64 || !unboxedTemps[tv.ID] {
						t.Fatalf("GlobalStoreInst Holder::$s val not unboxed i64: %v (type=%s)", i.Val, i.Val.Type().String())
					}
				}
			}
		}
	}

	if !sawCtorCall || !sawFuncCall || !sawFieldStore || !sawGlobalStore {
		t.Fatalf("missing expected IR sites (ctor=%v func=%v field=%v global=%v):\n%s",
			sawCtorCall, sawFuncCall, sawFieldStore, sawGlobalStore, fn.Dump())
	}
}

func TestMapScalarForeachValueUnboxesTypedIntAndBool(t *testing.T) {
	prepared := preparedForPipeline(t, `
public class OffsetHolder {
    public map<string, int> $offsets = {}
    public map<string, bool> $flags = {}
}

public func sumOffsets(OffsetHolder $obj): int {
    int $total = 0
    foreach ($obj->offsets as $k => $v) {
        ($k != "") ? {
            $total = $total + $v
        }
    }
    foreach ($obj->flags as $fk => $fv) {
        ($fv && $fk != "") ? {
            $total = $total + 1
        }
    }
    return $total
}

public func main(): int {
    OffsetHolder $h = new OffsetHolder()
    $h->offsets["a"] = 40
    $h->flags["ok"] = false
    return sumOffsets($h)
}
`)
	if prepared.HasErrors() {
		t.Fatalf("analysis errors: %v", prepared.Diagnostics)
	}
	prog, err := ir.LowerAndVerify(prepared, "map_foreach_unbox", nil)
	if err != nil {
		t.Fatalf("LowerAndVerify failed: %v", err)
	}
	fn := prog.Functions["sumOffsets"]
	if fn == nil {
		t.Fatalf("missing sumOffsets in IR")
	}

	mixedMapVals := make(map[int]bool)
	unboxedInts := make(map[int]bool)
	unboxedBools := make(map[int]bool)
	sawIntStore := false

	for _, blk := range fn.Blocks {
		for _, inst := range blk.Instructions {
			switch i := inst.(type) {
			case *ir.CallInst:
				if i.Callee == "joss_map_val_at" && i.Dest != nil {
					if i.Dest.Type().Kind != ir.TypeKindMixed {
						t.Fatalf("expected joss_map_val_at dest type mixed, got %s", i.Dest.Type().String())
					}
					mixedMapVals[i.Dest.ID] = true
				}
			case *ir.UnboxValueInst:
				if i.Dest == nil {
					continue
				}
				src, ok := i.Val.(*ir.TempValue)
				if !ok || !mixedMapVals[src.ID] {
					continue
				}
				if i.Dest.Type().Kind == ir.TypeKindI64 {
					unboxedInts[i.Dest.ID] = true
				} else if i.Dest.Type().Kind == ir.TypeKindBool {
					unboxedBools[i.Dest.ID] = true
				}
			case *ir.StoreInst:
				tv, ok := i.Val.(*ir.TempValue)
				if !ok {
					continue
				}
				if mixedMapVals[tv.ID] {
					t.Fatalf("StoreInst bypassed UnboxValueInst with raw mixed value %v:\n%s", tv, fn.Dump())
				}
				if unboxedInts[tv.ID] {
					sawIntStore = true
				}
			}
		}
		if br, ok := blk.Terminator.(*ir.BranchTerminator); ok {
			if tv, isTmp := br.Cond.(*ir.TempValue); isTmp && mixedMapVals[tv.ID] {
				t.Fatalf("BranchTerminator bypassed UnboxValueInst with raw mixed value %v:\n%s", tv, fn.Dump())
			}
		}
	}

	if len(mixedMapVals) < 2 || len(unboxedInts) == 0 || len(unboxedBools) == 0 || !sawIntStore {
		t.Fatalf("expected unboxed i64/bool temps from joss_map_val_at (mixed=%d ints=%d bools=%d intStore=%v):\n%s",
			len(mixedMapVals), len(unboxedInts), len(unboxedBools), sawIntStore, fn.Dump())
	}
}
