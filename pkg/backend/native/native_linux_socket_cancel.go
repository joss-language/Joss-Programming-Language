package native

const (
	linuxEventFDFlags = 0x80800 // EFD_CLOEXEC | EFD_NONBLOCK
	linuxInterrupted  = 4
	linuxWouldBlock   = 11
)

// A worker registers fd+1 under the same lock as cancel. The cancellation
// path signals the event, and the worker unlinks it before closing it. The
// socket remains open, with its blocking mode and unread data intact.
func (b *MachineCodeBuilder) emitLinuxIOCancelSignal() {
	b.defineLabel("__joss_cancel_socket_io") // rax = event fd+1, lock held
	b.emitX64Register("Push", x64RDI, x64RSI)
	b.emitX64Form("SubtractSmall", x64RSP, 8)
	b.emitX64Form("AddressOf32Offset8", x64RDI, x64RAX, 255)
	b.emitX64Form("Write64MemoryStack", x64RSP, 1)
	b.emitX64Form("Mov", x64RSI, x64RSP)
	b.emitX64MoveInt(x64RDX, 8)
	b.defineLabel(".cancel_io_write")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Syscall") // write
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(256-linuxInterrupted))
	b.emitJeLabel(".cancel_io_write")
	b.emitX64Form("AddSmall", x64RSP, 8)
	b.emitX64Register("Pop", x64RSI, x64RDI)
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitJmpLabel(".future_cancel_release")
}

func (b *ARM64Builder) emitLinuxIOCancelSignal() {
	b.defineLabel("__joss_cancel_socket_io") // x3 = event fd+1, lock held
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
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // stlr wzr,[x1]
	b.emitMovReg(regX0, regXZR)
	b.emitEpilog(32)
}

func (b *MachineCodeBuilder) emitLinuxIOPoll() {
	if _, emitted := b.labels["__joss_io_poll"]; emitted {
		return
	}
	b.defineLabel("__joss_socket_poll_once")
	b.emitNativeWaitSafepoint("__joss_io_poll", "__joss_io_poll_platform")
	b.emitMovX64(7, 1)
	b.emitX64MoveInt(x64RSI, 2)
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitX64Pair32("Xor32", x64R10, x64R10)
	b.emitX64Pair32("Xor32", x64R8, x64R8)
	b.emitX64MoveInt(x64RAX, 271)
	b.emitX64Form("Syscall")
	b.emitX64Form("Return") // ppoll (271)
}

func (b *ARM64Builder) emitLinuxIOPoll() {
	if _, emitted := b.labels["__joss_io_poll"]; emitted {
		return
	}
	b.defineLabel("__joss_socket_poll_once")
	b.emitNativeWaitSafepoint("__joss_io_poll", "__joss_io_poll_platform")
	b.emitLoadImm64(regX1, 2)
	for _, reg := range []uint32{regX2, regX3, regX4} {
		b.emitMovReg(reg, regXZR)
	}
	b.emitLoadImm64(regX8, 73) // ppoll
	b.emitSyscall()
	b.emitRet(regX30)
}
