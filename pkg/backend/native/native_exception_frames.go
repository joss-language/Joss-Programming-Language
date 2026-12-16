package native

import (
	"fmt"
	"github.com/jossecurity/joss/pkg/ir"
)

// JIT fatal errors unwind to the entrypoint or native worker that owns the stack.
const (
	dataOffJITAbortFP uint32 = 0x0028
	dataOffJITAbortPC uint32 = 0x0030
)

func (b *MachineCodeBuilder) emitJITAbortBoundary(target string) {
	b.emitX64Form("Mov", x64RAX, x64RBP) // mov rax, rbp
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
	if reg < 0 || reg > int(x64R15) {
		if b.registers.err == nil {
			b.registers.err = fmt.Errorf("invalid try-frame register %d", reg)
		}
		return
	}
	form := "StoreOffset8"
	if load {
		form = "LoadOffset8"
	}
	b.emitX64Form(form, uint32(reg), x64R8, uint32(offset))
}

// Publish only after recording all the state needed by the throw trampoline.
func (b *MachineCodeBuilder) emitPushTryFrame(handler string) {
	b.emitMovRAXData(dataOffTryFrame)
	b.emitTryFrameRegister(0, tryFramePrev, false)
	b.emitTryFrameRegister(4, tryFrameSP, false)
	b.emitTryFrameRegister(5, tryFrameFP, false)
	b.emitLeaRAXLabel(handler)
	b.emitTryFrameRegister(0, tryFramePC, false)
	b.emitMovRAXData(dataOffCallStackDepth)
	b.emitTryFrameRegister(0, tryFrameCallDepth, false)
	for idx, reg := range x64TrySavedRegisters {
		b.emitTryFrameRegister(reg, byte(tryFrameRegisters+idx*8), false)
	}
	b.emitMovX64(0, 8)
	b.emitMovDataRAX(dataOffTryFrame)
	b.invalidateRegCache()
}

// The caller supplies the address of the stack-resident record in x9.
func (b *ARM64Builder) emitPushTryFrame(handler string) {
	b.emitLoadDataAddr(regX1, dataOffTryFrame)
	b.emitLdr(regX2, regX1, 0)
	b.emitStr(regX2, regX9, tryFramePrev)
	b.emitAddImm(regX2, regSP, 0)
	b.emitStr(regX2, regX9, tryFrameSP)
	b.emitStr(regX29, regX9, tryFrameFP)
	b.emitLoadCodeAddr(regX2, handler)
	b.emitStr(regX2, regX9, tryFramePC)
	b.emitLoadDataAddr(regX3, dataOffCallStackDepth)
	b.emitLdr(regX2, regX3, 0)
	b.emitStr(regX2, regX9, tryFrameCallDepth)
	for reg := regX19; reg <= regX28; reg++ {
		b.emitStr(reg, regX9, tryFrameRegisters+(reg-regX19)*8)
	}
	b.emitStr(regX9, regX1, 0)
}

func (b *MachineCodeBuilder) emitPopTryFrames(current, target int) {
	if current <= target {
		return
	}
	b.emitMovRCXData(dataOffTryFrame)
	for depth := target; depth < current; depth++ {
		b.emitX64Memory("Load", x64RCX, x64RCX, 0) // mov rcx,[rcx+prev]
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
