package core

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestTruthinessUsesSemanticCategories(t *testing.T) {
	tests := []struct {
		name  string
		value interface{}
		want  bool
	}{
		{"null", nil, false},
		{"false", false, false},
		{"true", true, true},
		{"integer zero", int64(0), false},
		{"float zero", float64(0), false},
		{"decimal zero", decimal.Zero, false},
		{"integer nonzero", int64(-1), true},
		{"float nonzero", float64(0.5), true},
		{"decimal nonzero", decimal.RequireFromString("0.01"), true},
		{"empty string", "", false},
		{"nonempty zero string", "0", true},
		{"empty array", []interface{}{}, false},
		{"nonempty array", []interface{}{nil}, true},
		{"empty map", map[string]interface{}{}, false},
		{"nonempty map", map[string]interface{}{"x": nil}, true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := isTruthy(test.value); got != test.want {
				t.Fatalf("isTruthy(%#v) = %v, want %v", test.value, got, test.want)
			}
		})
	}
}

func TestEmptyExpressionsAndAbsentBindings(t *testing.T) {
	rt := executeTypingSource(t, `public func value(): int { return 7 }
bool $literal = empty("0")
bool $call = empty(value())
bool $zero = empty(-0.0)
bool $missing = empty($undefined)`)
	defer rt.Free()
	for name, want := range map[string]bool{"literal": false, "call": false, "zero": true, "missing": true} {
		if got := rt.Variables[name]; got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
}
