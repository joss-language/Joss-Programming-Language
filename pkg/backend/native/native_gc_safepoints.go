package native

import (
	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// The scheduler publishes the whole frame, including stack homes that
// register allocation or a branch may leave unwritten. Initialize those
// homes before evaluating the first instruction, never when suspending:
// a catch binding or another local can already be live at suspension.
func initializeParkedFrame(fn *ir.Function, abi leaf.StackABI, homes int, storeZero func(int32)) error {
	// The entry frame can reuse stack memory left by runtime initialization.
	// A future temporary may otherwise appear to be an interior pointer before
	// its first assignment when the entry thread scans a parked worker.
	if fn.Name != "main" && !publishesEventStack(fn.Blocks) {
		return nil
	}
	for i := 0; i < homes; i++ {
		offset, err := abi.Local(len(fn.Params) + i)
		if err != nil {
			return err
		}
		storeZero(offset)
	}
	return nil
}

func publishesEventStack(blocks []*ir.BasicBlock) bool {
	for _, bb := range blocks {
		for _, inst := range bb.Instructions {
			switch op := inst.(type) {
			case *ir.ExternCallInst:
				// The worker timer tail-branches to the event owner. Both
				// frames remain visible during the same parked interval.
				if op.Symbol == "joss_channel_event_wait" || op.Symbol == "joss_timer_wait" {
					return true
				}
			case *ir.TryCatchInst:
				if publishesEventStack(op.TryBlocks) || publishesEventStack(op.CatchBlocks) {
					return true
				}
			}
		}
	}
	return false
}

const (
	dataOffGCParkedHead   uint32 = 0x0038
	dataOffGCParkedLock   uint32 = 0x0040
	dataOffGCParkedCount  uint32 = 0x0048
	dataOffGCWorkerFuture uint32 = 0x0050
)

const (
	parkedNext = iota * 8
	parkedStackLow
	parkedStackHigh
	parkedFuture
	parkedException
	parkedRootsLow
	parkedRootsHigh
	parkedRecordBytes
)

// Native waits have no Joss callbacks or reference writes. A read may write
// to a pointer-free buffer. Saved arguments and registers stay stable until
// the wait completes.
// The record stays on this stack and must be unlinked before the wrapper returns.
func (b *MachineCodeBuilder) emitNativeWaitSafepoint(entry, platform string) {
	b.emitNativeWaitSafepointArgs(entry, platform, 1)
}

func (b *MachineCodeBuilder) emitNativeWaitSafepointArgs(entry, platform string, argc int) {
	b.defineLabel(entry)
	if !b.usesAsync {
		return
	}
	const record = 32
	const argument = record + parkedRecordBytes
	locals := byte((argument+argc*8+7)&^15 + 8)
	b.emitX64Register("Push", x64RBX, x64RBP, x64RSI, x64RDI, x64R12, x64R13, x64R14, x64R15)
	b.emitX64Form("Subtract64Imm8", x64RSP, uint32(locals)) // shadow space, record, argument, alignment
	b.emitX64Memory("Store", x64RCX, x64RSP, int32(argument))
	if argc >= 2 {
		b.emitX64Memory("Store", x64RDX, x64RSP, int32(argument+8))
	}
	if argc >= 3 {
		b.emitX64Memory("Store", x64R8, x64RSP, int32(argument+16))
	}
	if argc == 4 {
		b.emitX64Memory("Store", x64R9, x64RSP, int32(argument+24))
	}
	b.emitX64Form("Write64MemoryStackOffset8", x64RSP, uint32(record+parkedFuture))
	b.emitX64Form("Word32", 0)
	b.emitX64Memory("Address", x64RCX, x64RSP, int32(record))
	b.emitCallLabel("__joss_gc_park_worker")
	b.emitX64Memory("Load", x64RCX, x64RSP, int32(argument))
	if argc >= 2 {
		b.emitX64Memory("Load", x64RDX, x64RSP, int32(argument+8))
	}
	if argc >= 3 {
		b.emitX64Memory("Load", x64R8, x64RSP, int32(argument+16))
	}
	if argc == 4 {
		b.emitX64Memory("Load", x64R9, x64RSP, int32(argument+24))
	}
	b.emitCallLabel(platform)
	b.emitX64Form("Mov", x64R12, x64RAX) // mov r12, rax without touching the published stack
	b.emitX64Memory("Address", x64RCX, x64RSP, int32(record))
	b.emitCallLabel("__joss_gc_unpark_worker")
	b.emitX64Form("Mov", x64RAX, x64R12)
	b.emitX64Form("Add64Imm8", x64RSP, uint32(locals)) // mov rax, r12; add rsp, locals
	b.emitX64Register("Pop", x64R15, x64R14, x64R13, x64R12, x64RDI, x64RSI, x64RBP, x64RBX)
	b.emitX64Form("Return")
	b.defineLabel(platform)
}

func (b *MachineCodeBuilder) emitGCParkedWorkers() {
	b.defineLabel("__joss_gc_park_worker") // rcx = record
	for _, offset := range []uint32{dataOffActiveArena, dataOffRequestState} {
		b.emitMovRAXData(offset)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJneLabel(".gc_park_ret")
	}
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".gc_park_ret")
	b.emitLeaRDXData(dataOffStackBottom)
	b.emitX64Memory("Load", x64RDX, x64RDX, 0) // mov rdx, [rdx]
	b.emitX64Memory("Store", x64RAX, x64RCX, int32(parkedFuture))
	b.emitX64Memory("Store", x64RCX, x64RCX, int32(parkedStackLow))
	b.emitX64Memory("Store", x64RDX, x64RCX, int32(parkedStackHigh))
	b.emitMovRAXData(dataOffExceptionVal)
	b.emitX64Memory("Store", x64RAX, x64RCX, int32(parkedException))
	b.emitLeaRDXData(dataOffTaskRoots)
	b.emitX64Memory("Store", x64RDX, x64RCX, int32(parkedRootsLow))
	b.emitLeaRDXData(dataOffTaskRootsEnd)
	b.emitX64Memory("Store", x64RDX, x64RCX, int32(parkedRootsHigh))
	b.emitGCParkedLock(".gc_park_lock")
	b.emitMovRAXData(dataOffGCParkedHead)
	b.emitX64Memory("Store", x64RAX, x64RCX, 0) // record.next = head
	b.emitMovDataRCX(dataOffGCParkedHead)
	b.emitLeaRDXData(dataOffGCParkedCount)
	b.emitX64Form("AtomicIncrement64", x64RDX) // increment the published count
	b.emitGCParkedUnlock()
	b.defineLabel(".gc_park_ret")
	b.emitX64Form("Return")

	b.defineLabel("__joss_gc_unpark_worker") // rcx = record
	b.emitX64Form("Compare64MemoryOffset8", x64RCX, uint32(parkedFuture), 0)
	b.emitJeLabel(".gc_unpark_ret")
	b.emitGCParkedLock(".gc_unpark_lock")
	b.emitLeaRDXData(dataOffGCParkedHead)
	b.defineLabel(".gc_unpark_find")
	b.emitX64Memory("Load", x64RAX, x64RDX, 0)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".gc_unpark_missing")
	b.emitX64Form("Compare", x64RAX, x64RCX) // current = *link, compare with record
	b.emitJeLabel(".gc_unpark_unlink")
	b.emitX64Form("Mov", x64RDX, x64RAX) // link = &current.next
	b.emitJmpLabel(".gc_unpark_find")
	b.defineLabel(".gc_unpark_unlink")
	b.emitX64Memory("Load", x64RAX, x64RCX, 0)
	b.emitX64Memory("Store", x64RAX, x64RDX, 0) // *link = record.next
	b.emitLeaRDXData(dataOffGCParkedCount)
	b.emitX64Form("AtomicDecrement64", x64RDX)
	b.defineLabel(".gc_unpark_missing")
	b.emitGCParkedUnlock()
	b.defineLabel(".gc_unpark_ret")
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitNativeWaitSafepoint(entry, platform string) {
	b.emitNativeWaitSafepointArgs(entry, platform, 1)
}

