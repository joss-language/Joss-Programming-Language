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
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".worker_capacity_return")
	b.emitBytes(0x48, 0x83, 0xEC, 40)
	b.emitCallLabel("__joss_query_worker_capacity")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x48, 0x85, 0xC0)
	b.emitJleLabel(".worker_capacity_unavailable")
	b.emitLeaRDXData(dataOffNativeWorkerCapacity)
	b.emitMovX64(1, 0)
	b.emitBytes(0x31, 0xC0, 0xF0, 0x48, 0x0F, 0xB1, 0x0A) // publish if still zero
	b.emitJneLabel(".worker_capacity_return")
	b.emitMovX64(0, 1)
	b.defineLabel(".worker_capacity_return")
	b.emitBytes(0xC3)
	b.defineLabel(".worker_capacity_unavailable")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0xC3)

	b.defineLabel("__joss_query_worker_capacity")
	switch b.target.OS {
	case "windows":
		b.emitBytes(0x48, 0x83, 0xEC, 56)
		b.emitBytes(0x48, 0xC7, 0xC1, 0xFF, 0xFF, 0xFF, 0xFF) // current process
		b.emitBytes(0x48, 0x8D, 0x54, 0x24, 32, 0x4C, 0x8D, 0x44, 0x24, 40)
		b.emitPlatformImportCall("KERNEL32.dll", "GetProcessAffinityMask")
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(".worker_capacity_win_active")
		b.emitBytes(0x48, 0x8B, 0x54, 0x24, 32, 0x48, 0x85, 0xD2)
		b.emitJeLabel(".worker_capacity_win_active")
		b.emitCallLabel("__joss_count_affinity_word")
		b.emitJmpLabel(".worker_capacity_win_done")
		b.defineLabel(".worker_capacity_win_active")
		b.emitBytes(0xB9, 0xFF, 0xFF, 0, 0) // ALL_PROCESSOR_GROUPS
		b.emitPlatformImportCall("KERNEL32.dll", "GetActiveProcessorCount")
		b.defineLabel(".worker_capacity_win_done")
		b.emitBytes(0x48, 0x83, 0xC4, 56, 0xC3)
	case "darwin":
		b.emitBytes(0x56, 0x57, 0x48, 0x83, 0xEC, 24)
		b.emitBytes(0xC7, 0x04, 0x24, darwinHardwareControl, 0, 0, 0)
		b.emitBytes(0xC7, 0x44, 0x24, 4, darwinAvailableCPUs, 0, 0, 0)
		b.emitBytes(0x48, 0xC7, 0x44, 0x24, 16, 4, 0, 0, 0) // size_t length
		b.emitBytes(0x48, 0x89, 0xE7, 0xBE, 2, 0, 0, 0, 0x48, 0x8D, 0x54, 0x24, 8)
		b.emitBytes(0x4C, 0x8D, 0x54, 0x24, 16, 0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9)
		b.emitBytes(0xB8)
		b.emitU32(0x02000000 | 202) // Darwin SYS_sysctl
		b.emitBytes(0x0F, 0x05)
		b.emitJbLabel(".worker_capacity_darwin_error")
		b.emitBytes(0x8B, 0x44, 0x24, 8)
		b.emitJmpLabel(".worker_capacity_darwin_done")
		b.defineLabel(".worker_capacity_darwin_error")
		b.emitBytes(0x31, 0xC0)
		b.defineLabel(".worker_capacity_darwin_done")
		b.emitBytes(0x48, 0x83, 0xC4, 24, 0x5F, 0x5E, 0xC3)
	default:
		b.emitLinuxWorkerCapacity()
	}
	if b.target.OS != "darwin" {
		b.defineLabel("__joss_count_affinity_word") // rdx = bit mask
		b.emitBytes(0x31, 0xC0)
		b.defineLabel(".count_affinity_bits")
		b.emitBytes(0x48, 0x85, 0xD2)
		b.emitJeLabel(".count_affinity_done")
		b.emitBytes(0x48, 0x8D, 0x4A, 0xFF, 0x48, 0x21, 0xCA, 0x48, 0xFF, 0xC0)
		b.emitJmpLabel(".count_affinity_bits")
		b.defineLabel(".count_affinity_done")
		b.emitBytes(0xC3)
	}
}

