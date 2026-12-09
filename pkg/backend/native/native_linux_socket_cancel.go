package native

const (
	linuxEventFDFlags  = 0x80800 // EFD_CLOEXEC | EFD_NONBLOCK
	linuxMsgDontWait   = 0x40
	linuxInterrupted   = 4
	linuxWouldBlock    = 11
	linuxCancelled     = 125
	ioEventUnavailable = "unable to allocate a socket cancellation event"
)

// A worker registers fd+1 under the same lock as cancel. The cancellation
// path signals the event, and the worker unlinks it before closing it. The
// socket remains open, with its blocking mode and unread data intact.
func (b *MachineCodeBuilder) emitLinuxIOCancelSignal() {
	b.defineLabel("__joss_cancel_linux_io") // rax = event fd+1, lock held
	b.emitBytes(0x57, 0x56, 0x48, 0x83, 0xEC, 8)
	b.emitBytes(0x8D, 0x78, 0xFF, 0x48, 0xC7, 0x04, 0x24, 1, 0, 0, 0)
	b.emitBytes(0x48, 0x89, 0xE6, 0xBA, 8, 0, 0, 0)
	b.defineLabel(".cancel_io_write")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0x0F, 0x05) // write
	b.emitBytes(0x48, 0x83, 0xF8, 256-linuxInterrupted)
	b.emitJeLabel(".cancel_io_write")
	b.emitBytes(0x48, 0x83, 0xC4, 8, 0x5E, 0x5F)
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitJmpLabel(".future_cancel_release")
}

func (b *ARM64Builder) emitLinuxIOCancelSignal() {
	b.defineLabel("__joss_cancel_linux_io") // x3 = event fd+1, lock held
	b.emitProlog(32)
	b.emitSubImm(regX0, regX3, 1)
	b.emitStr(regX0, regSP, 16)
	b.emitLoadImm64(regX2, 1)
	b.emitStr(regX2, regSP, 24)
	b.emitAddImm(regX1, regSP, 24)
	b.emitLoadImm64(regX2, 8)
	b.defineLabel(".arm_cancel_io_write")
	b.emitLdr(regX0, regSP, 16)
	b.emitLoadImm64(regX8, 64) // write
	b.emitSyscall()
	b.emitLoadImm64(regX3, ^uint64(linuxInterrupted-1))
	b.emitCmp(regX0, regX3)
	b.emitBranchCond(condEQ, ".arm_cancel_io_write")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitInst(0x889FFC3F) // stlr wzr,[x1]
	b.emitMovReg(regX0, regXZR)
	b.emitEpilog(32)
}

