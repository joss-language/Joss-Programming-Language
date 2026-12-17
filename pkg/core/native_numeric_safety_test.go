package core

import (
	"math"
	"testing"
)

func TestIntvalFloatRange(t *testing.T) {
	r := new(Runtime)
	for _, tc := range []struct {
		input any
		want  int64
	}{
		{0x1p63, math.MinInt64}, {math.Nextafter(0x1p63, 0), math.MaxInt64 - 1023},
		{-0x1p63, math.MinInt64}, {float32(0x1p63), math.MinInt64},
		{math.NaN(), math.MinInt64}, {math.Inf(1), math.MinInt64},
		{"9223372036854775808.0", math.MinInt64}, {"Inf", 0}, {"NaN", 0}, {-1.75, -1},
	} {
		if got, ok := r.callBuiltinArray("intval", []any{tc.input}); !ok || got != tc.want {
			t.Fatalf("intval(%v) = %v, want %d", tc.input, got, tc.want)
		}
	}
}

func TestMathRandomSupportsFullInt64RangeWithoutHostPanic(t *testing.T) {
	r := NewRuntime()
	defer r.Free()
	for index := 0; index < 32; index++ {
		if _, ok := r.executeMathMethod(nil, "random", []interface{}{int64(math.MinInt64), int64(math.MaxInt64)}).(int64); !ok {
			t.Fatal("Math.random did not return int64")
		}
	}
}

func TestNativeStringAndRandomRangesRejectNegativeLengths(t *testing.T) {
	r := NewRuntime()
	defer r.Free()
	checks := []func(){
		func() { r.executeMathMethod(nil, "random", []interface{}{int64(2), int64(1)}) },
	}
	for index, check := range checks {
		func() {
			defer func() {
				raw := recover()
				recovered, ok := raw.(*JossError)
				if !ok || recovered.Type != "ValueError" {
					t.Fatalf("case %d: expected ValueError, got %#v", index, raw)
				}
			}()
			check()
		}()
	}
}
