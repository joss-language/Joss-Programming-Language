package native

// A cancelled wait transfers the PID to a detached waiter. Only that waiter
// reaps the child. Before returning, the task unregisters the cancellation
// event and closes both descriptors. The linked process owns the code for the
// lifetime of the waiter.
func (b *MachineCodeBuilder) emitLinuxCancellableProcessWait() {
	const pollfds = 32
	b.defineLabel("__joss_unix_wait_process") // rcx = positive child PID
	b.emitX64Register("Push", x64RBX, x64RSI, x64RDI, x64R12, x64R13, x64R14, x64R15)
	b.emitX64Form("SubtractSmall", x64RSP, 48)
	b.emitMovX64(12, 1)
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".process_linux_wait_inline")
	b.emitMovX64(3, 0) // Future
	b.emitMovX64(7, 12)
	b.emitX64Pair32("Xor32", x64RSI, x64RSI)
	b.emitStreamSyscall(434, 0) // pidfd_open(pid, 0)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJlLabel(".process_linux_wait_inline")
	b.emitMovX64(13, 0) // pidfd
	b.emitX64Pair32("Xor32", x64RDI, x64RDI)
	b.emitX64MoveInt(x64RSI, linuxEventFDFlags)
	b.emitStreamSyscall(290, 0) // eventfd2
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJlLabel(".process_linux_close_pidfd")
	b.emitMovX64(14, 0) // eventfd
	b.emitFutureCancelLock(".process_linux_register")
	b.emitX64Memory("Address", x64RAX, x64R14, 1)
	b.emitIOWaitUpdate(".process_linux_already_cancelled")
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Form("WriteRegister32ExtStackOffset8", x64R13, x64RSP, uint32(pollfds))
	b.emitX64Form("WriteRegister32ExtStackOffset8", x64R14, x64RSP, uint32(pollfds+8))
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, uint32(pollfds+4), 1)
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, uint32(pollfds+12), 1)
	b.defineLabel(".process_linux_poll")
	b.emitX64Memory("Address", x64RCX, x64RSP, int32(pollfds))
	b.emitCallLabel("__joss_io_poll")
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(256-linuxInterrupted))
	b.emitJeLabel(".process_linux_poll")
	b.emitX64Pair32("Xor32", x64R15, x64R15)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJleLabel(".process_linux_unregister")
	// The child wins when both descriptors are ready.
	b.emitX64Form("CompareWordStackOffset8", x64RSP, uint32(pollfds+6), 0)
	b.emitJneLabel(".process_linux_unregister")
	b.emitX64Form("CompareWordStackOffset8", x64RSP, uint32(pollfds+14), 0)
	b.emitJeLabel(".process_linux_unregister")
	b.emitX64MoveInt(x64R15, 1)
	b.defineLabel(".process_linux_unregister")
	b.emitFutureCancelLock(".process_linux_unlink")
	b.emitIOWaitClear()
	b.emitJmpLabel(".process_linux_close_event")
	b.defineLabel(".process_linux_already_cancelled")
	b.emitX64MoveInt(x64R15, 1)
	b.defineLabel(".process_linux_close_event")
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitMovX64(7, 14)
	b.emitStreamSyscall(3, 0) // close eventfd
	b.emitMovX64(7, 13)
	b.emitStreamSyscall(3, 0) // close pidfd
	b.emitX64Pair32("Test32", x64R15, x64R15)
	b.emitJeLabel(".process_linux_wait_inline")

	b.emitX64Memory("Address", x64RDI, x64RSP, 0)
	b.emitX64Pair32("Xor32", x64RSI, x64RSI) // pthread_create(&thread, NULL, reaper, pid)
	b.emitLeaRDXLabel("__joss_linux_reap_child")
	b.emitMovX64(1, 12)
	b.emitPlatformImportCall("c", "pthread_create")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".process_linux_wait_inline")
	b.emitX64Memory("Load", x64RDI, x64RSP, 0)
	b.emitPlatformImportCall("c", "pthread_detach")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitJmpLabel(".process_linux_wait_return")
	b.defineLabel(".process_linux_close_pidfd")
	b.emitMovX64(7, 13)
	b.emitStreamSyscall(3, 0)
	b.defineLabel(".process_linux_wait_inline")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.defineLabel(".process_linux_wait_return")
	b.emitX64Form("AddSmall", x64RSP, 48)
	b.emitX64Register("Pop", x64R15, x64R14, x64R13, x64R12, x64RDI, x64RSI, x64RBX)
	b.emitX64Form("Return")

	b.defineLabel("__joss_linux_reap_child") // rdi = child PID
	b.emitX64Pair32("Xor32", x64RSI, x64RSI)
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitX64Pair32("Xor32", x64R10, x64R10)
	b.defineLabel(".process_linux_reap")
	b.emitStreamSyscall(61, 0) // wait4(pid, NULL, 0, NULL)
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(256-linuxInterrupted))
	b.emitJeLabel(".process_linux_reap")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Return")
	b.emitLinuxIOPoll()
}

