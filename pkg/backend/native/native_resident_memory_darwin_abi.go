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
	b.emitX64Form("Subtract64Imm8", x64RSP, uint32(darwinTaskInfoSize)) // reserve struct proc_taskinfo
	b.emitX64MoveInt(x64RAX, darwinUnixSyscallClass|darwinGetpid)
	b.emitX64Form("Syscall") // syscall
	b.emitJbLabel(".rss_darwin_unavailable")
	b.emitX64Pair32("Mov32", x64RSI, x64RAX) // mov esi, eax (pid)
	b.emitX64MoveInt(x64RDI, darwinProcInfoCallPIDInfo)
	b.emitX64MoveInt(x64RDX, darwinTaskInfoFlavor)
	b.emitX64Pair32("Xor32", x64R10, x64R10) // xor r10d, r10d (arg)
	b.emitX64Form("Mov", x64R8, x64RSP)      // mov r8, rsp (buffer)
	b.emitX64MoveInt(x64R9, darwinTaskInfoSize)
	b.emitX64MoveInt(x64RAX, darwinUnixSyscallClass|darwinProcInfo)
	b.emitX64Form("Syscall")
	b.emitJbLabel(".rss_darwin_unavailable")
	b.emitX64Form("Compare32Imm8", x64RAX, uint32(darwinTaskInfoSize))
	b.emitJneLabel(".rss_darwin_unavailable")
	b.emitX64Memory("Load", x64RAX, x64RSP, int32(darwinTaskInfoResidentOffset))
	b.emitJmpLabel(".rss_darwin_done")
	b.defineLabel(".rss_darwin_unavailable")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.defineLabel(".rss_darwin_done")
	b.emitX64Form("Add64Imm8", x64RSP, uint32(darwinTaskInfoSize))
	b.emitX64Form("Return")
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
