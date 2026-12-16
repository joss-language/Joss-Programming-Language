package native

const (
	dataOffNativeWorkerCapacity uint32 = 0x0060
	darwinHardwareControl              = 6  // CTL_HW
	darwinAvailableCPUs                = 25 // HW_AVAILCPU
)

// The process-wide value is initialized on first use. The scheduler can
// size its runnable-worker pool from this result independently of task count.
func (b *MachineCodeBuilder) emitNativeWorkerCapacity() {
	b.defineLabel("joss_native_worker_capacity")
	b.emitMovRAXData(dataOffNativeWorkerCapacity)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".worker_capacity_return")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitCallLabel("__joss_query_worker_capacity")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJleLabel(".worker_capacity_unavailable")
	b.emitLeaRDXData(dataOffNativeWorkerCapacity)
	b.emitMovX64(1, 0)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("AtomicCompareExchange64", x64RCX, x64RDX) // publish if still zero
	b.emitJneLabel(".worker_capacity_return")
	b.emitMovX64(0, 1)
	b.defineLabel(".worker_capacity_return")
	b.emitX64Form("Return")
	b.defineLabel(".worker_capacity_unavailable")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Return")

	b.defineLabel("__joss_query_worker_capacity")
	switch b.target.OS {
	case "windows":
		b.emitX64Form("SubtractSmall", x64RSP, 56)
		b.emitX64Form("Set64", x64RCX, 0xffffffff) // current process
		b.emitX64Memory("Address", x64RDX, x64RSP, 32)
		b.emitX64Memory("Address", x64R8, x64RSP, 40)
		b.emitPlatformImportCall("KERNEL32.dll", "GetProcessAffinityMask")
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJeLabel(".worker_capacity_win_active")
		b.emitX64Memory("Load", x64RDX, x64RSP, 32)
		b.emitX64Form("Test", x64RDX, x64RDX)
		b.emitJeLabel(".worker_capacity_win_active")
		b.emitCallLabel("__joss_count_affinity_word")
		b.emitJmpLabel(".worker_capacity_win_done")
		b.defineLabel(".worker_capacity_win_active")
		b.emitX64MoveInt(x64RCX, 0xffff) // ALL_PROCESSOR_GROUPS
		b.emitPlatformImportCall("KERNEL32.dll", "GetActiveProcessorCount")
		b.defineLabel(".worker_capacity_win_done")
		b.emitX64Form("AddSmall", x64RSP, 56)
		b.emitX64Form("Return")
	case "darwin":
		b.emitX64Register("Push", x64RSI, x64RDI)
		b.emitX64Form("SubtractSmall", x64RSP, 24)
		b.emitX64Form("Write32MemoryStack", x64RSP, uint32(darwinHardwareControl))
		b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 4, uint32(darwinAvailableCPUs))
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 16)
		b.emitX64Form("Word32", 4) // size_t length
		b.emitX64Form("Mov", x64RDI, x64RSP)
		b.emitX64MoveInt(x64RSI, 2)
		b.emitX64Memory("Address", x64RDX, x64RSP, 8)
		b.emitX64Memory("Address", x64R10, x64RSP, 16)
		b.emitX64Pair32("Xor32", x64R8, x64R8)
		b.emitX64Pair32("Xor32", x64R9, x64R9)
		b.emitX64MoveInt(x64RAX, 0x02000000|202) // Darwin SYS_sysctl
		b.emitX64Form("Syscall")
		b.emitJbLabel(".worker_capacity_darwin_error")
		b.emitX64Form("ReadRegister32StackOffset8", x64RAX, x64RSP, 8)
		b.emitJmpLabel(".worker_capacity_darwin_done")
		b.defineLabel(".worker_capacity_darwin_error")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.defineLabel(".worker_capacity_darwin_done")
		b.emitX64Form("AddSmall", x64RSP, 24)
		b.emitX64Register("Pop", x64RDI, x64RSI)
		b.emitX64Form("Return")
	default:
		b.emitLinuxWorkerCapacity()
	}
	if b.target.OS != "darwin" {
		b.defineLabel("__joss_count_affinity_word") // rdx = bit mask
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.defineLabel(".count_affinity_bits")
		b.emitX64Form("Test", x64RDX, x64RDX)
		b.emitJeLabel(".count_affinity_done")
		b.emitX64Memory("Address", x64RCX, x64RDX, -1)
		b.emitX64Form("And", x64RDX, x64RCX)
		b.emitX64Form("Increment", x64RAX)
		b.emitJmpLabel(".count_affinity_bits")
		b.defineLabel(".count_affinity_done")
		b.emitX64Form("Return")
	}
}