func (b *MachineCodeBuilder) emitLinuxCancellableSocketRead() {
	const pollfds = 32
	b.defineLabel("__joss_socket_read_cancellable")
	b.emitBytes(0x53, 0x56, 0x57, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57)
	b.emitBytes(0x48, 0x83, 0xEC, 48)
	b.emitMovX64(12, 1) // socket
	b.emitMovX64(13, 2) // buffer
	b.emitMovX64(14, 8) // size
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".io_read_entry")
	b.emitMovX64(3, 0) // Future
	b.emitCallLabel("fn_check_cancellation")
	b.emitBytes(0x31, 0xFF, 0xBE)
	b.emitU32(linuxEventFDFlags)
	b.emitBytes(0xB8, 34, 1, 0, 0, 0x0F, 0x05) // eventfd2 (290)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJlLabel(".io_read_no_event")
	b.emitMovX64(15, 0)
	b.emitFutureCancelLock(".io_read_register")
	b.emitBytes(0x83, 0x7B, futureCancelOffset, 0)
	b.emitJneLabel(".io_read_already_cancelled")
	b.emitBytes(0x49, 0x8D, 0x47, 1, 0x48, 0x89, 0x43, futureIOEvent)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0) // unlock
	b.emitBytes(0x44, 0x89, 0x64, 0x24, pollfds, 0x44, 0x89, 0x7C, 0x24, pollfds+8)
	b.emitBytes(0xC7, 0x44, 0x24, pollfds+4, 1, 0, 0, 0, 0xC7, 0x44, 0x24, pollfds+12, 1, 0, 0, 0) // POLLIN
	b.defineLabel(".io_read_poll")
	b.emitBytes(0x48, 0x8D, 0x4C, 0x24, pollfds)
	b.emitCallLabel("__joss_io_poll")
	b.emitBytes(0x48, 0x83, 0xF8, 256-linuxInterrupted)
	b.emitJeLabel(".io_read_poll")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJlLabel(".io_read_result")
	b.emitBytes(0x66, 0x83, 0x7C, 0x24, pollfds+14, 0)
	b.emitJneLabel(".io_read_interrupted")
	b.emitMovX64(7, 12)
	b.emitMovX64(6, 13)
	b.emitMovX64(2, 14)
	b.emitBytes(0x41, 0xBA, linuxMsgDontWait, 0, 0, 0, 0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9)
	b.emitBytes(0xB8, 45, 0, 0, 0, 0x0F, 0x05) // recvfrom
	b.emitBytes(0x48, 0x83, 0xF8, 256-linuxWouldBlock)
	b.emitJeLabel(".io_read_poll")
	b.emitBytes(0x48, 0x83, 0xF8, 256-linuxInterrupted)
	b.emitJeLabel(".io_read_poll")
	b.emitJmpLabel(".io_read_result")
	b.defineLabel(".io_read_already_cancelled")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.defineLabel(".io_read_interrupted")
	b.emitBytes(0x48, 0xC7, 0xC0)
	b.emitU32(^uint32(linuxCancelled - 1))
	b.defineLabel(".io_read_result")
	b.emitMovX64(12, 0)
	b.emitFutureCancelLock(".io_read_unregister")
	b.emitBytes(0x48, 0xC7, 0x43, futureIOEvent, 0, 0, 0, 0)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.emitMovX64(7, 15)
	b.emitBytes(0xB8, 3, 0, 0, 0, 0x0F, 0x05) // close
	b.emitBytes(0x49, 0x83, 0xFC, 256-linuxCancelled)
	b.emitJneLabel(".io_read_return")
	b.emitCallLabel("fn_check_cancellation")
	b.defineLabel(".io_read_return")
	b.emitMovX64(0, 12)
	b.emitLinuxSocketReadEpilog()
	b.emitBytes(0xC3)
	b.defineLabel(".io_read_entry")
	b.emitMovX64(1, 12)
	b.emitMovX64(2, 13)
	b.emitMovX64(8, 14)
	b.emitLinuxSocketReadEpilog()
	b.emitJmpLabel("__joss_socket_wait_read")
	b.defineLabel(".io_read_no_event")
	b.emitLeaRCXString(ioEventUnavailable)
	b.emitCallLabel("__joss_rt_throw")

	b.emitNativeWaitSafepoint("__joss_io_poll", "__joss_io_poll_platform")
	b.emitMovX64(7, 1)
	b.emitBytes(0xBE, 2, 0, 0, 0, 0x31, 0xD2, 0x45, 0x31, 0xD2, 0x45, 0x31, 0xC0)
	b.emitBytes(0xB8, 15, 1, 0, 0, 0x0F, 0x05, 0xC3) // ppoll (271)
}

func (b *MachineCodeBuilder) emitLinuxSocketReadEpilog() {
	b.emitBytes(0x48, 0x83, 0xC4, 48, 0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E, 0x5B)
}

