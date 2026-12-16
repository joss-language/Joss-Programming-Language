package typesystem

import (
	"math"
	"testing"
)

func TestFixedIntegerContract(t *testing.T) {
	for _, tt := range []struct {
		name            string
		width, min, max int64
	}{
		{"i8", 1, -128, 127}, {"i16", 2, -32768, 32767}, {"i32", 4, math.MinInt32, math.MaxInt32}, {"i64", 8, math.MinInt64, math.MaxInt64},
		{"u8", 1, 0, 255}, {"u16", 2, 0, 65535}, {"u32", 4, 0, math.MaxUint32}, {"u64", 8, 0, math.MaxInt64}, {"usize", 8, 0, math.MaxInt64},
	} {
		typ := Parse("explicit " + tt.name)
		if !typ.IsFixedInteger() || !typ.IsNumeric() || typ.String() != tt.name || typ.ScalarLayoutBytes() != tt.width {
			t.Errorf("wrong layout %s", tt.name)
		}
		if !typ.FitsInteger(tt.min) || !typ.FitsInteger(tt.max) || tt.min > math.MinInt64 && typ.FitsInteger(tt.min-1) || tt.max < math.MaxInt64 && typ.FitsInteger(tt.max+1) {
			t.Errorf("wrong bounds %s", tt.name)
		}
		if Assignable(typ, Parse("int")) || !Assignable(typ, typ) || MergeInference(Parse("var"), typ) != typ {
			t.Errorf("wrong inference %s", tt.name)
		}
		if _, ok := CoerceString(typ, "1"); ok {
			t.Errorf("unexpected string conversion to %s", tt.name)
		}
	}
	if Parse("int").IsFixedInteger() || Parse("i64").Kind == Int {
		t.Fatal("int aliased")
	}
}
