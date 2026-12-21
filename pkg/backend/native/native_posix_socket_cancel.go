package native

// Joss owns event allocation, publication, poll descriptors and cancellation.
// The shared ABI lends four aligned words to Windows or three to POSIX.
// For TLS, the fourth argument already contains the operation code (0..2).
type socketWaitCall struct {
	entry, wait, synchronous string
	code, errno              uint32
}

var socketTLSCall = socketWaitCall{"__joss_socket_tls_op_cancellable", "fn___joss_socket_tls_wait", "fn___joss_tls_step", 0, 0}

func posixSocketCalls(os string) []socketWaitCall {
	wouldBlock, inProgress := uint32(linuxWouldBlock), uint32(115)
	if os == "darwin" {
		wouldBlock, inProgress = darwinWouldBlock, darwinInProgress
	}
	return []socketWaitCall{
		{"__joss_socket_read_cancellable", "fn___joss_socket_transfer", "__joss_socket_wait_read", 3, wouldBlock},
		{"__joss_socket_send_cancellable", "fn___joss_socket_transfer", "write", 4, wouldBlock},
		{"__joss_socket_accept_cancellable", "fn___joss_socket_accept_wait", "__joss_socket_wait_accept", 5, wouldBlock},
		{"__joss_socket_connect_cancellable", "fn___joss_socket_connect_wait", "connect", 6, inProgress},
		socketTLSCall,
	}
}

func (b *MachineCodeBuilder) emitPosixSocketOps() {
	b.emitSocketEventPrimitives("__joss_socket_event_cancelled", "__joss_socket_event_update")
	for _, op := range posixSocketCalls(b.target.OS) {
		b.emitSocketWaitBridge(op)
	}
}

