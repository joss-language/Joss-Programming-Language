package core

import (
	"github.com/jossecurity/joss/pkg/parser"
	"testing"
)

func TestIntegerShiftParity(t *testing.T) {
	r := &Runtime{}
	for _, tc := range []struct {
		op                string
		left, right, want int64
	}{
		{">>", -16, 2, -4}, {"<<", 1, 32, 4294967296}, {"<<", 1, 64, 1}, {">>", -1, -1, -1},
	} {
		v, ok := r.evaluateNumericInfix(&parser.InfixExpression{Operator: tc.op}, tc.left, tc.right)
		if !ok || v != tc.want {
			t.Errorf("%d %s %d returned %v, expected %d", tc.left, tc.op, tc.right, v, tc.want)
		}
	}
}
