package native

const (
	gcHeadroomLabel        = "__joss_gc_system_headroom"
	darwinSysctl           = 202
	darwinPressure         = "kern.memorystatus_vm_pressure_level"
	darwinNameToMIB        = 3 // sysctl({0, 3}, ...) resolves a name to its MIB.
	darwinPressureMIBBytes = 8 // A direct child of kern has two int32 selectors.
)

// The policy consumes bytes, -1 for unavailable, -2 for a pressure alarm,
// or -3 for a normal sample from a system reporting levels instead of bytes.
func (b *MachineCodeBuilder) emitGCSystemHeadroom() {
	b.defineLabel(gcHeadroomLabel)
	switch b.target.OS {
	case "windows":
		b.emitX64Form("SubtractSmall", x64RSP, 104)                // shadow space + MEMORYSTATUSEX
		b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 32, 64) // dwLength
		b.emitX64Memory("Address", x64RCX, x64RSP, 32)             // rcx = &status
		b.emitPlatformImportCall("KERNEL32.dll", "GlobalMemoryStatusEx")
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJeLabel(".gc_win_headroom_unavailable")
		b.emitX64Memory("Load", x64RAX, x64RSP, 48)
		b.emitX64Memory("Load", x64RDX, x64RSP, 64) // available physical and commit
		b.emitX64Form("Compare", x64RAX, x64RDX)
		b.emitX64Form("MoveAbove64", x64RAX, x64RDX) // min(rax, rdx)
		b.emitJmpLabel(".gc_win_headroom_done")
		b.defineLabel(".gc_win_headroom_unavailable")
		b.emitX64Form("Set64", x64RAX, 0xffffffff)
		b.defineLabel(".gc_win_headroom_done")
		b.emitX64Form("AddSmall", x64RSP, 104)
		b.emitX64Form("Return")
	case "darwin":
		b.emitDarwinGCSystemHeadroom()
	default:
		b.emitX64Register("Push", x64RDI)
		b.emitX64Form("SubtractSmall", x64RSP, 112) // save rdi, reserve struct sysinfo
		b.emitX64Form("Mov", x64RDI, x64RSP)
		b.emitX64MoveInt(x64RAX, 99)
		b.emitX64Form("Syscall")
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJneLabel(".gc_linux_headroom_unavailable")
		b.emitX64Memory("Load", x64RAX, x64RSP, 40)
		b.emitX64Form("AddMemory64StackOffset8", x64RAX, x64RSP, 56) // free + buffer RAM
		b.emitX64Form("ReadRegister32StackOffset8", x64RCX, x64RSP, 104)
		b.emitX64Form("Multiply", x64RAX, x64RCX) // multiply by mem_unit
		b.emitJmpLabel(".gc_linux_headroom_done")
		b.defineLabel(".gc_linux_headroom_unavailable")
		b.emitX64Form("Set64", x64RAX, 0xffffffff)
		b.defineLabel(".gc_linux_headroom_done")
		b.emitX64Form("AddSmall", x64RSP, 112)
		b.emitX64Register("Pop", x64RDI)
		b.emitX64Form("Return")
	}
}