func (b *MachineCodeBuilder) emitLinuxWorkerCapacity() {
	b.emitX64Register("Push", x64RBX, x64RSI, x64RDI, x64R12, x64R13, x64R14)
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitMovRAXData(dataOffPageBytes)
	b.emitMovX64(12, 0) // r12 = mapping length
	b.defineLabel(".worker_capacity_linux_alloc")
	b.emitX64Pair32("Xor32", x64RDI, x64RDI)
	b.emitX64Form("Mov", x64RSI, x64R12)
	b.emitX64MoveInt(x64RDX, 3)
	b.emitX64MoveInt(x64R10, 34)
	b.emitX64Form("Set64", x64R8, 0xffffffff)
	b.emitX64Pair32("Xor32", x64R9, x64R9)
	b.emitX64MoveInt(x64RAX, 9)
	b.emitX64Form("Syscall") // mmap
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJlLabel(".worker_capacity_linux_error")
	b.emitMovX64(3, 0) // rbx = mask buffer
	b.emitX64MoveInt(x64RAX, 39)
	b.emitX64Form("Syscall") // getpid: query the thread group leader
	b.emitX64Pair32("Mov32", x64RDI, x64RAX)
	b.emitX64Form("Mov", x64RSI, x64R12)
	b.emitX64Form("Mov", x64RDX, x64RBX)
	b.emitX64MoveInt(x64RAX, 204)
	b.emitX64Form("Syscall") // sched_getaffinity
	b.emitMovX64(13, 0)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJleLabel(".worker_capacity_linux_release")
	b.emitX64Pair32("Xor32", x64R14, x64R14)
	b.emitX64Pair32("Xor32", x64R8, x64R8) // r14 = count, r8 = offset
	b.defineLabel(".worker_capacity_linux_word")
	b.emitX64Form("Compare", x64R8, x64R13) // cmp offset, bytes returned
	b.emitJaeLabel(".worker_capacity_linux_release")
	b.emitX64Form("LoadIndexed1", x64RDX, x64RBX, x64R8) // rdx = mask word
	b.emitCallLabel("__joss_count_affinity_word")
	b.emitX64Form("Add", x64R14, x64RAX)
	b.emitX64Form("AddSmall", x64R8, 8)
	b.emitJmpLabel(".worker_capacity_linux_word")
	b.defineLabel(".worker_capacity_linux_release")
	b.emitX64Form("Mov", x64RDI, x64RBX)
	b.emitX64Form("Mov", x64RSI, x64R12)
	b.emitX64MoveInt(x64RAX, 11)
	b.emitX64Form("Syscall")                    // munmap
	b.emitX64Form("Compare64Imm8", x64R13, 234) // -EINVAL: the mask needs a wider buffer.
	b.emitJneLabel(".worker_capacity_linux_result")
	b.emitX64Form("Add", x64R12, x64R12)
	b.emitX64Form("Test", x64R12, x64R12)
	b.emitJgLabel(".worker_capacity_linux_alloc")
	b.defineLabel(".worker_capacity_linux_error")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitJmpLabel(".worker_capacity_linux_done")
	b.defineLabel(".worker_capacity_linux_result")
	b.emitX64Form("Test", x64R13, x64R13)
	b.emitJleLabel(".worker_capacity_linux_error")
	b.emitMovX64(0, 14)
	b.defineLabel(".worker_capacity_linux_done")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Register("Pop", x64R14, x64R13, x64R12, x64RDI, x64RSI, x64RBX)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitNativeWorkerCapacity() {
	b.defineLabel("joss_native_worker_capacity")
	b.emitLoadDataAddr(regX1, dataOffNativeWorkerCapacity)
	b.registers.write(&b.text, "arm64.Ldar", regX0, regX1) // ldar x0,[x1]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_capacity_return")
	b.emitProlog(16)
	b.emitCall("__joss_query_worker_capacity")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condGT, ".arm_worker_capacity_cache")
	b.emitLoadImm64(regX0, 1)
	b.emitBranch(".arm_worker_capacity_done")
	b.defineLabel(".arm_worker_capacity_cache")
	b.emitLoadDataAddr(regX1, dataOffNativeWorkerCapacity)
	b.defineLabel(".arm_worker_capacity_retry")
	b.registers.write(&b.text, "arm64.Ldaxr", regX2, regX1) // ldaxr x2,[x1]
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_capacity_cached")
	b.registers.write(&b.text, "arm64.Stlxr", regX3, regX0, regX1) // stlxr w3,x0,[x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_capacity_retry")
	b.emitBranch(".arm_worker_capacity_done")
	b.defineLabel(".arm_worker_capacity_cached")
	b.registers.write(&b.text, "arm64.Clrex") // clrex
	b.emitMovReg(regX0, regX2)
	b.defineLabel(".arm_worker_capacity_done")
	b.emitEpilog(16)
	b.defineLabel(".arm_worker_capacity_return")
	b.emitRet(regX30)

	b.defineLabel("__joss_query_worker_capacity")
	switch b.target.OS {
	case "windows":
		b.emitProlog(32)
		b.emitLoadImm64(regX0, ^uint64(0)) // current process
		b.emitAddImm(regX1, regSP, 16)
		b.emitAddImm(regX2, regSP, 24)
		b.emitDynamicImportCall("KERNEL32.dll", "GetProcessAffinityMask")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_worker_capacity_win_active")
		b.emitLdr(regX2, regSP, 16)
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm_worker_capacity_win_active")
		b.emitCall("__joss_count_affinity_word")
		b.emitBranch(".arm_worker_capacity_win_done")
		b.defineLabel(".arm_worker_capacity_win_active")
		b.emitLoadImm64(regX0, 0xFFFF) // ALL_PROCESSOR_GROUPS
		b.emitDynamicImportCall("KERNEL32.dll", "GetActiveProcessorCount")
		b.defineLabel(".arm_worker_capacity_win_done")
		b.emitEpilog(32)
	case "darwin":
		b.emitProlog(48)
		b.emitLoadImm64(regX1, darwinAvailableCPUs<<32|darwinHardwareControl)
		b.emitStr(regX1, regSP, 16)
		b.emitLoadImm64(regX1, 4)
		b.emitStr(regX1, regSP, 32)
		b.emitAddImm(regX0, regSP, 16)
		b.emitLoadImm64(regX1, 2)
		b.emitAddImm(regX2, regSP, 24)
		b.emitAddImm(regX3, regSP, 32)
		b.emitMovReg(regX4, regXZR)
		b.emitMovReg(regX5, regXZR)
		b.emitLoadImm64(regX16, 202) // Darwin SYS_sysctl
		b.emitSyscall()
		b.emitBranchCond(condCS, ".arm_worker_capacity_darwin_error")
		b.registers.write(&b.text, "arm64.LdrW", regX0, regSP, 6) // ldr w0,[sp,#24]
		b.emitBranch(".arm_worker_capacity_darwin_done")
		b.defineLabel(".arm_worker_capacity_darwin_error")
		b.emitMovReg(regX0, regXZR)
		b.defineLabel(".arm_worker_capacity_darwin_done")
		b.emitEpilog(48)
	default:
		b.emitLinuxWorkerCapacity()
	}
	if b.target.OS != "darwin" {
		b.defineLabel("__joss_count_affinity_word") // x2 = bit mask
		b.emitMovReg(regX0, regXZR)
		b.defineLabel(".arm_count_affinity_bits")
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm_count_affinity_done")
		b.emitSubImm(regX1, regX2, 1)
		b.registers.write(&b.text, "arm64.And", regX2, regX2, regX1) // and x2,x2,x1
		b.emitAddImm(regX0, regX0, 1)
		b.emitBranch(".arm_count_affinity_bits")
		b.defineLabel(".arm_count_affinity_done")
		b.emitRet(regX30)
	}
}

