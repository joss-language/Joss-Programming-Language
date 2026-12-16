package native

import (
	"github.com/jossecurity/joss/pkg/ir"
)

// X29 remains stable while the outgoing area is live. The plan supplies
// the evaluation order and scratch register for each stack argument.
func (b *ARM64Builder) prepareInternalCall(layout *arm64FrameLayout, args []ir.Value, indirect bool) uint32 {
	return b.registers.prepareInternalCall(&b.text, &layout.stack, "arm64", b.target.OS, args, indirect, func(reg uint32, val ir.Value) {
		b.emitLoadValToReg(layout, reg, val)
	})
}
