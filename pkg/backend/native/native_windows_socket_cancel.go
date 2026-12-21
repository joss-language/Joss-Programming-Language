package native

const (
	winReadSocket     = 0
	winReadOverlapped = 8
	winReadEvent      = winReadOverlapped + 24
	winReadBuffer     = 40
	winReadBufferPtr  = winReadBuffer + 8
	winReadFlags      = 56
	winReadCount      = winReadFlags + 4
	winReadBytes      = 64

	winIOPending = 997
	winIOAborted = 995
)

// Submission and publication share the cancellation lock. This prevents a
// cancel between publishing the record and initiating the WinSock operation.
// The worker waits for completion before unlinking the record, closing the
// event and returning the buffer to its caller.
func (b *MachineCodeBuilder) emitWindowsIOCancelSignal() {
	b.defineLabel("__joss_cancel_socket_io") // rax = operation record or handle|1, lock held
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitX64Form("TestAL", 1) // test al, 1
	b.emitJneLabel(".win_cancel_set_event")
	b.emitX64Memory("Load", x64RCX, x64RAX, int32(winReadSocket))
	b.emitX64Memory("Address", x64RDX, x64RAX, int32(winReadOverlapped))
	b.emitPlatformImportCall("kernel32.dll", "CancelIoEx")
	b.emitJmpLabel(".win_cancel_io_done")
	b.defineLabel(".win_cancel_set_event")
	b.emitX64Form("And64Imm8", x64RAX, 254) // and rax, -2
	b.emitX64Form("Mov", x64RCX, x64RAX)    // mov rcx, rax
	b.emitPlatformImportCall("kernel32.dll", "SetEvent")
	b.defineLabel(".win_cancel_io_done")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitJmpLabel(".future_cancel_release")
}

func (b *ARM64Builder) emitWindowsIOCancelSignal() {
	b.defineLabel("__joss_cancel_socket_io") // x3 = operation record or handle|1, lock held
	b.emitProlog(16)
	b.registers.write(&b.text, "arm64.TstMask0000000000000001", regX3) // tst x3, #1
	b.emitBranchCond(condNE, ".arm_win_cancel_set_event")
	b.emitLdr(regX0, regX3, winReadSocket)
	b.emitAddImm(regX1, regX3, winReadOverlapped)
	b.emitDynamicImportCall("kernel32.dll", "CancelIoEx")
	b.emitBranch(".arm_win_cancel_io_done")
	b.defineLabel(".arm_win_cancel_set_event")
	b.emitSubImm(regX0, regX3, 1)
	b.emitDynamicImportCall("kernel32.dll", "SetEvent")
	b.defineLabel(".arm_win_cancel_io_done")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // stlr wzr,[x1]
	b.emitMovReg(regX0, regXZR)
	b.emitEpilog(16)
}