func (b *ARM64Builder) emitLinuxWorkerCapacity() {
	b.emitProlog(48)
	registers := [...]uint32{regX19, regX20, regX21, regX22}
	for i, reg := range registers {
		b.emitStr(reg, regSP, uint32(16+i*8))
	}
	b.emitLoadDataAddr(regX1, dataOffPageBytes)
	b.emitLdr(regX19, regX1, 0) // mapping length
	b.defineLabel(".arm_worker_capacity_linux_alloc")
	b.emitMovReg(regX0, regXZR)
	b.emitMovReg(regX1, regX19)
	b.emitLoadImm64(regX2, 3)
	b.emitLoadImm64(regX3, 0x22)
	b.emitLoadImm64(regX4, ^uint64(0))
	b.emitMovReg(regX5, regXZR)
	b.emitLoadImm64(regX8, 222) // mmap
	b.emitSyscall()
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLT, ".arm_worker_capacity_linux_error")
	b.emitMovReg(regX20, regX0) // mask buffer
	b.emitLoadImm64(regX8, 172) // getpid: query the thread group leader
	b.emitSyscall()
	b.emitMovReg(regX1, regX19)
	b.emitMovReg(regX2, regX20)
	b.emitLoadImm64(regX8, 123) // sched_getaffinity
	b.emitSyscall()
	b.emitMovReg(regX21, regX0) // bytes copied or negative errno
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLE, ".arm_worker_capacity_linux_release")
	b.emitMovReg(regX22, regXZR) // count
	b.emitMovReg(regX3, regXZR)  // byte offset
	b.defineLabel(".arm_worker_capacity_linux_word")
	b.emitCmp(regX3, regX21)
	b.emitBranchCond(condCS, ".arm_worker_capacity_linux_release")
	b.emitAdd(regX2, regX20, regX3)
	b.emitLdr(regX2, regX2, 0)
	b.emitCall("__joss_count_affinity_word")
	b.emitAdd(regX22, regX22, regX0)
	b.emitAddImm(regX3, regX3, 8)
	b.emitBranch(".arm_worker_capacity_linux_word")
	b.defineLabel(".arm_worker_capacity_linux_release")
	b.emitMovReg(regX0, regX20)
	b.emitMovReg(regX1, regX19)
	b.emitLoadImm64(regX8, 215) // munmap
	b.emitSyscall()
	b.emitLoadImm64(regX0, ^uint64(21)) // -EINVAL
	b.emitCmp(regX21, regX0)
	b.emitBranchCond(condNE, ".arm_worker_capacity_linux_result")
	b.emitAdd(regX19, regX19, regX19)
	b.emitCmp(regX19, regXZR)
	b.emitBranchCond(condGT, ".arm_worker_capacity_linux_alloc")
	b.defineLabel(".arm_worker_capacity_linux_error")
	b.emitMovReg(regX0, regXZR)
	b.emitBranch(".arm_worker_capacity_linux_done")
	b.defineLabel(".arm_worker_capacity_linux_result")
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condLE, ".arm_worker_capacity_linux_error")
	b.emitMovReg(regX0, regX22)
	b.defineLabel(".arm_worker_capacity_linux_done")
	for i, reg := range registers {
		b.emitLdr(reg, regSP, uint32(16+i*8))
	}
	b.emitEpilog(48)
}