func (b *MachineCodeBuilder) emitLinuxWorkerCapacity() {
	b.emitBytes(0x53, 0x56, 0x57, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x48, 0x83, 0xEC, 40)
	b.emitMovRAXData(dataOffPageBytes)
	b.emitMovX64(12, 0) // r12 = mapping length
	b.defineLabel(".worker_capacity_linux_alloc")
	b.emitBytes(0x31, 0xFF, 0x4C, 0x89, 0xE6, 0xBA, 3, 0, 0, 0, 0x41, 0xBA, 0x22, 0, 0, 0)
	b.emitBytes(0x49, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF, 0x45, 0x31, 0xC9, 0xB8, 9, 0, 0, 0, 0x0F, 0x05) // mmap
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJlLabel(".worker_capacity_linux_error")
	b.emitMovX64(3, 0)                                                                          // rbx = mask buffer
	b.emitBytes(0xB8, 39, 0, 0, 0, 0x0F, 0x05)                                                  // getpid: query the thread group leader
	b.emitBytes(0x89, 0xC7, 0x4C, 0x89, 0xE6, 0x48, 0x89, 0xDA, 0xB8, 204, 0, 0, 0, 0x0F, 0x05) // sched_getaffinity
	b.emitMovX64(13, 0)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJleLabel(".worker_capacity_linux_release")
	b.emitBytes(0x45, 0x31, 0xF6, 0x45, 0x31, 0xC0) // r14 = count, r8 = offset
	b.defineLabel(".worker_capacity_linux_word")
	b.emitBytes(0x4D, 0x39, 0xE8) // cmp offset, bytes returned
	b.emitJaeLabel(".worker_capacity_linux_release")
	b.emitBytes(0x4A, 0x8B, 0x14, 0x03) // rdx = mask word
	b.emitCallLabel("__joss_count_affinity_word")
	b.emitBytes(0x49, 0x01, 0xC6, 0x49, 0x83, 0xC0, 8)
	b.emitJmpLabel(".worker_capacity_linux_word")
	b.defineLabel(".worker_capacity_linux_release")
	b.emitBytes(0x48, 0x89, 0xDF, 0x4C, 0x89, 0xE6, 0xB8, 11, 0, 0, 0, 0x0F, 0x05) // munmap
	b.emitBytes(0x49, 0x83, 0xFD, 0xEA)                                            // -EINVAL: the mask needs a wider buffer.
	b.emitJneLabel(".worker_capacity_linux_result")
	b.emitBytes(0x4D, 0x01, 0xE4, 0x4D, 0x85, 0xE4)
	b.emitJgLabel(".worker_capacity_linux_alloc")
	b.defineLabel(".worker_capacity_linux_error")
	b.emitBytes(0x31, 0xC0)
	b.emitJmpLabel(".worker_capacity_linux_done")
	b.defineLabel(".worker_capacity_linux_result")
	b.emitBytes(0x4D, 0x85, 0xED)
	b.emitJleLabel(".worker_capacity_linux_error")
	b.emitMovX64(0, 14)
	b.defineLabel(".worker_capacity_linux_done")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E, 0x5B, 0xC3)
}

func (b *ARM64Builder) emitNativeWorkerCapacity() {
	b.defineLabel("joss_native_worker_capacity")
	b.emitLoadDataAddr(regX1, dataOffNativeWorkerCapacity)
	b.emitInst(0xC8DFFC20) // ldar x0,[x1]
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
	b.emitInst(0xC85FFC22) // ldaxr x2,[x1]
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_capacity_cached")
	b.emitInst(0xC803FC20) // stlxr w3,x0,[x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_capacity_retry")
	b.emitBranch(".arm_worker_capacity_done")
	b.defineLabel(".arm_worker_capacity_cached")
	b.emitInst(0xD5033F5F) // clrex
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
		b.emitInst(0xB9401BE0) // ldr w0,[sp,#24]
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
		b.emitInst(0x8A010042) // and x2,x2,x1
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
