package native

// These internal symbols can be referenced before the socket routines are
// emitted. They use the Joss calling convention even on System V.
func isSocketPrimitive(symbol string) bool {
	switch symbol {
	case "__joss_socket_event_pair", "__joss_socket_event_close", "__joss_socket_event_update", "__joss_socket_event_cancelled":
		return true
	case "__joss_socket_wait_read", "__joss_win_socket_submit", "__joss_wait_windows_read":
		return true
	case "__joss_win_socket_check", "__joss_win_socket_update", "__joss_win_socket_send", "__joss_win_socket_connect", "__joss_socket_wait_accept":
		return true
	case "joss_tls_try_connect", "joss_tls_try_read", "joss_tls_try_write", "joss_tls_error", "joss_tls_connect", "fn___joss_listener_fd", "fn___joss_dial_fd", "joss_tls_open", "joss_tls_bind", "joss_tls_unload", "joss_socket_tls_read", "joss_socket_tls_send", "joss_socket_read_platform", "joss_socket_send_platform", "joss_socket_storage", "joss_socket_accept_fd", "joss_linux_socket_adopt", "joss_socket_type_id", "joss_socket_release", "joss_tls_shutdown", "joss_tls_free", "joss_tls_free_context",
		"joss_dial_resolve", "joss_dial_next", "joss_dial_free", "joss_dial_open", "joss_dial_connect", "joss_dial_release",
		"__joss_socket_accept_once", "__joss_socket_fcntl", "__joss_socket_close_fd", "__joss_socket_nonblock_mask", "__joss_socket_connect_once", "__joss_socket_error", "fn___joss_tls_step", "__joss_win_wait_multiple", "__joss_socket_recv_once", "__joss_socket_send_once", "__joss_darwin_send_raw", "__joss_socket_poll_once", "__joss_socket_alloc_receive_buffer", "__joss_socket_receive_into", "joss_listener_open", "joss_listener_bind", "joss_listener_start", "joss_listener_release":
		return true
	}
	for _, call := range tlsPhysicalCalls {
		if symbol == call.label {
			return true
		}
	}
	return false
}

// Both public receive forms use this bridge. OpenSSL uses its native callbacks
// only. The buffer was allocated as a leaf before either wait can publish roots.
func (b *MachineCodeBuilder) emitSocketReceiveWait() {
	b.emitTLSAttempts()
	if !usesFutureIOCancellation(b.target, b.prog) {
		b.defineLabel("joss_socket_tls_read")
		b.emitX64Memory("Load", x64R9, x64RCX, 32)
		b.emitX64Memory("Load", x64RCX, x64RCX, 24) // SSL state
		b.emitJmpLabel("__joss_socket_wait_tls_read")
	}
	b.defineLabel("joss_socket_read_platform") // fd, buffer, size
	if usesLinuxIOCancellation(b.target, b.prog) {
		b.emitJmpLabel("__joss_socket_read_cancellable")
		b.emitLinuxIOPoll()
		b.emitPosixSocketOps()
	} else if usesWindowsIOCancellation(b.target, b.prog) {
		b.emitJmpLabel("__joss_socket_read_cancellable")
		b.emitWindowsCancellableSocketRead()
		b.emitWindowsCancellableSocketOps()
	} else if usesDarwinIOCancellation(b.target, b.prog) {
		b.emitJmpLabel("__joss_socket_read_cancellable")
		b.emitDarwinSocketTransferPrimitives()
		b.emitDarwinSocketModeOps()
		b.emitPosixSocketOps()
	} else {
		b.emitJmpLabel("__joss_socket_wait_read")
	}

	b.emitNativeWaitSafepointArgs("__joss_socket_wait_tls_read", "__joss_socket_tls_read_platform", 4)
	b.defineLabel(".socket_ssl_call") // SSL_read and SSL_write share a physical ABI
	if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40)
		b.emitX64Register("Call", x64R9)
		b.emitX64Form("AddSmall", x64RSP, 40)
	} else {
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Form("SubtractSmall", x64RSP, 8) // preserve rdi/rsi and align the stack
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Form("Mov", x64RSI, x64RDX)
		b.emitX64Pair32("Mov32", x64RDX, x64R8) // System V arguments
		b.emitX64Register("Call", x64R9)
		b.emitX64Form("AddSmall", x64RSP, 8)
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	b.emitX64Form("SignExtend32", x64RAX, x64RAX)
	b.emitX64Form("Return") // sign-extend SSL_read's int result
}

