package native

// A cancelled wait transfers the PID to a detached waiter. Only that waiter
// reaps the child. Before returning, the task unregisters the cancellation
// event and closes both descriptors. The linked process owns the code for the
// lifetime of the waiter.
func (b *MachineCodeBuilder) emitLinuxCancellableProcessWait() {
	const pollfds = 32
	b.defineLabel("__joss_linux_wait_process") // rcx = positive child PID
	b.emitBytes(0x53, 0x56, 0x57, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57, 0x48, 0x83, 0xEC, 48)
	b.emitMovX64(12, 1)
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".process_linux_wait_inline")
	b.emitMovX64(3, 0) // Future
	b.emitMovX64(7, 12)
	b.emitBytes(0x31, 0xF6)
	b.emitStreamSyscall(434, 0) // pidfd_open(pid, 0)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJlLabel(".process_linux_wait_inline")
	b.emitMovX64(13, 0) // pidfd
	b.emitBytes(0x31, 0xFF, 0xBE)
	b.emitU32(linuxEventFDFlags)
	b.emitStreamSyscall(290, 0) // eventfd2
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJlLabel(".process_linux_close_pidfd")
	b.emitMovX64(14, 0) // eventfd
	b.emitFutureCancelLock(".process_linux_register")
	b.emitBytes(0x83, 0x7B, futureCancelOffset, 0)
	b.emitJneLabel(".process_linux_already_cancelled")
	b.emitBytes(0x49, 0x8D, 0x46, 1, 0x48, 0x89, 0x43, futureIOEvent)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.emitBytes(0x44, 0x89, 0x6C, 0x24, pollfds, 0x44, 0x89, 0x74, 0x24, pollfds+8)
	b.emitBytes(0xC7, 0x44, 0x24, pollfds+4, 1, 0, 0, 0, 0xC7, 0x44, 0x24, pollfds+12, 1, 0, 0, 0)
	b.defineLabel(".process_linux_poll")
	b.emitBytes(0x48, 0x8D, 0x4C, 0x24, pollfds)
	b.emitCallLabel("__joss_io_poll")
	b.emitBytes(0x48, 0x83, 0xF8, 256-linuxInterrupted)
	b.emitJeLabel(".process_linux_poll")
	b.emitBytes(0x45, 0x31, 0xFF, 0x48, 0x85, 0xC0)
	b.emitJleLabel(".process_linux_unregister")
	// The child wins when both descriptors are ready.
	b.emitBytes(0x66, 0x83, 0x7C, 0x24, pollfds+6, 0)
	b.emitJneLabel(".process_linux_unregister")
	b.emitBytes(0x66, 0x83, 0x7C, 0x24, pollfds+14, 0)
	b.emitJeLabel(".process_linux_unregister")
	b.emitBytes(0x41, 0xBF, 1, 0, 0, 0)
	b.defineLabel(".process_linux_unregister")
	b.emitFutureCancelLock(".process_linux_unlink")
	b.emitBytes(0x48, 0xC7, 0x43, futureIOEvent, 0, 0, 0, 0)
	b.emitJmpLabel(".process_linux_close_event")
	b.defineLabel(".process_linux_already_cancelled")
	b.emitBytes(0x41, 0xBF, 1, 0, 0, 0)
	b.defineLabel(".process_linux_close_event")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.emitMovX64(7, 14)
	b.emitStreamSyscall(3, 0) // close eventfd
	b.emitMovX64(7, 13)
	b.emitStreamSyscall(3, 0) // close pidfd
	b.emitBytes(0x45, 0x85, 0xFF)
	b.emitJeLabel(".process_linux_wait_inline")

	b.emitBytes(0x48, 0x8D, 0x3C, 0x24, 0x31, 0xF6) // pthread_create(&thread, NULL, reaper, pid)
	b.emitLeaRDXLabel("__joss_linux_reap_child")
	b.emitMovX64(1, 12)
	b.emitPlatformImportCall("c", "pthread_create")
	b.emitBytes(0x85, 0xC0)
	b.emitJneLabel(".process_linux_wait_inline")
	b.emitBytes(0x48, 0x8B, 0x3C, 0x24)
	b.emitPlatformImportCall("c", "pthread_detach")
	b.emitBytes(0xB8, 1, 0, 0, 0)
	b.emitJmpLabel(".process_linux_wait_return")
	b.defineLabel(".process_linux_close_pidfd")
	b.emitMovX64(7, 13)
	b.emitStreamSyscall(3, 0)
	b.defineLabel(".process_linux_wait_inline")
	b.emitBytes(0x31, 0xC0)
	b.defineLabel(".process_linux_wait_return")
	b.emitBytes(0x48, 0x83, 0xC4, 48, 0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E, 0x5B, 0xC3)

	b.defineLabel("__joss_linux_reap_child") // rdi = child PID
	b.emitBytes(0x31, 0xF6, 0x31, 0xD2, 0x45, 0x31, 0xD2)
	b.defineLabel(".process_linux_reap")
	b.emitStreamSyscall(61, 0) // wait4(pid, NULL, 0, NULL)
	b.emitBytes(0x48, 0x83, 0xF8, 256-linuxInterrupted)
	b.emitJeLabel(".process_linux_reap")
	b.emitBytes(0x31, 0xC0, 0xC3)
	b.emitLinuxIOPoll()
}

func (b *ARM64Builder) emitLinuxCancellableProcessWait() {
	const pollfds = 64
	registers := [...]uint32{regX19, regX20, regX21, regX22, regX23}
	b.defineLabel("__joss_linux_wait_process") // x0 = positive child PID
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
	b.emitLdr(regX3, regX23, futureCancelOffset)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_process_linux_already_cancelled")
	b.emitAddImm(regX3, regX21, 1)
	b.emitStr(regX3, regX23, futureIOEvent)
	b.emitInst(0x889FFC3F)
	b.emitLoadImm64(regX3, 1<<32) // POLLIN
	b.emitInst(0xAA140064)        // orr x4,x3,x20
	b.emitStr(regX4, regSP, pollfds)
	b.emitInst(0xAA150064) // orr x4,x3,x21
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
	b.emitInst(0xD370FC63) // lsr x3,x3,#48
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_process_linux_unregister")
	b.emitLdr(regX3, regSP, pollfds+8)
	b.emitInst(0xD370FC63) // lsr x3,x3,#48
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, ".arm_process_linux_unregister")
	b.emitLoadImm64(regX22, 1)
	b.defineLabel(".arm_process_linux_unregister")
	b.emitFutureCancelLock(".arm_process_linux_unlink")
	b.emitStr(regXZR, regX23, futureIOEvent)
	b.emitBranch(".arm_process_linux_close_event")
	b.defineLabel(".arm_process_linux_already_cancelled")
	b.emitLoadImm64(regX22, 1)
	b.defineLabel(".arm_process_linux_close_event")
	b.emitInst(0x889FFC3F)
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
