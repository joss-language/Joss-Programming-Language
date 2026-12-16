package core

import (
	"math"
	"reflect"
	"testing"
)

func TestArrayFillContract(t *testing.T) {
	r := &Runtime{}
	for _, tc := range []struct{ args, want []any }{
		{[]any{int64(2), false}, []any{false, false}},
		{[]any{int64(1), int64(2), "x"}, []any{nil, "x", "x"}},
		{[]any{int64(-1), int64(2), "x"}, []any{}},
		{[]any{int64(math.MaxInt64), int64(2), "x"}, []any{}},
		{[]any{"invalid", 42}, []any{}},
		{[]any{2}, []any{}},
		{[]any{1, 2, 3, 4}, []any{}},
	} {
		got, ok := r.callBuiltinArray("array_fill", tc.args)
		if !ok || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("array_fill(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}
