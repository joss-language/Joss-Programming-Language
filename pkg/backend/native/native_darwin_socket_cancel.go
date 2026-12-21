package native

const (
	darwinMsgDontWait = 0x80
	darwinInterrupted = 4
	darwinWouldBlock  = 35
	darwinInProgress  = 36
)

// A worker registers pipeWriteFd+1 under the same lock as cancel. The
// cancellation path writes one byte to wake poll(), and the worker unlinks
// futureIOEvent before closing both pipe descriptors.
func (b *MachineCodeBuilder) emitDarwinIOCancelSignal() {
	b.defineLabel("__joss_cancel_socket_io") // rax = write_fd + 1, lock held
	if usesDarwinFileAIO(b.target, b.prog) {
		b.emitX64Form("BitTest", x64RAX, 62) // bt rax,62 (tagged file AIO)
		b.emitJbLabel("__joss_darwin_cancel_file_io")
	}
	b.emitX64Register("Push", x64RDI, x64RSI)
	b.emitX64Form("SubtractSmall", x64RSP, 24)
	b.emitX64Form("AddressOf32Offset8", x64RDI, x64RAX, 255) // edi = write_fd
	b.emitX64Form("WriteRegister32StackOffset8", x64RDI, x64RSP, 16)
	b.emitX64Form("WriteOctet32MemoryStackOffset8", x64RSP, 8, 1) // 1-byte wakeup payload
	b.defineLabel(".darwin_cancel_io_write")
	b.emitX64Form("ReadRegister32StackOffset8", x64RDI, x64RSP, 16) // rdi = write_fd
	b.emitX64Memory("Address", x64RSI, x64RSP, 8)
	b.emitX64MoveInt(x64RDX, 1) // rdx = 1
	b.emitPlatformImportCall("c", "write")
	b.emitX64Form("Compare64Imm8", x64RAX, 255) // cmp rax, -1
	b.emitJneLabel(".darwin_cancel_io_done")
	b.emitPlatformImportCall("c", "__error")
	b.emitX64Form("CompareMemory", x64RAX, uint32(darwinInterrupted))
	b.emitJeLabel(".darwin_cancel_io_write")
	b.defineLabel(".darwin_cancel_io_done")
	b.emitX64Form("AddSmall", x64RSP, 24)
	b.emitX64Register("Pop", x64RSI, x64RDI)
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitJmpLabel(".future_cancel_release")
}

func (b *ARM64Builder) emitDarwinIOCancelSignal() {
	b.defineLabel("__joss_cancel_socket_io") // x3 = write_fd + 1, lock held
	if usesDarwinFileAIO(b.target, b.prog) {
		b.registers.write(&b.text, "arm64.AndMask4000000000000000", regX0, regX3) // and x0,x3,#(1<<62)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, "__joss_darwin_cancel_file_io")
	}
	b.emitProlog(32)
	b.emitSubImm(regX0, regX3, 1)
	b.emitStr(regX0, regSP, 16)
	b.emitLoadImm64(regX2, 1)
	b.emitStr(regX2, regSP, 24)
	b.defineLabel(".arm_darwin_cancel_io_write")
	b.emitLdr(regX0, regSP, 16)
	b.emitAddImm(regX1, regSP, 24)
	b.emitLoadImm64(regX2, 1)
	b.emitDynamicImportCall("c", "write")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condGE, ".arm_darwin_cancel_io_done")
	b.emitDynamicImportCall("c", "__error")
	b.registers.write(&b.text, "arm64.LdrW", regX0, regX0, 0) // ldr w0, [x0]
	b.emitCmpImm(regX0, darwinInterrupted)
	b.emitBranchCond(condEQ, ".arm_darwin_cancel_io_write")
	b.defineLabel(".arm_darwin_cancel_io_done")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // stlr wzr,[x1]
	b.emitMovReg(regX0, regXZR)
	b.emitEpilog(32)
}

