package native

const (
	dataOffGCLastPauseNS  uint32 = 0x0140
	dataOffGCTotalPauseNS uint32 = 0x0148
	dataOffGCMaxPauseNS   uint32 = 0x0150
	dataOffMachTimebase   uint32 = 0x0158

	// Pacing sample and history, laid out for std/mem/gc.joss.
	dataOffGCStartedNS      uint32 = 0x0160
	dataOffGCEndedNS        uint32 = 0x0168
	dataOffGCSampledAlloc   uint32 = 0x0170
	dataOffGCSystemHeadroom uint32 = 0x0178
	dataOffGCRecentAlloc    uint32 = 0x0190
	dataOffGCRecentMutator  uint32 = 0x0198

	gcClockLabel           = "__joss_gc_clock_ns"
	darwinGettimeofday     = 116
	darwinMachTimebaseInfo = 89
	darwinMachSyscallClass = 0x01000000
)

// XNU gettimeofday can return Mach absolute ticks through its third argument
// without returning wall time. Convert with the kernel's cached numerator and
// denominator so the in-memory JIT can sample the same clock as AOT.
func (b *MachineCodeBuilder) emitDarwinGCClock() {
	b.defineLabel(gcClockLabel)
	b.emitX64Register("Push", x64RDI, x64RSI)
	b.emitX64Form("SubtractSmall", x64RSP, 16) // preserve rdi/rsi, reserve ticks and timebase
	b.emitMovRAXData(dataOffMachTimebase)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".gc_clock_darwin_timebase_ready")
	b.emitX64Form("Mov", x64RDI, x64RSP) // rdi = &timebase
	b.emitX64MoveInt(x64RAX, darwinMachSyscallClass|darwinMachTimebaseInfo)
	b.emitX64Form("Syscall")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".gc_clock_darwin_unavailable")
	b.emitX64Memory("Load", x64RAX, x64RSP, 0) // rax = {numerator, denominator}
	b.emitMovDataRAX(dataOffMachTimebase)
	b.defineLabel(".gc_clock_darwin_timebase_ready")
	b.emitX64Pair32("Xor32", x64RDI, x64RDI)
	b.emitX64Pair32("Xor32", x64RSI, x64RSI)      // rdi = rsi = NULL
	b.emitX64Memory("Address", x64RDX, x64RSP, 8) // rdx = &ticks
	b.emitX64Form("Write64", x64RDX, 0)           // clear ticks
	b.emitX64MoveInt(x64RAX, darwinUnixSyscallClass|darwinGettimeofday)
	b.emitX64Form("Syscall")
	b.emitJbLabel(".gc_clock_darwin_unavailable")
	b.emitMovRCXData(dataOffMachTimebase)
	b.emitX64Pair32("Mov32", x64R8, x64RCX)
	b.emitX64Form("ShiftRight", x64RCX, 32) // r8 = numer, rcx = denom
	b.emitX64Form("Test", x64RCX, x64RCX)
	b.emitJeLabel(".gc_clock_darwin_unavailable")
	b.emitX64Memory("Load", x64RAX, x64RSP, 8)
	b.emitX64Form("MultiplyUnsigned", x64R8)       // rdx:rax = ticks * numer
	b.emitX64Form("Compare", x64RDX, x64RCX)       // cmp rdx, rcx
	b.emitJaeLabel(".gc_clock_darwin_unavailable") // quotient overflow
	b.emitX64Form("DivideUnsigned", x64RCX)        // div rcx
	b.emitJmpLabel(".gc_clock_darwin_done")
	b.defineLabel(".gc_clock_darwin_unavailable")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.defineLabel(".gc_clock_darwin_done")
	b.emitX64Form("AddSmall", x64RSP, 16)
	b.emitX64Register("Pop", x64RSI, x64RDI)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitDarwinGCClock() {
	b.defineLabel(gcClockLabel)
	b.emitProlog(32)
	b.emitLoadDataAddr(regX1, dataOffMachTimebase)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_clock_timebase_ready")
	b.emitAddImm(regX0, regSP, 16)
	b.emitLoadImm64(regX16, ^uint64(darwinMachTimebaseInfo-1))
	b.emitSyscall()
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_clock_unavailable")
	b.emitLdr(regX0, regSP, 16)
	b.emitLoadDataAddr(regX1, dataOffMachTimebase)
	b.emitStr(regX0, regX1, 0)
	b.defineLabel(".arm_gc_clock_timebase_ready")
	b.emitMovReg(regX0, regXZR)
	b.emitMovReg(regX1, regXZR)
	b.emitAddImm(regX2, regSP, 24)
	b.emitStr(regXZR, regSP, 24)
	b.emitLoadImm64(regX16, darwinGettimeofday)
	b.emitSyscall()
	b.emitBranchCond(condCS, ".arm_gc_clock_unavailable")
	b.emitLoadDataAddr(regX1, dataOffMachTimebase)
	b.emitLdr(regX1, regX1, 0)
	b.registers.write(&b.text, "arm64.MovW", regX2, regX1)       // mov w2, w1 (numerator)
	b.registers.write(&b.text, "arm64.LsrImm", regX1, regX1, 32) // lsr x1, x1, #32 (denominator)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_clock_unavailable")
	b.emitLdr(regX0, regSP, 24)
	// Convert the quotient and the remainder separately to avoid overflowing
	// ticks*numerator after long system uptimes.
	b.emitUDiv(regX3, regX0, regX1)
	b.emitMul(regX4, regX3, regX1)
	b.emitSub(regX4, regX0, regX4)
	b.emitMul(regX3, regX3, regX2)
	b.emitMul(regX4, regX4, regX2)
	b.emitUDiv(regX4, regX4, regX1)
	b.emitAdd(regX0, regX3, regX4)
	b.emitBranch(".arm_gc_clock_done")
	b.defineLabel(".arm_gc_clock_unavailable")
	b.emitMovReg(regX0, regXZR)
	b.defineLabel(".arm_gc_clock_done")
	b.emitEpilog(32)
}

