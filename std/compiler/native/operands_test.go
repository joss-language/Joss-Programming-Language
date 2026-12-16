package nativeleaf

import (
	"strings"
	"testing"
)

func TestTempOperandSelection(t *testing.T) {
	for i, want := range []TempOperand{rejectTemp, FrameLoad, RegisterValue, RegisterValue, rejectTemp, FrameAddress, rejectTemp, FrameAddress} {
		got, err := SelectTemp(i&4 != 0, i&2 != 0, i&1 != 0)
		if got != want || (err != nil) != (want == rejectTemp) {
			t.Fatalf("operand state %03b: got %d, %v", i, got, err)
		}
	}
	for _, bad := range []string{"", "operands-v1 reject", "operands-v1 load load register register reject address reject address", "operands-v1 reject load register register reject address register address", "operands-v1 reject load register register reject address reject unknown"} {
		lines := strings.Fields(bad)
		if _, err := parseOperands(&lines); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
