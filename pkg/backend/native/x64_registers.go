package native

import leaf "github.com/jossecurity/joss/std/compiler/native"

// Physical registers in the same order as the allocator and ABI descriptors.
const (
	x64RAX uint32 = iota
	x64RCX
	x64RDX
	x64RBX
	x64RSP
	x64RBP
	x64RSI
	x64RDI
	x64R8
	x64R9
	x64R10
	x64R11
	x64R12
	x64R13
	x64R14
	x64R15
)

const (
	x64XMM0 uint32 = iota
	x64XMM1
	x64XMM2
	x64XMM3
	x64XMM4
	x64XMM5
	x64XMM6
	x64XMM7
	x64XMM8
	x64XMM9
	x64XMM10
	x64XMM11
	x64XMM12
	x64XMM13
	x64XMM14
	x64XMM15
)

// Preserve the same cache boundaries as the raw writer during migration.
func (b *MachineCodeBuilder) emitX64Form(form string, args ...uint32) {
	b.cachedRAXVal = nil
	b.cachedRCXVal = nil
	b.registers.write(&b.text, "amd64."+form, args...)
}

func (b *MachineCodeBuilder) emitX64Choice(op string, inputs ...int64) {
	b.cachedRAXVal = nil
	b.cachedRCXVal = nil
	b.registers.selectForm(&b.text, "amd64."+op, inputs...)
}

func (b *MachineCodeBuilder) emitX64Register(op string, regs ...uint32) {
	for _, r := range regs {
		b.emitX64Choice(op, int64(r))
	}
}

func (b *MachineCodeBuilder) emitX64Pair32(op string, dst, src uint32) {
	b.emitX64Choice(op, int64(dst), int64(src))
}

func (b *MachineCodeBuilder) emitX64Memory(op string, reg, base uint32, offset int32) {
	b.emitX64Choice(op, int64(reg), int64(base), int64(offset))
}

func (b *MachineCodeBuilder) emitConstant(reg uint32, value uint64, mode leaf.ConstantMode) {
	b.cachedRAXVal = nil
	b.cachedRCXVal = nil
	b.registers.constant(&b.text, "amd64", reg, value, mode)
}

func (b *MachineCodeBuilder) emitWideConstant(reg uint32, value uint64) {
	b.emitConstant(reg, value, leaf.PreserveFlags)
}

func (b *MachineCodeBuilder) emitX64MoveInt(reg, value uint32) {
	b.emitX64Choice("MoveInt", int64(reg), int64(value))
}
