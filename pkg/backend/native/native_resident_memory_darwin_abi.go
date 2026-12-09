package native

// XNU syscalls.master and proc_info{,_private}.h define the kernel ABI for
// querying our own process. Use it in both image types so the in-memory JIT
// does not need to resolve proc_pidinfo through dyld.
const (
	darwinGetpid                 = 20
	darwinProcInfo               = 336
	darwinProcInfoCallPIDInfo    = 2
	darwinTaskInfoFlavor         = 4
	darwinTaskInfoSize           = 96
	darwinTaskInfoResidentOffset = 8
	darwinUnixSyscallClass       = 0x02000000
)

func (b *MachineCodeBuilder) emitDarwinResidentMemory() {
	b.emitBytes(0x48, 0x83, 0xEC, darwinTaskInfoSize) // reserve struct proc_taskinfo
	b.emitBytes(0xB8)
	b.emitU32(darwinUnixSyscallClass | darwinGetpid)
	b.emitBytes(0x0F, 0x05) // syscall
	b.emitJbLabel(".rss_darwin_unavailable")
	b.emitBytes(0x89, 0xC6) // mov esi, eax (pid)
	b.emitBytes(0xBF)
	b.emitU32(darwinProcInfoCallPIDInfo)
	b.emitBytes(0xBA)
	b.emitU32(darwinTaskInfoFlavor)
	b.emitBytes(0x45, 0x31, 0xD2) // xor r10d, r10d (arg)
	b.emitBytes(0x49, 0x89, 0xE0) // mov r8, rsp (buffer)
	b.emitBytes(0x41, 0xB9)
	b.emitU32(darwinTaskInfoSize)
	b.emitBytes(0xB8)
	b.emitU32(darwinUnixSyscallClass | darwinProcInfo)
	b.emitBytes(0x0F, 0x05)
	b.emitJbLabel(".rss_darwin_unavailable")
	b.emitBytes(0x83, 0xF8, darwinTaskInfoSize)
	b.emitJneLabel(".rss_darwin_unavailable")
	b.emitBytes(0x48, 0x8B, 0x44, 0x24, darwinTaskInfoResidentOffset)
	b.emitJmpLabel(".rss_darwin_done")
	b.defineLabel(".rss_darwin_unavailable")
	b.emitBytes(0x31, 0xC0)
	b.defineLabel(".rss_darwin_done")
	b.emitBytes(0x48, 0x83, 0xC4, darwinTaskInfoSize, 0xC3)
}

func (b *ARM64Builder) emitDarwinResidentMemory() {
	b.emitProlog(darwinTaskInfoSize + 16)
	b.emitLoadImm64(regX16, darwinGetpid)
	b.emitSyscall()
	b.emitBranchCond(condCS, ".arm_rss_darwin_unavailable")
	b.emitMovReg(regX1, regX0) // pid
	b.emitLoadImm64(regX0, darwinProcInfoCallPIDInfo)
	b.emitLoadImm64(regX2, darwinTaskInfoFlavor)
	b.emitLoadImm64(regX3, 0) // arg
	b.emitAddImm(regX4, regSP, 16)
	b.emitLoadImm64(regX5, darwinTaskInfoSize)
	b.emitLoadImm64(regX16, darwinProcInfo)
	b.emitSyscall()
	b.emitBranchCond(condCS, ".arm_rss_darwin_unavailable")
	b.emitCmpImm(regX0, darwinTaskInfoSize)
	b.emitBranchCond(condNE, ".arm_rss_darwin_unavailable")
	b.emitLdr(regX0, regSP, 16+darwinTaskInfoResidentOffset)
	b.emitBranch(".arm_rss_darwin_done")
	b.defineLabel(".arm_rss_darwin_unavailable")
	b.emitLoadImm64(regX0, 0)
	b.defineLabel(".arm_rss_darwin_done")
	b.emitEpilog(darwinTaskInfoSize + 16)
}