func (b *MachineCodeBuilder) emitWindowsCancellableSocketRead() {
	b.defineLabel("__joss_socket_read_cancellable")
	b.emitX64Form("SubtractSmall", x64RSP, 40+winReadBytes)
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Memory("Store", x64RAX, x64RSP, 32)
	b.emitX64Memory("Address", x64R9, x64RSP, 32)
	b.emitCallLabel("fn___joss_win_socket_read")
	b.emitX64Form("AddSmall", x64RSP, 40+winReadBytes)
	b.emitX64Form("Return")

	b.defineLabel("__joss_win_socket_submit")
	b.emitX64Register("Push", x64RBX, x64R12, x64R15)
	b.emitX64Form("SubtractSmall", x64RSP, 64)
	b.emitX64Form("Mov", x64RBX, x64RCX)
	b.emitX64Form("Mov", x64R15, x64RDX)
	b.emitX64Memory("Load", x64R12, x64R15, int32(winReadSocket))
	b.emitFutureCancelLock(".win_io_submit")
	b.emitX64Form("CompareAt", x64RBX, uint32(futureCancelOffset), 0)
	b.emitJneLabel(".win_io_read_cancel_before_submit")
	b.emitX64Memory("Address", x64RAX, x64R15, int32(winReadFlags))
	b.emitX64Memory("Store", x64RAX, x64RSP, 32)
	b.emitX64Memory("Address", x64RAX, x64R15, int32(winReadOverlapped))
	b.emitX64Memory("Store", x64RAX, x64RSP, 40)
	b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 48)
	b.emitX64Form("Word32", 0) // no completion routine
	b.emitMovX64(1, 12)
	b.emitX64Memory("Address", x64RDX, x64R15, int32(winReadBuffer))
	b.emitX64MoveInt(x64R8, 1)
	b.emitX64Pair32("Xor32", x64R9, x64R9)
	b.emitPlatformImportCall("ws2_32.dll", "WSARecv")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".win_io_read_submitted")
	b.emitPlatformImportCall("ws2_32.dll", "WSAGetLastError")
	b.emitX64Form("CompareAccumulator32", winIOPending)
	b.emitJneLabel(".win_io_read_submit_failed")
	b.defineLabel(".win_io_read_submitted")
	// Publish only a submitted OVERLAPPED. The precheck and WSARecv share this lock.
	b.emitMovX64(0, 15)
	b.emitIOWaitUpdate("")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitJmpLabel(".win_io_read_finish")
	b.defineLabel(".win_io_read_submit_failed")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Set64", x64RAX, 0xffffffff)
	b.emitJmpLabel(".win_io_read_finish")
	b.defineLabel(".win_io_read_cancel_before_submit")
	b.emitX64Form("Set64", x64RAX, ^uint32(winIOAborted-1))
	b.defineLabel(".win_io_read_finish")
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Form("AddSmall", x64RSP, 64)
	b.emitX64Register("Pop", x64R15, x64R12, x64RBX)
	b.emitX64Form("Return")

	b.emitNativeWaitSafepoint("__joss_wait_windows_read", "__joss_wait_windows_read_platform")
	b.emitX64Register("Push", x64RBX)
	b.emitX64Form("SubtractSmall", x64RSP, 48)
	b.emitMovX64(3, 1)
	b.emitX64Memory("Load", x64RCX, x64RBX, 0)
	b.emitX64Memory("Address", x64RDX, x64RBX, int32(winReadOverlapped))
	b.emitX64Memory("Address", x64R8, x64RBX, int32(winReadCount))
	b.emitX64MoveInt(x64R9, 1)
	b.emitX64Memory("Address", x64RAX, x64RBX, int32(winReadFlags))
	b.emitX64Memory("Store", x64RAX, x64RSP, 32)
	b.emitPlatformImportCall("ws2_32.dll", "WSAGetOverlappedResult")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".win_io_read_error")
	b.emitX64Form("ReadRegister32Offset8", x64RAX, x64RBX, uint32(winReadCount))
	b.emitJmpLabel(".win_io_wait_return")
	b.defineLabel(".win_io_read_error")
	b.emitPlatformImportCall("ws2_32.dll", "WSAGetLastError")
	b.emitX64Form("CompareAccumulator32", winIOAborted)
	b.emitJeLabel(".win_io_wait_negate")
	b.emitX64MoveInt(x64RAX, 1)
	b.defineLabel(".win_io_wait_negate")
	b.emitX64Form("Negate", x64RAX)
	b.defineLabel(".win_io_wait_return")
	b.emitX64Form("AddSmall", x64RSP, 48)
	b.emitX64Register("Pop", x64RBX)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitWindowsCancellableSocketRead() {
	b.defineLabel("__joss_socket_read_cancellable")
	b.emitProlog(16 + winReadBytes)
	b.emitLoadDataAddr(regX3, dataOffGCWorkerFuture)
	b.emitLdr(regX3, regX3, 0)
	b.emitStr(regX3, regSP, 16)
	b.emitAddImm(regX3, regSP, 16)
	b.emitCall("fn___joss_win_socket_read")
	b.emitEpilog(16 + winReadBytes)

	b.defineLabel("__joss_win_socket_submit")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX22, regSP, 24)
	b.emitStr(regX23, regSP, 32)
	b.emitMovReg(regX23, regX0)
	b.emitMovReg(regX22, regX1)
	b.emitLdr(regX19, regX22, winReadSocket)
	b.emitFutureCancelLock(".arm_win_io_submit")
	b.emitLdr(regX3, regX23, futureCancelOffset)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_win_io_cancel_before_submit")
	b.emitMovReg(regX0, regX19)
	b.emitAddImm(regX1, regX22, winReadBuffer)
	b.emitLoadImm64(regX2, 1)
	b.emitMovReg(regX3, regXZR)
	b.emitAddImm(regX4, regX22, winReadFlags)
	b.emitAddImm(regX5, regX22, winReadOverlapped)
	b.emitMovReg(regX6, regXZR)
	b.emitDynamicImportCall("ws2_32.dll", "WSARecv")
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0) // sxtw x0,w0
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_io_submitted")
	b.emitDynamicImportCall("ws2_32.dll", "WSAGetLastError")
	b.emitCmpImm(regX0, winIOPending)
	b.emitBranchCond(condNE, ".arm_win_io_submit_failed")
	b.defineLabel(".arm_win_io_submitted")
	// The submission lock still excludes cancellation until publication.
	b.emitMovReg(regX3, regX22)
	b.emitIOWaitUpdate(regX23, "")
	b.emitMovReg(regX0, regXZR)
	b.emitBranch(".arm_win_io_read_finish")
	b.defineLabel(".arm_win_io_submit_failed")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitLoadImm64(regX0, ^uint64(0))
	b.emitBranch(".arm_win_io_read_finish")
	b.defineLabel(".arm_win_io_cancel_before_submit")
	b.emitLoadImm64(regX0, ^uint64(winIOAborted-1))
	b.defineLabel(".arm_win_io_read_finish")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX22, regSP, 24)
	b.emitLdr(regX23, regSP, 32)
	b.emitEpilog(48)

	b.emitNativeWaitSafepoint("__joss_wait_windows_read", "__joss_wait_windows_read_platform")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0)
	b.emitLdr(regX0, regX19, winReadSocket)
	b.emitAddImm(regX1, regX19, winReadOverlapped)
	b.emitAddImm(regX2, regX19, winReadCount)
	b.emitLoadImm64(regX3, 1)
	b.emitAddImm(regX4, regX19, winReadFlags)
	b.emitDynamicImportCall("ws2_32.dll", "WSAGetOverlappedResult")
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0) // sxtw x0,w0
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_io_read_error")
	b.registers.write(&b.text, "arm64.LdrW", regX0, regX19, 15) // ldr w0,[x19,#60]
	b.emitBranch(".arm_win_io_wait_return")
	b.defineLabel(".arm_win_io_read_error")
	b.emitDynamicImportCall("ws2_32.dll", "WSAGetLastError")
	b.emitCmpImm(regX0, winIOAborted)
	b.emitBranchCond(condEQ, ".arm_win_io_wait_aborted")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.emitBranch(".arm_win_io_wait_return")
	b.defineLabel(".arm_win_io_wait_aborted")
	b.emitLoadImm64(regX0, ^uint64(winIOAborted-1))
	b.defineLabel(".arm_win_io_wait_return")
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
}

