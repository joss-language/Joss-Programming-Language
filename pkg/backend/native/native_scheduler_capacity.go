package native

const (
	dataOffNativeWorkerCapacity uint32 = 0x0060
	darwinHardwareControl              = 6  // CTL_HW
	darwinAvailableCPUs                = 25 // HW_AVAILCPU
)

// Cached reads use acquire semantics. Only a cache miss enters the shared
// policy. Publication returns the winner of a concurrent first query.
func (b *MachineCodeBuilder) emitNativeWorkerCapacity() {
	b.defineLabel("joss_native_worker_capacity")
	b.emitMovRAXData(dataOffNativeWorkerCapacity)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".worker_capacity_return")
	b.emitMovRCXData(dataOffPageBytes)
	b.emitJmpLabel("fn___joss_worker_capacity")

	b.defineLabel("joss_worker_capacity_publish")
	b.emitLeaRDXData(dataOffNativeWorkerCapacity)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("AtomicCompareExchange64", x64RCX, x64RDX)
	b.emitJneLabel(".worker_capacity_return")
	b.emitMovX64(0, 1)
	b.defineLabel(".worker_capacity_return")
	b.emitX64Form("Return")
	if b.target.OS == "darwin" {
		b.defineLabel("joss_worker_active_cpus")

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
	}
}

func (b *ARM64Builder) emitNativeWorkerCapacity() {
	b.defineLabel("joss_native_worker_capacity")
	b.emitLoadDataAddr(regX1, dataOffNativeWorkerCapacity)
	b.registers.write(&b.text, "arm64.Ldar", regX0, regX1)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_capacity_return")
	b.emitLoadDataAddr(regX1, dataOffPageBytes)
	b.emitLdr(regX0, regX1, 0)
	b.emitBranch("fn___joss_worker_capacity")

	b.defineLabel("joss_worker_capacity_publish")
	b.emitLoadDataAddr(regX1, dataOffNativeWorkerCapacity)
	b.defineLabel(".arm_worker_capacity_retry")
	b.registers.write(&b.text, "arm64.Ldaxr", regX2, regX1)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_capacity_cached")
	b.registers.write(&b.text, "arm64.Stlxr", regX3, regX0, regX1)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_capacity_retry")
	b.emitBranch(".arm_worker_capacity_return")
	b.defineLabel(".arm_worker_capacity_cached")
	b.registers.write(&b.text, "arm64.Clrex")
	b.emitMovReg(regX0, regX2)
	b.defineLabel(".arm_worker_capacity_return")
	b.emitRet(regX30)
	if b.target.OS == "darwin" {
		b.defineLabel("joss_worker_active_cpus")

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
	}
}
