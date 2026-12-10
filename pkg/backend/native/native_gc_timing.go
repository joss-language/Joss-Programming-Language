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
	b.emitBytes(0x57, 0x56, 0x48, 0x83, 0xEC, 16) // preserve rdi/rsi, reserve ticks and timebase
	b.emitMovRAXData(dataOffMachTimebase)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".gc_clock_darwin_timebase_ready")
	b.emitBytes(0x48, 0x89, 0xE7) // rdi = &timebase
	b.emitBytes(0xB8)
	b.emitU32(darwinMachSyscallClass | darwinMachTimebaseInfo)
	b.emitBytes(0x0F, 0x05, 0x85, 0xC0)
	b.emitJneLabel(".gc_clock_darwin_unavailable")
	b.emitBytes(0x48, 0x8B, 0x04, 0x24) // rax = {numerator, denominator}
	b.emitMovDataRAX(dataOffMachTimebase)
	b.defineLabel(".gc_clock_darwin_timebase_ready")
	b.emitBytes(0x31, 0xFF, 0x31, 0xF6)                   // rdi = rsi = NULL
	b.emitBytes(0x48, 0x8D, 0x54, 0x24, 8)                // rdx = &ticks
	b.emitBytes(0x48, 0xC7, 0x02, 0x00, 0x00, 0x00, 0x00) // clear ticks
	b.emitBytes(0xB8)
	b.emitU32(darwinUnixSyscallClass | darwinGettimeofday)
	b.emitBytes(0x0F, 0x05)
	b.emitJbLabel(".gc_clock_darwin_unavailable")
	b.emitMovRCXData(dataOffMachTimebase)
	b.emitBytes(0x41, 0x89, 0xC8, 0x48, 0xC1, 0xE9, 32) // r8 = numer, rcx = denom
	b.emitBytes(0x48, 0x85, 0xC9)
	b.emitJeLabel(".gc_clock_darwin_unavailable")
	b.emitBytes(0x48, 0x8B, 0x44, 0x24, 8, 0x49, 0xF7, 0xE0) // rdx:rax = ticks * numer
	b.emitBytes(0x48, 0x39, 0xCA)                            // cmp rdx, rcx
	b.emitJaeLabel(".gc_clock_darwin_unavailable")           // quotient overflow
	b.emitBytes(0x48, 0xF7, 0xF1)                            // div rcx
	b.emitJmpLabel(".gc_clock_darwin_done")
	b.defineLabel(".gc_clock_darwin_unavailable")
	b.emitBytes(0x31, 0xC0)
	b.defineLabel(".gc_clock_darwin_done")
	b.emitBytes(0x48, 0x83, 0xC4, 16, 0x5E, 0x5F, 0xC3)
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
	b.emitInst(0x2A0103E2) // mov w2, w1 (numerator)
	b.emitInst(0xD360FC21) // lsr x1, x1, #32 (denominator)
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
	b.emitBytes(0x48, 0x85, 0xD2)
	b.emitJeLabel(".gc_pause_done")
	b.emitBytes(0x48, 0x39, 0xC2) // cmp rdx, rax
	b.emitJaeLabel(".gc_pause_done")
	b.emitBytes(0x48, 0x29, 0xD0) // sub rax, rdx
	b.emitMovDataRAX(dataOffGCLastPauseNS)
	b.emitMovRDXData(dataOffGCTotalPauseNS)
	b.emitBytes(0x48, 0x01, 0xC2) // add rdx, rax
	b.emitMovDataRDX(dataOffGCTotalPauseNS)
	b.emitMovRDXData(dataOffGCMaxPauseNS)
	b.emitBytes(0x48, 0x39, 0xC2) // cmp rdx, rax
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
