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
		b.emitBytes(0x48, 0x83, 0xEC, 104)             // shadow space + MEMORYSTATUSEX
		b.emitBytes(0xC7, 0x44, 0x24, 32, 64, 0, 0, 0) // dwLength
		b.emitBytes(0x48, 0x8D, 0x4C, 0x24, 32)        // rcx = &status
		b.emitPlatformImportCall("KERNEL32.dll", "GlobalMemoryStatusEx")
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(".gc_win_headroom_unavailable")
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 48, 0x48, 0x8B, 0x54, 0x24, 64) // available physical and commit
		b.emitBytes(0x48, 0x39, 0xD0, 0x48, 0x0F, 0x47, 0xC2)               // min(rax, rdx)
		b.emitJmpLabel(".gc_win_headroom_done")
		b.defineLabel(".gc_win_headroom_unavailable")
		b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF)
		b.defineLabel(".gc_win_headroom_done")
		b.emitBytes(0x48, 0x83, 0xC4, 104, 0xC3)
	case "darwin":
		b.emitDarwinGCSystemHeadroom()
	default:
		b.emitBytes(0x57, 0x48, 0x83, 0xEC, 112) // save rdi, reserve struct sysinfo
		b.emitBytes(0x48, 0x89, 0xE7, 0xB8, 99, 0, 0, 0, 0x0F, 0x05)
		b.emitBytes(0x85, 0xC0)
		b.emitJneLabel(".gc_linux_headroom_unavailable")
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 40, 0x48, 0x03, 0x44, 0x24, 56) // free + buffer RAM
		b.emitBytes(0x8B, 0x4C, 0x24, 104, 0x48, 0x0F, 0xAF, 0xC1)          // multiply by mem_unit
		b.emitJmpLabel(".gc_linux_headroom_done")
		b.defineLabel(".gc_linux_headroom_unavailable")
		b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF)
		b.defineLabel(".gc_linux_headroom_done")
		b.emitBytes(0x48, 0x83, 0xC4, 112, 0x5F, 0xC3)
	}
}

func (b *MachineCodeBuilder) emitDarwinGCSystemHeadroom() {
	b.emitBytes(0x57, 0x56, 0x48, 0x83, 0xEC, 32)
	b.emitBytes(0x48, 0xC7, 0x04, 0x24, 0, 0, 0, 0)                          // [rsp] = {0, 0}
	b.emitBytes(0xC7, 0x44, 0x24, 4, darwinNameToMIB, 0, 0, 0)               // [rsp+4] = 3
	b.emitBytes(0x48, 0xC7, 0x44, 0x24, 16, darwinPressureMIBBytes, 0, 0, 0) // size_t mib length
	b.emitBytes(0x48, 0x89, 0xE7, 0xBE, 2, 0, 0, 0)                          // rdi = name, esi = 2
	b.emitBytes(0x48, 0x8D, 0x54, 0x24, 8, 0x4C, 0x8D, 0x54, 0x24, 16)       // rdx = &mib, r10 = &length
	b.emitLeaR8String(darwinPressure)
	b.emitBytes(0x41, 0xB9)
	b.emitU32(uint32(len(darwinPressure)))
	b.emitBytes(0xB8)
	b.emitU32(darwinUnixSyscallClass | darwinSysctl)
	b.emitBytes(0x0F, 0x05)
	b.emitJbLabel(".gc_darwin_headroom_unavailable")
	b.emitBytes(0x48, 0x83, 0x7C, 0x24, 16, darwinPressureMIBBytes)
	b.emitJneLabel(".gc_darwin_headroom_unavailable")
	b.emitBytes(0x48, 0xC7, 0x44, 0x24, 16, 4, 0, 0, 0)                 // size_t for int32 pressure
	b.emitBytes(0x48, 0x8D, 0x7C, 0x24, 8, 0xBE, 2, 0, 0, 0)            // rdi = mib, esi = 2
	b.emitBytes(0x48, 0x8D, 0x54, 0x24, 24, 0x4C, 0x8D, 0x54, 0x24, 16) // rdx = &pressure, r10 = &length
	b.emitBytes(0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9, 0xB8)
	b.emitU32(darwinUnixSyscallClass | darwinSysctl)
	b.emitBytes(0x0F, 0x05)
	b.emitJbLabel(".gc_darwin_headroom_unavailable")
	b.emitBytes(0x8B, 0x44, 0x24, 24, 0x83, 0xF8, 1) // DISPATCH_MEMORYPRESSURE_NORMAL
	b.emitJbLabel(".gc_darwin_headroom_unavailable")
	b.emitBytes(0x0F, 0x97, 0xC0, 0x0F, 0xB6, 0xC0, 0x48, 0x83, 0xE8, 3) // normal = -3, elevated = -2
	b.emitJmpLabel(".gc_darwin_headroom_done")
	b.defineLabel(".gc_darwin_headroom_unavailable")
	b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF)
	b.defineLabel(".gc_darwin_headroom_done")
	b.emitBytes(0x48, 0x83, 0xC4, 32, 0x5E, 0x5F, 0xC3)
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
		b.emitInst(0xB9407BE1) // ldr w1,[sp,#120] (mem_unit)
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
	b.emitInst(0xB9402BE0) // ldr w0,[sp,#40] (pressure)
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