func (b *MachineCodeBuilder) emitDarwinGCSystemHeadroom() {
	b.emitX64Register("Push", x64RDI, x64RSI)
	b.emitX64Form("SubtractSmall", x64RSP, 32)
	b.emitX64Form("Write64MemoryStack", x64RSP, 0)                                 // [rsp] = {0, 0}
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 4, uint32(darwinNameToMIB)) // [rsp+4] = 3
	b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 16)
	b.emitX64Form("Word32", uint32(darwinPressureMIBBytes)) // size_t mib length
	b.emitX64Form("Mov", x64RDI, x64RSP)
	b.emitX64MoveInt(x64RSI, 2) // rdi = name, esi = 2
	b.emitX64Memory("Address", x64RDX, x64RSP, 8)
	b.emitX64Memory("Address", x64R10, x64RSP, 16) // rdx = &mib, r10 = &length
	b.emitLeaR8String(darwinPressure)
	b.emitX64MoveInt(x64R9, uint32(len(darwinPressure)))
	b.emitX64MoveInt(x64RAX, darwinUnixSyscallClass|darwinSysctl)
	b.emitX64Form("Syscall")
	b.emitJbLabel(".gc_darwin_headroom_unavailable")
	b.emitX64Form("Compare64MemoryStackOffset8", x64RSP, 16, uint32(darwinPressureMIBBytes))
	b.emitJneLabel(".gc_darwin_headroom_unavailable")
	b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 16)
	b.emitX64Form("Word32", 4) // size_t for int32 pressure
	b.emitX64Memory("Address", x64RDI, x64RSP, 8)
	b.emitX64MoveInt(x64RSI, 2) // rdi = mib, esi = 2
	b.emitX64Memory("Address", x64RDX, x64RSP, 24)
	b.emitX64Memory("Address", x64R10, x64RSP, 16) // rdx = &pressure, r10 = &length
	b.emitX64Pair32("Xor32", x64R8, x64R8)
	b.emitX64Pair32("Xor32", x64R9, x64R9)
	b.emitX64MoveInt(x64RAX, darwinUnixSyscallClass|darwinSysctl)
	b.emitX64Form("Syscall")
	b.emitJbLabel(".gc_darwin_headroom_unavailable")
	b.emitX64Form("ReadRegister32StackOffset8", x64RAX, x64RSP, 24)
	b.emitX64Form("Compare32Imm8", x64RAX, 1) // DISPATCH_MEMORYPRESSURE_NORMAL
	b.emitJbLabel(".gc_darwin_headroom_unavailable")
	b.emitX64Form("SetAbove32", x64RAX)
	b.emitX64Form("ZeroExtendByte32Pair", x64RAX, x64RAX)
	b.emitX64Form("Subtract64Imm8", x64RAX, 3) // normal = -3, elevated = -2
	b.emitJmpLabel(".gc_darwin_headroom_done")
	b.defineLabel(".gc_darwin_headroom_unavailable")
	b.emitX64Form("Set64", x64RAX, 0xffffffff)
	b.defineLabel(".gc_darwin_headroom_done")
	b.emitX64Form("AddSmall", x64RSP, 32)
	b.emitX64Register("Pop", x64RSI, x64RDI)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitGCSystemHeadroom() {
	b.defineLabel(gcHeadroomLabel)
	switch b.target.OS {
	case "windows":
		b.emitProlog(80)
		b.emitLoadImm64(regX0, 64)
		b.emitStr(regX0, regSP, 16)
		b.emitAddImm(regX0, regSP, 16)
		b.emitDynamicImportCall("KERNEL32.dll", "GlobalMemoryStatusEx")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_gc_win_headroom_unavailable")
		b.emitLdr(regX0, regSP, 32) // available physical
		b.emitLdr(regX1, regSP, 48) // available commit
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condLS, ".arm_gc_win_headroom_done")
		b.emitMovReg(regX0, regX1)
		b.emitBranch(".arm_gc_win_headroom_done")
		b.defineLabel(".arm_gc_win_headroom_unavailable")
		b.emitLoadImm64(regX0, ^uint64(0))
		b.defineLabel(".arm_gc_win_headroom_done")
		b.emitEpilog(80)
	case "darwin":
		b.emitDarwinGCSystemHeadroom()
	default:
		b.emitProlog(128)
		b.emitAddImm(regX0, regSP, 16)
		b.emitLoadImm64(regX8, 179) // sysinfo
		b.emitSyscall()
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_gc_linux_headroom_unavailable")
		b.emitLdr(regX0, regSP, 16+40) // freeram
		b.emitLdr(regX1, regSP, 16+56) // bufferram
		b.emitAdd(regX0, regX0, regX1)
		b.registers.write(&b.text, "arm64.LdrW", regX1, regSP, 30) // ldr w1,[sp,#120] (mem_unit)
		b.emitMul(regX0, regX0, regX1)
		b.emitBranch(".arm_gc_linux_headroom_done")
		b.defineLabel(".arm_gc_linux_headroom_unavailable")
		b.emitLoadImm64(regX0, ^uint64(0))
		b.defineLabel(".arm_gc_linux_headroom_done")
		b.emitEpilog(128)
	}
}

func (b *ARM64Builder) emitDarwinGCSystemHeadroom() {
	b.emitProlog(48)
	b.emitLoadImm64(regX0, darwinNameToMIB<<32)
	b.emitStr(regX0, regSP, 16) // name {0, 3}
	b.emitLoadImm64(regX0, darwinPressureMIBBytes)
	b.emitStr(regX0, regSP, 32)
	b.emitAddImm(regX0, regSP, 16)
	b.emitLoadImm64(regX1, 2)
	b.emitAddImm(regX2, regSP, 24)
	b.emitAddImm(regX3, regSP, 32)
	b.emitLoadStringAddr(regX4, darwinPressure)
	b.emitLoadImm64(regX5, uint64(len(darwinPressure)))
	b.emitLoadImm64(regX16, darwinSysctl)
	b.emitSyscall()
	b.emitBranchCond(condCS, ".arm_gc_darwin_headroom_unavailable")
	b.emitLdr(regX0, regSP, 32)
	b.emitCmpImm(regX0, darwinPressureMIBBytes)
	b.emitBranchCond(condNE, ".arm_gc_darwin_headroom_unavailable")
	b.emitLoadImm64(regX0, 4)
	b.emitStr(regX0, regSP, 32)
	b.emitAddImm(regX0, regSP, 24)
	b.emitLoadImm64(regX1, 2)
	b.emitAddImm(regX2, regSP, 40)
	b.emitAddImm(regX3, regSP, 32)
	b.emitMovReg(regX4, regXZR)
	b.emitMovReg(regX5, regXZR)
	b.emitLoadImm64(regX16, darwinSysctl)
	b.emitSyscall()
	b.emitBranchCond(condCS, ".arm_gc_darwin_headroom_unavailable")
	b.registers.write(&b.text, "arm64.LdrW", regX0, regSP, 10) // ldr w0,[sp,#40] (pressure)
	b.emitCmpImm(regX0, 1)
	b.emitBranchCond(condCC, ".arm_gc_darwin_headroom_unavailable")
	b.emitBranchCond(condEQ, ".arm_gc_darwin_headroom_normal")
	b.emitLoadImm64(regX0, ^uint64(1))
	b.emitBranch(".arm_gc_darwin_headroom_done")
	b.defineLabel(".arm_gc_darwin_headroom_normal")
	b.emitLoadImm64(regX0, ^uint64(2))
	b.emitBranch(".arm_gc_darwin_headroom_done")
	b.defineLabel(".arm_gc_darwin_headroom_unavailable")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.defineLabel(".arm_gc_darwin_headroom_done")
	b.emitEpilog(48)
}