func (b *ARM64Builder) emitSocketReceiveWait() {
	b.emitTLSAttempts()
	if !usesFutureIOCancellation(b.target, b.prog) {
		b.defineLabel("joss_socket_tls_read")
		b.emitLdr(regX3, regX0, 32) // SSL_read
		b.emitLdr(regX0, regX0, 24) // SSL state
		b.emitBranch("__joss_socket_wait_tls_read")
	}
	b.defineLabel("joss_socket_read_platform") // fd, buffer, size
	if usesLinuxIOCancellation(b.target, b.prog) {
		b.emitBranch("__joss_socket_read_cancellable")
		b.emitLinuxIOPoll()
		b.emitPosixSocketOps()
	} else if usesWindowsIOCancellation(b.target, b.prog) {
		b.emitBranch("__joss_socket_read_cancellable")
		b.emitWindowsCancellableSocketRead()
		b.emitWindowsCancellableSocketOps()
	} else if usesDarwinIOCancellation(b.target, b.prog) {
		b.emitBranch("__joss_socket_read_cancellable")
		b.emitDarwinSocketTransferPrimitives()
		b.emitDarwinSocketModeOps()
		b.emitPosixSocketOps()
	} else {
		b.emitBranch("__joss_socket_wait_read")
	}

	b.emitNativeWaitSafepointArgs("__joss_socket_wait_tls_read", "__joss_socket_tls_read_platform", 4)
	b.defineLabel(".arm_socket_ssl_call")
	b.emitProlog(16)
	b.registers.write(&b.text, "arm64.Blr", regX3)         // blr x3
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0) // sxtw x0, w0
	b.emitEpilog(16)
}

// Callback slots in the native Socket ABI. Only these fixed slots can be
// invoked by the authorized owner, never an arbitrary supplied address.
var socketTLSCallbacks = [...]struct {
	name   string
	offset uint32
}{
	{"joss_tls_shutdown", 48}, {"joss_tls_free", 56}, {"joss_tls_free_context", 64},
}

func (b *nativeImage) needsSocketClose() bool {
	return b.hasRelocTarget("fn_Socket_close", "Socket_close", "fn_Socket_tls", "Socket_tls") ||
		(b.hasRelocTarget("fn_close") && b.prog.Functions["close"] == nil)
}
func (b *nativeImage) needsSocketRuntime() bool {
	return b.needsSocketClose() || b.hasRelocTarget("fn___joss_tls_step", "fn_Socket_accept", "Socket_accept", "fn_Socket_listen", "Socket_listen", "fn_Socket_tcp", "Socket_tcp", "__joss_socket_receive_into", "__joss_socket_alloc_receive_buffer", "fn___joss_socket_send_raw") || b.programUsesAny("joss_linux_socket_connect", "joss_linux_socket_adopt")
}

// The Joss caller supplies the operation and all four arguments.
// Cancellable transports share one entry point on every platform.
func defineCancellableTLS(label func(string)) {
	label("joss_tls_connect")
	label("joss_socket_tls_read")
	label("joss_socket_tls_send")
	label("__joss_socket_tls_op_cancellable")
}

// The worker and Future.cancel exchange the event token under one lock.
func (b *MachineCodeBuilder) emitSocketEventPrimitives(check, update string) {
	b.defineLabel(check)
	b.emitX64Form("ReadRegister32Offset8", x64RAX, x64RCX, uint32(futureCancelOffset))
	b.emitX64Form("Return")

	// Transfer a token under the allocator lock shared with cancellation.
	b.defineLabel(update)
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitX64Form("Mov", x64R8, x64RDX)
	b.emitFutureCancelLock(".socket_token")
	b.emitX64Form("Mov", x64RDX, x64R8)
	b.emitCallLabel("fn___joss_future_io_update")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitSocketEventPrimitives(check, update string) {
	b.defineLabel(check)
	b.emitAddImm(regX0, regX0, futureCancelOffset)
	b.registers.write(&b.text, "arm64.LdarW", regX0, regX0)
	b.emitRet(regX30)

	b.defineLabel(update)
	b.emitProlog(16)
	b.emitMovReg(regX4, regX1)
	b.emitFutureCancelLock(".arm_socket_token")
	b.emitMovReg(regX1, regX4)
	b.emitCall("fn___joss_future_io_update")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitEpilog(16)
}