func (b *ARM64Builder) emitLinuxCancellableSocketRead() {
	const pollfds = 64
	registers := [...]uint32{regX19, regX20, regX21, regX22, regX23}
	restore := func() {
		for i, reg := range registers {
			b.emitLdr(reg, regSP, uint32(16+i*8))
		}
	}
	b.defineLabel("__joss_socket_read_cancellable")
	b.emitProlog(80)
	for i, reg := range registers {
		b.emitStr(reg, regSP, uint32(16+i*8))
	}
	b.emitMovReg(regX19, regX0) // socket
	b.emitMovReg(regX20, regX1) // buffer
	b.emitMovReg(regX21, regX2) // size
	b.emitLoadDataAddr(regX0, dataOffGCWorkerFuture)
	b.emitLdr(regX23, regX0, 0)
	b.emitCmp(regX23, regXZR)
	b.emitBranchCond(condEQ, ".arm_io_read_entry")
	b.emitCall("fn_check_cancellation")
	b.emitMovReg(regX0, regXZR)
	b.emitLoadImm64(regX1, linuxEventFDFlags)
	b.emitLoadImm64(regX8, 19) // eventfd2
	b.emitSyscall()
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLT, ".arm_io_read_no_event")
	b.emitMovReg(regX22, regX0)
	b.emitFutureCancelLock(".arm_io_read_register")
	b.emitLdr(regX3, regX23, futureCancelOffset)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_io_read_already_cancelled")
	b.emitAddImm(regX3, regX22, 1)
	b.emitStr(regX3, regX23, futureIOEvent)
	b.emitInst(0x889FFC3F)        // stlr wzr,[x1]
	b.emitLoadImm64(regX3, 1<<32) // POLLIN in upper half of pollfd
	b.emitInst(0xAA130064)        // orr x4,x3,x19
	b.emitStr(regX4, regSP, pollfds)
	b.emitInst(0xAA160064) // orr x4,x3,x22
	b.emitStr(regX4, regSP, pollfds+8)
	b.defineLabel(".arm_io_read_poll")
	b.emitAddImm(regX0, regSP, pollfds)
	b.emitCall("__joss_io_poll")
	b.emitLoadImm64(regX3, ^uint64(linuxInterrupted-1))
	b.emitCmp(regX0, regX3)
	b.emitBranchCond(condEQ, ".arm_io_read_poll")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLT, ".arm_io_read_result")
	b.emitLdr(regX3, regSP, pollfds+8)
	b.emitInst(0xD370FC63) // lsr x3,x3,#48 (revents)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_io_read_interrupted")
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX20)
	b.emitMovReg(regX2, regX21)
	b.emitLoadImm64(regX3, linuxMsgDontWait)
	b.emitMovReg(regX4, regXZR)
	b.emitMovReg(regX5, regXZR)
	b.emitLoadImm64(regX8, 207) // recvfrom
	b.emitSyscall()
	for _, errno := range []uint64{linuxWouldBlock, linuxInterrupted} {
		b.emitLoadImm64(regX3, ^(errno - 1))
		b.emitCmp(regX0, regX3)
		b.emitBranchCond(condEQ, ".arm_io_read_poll")
	}
	b.emitBranch(".arm_io_read_result")
	b.defineLabel(".arm_io_read_already_cancelled")
	b.emitInst(0x889FFC3F) // stlr wzr,[x1]
	b.defineLabel(".arm_io_read_interrupted")
	b.emitLoadImm64(regX0, ^uint64(linuxCancelled-1))
	b.defineLabel(".arm_io_read_result")
	b.emitMovReg(regX19, regX0)
	b.emitFutureCancelLock(".arm_io_read_unregister")
	b.emitStr(regXZR, regX23, futureIOEvent)
	b.emitInst(0x889FFC3F) // stlr wzr,[x1]
	b.emitMovReg(regX0, regX22)
	b.emitLoadImm64(regX8, 57) // close
	b.emitSyscall()
	b.emitLoadImm64(regX3, ^uint64(linuxCancelled-1))
	b.emitCmp(regX19, regX3)
	b.emitBranchCond(condNE, ".arm_io_read_return")
	b.emitCall("fn_check_cancellation")
	b.defineLabel(".arm_io_read_return")
	b.emitMovReg(regX0, regX19)
	restore()
	b.emitEpilog(80)
	b.defineLabel(".arm_io_read_entry")
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX20)
	b.emitMovReg(regX2, regX21)
	restore()
	// Restore the caller's stack and link register before tail-calling read.
	b.emitInst(0xA8C57BFD) // ldp x29,x30,[sp],#80
	b.emitBranch("__joss_socket_wait_read")
	b.defineLabel(".arm_io_read_no_event")
	b.emitLoadStringAddr(regX0, ioEventUnavailable)
	b.emitCall("__joss_rt_throw")

	b.emitNativeWaitSafepoint("__joss_io_poll", "__joss_io_poll_platform")
	b.emitLoadImm64(regX1, 2)
	for _, reg := range []uint32{regX2, regX3, regX4} {
		b.emitMovReg(reg, regXZR)
	}
	b.emitLoadImm64(regX8, 73) // ppoll
	b.emitSyscall()
	b.emitRet(regX30)
}
