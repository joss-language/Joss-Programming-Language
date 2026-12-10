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
		for _, symbol := range linuxFileRingSymbols {
			b.defineLabel(symbol)
			b.emitBytes(0x31, 0xC0, 0xC3)
		}
		return
	}

	b.defineLabel("joss_file_ring_slot")
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".file_ring_slot_done")
	b.emitLeaRDXData(dataOffFileRing)
	b.emitMovX64(0, 2)
	b.defineLabel(".file_ring_slot_done")
	b.emitBytes(0xC3)

	b.defineLabel("joss_file_ring_page_bytes")
	b.emitMovRAXData(dataOffPageBytes)
	b.emitBytes(0xC3)

	b.defineLabel("joss_file_ring_setup")
	b.emitMovX64(6, 7)            // rsi = io_uring_params
	b.emitBytes(0xBF, 2, 0, 0, 0) // one operation and one cancellation entry
	b.emitStreamSyscall(linuxIORingSetup, 0)
	b.emitBytes(0xC3)

	b.defineLabel("joss_file_ring_enter")
	b.emitMovX64(8, 2)
	b.emitMovX64(2, 6)
	b.emitMovX64(1, 7)
	b.emitNativeWaitSafepointArgs(".file_ring_enter_wait", ".file_ring_enter_platform", 3)
	b.emitMovX64(7, 1)
	b.emitMovX64(6, 2)
	b.emitMovX64(2, 8)
	b.emitBytes(0x31, 0xC0, 0x85, 0xD2, 0x0F, 0x95, 0xC0) // IORING_ENTER_GETEVENTS when minComplete > 0
	b.emitMovX64(10, 0)
	b.emitBytes(0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9) // no signal mask
	b.emitStreamSyscall(linuxIORingEnter, 0)
	b.emitBytes(0xC3)

	b.defineLabel("joss_file_ring_event")
	b.emitBytes(0x31, 0xFF, 0xBE) // initial count = 0
	b.emitU32(linuxEventFDFlags)
	b.emitStreamSyscall(290, 0) // eventfd2
	b.emitBytes(0xC3)

	b.defineLabel("joss_file_ring_register") // rdi = event fd + 1; 0 clears
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitMovX64(1, 0)
	b.emitFutureCancelLock(".file_ring_register")
	b.emitBytes(0x48, 0x85, 0xFF)
	b.emitJeLabel(".file_ring_register_store")
	b.emitBytes(0x83, 0x79, futureCancelOffset, 0)
	b.emitJneLabel(".file_ring_register_done")
	b.defineLabel(".file_ring_register_store")
	b.emitBytes(0x48, 0x89, 0x79, futureIOEvent, 0xB8, 1, 0, 0, 0)
	b.defineLabel(".file_ring_register_done")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0, 0xC3)

	b.defineLabel("joss_file_ring_poll")
	b.emitMovX64(1, 7)
	b.emitJmpLabel("__joss_io_poll")
	b.emitLinuxIOPoll()
	b.defineLabel("joss_file_ring_load32")
	b.emitBytes(0x8B, 0x07, 0xC3) // x86 loads already acquire
	b.defineLabel("joss_file_ring_store32")
	b.emitBytes(0x89, 0x37, 0xC3) // x86 stores already release
}

func (b *ARM64Builder) emitLinuxFileRing() {
	if !programUsesAny(b.prog, linuxFileRingSymbols[:]...) {
		return
	}
	if !usesLinuxIOCancellation(b.target, b.prog) || !programUsesAny(b.prog, "joss_file_ring_slot") {
		for _, symbol := range linuxFileRingSymbols {
			b.defineLabel(symbol)
			b.emitMovReg(regX0, regXZR)
			b.emitRet(regX30)
		}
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
	b.emitInst(0x9A9F07E3) // cset x3, ne (IORING_ENTER_GETEVENTS)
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
	b.emitMovReg(regX0, regXZR)
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".arm_file_ring_register_store")
	b.emitLdr(regX2, regX5, futureCancelOffset)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_file_ring_register_done")
	b.defineLabel(".arm_file_ring_register_store")
	b.emitStr(regX4, regX5, futureIOEvent)
	b.emitLoadImm64(regX0, 1)
	b.defineLabel(".arm_file_ring_register_done")
	b.emitInst(0x889FFC3F) // stlr wzr,[x1]
	b.emitRet(regX30)

	b.defineLabel("joss_file_ring_poll")
	b.emitBranch("__joss_io_poll")
	b.emitLinuxIOPoll()
	b.defineLabel("joss_file_ring_load32")
	b.emitInst(0x88DFFC00) // ldar w0,[x0]
	b.emitRet(regX30)
	b.defineLabel("joss_file_ring_store32")
	b.emitInst(0x889FFC01) // stlr w1,[x0]
	b.emitRet(regX30)
}