func (b *MachineCodeBuilder) emitSocketWaitBridge(op socketWaitCall) {
	const work = 32 // after the call shadow space

	sync, leave := "."+op.entry+"_sync", "."+op.entry+"_return"
	if op.code == 0 {
		defineCancellableTLS(b.defineLabel)
	} else {
		b.defineLabel(op.entry)
	}
	b.emitX64Register("Push", x64RBX, x64RBP, x64RSI, x64RDI, x64R12, x64R13, x64R14)
	b.emitX64Form("SubtractSmall", x64RSP, 64)
	b.emitX64Form("Mov", x64R12, x64RCX)
	b.emitX64Form("Mov", x64R13, x64RDX)
	b.emitX64Form("Mov", x64R14, x64R8)
	if op.code == 0 {
		b.emitX64Form("Mov", x64RBP, x64R9)
	} else {
		b.emitX64MoveInt(x64RBP, op.code)
	}
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(sync)
	b.emitX64Form("Mov", x64RBX, x64RAX)
	b.emitX64Memory("Address", x64RCX, x64RSP, work)
	b.emitX64Form("Mov", x64RDX, x64R12)
	b.emitX64Form("Mov", x64R8, x64RBP)
	b.emitX64Form("Mov", x64R9, x64RBX)
	b.emitCallLabel("fn___joss_socket_watch")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(leave)

	if op.code == 0 {
		b.emitSocketTLSWait(work)
	} else {
		b.emitX64Memory("Address", x64RCX, x64RSP, work)
		if op.code == 5 {
			b.emitX64MoveInt(x64RDX, op.errno)
		} else {
			b.emitX64Form("Mov", x64RDX, x64R13)
			b.emitX64Form("Mov", x64R8, x64R14)
			b.emitX64MoveInt(x64R9, op.errno)
		}
		b.emitCallLabel(op.wait)
	}
	b.emitX64Memory("Address", x64RCX, x64RSP, work)
	b.emitX64Form("Mov", x64RDX, x64RAX)
	b.emitX64Form("Mov", x64R8, x64RBP)
	b.emitX64Form("Mov", x64R9, x64RBX)
	b.emitCallLabel("fn___joss_socket_unwatch")
	b.emitJmpLabel(leave)

	b.defineLabel(sync)
	switch op.synchronous {
	case "write", "connect":
		b.emitX64Form("Mov", x64RDI, x64R12)
		b.emitX64Form("Mov", x64RSI, x64R13)
		b.emitX64Form("Mov", x64RDX, x64R14)
		if b.target.OS == "darwin" {
			b.emitPlatformImportCall("c", op.synchronous)
			if op.synchronous == "connect" {
				b.emitX64Form("SignExtend32", x64RAX, x64RAX)
			}
		} else {
			number := uint32(1) // write
			if op.synchronous == "connect" {
				number = 42
			}
			b.emitX64MoveInt(x64RAX, number)
			b.emitX64Form("Syscall")
		}
	case "fn___joss_tls_step":
		b.emitTLSStep()
	default:
		b.emitX64Form("Mov", x64RCX, x64R12)
		b.emitX64Form("Mov", x64RDX, x64R13)
		b.emitX64Form("Mov", x64R8, x64R14)
		b.emitCallLabel(op.synchronous)
	}
	b.defineLabel(leave)
	b.emitX64Form("AddSmall", x64RSP, 64)
	b.emitX64Register("Pop", x64R14, x64R13, x64R12, x64RDI, x64RSI, x64RBP, x64RBX)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitPosixSocketOps() {
	b.emitSocketEventPrimitives("__joss_socket_event_cancelled", "__joss_socket_event_update")
	for _, op := range posixSocketCalls(b.target.OS) {
		b.emitSocketWaitBridge(op)
	}
}

func (b *ARM64Builder) emitSocketWaitBridge(op socketWaitCall) {
	const work = 64
	registers := [...]uint32{regX19, regX20, regX21, regX23, regX25}

	sync, leave := "."+op.entry+"_sync", "."+op.entry+"_return"
	if op.code == 0 {
		defineCancellableTLS(b.defineLabel)
	} else {
		b.defineLabel(op.entry)
	}
	b.emitProlog(96)
	for i, r := range registers {
		b.emitStr(r, regSP, uint32(16+i*8))
	}
	b.emitMovReg(regX19, regX0)
	b.emitMovReg(regX20, regX1)
	b.emitMovReg(regX21, regX2)
	if op.code == 0 {
		b.emitMovReg(regX25, regX3)
	} else {
		b.emitLoadImm64(regX25, uint64(op.code))
	}
	b.emitLoadDataAddr(regX0, dataOffGCWorkerFuture)
	b.emitLdr(regX23, regX0, 0)
	b.emitCmp(regX23, regXZR)
	b.emitBranchCond(condEQ, sync)
	b.emitAddImm(regX0, regSP, work)
	b.emitMovReg(regX1, regX19)
	b.emitMovReg(regX2, regX25)
	b.emitMovReg(regX3, regX23)
	b.emitCall("fn___joss_socket_watch")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, leave)

	if op.code == 0 {
		b.emitSocketTLSWait(work)
	} else {
		b.emitAddImm(regX0, regSP, work)
		if op.code == 5 {
			b.emitLoadImm64(regX1, uint64(op.errno))
		} else {
			b.emitMovReg(regX1, regX20)
			b.emitMovReg(regX2, regX21)
			b.emitLoadImm64(regX3, uint64(op.errno))
		}
		b.emitCall(op.wait)
	}
	b.emitMovReg(regX1, regX0)
	b.emitAddImm(regX0, regSP, work)
	b.emitMovReg(regX2, regX25)
	b.emitMovReg(regX3, regX23)
	b.emitCall("fn___joss_socket_unwatch")
	b.emitBranch(leave)

	b.defineLabel(sync)
	if op.code == 0 {
		b.emitTLSStep()
	} else {
		b.emitMovReg(regX0, regX19)
		b.emitMovReg(regX1, regX20)
		b.emitMovReg(regX2, regX21)
		switch op.synchronous {
		case "write", "connect":
			if b.target.OS == "darwin" {
				b.emitDynamicImportCall("c", op.synchronous)
				if op.synchronous == "connect" {
					b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
				}
			} else {
				number := uint64(64) // write
				if op.synchronous == "connect" {
					number = 203
				}
				b.emitLoadImm64(regX8, number)
				b.emitSyscall()
			}
		default:
			b.emitCall(op.synchronous)
		}
	}
	b.defineLabel(leave)
	for i, r := range registers {
		b.emitLdr(r, regSP, uint32(16+i*8))
	}
	b.emitEpilog(96)
}