func (b *ARM64Builder) emitNativeWaitSafepointArgs(entry, platform string, argc int) {
	b.defineLabel(entry)
	if !b.usesAsync {
		return
	}
	const record = 96
	const argument = record + parkedRecordBytes
	locals := int32(argument + argc*8)
	registers := [...]uint32{regX19, regX20, regX21, regX22, regX23, regX24, regX25, regX26, regX27, regX28}
	b.emitProlog(locals)
	for i, reg := range registers {
		b.emitStr(reg, regSP, uint32(16+i*8))
	}
	for i := range argc {
		b.emitStr(uint32(i), regSP, uint32(argument+i*8))
	}
	b.emitStr(regXZR, regSP, record+parkedFuture)
	// Include the saved registers, not just the descriptor, in the stack range.
	b.emitAddImm(regX1, regSP, 0)
	b.emitAddImm(regX0, regSP, record)
	b.emitCall("__joss_gc_park_worker")
	for i := range argc {
		b.emitLdr(uint32(i), regSP, uint32(argument+i*8))
	}
	b.emitCall(platform)
	b.emitMovReg(regX19, regX0)
	b.emitAddImm(regX0, regSP, record)
	b.emitCall("__joss_gc_unpark_worker")
	b.emitMovReg(regX0, regX19)
	for i, reg := range registers {
		b.emitLdr(reg, regSP, uint32(16+i*8))
	}
	b.emitEpilog(locals)
	b.defineLabel(platform)
}

