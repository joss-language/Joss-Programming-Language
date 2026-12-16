package native

import (
	"encoding/hex"
	"testing"
)

func TestARM64ImmediateAndDisplacementForms(t *testing.T) {
	var builder ARM64Builder
	builder.emitCmpImm(regX0, 65536)
	builder.emitLdr(regX0, regX1, 8)
	if got := hex.EncodeToString(builder.text.Bytes()); got != "1f4040f1200440f9" || builder.registers.err != nil {
		t.Fatalf("incorrect immediate or displacement %s (%v)", got, builder.registers.err)
	}
	for name, emit := range map[string]func(*ARM64Builder){
		"unaligned":          func(b *ARM64Builder) { b.emitStr(regX0, regX1, 7) },
		"scaled overflow":    func(b *ARM64Builder) { b.emitLdr(regX0, regX1, 32768) },
		"immediate overflow": func(b *ARM64Builder) { b.emitCmpImm(regX0, 4097) },
	} {
		t.Run(name, func(t *testing.T) {
			var b ARM64Builder
			emit(&b)
			b.emitRet(regX30)
			if b.registers.err == nil || b.text.Len() != 0 {
				t.Fatalf("invalid operand produced text or lost the error: %x %v", b.text.Bytes(), b.registers.err)
			}
		})
	}
}