func (b *MachineCodeBuilder) emitDarwinSocketTransferPrimitives() {
	b.defineLabel("__joss_socket_event_pair")
	b.emitX64Register("Push", x64RDI, x64RSI)
	b.emitX64Form("SubtractSmall", x64RSP, 8)
	b.emitX64Form("Mov", x64RDI, x64RCX)
	b.emitPlatformImportCall("c", "pipe")
	b.emitX64Form("SignExtend32", x64RAX, x64RAX)
	b.emitX64Form("AddSmall", x64RSP, 8)
	b.emitX64Register("Pop", x64RSI, x64RDI)
	b.emitX64Form("Return")

	// Internal RCX/RDX/R8 -> Darwin RDI/RSI/RDX. Keep flags local to each call.
	for _, symbol := range []string{"recvfrom", "send"} {
		if symbol == "recvfrom" {
			b.defineLabel("__joss_socket_recv_once")
		} else {
			b.defineLabel("__joss_darwin_send_raw")
		}
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Form("SubtractSmall", x64RSP, 8)
		b.emitMovX64(7, 1)
		b.emitMovX64(6, 2)
		b.emitMovX64(2, 8)
		b.emitX64MoveInt(x64RCX, darwinMsgDontWait)
		if symbol == "recvfrom" {
			b.emitX64Pair32("Xor32", x64R8, x64R8)
			b.emitX64Pair32("Xor32", x64R9, x64R9)
		}
		b.emitPlatformImportCall("c", symbol)
		if symbol == "recvfrom" {
			b.emitJmpLabel(".darwin_transfer_result")
		}
	}
	b.defineLabel(".darwin_transfer_result")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJgeLabel(".darwin_transfer_ret")
	b.emitPlatformImportCall("c", "__error")
	b.emitX64Form("ReadRegister32", x64RAX, x64RAX)
	b.emitX64Form("Negate", x64RAX)
	b.defineLabel(".darwin_transfer_ret")
	b.emitX64Form("AddSmall", x64RSP, 8)
	b.emitX64Register("Pop", x64RSI, x64RDI)
	b.emitX64Form("Return")

	b.emitDarwinSocketPoll()
}

func (b *MachineCodeBuilder) emitDarwinSocketPoll() {
	b.emitNativeWaitSafepoint("__joss_socket_poll_once", "__joss_io_poll_platform")
	b.emitX64Register("Push", x64RDI, x64RSI)
	b.emitX64Form("SubtractSmall", x64RSP, 8)
	b.emitMovX64(7, 1) // rdi = pollfds
	b.emitX64MoveInt(x64RSI, 2)
	b.emitX64MoveInt(x64RDX, 0xffffffff)
	b.emitPlatformImportCall("c", "poll")
	// Capture errno before the safepoint exit can overwrite it.
	b.emitX64Form("SignExtend32", x64RAX, x64RAX)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJgeLabel(".darwin_poll_once_ret")
	b.emitPlatformImportCall("c", "__error")
	b.emitX64Form("ReadRegister32", x64RAX, x64RAX)
	b.emitX64Form("Negate", x64RAX)
	b.defineLabel(".darwin_poll_once_ret")
	b.emitX64Form("AddSmall", x64RSP, 8)
	b.emitX64Register("Pop", x64RSI, x64RDI)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitDarwinSocketTransferPrimitives() {
	b.defineLabel("__joss_socket_event_pair")
	b.emitProlog(16)
	b.emitDynamicImportCall("c", "pipe")
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
	b.emitEpilog(16)

	for _, symbol := range []string{"recvfrom", "send"} {
		if symbol == "recvfrom" {
			b.defineLabel("__joss_socket_recv_once")
		} else {
			b.defineLabel("__joss_darwin_send_raw")
		}
		b.emitProlog(16)
		b.emitLoadImm64(regX3, darwinMsgDontWait)
		if symbol == "recvfrom" {
			b.emitMovReg(regX4, regXZR)
			b.emitMovReg(regX5, regXZR)
		}
		b.emitDynamicImportCall("c", symbol)
		if symbol == "recvfrom" {
			b.emitBranch(".arm_darwin_transfer_result")
		}
	}
	b.defineLabel(".arm_darwin_transfer_result")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condGE, ".arm_darwin_transfer_ret")
	b.emitDynamicImportCall("c", "__error")
	b.registers.write(&b.text, "arm64.LdrW", regX0, regX0, 0)
	b.emitSub(regX0, regXZR, regX0)
	b.defineLabel(".arm_darwin_transfer_ret")
	b.emitEpilog(16)

	b.emitDarwinSocketPoll()
}

func (b *ARM64Builder) emitDarwinSocketPoll() {
	b.emitNativeWaitSafepoint("__joss_socket_poll_once", "__joss_io_poll_platform")
	b.emitProlog(16)
	b.emitLoadImm64(regX1, 2)
	b.emitLoadImm64(regX2, ^uint64(0))
	b.emitDynamicImportCall("c", "poll")
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condGE, ".arm_darwin_poll_once_ret")
	b.emitDynamicImportCall("c", "__error")
	b.registers.write(&b.text, "arm64.LdrW", regX0, regX0, 0)
	b.emitSub(regX0, regXZR, regX0)
	b.defineLabel(".arm_darwin_poll_once_ret")
	b.emitEpilog(16)
}