func (b *MachineCodeBuilder) emitWindowsWaitMultiple() {
	if _, emitted := b.labels["__joss_win_wait_multiple"]; emitted {
		return
	}
	b.emitNativeWaitSafepoint("__joss_win_wait_multiple", "__joss_win_wait_multiple_platform")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitMovX64(2, 1) // rdx = handles
	b.emitX64MoveInt(x64RCX, 2)
	b.emitX64Pair32("Xor32", x64R8, x64R8)
	b.emitX64MoveInt(x64R9, 0xffffffff)
	b.emitPlatformImportCall("kernel32.dll", "WaitForMultipleObjects")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
}

func (b *MachineCodeBuilder) emitWindowsCancellableSocketOps() {
	b.emitWindowsWaitMultiple()
	b.emitWindowsTCPBridge()
	b.emitSocketWaitBridge(socketTLSCall)
}

func (b *ARM64Builder) emitWindowsWaitMultiple() {
	if _, emitted := b.labels["__joss_win_wait_multiple"]; emitted {
		return
	}
	b.emitNativeWaitSafepoint("__joss_win_wait_multiple", "__joss_win_wait_multiple_platform")
	b.emitProlog(16)
	b.emitMovReg(regX1, regX0)
	b.emitLoadImm64(regX0, 2)
	b.emitMovReg(regX2, regXZR)
	b.emitLoadImm64(regX3, 0xFFFFFFFF)
	b.emitDynamicImportCall("kernel32.dll", "WaitForMultipleObjects")
	b.emitEpilog(16)
}

