package native

// The Joss owner borrows space for two kevent records (two pollfd records
// on Linux). A cancelled worker hands the PID to a detached pthread. The
// foreign thread has no executor or managed stack, so it only issues wait4.
// If pthread_create fails, the original waiter still owns the child.
func (b *MachineCodeBuilder) emitUnixCancellableProcessWait() {
	const records, pid, locals = 32, 96, 104
	b.defineLabel("__joss_unix_wait_process")
	b.emitX64Form("SubtractSmall", x64RSP, locals)
	b.emitX64Memory("Store", x64RCX, x64RSP, pid)
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".process_wait_inline")
	b.emitX64Memory("Load", x64RCX, x64RSP, pid)
	b.emitX64Memory("Address", x64RDX, x64RSP, records)
	b.emitCallLabel("fn___joss_process_events")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".process_wait_inline")
	b.emitX64Memory("Address", x64RDI, x64RSP, records)
	b.emitX64Pair32("Xor32", x64RSI, x64RSI)
	b.emitLeaRDXLabel("__joss_reap_child")
	b.emitX64Memory("Load", x64RCX, x64RSP, pid)
	b.emitPlatformImportCall("c", "pthread_create")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".process_wait_inline")
	b.emitX64Memory("Load", x64RDI, x64RSP, records)
	b.emitPlatformImportCall("c", "pthread_detach")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitJmpLabel(".process_wait_done")
	b.defineLabel(".process_wait_inline")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.defineLabel(".process_wait_done")
	b.emitX64Form("AddSmall", x64RSP, locals)
	b.emitX64Form("Return")

	b.defineLabel("__joss_reap_child") // rdi = PID
	b.defineLabel(".process_reap")
	b.emitX64Pair32("Xor32", x64RSI, x64RSI)
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitX64Pair32("Xor32", x64R10, x64R10)
	b.emitStreamSyscall(61, 7)
	if b.target.OS == "darwin" {
		b.emitJaeLabel(".process_reaped")
		b.emitX64Form("Compare64Imm8", x64RAX, uint32(darwinInterrupted))
	} else {
		b.emitX64Form("Compare64Imm8", x64RAX, uint32(256-linuxInterrupted))
	}
	b.emitJeLabel(".process_reap")
	b.defineLabel(".process_reaped")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Return")
	if b.target.OS == "darwin" {
		b.emitDarwinProcessEvents()
	} else {
		b.emitLinuxProcessEvents()
	}
}

func (b *ARM64Builder) emitUnixCancellableProcessWait() {
	const records, pid, locals = 16, 80, 96
	b.defineLabel("__joss_unix_wait_process")
	b.emitProlog(locals)
	b.emitStr(regX0, regSP, pid)
	b.emitLoadDataAddr(regX1, dataOffGCWorkerFuture)
	b.emitLdr(regX1, regX1, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_process_wait_inline")
	b.emitLdr(regX0, regSP, pid)
	b.emitAddImm(regX1, regSP, records)
	b.emitCall("fn___joss_process_events")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_process_wait_inline")
	b.emitAddImm(regX0, regSP, records)
	b.emitMovReg(regX1, regXZR)
	b.emitLoadCodeAddr(regX2, "__joss_reap_child")
	b.emitLdr(regX3, regSP, pid)
	b.emitDynamicImportCall("c", "pthread_create")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_process_wait_inline")
	b.emitLdr(regX0, regSP, records)
	b.emitDynamicImportCall("c", "pthread_detach")
	b.emitLoadImm64(regX0, 1)
	b.emitBranch(".arm_process_wait_done")
	b.defineLabel(".arm_process_wait_inline")
	b.emitMovReg(regX0, regXZR)
	b.defineLabel(".arm_process_wait_done")
	b.emitEpilog(locals)

	b.defineLabel("__joss_reap_child")
	b.emitMovReg(regX5, regX0)
	b.defineLabel(".arm_process_reap")
	b.emitMovReg(regX0, regX5)
	b.emitMovReg(regX1, regXZR)
	b.emitMovReg(regX2, regXZR)
	b.emitMovReg(regX3, regXZR)
	b.emitStreamSyscall(260, 7)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCC, ".arm_process_reaped")
		b.emitCmpImm(regX0, darwinInterrupted)
	} else {
		b.emitLoadImm64(regX4, ^uint64(linuxInterrupted-1))
		b.emitCmp(regX0, regX4)
	}
	b.emitBranchCond(condEQ, ".arm_process_reap")
	b.defineLabel(".arm_process_reaped")
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)
	if b.target.OS == "darwin" {
		b.emitDarwinProcessEvents()
	} else {
		b.emitLinuxProcessEvents()
	}
}
