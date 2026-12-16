package native

import (
	"encoding/hex"
	"testing"
)

func TestX64MemoryAddressForms(t *testing.T) {
	for _, tt := range []struct {
		base uint32
		disp int32
		want string
	}{
		{x64RSP, 0, "488b0424"},
		{x64RBP, 0, "488b4500"},
		{x64R13, 0, "498b4500"},
		{x64R12, -128, "498b442480"},
		{x64R12, -129, "498b84247fffffff"},
		{x64RBX, 127, "488b437f"},
		{x64RBX, 128, "488b8380000000"},
	} {
		var b MachineCodeBuilder
		b.emitX64Memory("Load", x64RAX, tt.base, tt.disp)
		if got := hex.EncodeToString(b.text.Bytes()); b.registers.err != nil || got != tt.want {
			t.Errorf("base=%d offset=%d: %s, %v, want %s", tt.base, tt.disp, got, b.registers.err, tt.want)
		}
	}
	var b MachineCodeBuilder
	b.emitX64Memory("Load", x64RAX, 16, 0)
	b.emitX64Memory("Load", x64RAX, x64RBX, 0)
	if b.registers.err == nil || b.text.Len() != 0 {
		t.Fatal("invalid base did not stop emission")
	}
}