func (b *ARM64Builder) emitLinuxCancellableProcessWait() {
	const pollfds = 64
	registers := [...]uint32{regX19, regX20, regX21, regX22, regX23}
	b.defineLabel("__joss_unix_wait_process") // x0 = positive child PID
	b.emitProlog(80)
	for i, reg := range registers {
		b.emitStr(reg, regSP, uint32(16+i*8))
	}
	b.emitMovReg(regX19, regX0)
	b.emitLoadDataAddr(regX0, dataOffGCWorkerFuture)
	b.emitLdr(regX23, regX0, 0)
	b.emitCmp(regX23, regXZR)
	b.emitBranchCond(condEQ, ".arm_process_linux_wait_inline")
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regXZR)
	b.emitStreamSyscall(434, 0) // pidfd_open
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLT, ".arm_process_linux_wait_inline")
	b.emitMovReg(regX20, regX0) // pidfd
	b.emitMovReg(regX0, regXZR)
	b.emitLoadImm64(regX1, linuxEventFDFlags)
	b.emitStreamSyscall(19, 0) // eventfd2
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLT, ".arm_process_linux_close_pidfd")
	b.emitMovReg(regX21, regX0) // eventfd
	b.emitFutureCancelLock(".arm_process_linux_register")
	b.emitAddImm(regX3, regX21, 1)
	b.emitIOWaitUpdate(regX23, ".arm_process_linux_already_cancelled")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitLoadImm64(regX3, 1<<32)                                 // POLLIN
	b.registers.write(&b.text, "arm64.Orr", regX4, regX3, regX20) // orr x4,x3,x20
	b.emitStr(regX4, regSP, pollfds)
	b.registers.write(&b.text, "arm64.Orr", regX4, regX3, regX21) // orr x4,x3,x21
	b.emitStr(regX4, regSP, pollfds+8)
	b.defineLabel(".arm_process_linux_poll")
	b.emitAddImm(regX0, regSP, pollfds)
	b.emitCall("__joss_io_poll")
	b.emitLoadImm64(regX3, ^uint64(linuxInterrupted-1))
	b.emitCmp(regX0, regX3)
	b.emitBranchCond(condEQ, ".arm_process_linux_poll")
	b.emitMovReg(regX22, regXZR)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLE, ".arm_process_linux_unregister")
	b.emitLdr(regX3, regSP, pollfds)
	b.registers.write(&b.text, "arm64.LsrImm", regX3, regX3, 48) // lsr x3,x3,#48
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_process_linux_unregister")
	b.emitLdr(regX3, regSP, pollfds+8)
	b.registers.write(&b.text, "arm64.LsrImm", regX3, regX3, 48) // lsr x3,x3,#48
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, ".arm_process_linux_unregister")
	b.emitLoadImm64(regX22, 1)
	b.defineLabel(".arm_process_linux_unregister")
	b.emitFutureCancelLock(".arm_process_linux_unlink")
	b.emitIOWaitClear(regX23)
	b.emitBranch(".arm_process_linux_close_event")
	b.defineLabel(".arm_process_linux_already_cancelled")
	b.emitLoadImm64(regX22, 1)
	b.defineLabel(".arm_process_linux_close_event")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitMovReg(regX0, regX21)
	b.emitStreamSyscall(57, 0)
	b.emitMovReg(regX0, regX20)
	b.emitStreamSyscall(57, 0)
	b.emitCmp(regX22, regXZR)
	b.emitBranchCond(condEQ, ".arm_process_linux_wait_inline")

	b.emitAddImm(regX0, regSP, pollfds)
	b.emitMovReg(regX1, regXZR)
	b.emitLoadCodeAddr(regX2, "__joss_linux_reap_child")
	b.emitMovReg(regX3, regX19)
	b.emitDynamicImportCall("c", "pthread_create")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_process_linux_wait_inline")
	b.emitLdr(regX0, regSP, pollfds)
	b.emitDynamicImportCall("c", "pthread_detach")
	b.emitLoadImm64(regX0, 1)
	b.emitBranch(".arm_process_linux_wait_return")
	b.defineLabel(".arm_process_linux_close_pidfd")
	b.emitMovReg(regX0, regX20)
	b.emitStreamSyscall(57, 0)
	b.defineLabel(".arm_process_linux_wait_inline")
	b.emitMovReg(regX0, regXZR)
	b.defineLabel(".arm_process_linux_wait_return")
	for i, reg := range registers {
		b.emitLdr(reg, regSP, uint32(16+i*8))
	}
	b.emitEpilog(80)

	b.defineLabel("__joss_linux_reap_child")
	b.emitMovReg(regX5, regX0)
	b.emitMovReg(regX1, regXZR)
	b.emitMovReg(regX2, regXZR)
	b.emitMovReg(regX3, regXZR)
	b.defineLabel(".arm_process_linux_reap")
	b.emitMovReg(regX0, regX5)
	b.emitStreamSyscall(260, 0) // wait4(pid, NULL, 0, NULL)
	b.emitLoadImm64(regX4, ^uint64(linuxInterrupted-1))
	b.emitCmp(regX0, regX4)
	b.emitBranchCond(condEQ, ".arm_process_linux_reap")
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)
	b.emitLinuxIOPoll()
}