func (b *MachineCodeBuilder) emitGCPauseCounters() {
	b.emitCallLabel(gcClockLabel)
	b.emitMovDataRAX(dataOffGCEndedNS)
	b.emitMovRDXData(dataOffGCStartedNS)
	b.emitX64Form("Test", x64RDX, x64RDX)
	b.emitJeLabel(".gc_pause_done")
	b.emitX64Form("Compare", x64RDX, x64RAX) // cmp rdx, rax
	b.emitJaeLabel(".gc_pause_done")
	b.emitX64Form("Subtract", x64RAX, x64RDX) // sub rax, rdx
	b.emitMovDataRAX(dataOffGCLastPauseNS)
	b.emitMovRDXData(dataOffGCTotalPauseNS)
	b.emitX64Form("Add", x64RDX, x64RAX) // add rdx, rax
	b.emitMovDataRDX(dataOffGCTotalPauseNS)
	b.emitMovRDXData(dataOffGCMaxPauseNS)
	b.emitX64Form("Compare", x64RDX, x64RAX) // cmp rdx, rax
	b.emitJaeLabel(".gc_pause_done")
	b.emitMovDataRAX(dataOffGCMaxPauseNS)
	b.defineLabel(".gc_pause_done")
}

func (b *ARM64Builder) emitGCPauseCounters() {
	b.emitCall(gcClockLabel)
	b.emitLoadDataAddr(regX1, dataOffGCEndedNS)
	b.emitStr(regX0, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCStartedNS)
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_pause_done")
	b.emitCmp(regX0, regX2)
	b.emitBranchCond(condLS, ".arm_gc_pause_done")
	b.emitSub(regX0, regX0, regX2)
	b.emitLoadDataAddr(regX1, dataOffGCLastPauseNS)
	b.emitStr(regX0, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCTotalPauseNS)
	b.emitLdr(regX2, regX1, 0)
	b.emitAdd(regX2, regX2, regX0)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCMaxPauseNS)
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX0, regX2)
	b.emitBranchCond(condLS, ".arm_gc_pause_done")
	b.emitStr(regX0, regX1, 0)
	b.defineLabel(".arm_gc_pause_done")
}
