package native

const (
	dataOffFileRing  uint32 = dataOffArenaScopeDepth + 8
	linuxIORingSetup        = 425
	linuxIORingEnter        = 426
)

var linuxFileRingSymbols = [...]string{
	"joss_file_ring_slot", "joss_file_ring_page_bytes", "joss_file_ring_setup",
	"joss_file_ring_enter", "joss_file_ring_event", "joss_file_ring_register",
	"joss_file_ring_poll", "joss_file_ring_load32", "joss_file_ring_store32",
}

func (b *MachineCodeBuilder) emitLinuxFileRing() {
	if !b.programUsesAny(linuxFileRingSymbols[:]...) {
		return
	}
	if !usesLinuxIOCancellation(b.target, b.prog) || !b.programUsesAny("joss_file_ring_slot") {
		b.emitInactiveFileIO(linuxFileRingSymbols[:])
		return
	}

	b.defineLabel("joss_file_ring_slot")
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".file_ring_slot_done")
	b.emitLeaRDXData(dataOffFileRing)
	b.emitMovX64(0, 2)
	b.defineLabel(".file_ring_slot_done")
	b.emitX64Form("Return")

	b.defineLabel("joss_file_ring_page_bytes")
	b.emitMovRAXData(dataOffPageBytes)
	b.emitX64Form("Return")

	b.defineLabel("joss_file_ring_setup")
	b.emitMovX64(6, 7)          // rsi = io_uring_params
	b.emitX64MoveInt(x64RDI, 2) // one operation and one cancellation entry
	b.emitStreamSyscall(linuxIORingSetup, 0)
	b.emitX64Form("Return")

	b.defineLabel("joss_file_ring_enter")
	b.emitMovX64(8, 2)
	b.emitMovX64(2, 6)
	b.emitMovX64(1, 7)
	b.emitNativeWaitSafepointArgs(".file_ring_enter_wait", ".file_ring_enter_platform", 3)
	b.emitMovX64(7, 1)
	b.emitMovX64(6, 2)
	b.emitMovX64(2, 8)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Pair32("Test32", x64RDX, x64RDX)
	b.emitX64Form("SetNotEqual32", x64RAX) // IORING_ENTER_GETEVENTS when minComplete > 0
	b.emitMovX64(10, 0)
	b.emitX64Pair32("Xor32", x64R8, x64R8)
	b.emitX64Pair32("Xor32", x64R9, x64R9) // no signal mask
	b.emitStreamSyscall(linuxIORingEnter, 0)
	b.emitX64Form("Return")

	b.defineLabel("joss_file_ring_event")
	b.emitX64Pair32("Xor32", x64RDI, x64RDI)
	b.emitX64MoveInt(x64RSI, linuxEventFDFlags) // initial count = 0
	b.emitStreamSyscall(290, 0)                 // eventfd2
	b.emitX64Form("Return")

	b.defineLabel("joss_file_ring_register") // rdi = event fd + 1; 0 clears
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitMovX64(1, 0)
	b.emitFutureCancelLock(".file_ring_register")
	b.emitMovX64(2, 7)
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitCallLabel("fn___joss_future_io_update")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Form("Return")

	b.defineLabel("joss_file_ring_poll")
	b.emitMovX64(1, 7)
	b.emitJmpLabel("__joss_io_poll")
	b.emitLinuxIOPoll()
	b.defineLabel("joss_file_ring_load32")
	b.emitX64Form("ReadRegister32", x64RAX, x64RDI)
	b.emitX64Form("Return") // x86 loads already acquire
	b.defineLabel("joss_file_ring_store32")
	b.emitX64Form("WriteRegister32", x64RSI, x64RDI)
	b.emitX64Form("Return") // x86 stores already release
}

func (b *ARM64Builder) emitLinuxFileRing() {
	if !b.programUsesAny(linuxFileRingSymbols[:]...) {
		return
	}
	if !usesLinuxIOCancellation(b.target, b.prog) || !b.programUsesAny("joss_file_ring_slot") {
		b.emitInactiveFileIO(linuxFileRingSymbols[:])
		return
	}

	b.defineLabel("joss_file_ring_slot")
	b.emitLoadDataAddr(regX1, dataOffGCWorkerFuture)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_file_ring_slot_done")
	b.emitLoadDataAddr(regX0, dataOffFileRing)
	b.defineLabel(".arm_file_ring_slot_done")
	b.emitRet(regX30)

	b.defineLabel("joss_file_ring_page_bytes")
	b.emitLoadDataAddr(regX1, dataOffPageBytes)
	b.emitLdr(regX0, regX1, 0)
	b.emitRet(regX30)

	b.defineLabel("joss_file_ring_setup")
	b.emitMovReg(regX1, regX0)
	b.emitLoadImm64(regX0, 2)
	b.emitStreamSyscall(linuxIORingSetup, 0)
	b.emitRet(regX30)

	b.emitNativeWaitSafepointArgs("joss_file_ring_enter", ".arm_file_ring_enter_platform", 3)
	b.emitCmp(regX2, regXZR)
	b.registers.write(&b.text, "arm64.CsetNE", regX3) // cset x3, ne (IORING_ENTER_GETEVENTS)
	b.emitMovReg(regX4, regXZR)
	b.emitMovReg(regX5, regXZR)
	b.emitStreamSyscall(linuxIORingEnter, 0)
	b.emitRet(regX30)

	b.defineLabel("joss_file_ring_event")
	b.emitMovReg(regX0, regXZR)
	b.emitLoadImm64(regX1, linuxEventFDFlags)
	b.emitStreamSyscall(19, 0) // eventfd2
	b.emitRet(regX30)

	b.defineLabel("joss_file_ring_register")
	b.emitMovReg(regX4, regX0) // event fd + 1; 0 clears
	b.emitLoadDataAddr(regX5, dataOffGCWorkerFuture)
	b.emitLdr(regX5, regX5, 0)
	b.emitFutureCancelLock(".arm_file_ring_register")
	b.emitProlog(16)
	b.emitMovReg(regX3, regX4)
	b.emitIOWaitUpdate(regX5, "")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitEpilog(16)

	b.defineLabel("joss_file_ring_poll")
	b.emitBranch("__joss_io_poll")
	b.emitLinuxIOPoll()
	b.defineLabel("joss_file_ring_load32")
	b.registers.write(&b.text, "arm64.LdarW", regX0, regX0) // ldar w0,[x0]
	b.emitRet(regX30)
	b.defineLabel("joss_file_ring_store32")
	b.registers.write(&b.text, "arm64.StlrW", regX1, regX0) // stlr w1,[x0]
	b.emitRet(regX30)
}
