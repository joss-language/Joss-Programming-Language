package native

import "github.com/jossecurity/joss/pkg/ir"

// JIT fatal errors unwind to the entrypoint or native worker that owns the stack.
const (
	dataOffJITAbortFP uint32 = 0x0028
	dataOffJITAbortPC uint32 = 0x0030
)

func (b *MachineCodeBuilder) emitJITAbortBoundary(target string) {
	b.emitBytes(0x48, 0x89, 0xE8) // mov rax, rbp
	b.emitMovDataRAX(dataOffJITAbortFP)
	b.emitLeaRAXLabel(target)
	b.emitMovDataRAX(dataOffJITAbortPC)
}

func (b *ARM64Builder) emitJITAbortBoundary(target string) {
	b.emitLoadDataAddr(regX1, dataOffJITAbortFP)
	b.emitStr(regX29, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffJITAbortPC)
	b.emitLoadCodeAddr(regX2, target)
	b.emitStr(regX2, regX1, 0)
}

const (
	tryFramePrev = iota * 8
	tryFrameSP
	tryFrameFP
	tryFramePC
	tryFrameCallDepth
	tryFrameRegisters

	x64TryFrameBytes = tryFrameRegisters + 7*8
	armTryFrameBytes = tryFrameRegisters + 10*8
)

// Catch blocks execute after their own handler has already been popped.
func nativeTryBlockDepth(blocks []*ir.BasicBlock) (map[*ir.BasicBlock]int, int) {
	depths := make(map[*ir.BasicBlock]int)
	maxDepth := 0
	var visit func([]*ir.BasicBlock, int)
	visit = func(blocks []*ir.BasicBlock, depth int) {
		for _, block := range blocks {
			depths[block] = depth
			for _, inst := range block.Instructions {
				if handler, ok := inst.(*ir.TryCatchInst); ok {
					maxDepth = max(maxDepth, depth+1)
					visit(handler.TryBlocks, depth+1)
					visit(handler.CatchBlocks, depth)
				}
			}
		}
	}
	visit(blocks, 0)
	return depths, maxDepth
}

var x64TrySavedRegisters = [...]int{3, 6, 7, 12, 13, 14, 15} // rbx, rsi, rdi, r12..r15

// The record address is held in r8.
func (b *MachineCodeBuilder) emitTryFrameRegister(reg int, offset byte, load bool) {
	prefix := byte(0x49)
	if reg >= 8 {
		prefix |= 4
	}
	opcode := byte(0x89)
	if load {
		opcode = 0x8B
	}
	b.emitBytes(prefix, opcode, 0x40|byte(reg&7)<<3, offset)
}

func (b *MachineCodeBuilder) emitPopTryFrames(current, target int) {
	if current <= target {
		return
	}
	b.emitMovRCXData(dataOffTryFrame)
	for depth := target; depth < current; depth++ {
		b.emitBytes(0x48, 0x8B, 0x09) // mov rcx,[rcx+prev]
	}
	b.emitMovDataRCX(dataOffTryFrame)
	b.invalidateRegCache()
}

func (b *ARM64Builder) emitPopTryFrames(current, target int) {
	if current <= target {
		return
	}
	b.emitLoadDataAddr(regX1, dataOffTryFrame)
	b.emitLdr(regX2, regX1, 0)
	for depth := target; depth < current; depth++ {
		b.emitLdr(regX2, regX2, tryFramePrev)
	}
	b.emitStr(regX2, regX1, 0)
}