func (b *ARM64Builder) emitWindowsCancellableSocketOps() {
	b.emitWindowsWaitMultiple()
	b.emitWindowsTCPBridge()
	b.emitSocketWaitBridge(socketTLSCall)
}

// The labels below translate the public socket ABI to one entry in std/net.
// The frame lends four aligned words to Joss. No handle outlives that call.
var windowsTCPOperations = [...]struct {
	entry string
	code  uint32
}{
	{"__joss_socket_accept_cancellable", 1},
	{"__joss_socket_connect_cancellable", 2},
	{"__joss_socket_send_cancellable", 3},
}

func (b *MachineCodeBuilder) emitWindowsTCPBridge() {
	for _, op := range windowsTCPOperations {
		b.defineLabel(op.entry)
		if op.code == 1 {
			b.emitX64Pair32("Xor32", x64RDX, x64RDX)
			b.emitX64Pair32("Xor32", x64R8, x64R8)
		}
		b.emitX64MoveInt(x64R9, op.code)
		b.emitJmpLabel(".win_tcp_dispatch")
	}
	b.defineLabel(".win_tcp_dispatch")
	b.emitX64Form("SubtractSmall", x64RSP, 72)
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Memory("Store", x64RAX, x64RSP, 64)
	b.emitX64Memory("Address", x64RAX, x64RSP, 40)
	b.emitX64Memory("Store", x64RAX, x64RSP, 32)
	b.emitCallLabel("fn___joss_win_socket_dispatch")
	b.emitX64Form("AddSmall", x64RSP, 72)
	b.emitX64Form("Return")

	b.emitSocketEventPrimitives("__joss_win_socket_check", "__joss_win_socket_update")

	b.defineLabel("__joss_win_socket_send")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitX64Pair32("Xor32", x64R9, x64R9)
	b.emitMovRAXData(dataOffSend)
	b.emitX64Register("Call", x64RAX)
	b.emitX64Form("SignExtend32", x64RAX, x64RAX)
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")

	b.defineLabel("__joss_win_socket_connect")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitPlatformImportCall("ws2_32.dll", "connect")
	b.emitX64Form("SignExtend32", x64RAX, x64RAX)
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitWindowsTCPBridge() {
	for _, op := range windowsTCPOperations {
		b.defineLabel(op.entry)
		if op.code == 1 {
			b.emitMovReg(regX1, regXZR)
			b.emitMovReg(regX2, regXZR)
		}
		b.emitLoadImm64(regX3, uint64(op.code))
		b.emitBranch(".arm_win_tcp_dispatch")
	}
	b.defineLabel(".arm_win_tcp_dispatch")
	b.emitProlog(48)
	b.emitLoadDataAddr(regX4, dataOffGCWorkerFuture)
	b.emitLdr(regX4, regX4, 0)
	b.emitStr(regX4, regSP, 40)
	b.emitAddImm(regX4, regSP, 16)
	b.emitCall("fn___joss_win_socket_dispatch")
	b.emitEpilog(48)

	b.emitSocketEventPrimitives("__joss_win_socket_check", "__joss_win_socket_update")

	b.defineLabel("__joss_win_socket_send")
	b.emitProlog(16)
	b.emitMovReg(regX3, regXZR)
	b.emitDynamicImportCall("ws2_32.dll", "send")
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
	b.emitEpilog(16)

	b.defineLabel("__joss_win_socket_connect")
	b.emitProlog(16)
	b.emitDynamicImportCall("ws2_32.dll", "connect")
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
	b.emitEpilog(16)
}