func (b *MachineCodeBuilder) emitDarwinSocketModeOps() {
	b.defineLabel("__joss_socket_fcntl")
	b.emitX64Register("Push", x64RSI, x64RDI)
	b.emitX64Form("SubtractSmall", x64RSP, 8)
	b.emitMovX64(7, 1)
	b.emitMovX64(6, 2)
	b.emitMovX64(2, 8)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX) // no vector arguments to variadic fcntl
	b.emitPlatformImportCall("c", "fcntl")
	b.emitJmpLabel(".darwin_socket_int_result")

	b.defineLabel("__joss_socket_connect_once")
	b.emitX64Register("Push", x64RSI, x64RDI)
	b.emitX64Form("SubtractSmall", x64RSP, 8)
	b.emitMovX64(7, 1)
	b.emitMovX64(6, 2)
	b.emitMovX64(2, 8)
	// Darwin returns errno in RAX with carry set. The Joss wait policy
	// consumes negative errno, including EINTR and EINPROGRESS.
	b.emitSocketSyscall(42, 98)
	b.emitX64Form("Syscall")
	b.emitJaeLabel(".darwin_socket_int_ret")
	b.emitX64Form("Negate", x64RAX)
	b.emitJmpLabel(".darwin_socket_int_ret")

	b.defineLabel("__joss_socket_error")
	b.emitX64Register("Push", x64RSI, x64RDI)
	b.emitX64Form("SubtractSmall", x64RSP, 8)
	b.emitMovX64(7, 1)               // fd
	b.emitMovX64(1, 2)               // optval; optlen already in R8
	b.emitX64MoveInt(x64RSI, 0xffff) // SOL_SOCKET
	b.emitX64MoveInt(x64RDX, 0x1007) // SO_ERROR
	b.emitPlatformImportCall("c", "getsockopt")
	b.emitX64Form("SignExtend32", x64RAX, x64RAX)
	b.emitJmpLabel(".darwin_socket_int_ret")

	b.defineLabel("__joss_socket_accept_once")
	b.emitX64Register("Push", x64RSI, x64RDI)
	b.emitX64Form("SubtractSmall", x64RSP, 8)
	b.emitMovX64(7, 1)
	b.emitX64Pair32("Xor32", x64RSI, x64RSI)
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitPlatformImportCall("c", "accept")
	b.defineLabel(".darwin_socket_int_result")
	b.emitX64Form("SignExtend32", x64RAX, x64RAX)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJgeLabel(".darwin_socket_int_ret")
	b.emitPlatformImportCall("c", "__error")
	b.emitX64Form("ReadRegister32", x64RAX, x64RAX)
	b.emitX64Form("Negate", x64RAX)
	b.defineLabel(".darwin_socket_int_ret")
	b.emitX64Form("AddSmall", x64RSP, 8)
	b.emitX64Register("Pop", x64RDI, x64RSI)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitDarwinSocketModeOps() {
	b.defineLabel("__joss_socket_fcntl")
	b.emitProlog(16)
	// Darwin passes the first variadic argument at SP, below saved FP/LR.
	b.emitSubImm(regSP, regSP, 16)
	b.emitStr(regX2, regSP, 0)
	b.emitDynamicImportCall("c", "fcntl")
	b.emitAddImm(regSP, regSP, 16)
	b.emitBranch(".arm_darwin_socket_int_result")

	b.defineLabel("__joss_socket_connect_once")
	b.emitProlog(16)
	b.emitDynamicImportCall("c", "connect")
	b.emitBranch(".arm_darwin_socket_int_result")

	b.defineLabel("__joss_socket_error")
	b.emitProlog(16)
	b.emitMovReg(regX3, regX1)     // optval
	b.emitMovReg(regX4, regX2)     // optlen
	b.emitLoadImm64(regX1, 0xffff) // SOL_SOCKET
	b.emitLoadImm64(regX2, 0x1007) // SO_ERROR
	b.emitDynamicImportCall("c", "getsockopt")
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
	b.emitEpilog(16)

	b.defineLabel("__joss_socket_accept_once")
	b.emitProlog(16)
	b.emitMovReg(regX1, regXZR)
	b.emitMovReg(regX2, regXZR)
	b.emitDynamicImportCall("c", "accept")
	b.defineLabel(".arm_darwin_socket_int_result")
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condGE, ".arm_darwin_socket_int_ret")
	b.emitDynamicImportCall("c", "__error")
	b.registers.write(&b.text, "arm64.LdrW", regX0, regX0, 0)
	b.emitSub(regX0, regXZR, regX0)
	b.defineLabel(".arm_darwin_socket_int_ret")
	b.emitEpilog(16)
}