func (b *ARM64Builder) emitGCParkedWorkers() {
	b.defineLabel("__joss_gc_park_worker") // x0 = record, x1 = stack low
	for _, offset := range []uint32{dataOffActiveArena, dataOffRequestState} {
		b.emitLoadDataAddr(regX2, offset)
		b.emitLdr(regX2, regX2, 0)
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condNE, ".arm_gc_park_ret")
	}
	b.emitLoadDataAddr(regX2, dataOffGCWorkerFuture)
	b.emitLdr(regX2, regX2, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_park_ret")
	b.emitStr(regX2, regX0, parkedFuture)
	b.emitStr(regX1, regX0, parkedStackLow)
	b.emitLoadDataAddr(regX2, dataOffStackBottom)
	b.emitLdr(regX2, regX2, 0)
	b.emitStr(regX2, regX0, parkedStackHigh)
	b.emitLoadDataAddr(regX2, dataOffExceptionVal)
	b.emitLdr(regX2, regX2, 0)
	b.emitStr(regX2, regX0, parkedException)
	b.emitLoadDataAddr(regX2, dataOffTaskRoots)
	b.emitStr(regX2, regX0, parkedRootsLow)
	b.emitLoadDataAddr(regX2, dataOffTaskRootsEnd)
	b.emitStr(regX2, regX0, parkedRootsHigh)
	b.emitGCParkedLock(".arm_gc_park_lock")
	b.emitLoadDataAddr(regX1, dataOffGCParkedHead)
	b.emitLdr(regX2, regX1, 0)
	b.emitStr(regX2, regX0, parkedNext)
	b.emitStr(regX0, regX1, 0)
	b.emitAtomicCountChange(dataOffGCParkedCount, ".arm_gc_park_count", true)
	b.emitGCParkedUnlock()
	b.defineLabel(".arm_gc_park_ret")
	b.emitRet(regX30)

	b.defineLabel("__joss_gc_unpark_worker") // x0 = record
	b.emitLdr(regX1, regX0, parkedFuture)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_unpark_ret")
	b.emitGCParkedLock(".arm_gc_unpark_lock")
	b.emitLoadDataAddr(regX1, dataOffGCParkedHead)
	b.defineLabel(".arm_gc_unpark_find")
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_unpark_missing")
	b.emitCmp(regX2, regX0)
	b.emitBranchCond(condEQ, ".arm_gc_unpark_unlink")
	b.emitMovReg(regX1, regX2) // link = &current.next
	b.emitBranch(".arm_gc_unpark_find")
	b.defineLabel(".arm_gc_unpark_unlink")
	b.emitLdr(regX2, regX0, parkedNext)
	b.emitStr(regX2, regX1, 0)
	b.emitAtomicCountChange(dataOffGCParkedCount, ".arm_gc_unpark_count", false)
	b.defineLabel(".arm_gc_unpark_missing")
	b.emitGCParkedUnlock()
	b.defineLabel(".arm_gc_unpark_ret")
	b.emitRet(regX30)
}

func (b *ARM64Builder) emitGCParkedLock(label string) {
	b.emitLoadDataAddr(regX1, dataOffGCParkedLock)
	b.emitLoadImm64(regX2, 1)
	b.defineLabel(label)
	b.registers.write(&b.text, "arm64.LdaxrW", regX3, regX1) // ldaxr w3, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, label)
	b.registers.write(&b.text, "arm64.StxrW", regX3, regX2, regX1) // stxr w3, w2, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, label)
}

func (b *ARM64Builder) emitGCParkedUnlock() {
	b.emitLoadDataAddr(regX1, dataOffGCParkedLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // stlr wzr, [x1]
}

func (b *MachineCodeBuilder) emitGCParkedLock(label string) {
	b.emitLeaRDXData(dataOffGCParkedLock)
	b.defineLabel(label)
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Exchange32", x64RAX, x64RDX)
	b.emitX64Pair32("Test32", x64RAX, x64RAX) // xchg eax,[rdx]; test eax,eax
	b.emitJeLabel(label + "_acquired")
	b.emitX64Form("Pause") // pause
	b.emitJmpLabel(label)
	b.defineLabel(label + "_acquired")
}

func (b *MachineCodeBuilder) emitGCParkedUnlock() {
	b.emitLeaRDXData(dataOffGCParkedLock)
	b.emitX64Form("Write32", x64RDX, 0) // mov dword ptr [rdx], 0
}
