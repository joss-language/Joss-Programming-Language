package native

// Both public receive forms use this bridge. OpenSSL uses its native callbacks
// only. The buffer was allocated as a leaf before either wait can publish roots.
func (b *MachineCodeBuilder) emitSocketReceiveWait() {
	b.defineLabel("__joss_socket_receive_into")         // rcx = Socket, rdx = buffer, r8 = size
	b.emitBytes(0x48, 0x8B, 0x41, 24, 0x48, 0x85, 0xC0) // SSL state
	b.emitJeLabel(".socket_receive_plain")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitBytes(0x41, 0xB9, 1, 0, 0, 0) // r9d = 1 (SSL_read)
		b.emitJmpLabel("__joss_socket_tls_op_cancellable")
	} else {
		b.emitBytes(0x4C, 0x8B, 0x49, 32, 0x48, 0x89, 0xC1) // r9 = SSL_read, rcx = SSL state
		b.emitJmpLabel("__joss_socket_wait_tls_read")
	}
	b.defineLabel(".socket_receive_plain")
	b.emitBytes(0x48, 0x8B, 0x49, 8) // rcx = descriptor
	if usesLinuxIOCancellation(b.target, b.prog) {
		b.emitJmpLabel("__joss_socket_read_cancellable")
		b.emitLinuxCancellableSocketRead()
		b.emitLinuxCancellableSocketOps()
	} else if usesWindowsIOCancellation(b.target, b.prog) {
		b.emitJmpLabel("__joss_socket_read_cancellable")
		b.emitWindowsCancellableSocketRead()
		b.emitWindowsCancellableSocketOps()
	} else if usesDarwinIOCancellation(b.target, b.prog) {
		b.emitJmpLabel("__joss_socket_read_cancellable")
		b.emitDarwinCancellableSocketRead()
		b.emitDarwinCancellableSocketOps()
	} else {
		b.emitJmpLabel("__joss_socket_wait_read")
	}

	b.emitNativeWaitSafepointArgs("__joss_socket_wait_tls_read", "__joss_socket_tls_read_platform", 4)
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 0x28, 0x41, 0xFF, 0xD1, 0x48, 0x83, 0xC4, 0x28)
	} else {
		b.emitBytes(0x57, 0x56, 0x48, 0x83, 0xEC, 8)                      // preserve rdi/rsi and align the stack
		b.emitBytes(0x48, 0x89, 0xCF, 0x48, 0x89, 0xD6, 0x44, 0x89, 0xC2) // System V arguments
		b.emitBytes(0x41, 0xFF, 0xD1, 0x48, 0x83, 0xC4, 8, 0x5E, 0x5F)
	}
	b.emitBytes(0x48, 0x63, 0xC0, 0xC3) // sign-extend SSL_read's int result
}

func (b *ARM64Builder) emitSocketReceiveWait() {
	b.defineLabel("__joss_socket_receive_into") // x0 = Socket, x1 = buffer, x2 = size
	b.emitLdr(regX4, regX0, 24)
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".arm_socket_receive_plain")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitLoadImm64(regX3, 1) // opKind = 1 (SSL_read)
		b.emitBranch("__joss_socket_tls_op_cancellable")
	} else {
		b.emitLdr(regX3, regX0, 32) // SSL_read
		b.emitMovReg(regX0, regX4)  // SSL state
		b.emitBranch("__joss_socket_wait_tls_read")
	}
	b.defineLabel(".arm_socket_receive_plain")
	b.emitLdr(regX0, regX0, 8) // descriptor
	if usesLinuxIOCancellation(b.target, b.prog) {
		b.emitBranch("__joss_socket_read_cancellable")
		b.emitLinuxCancellableSocketRead()
		b.emitLinuxCancellableSocketOps()
	} else if usesWindowsIOCancellation(b.target, b.prog) {
		b.emitBranch("__joss_socket_read_cancellable")
		b.emitWindowsCancellableSocketRead()
		b.emitWindowsCancellableSocketOps()
	} else if usesDarwinIOCancellation(b.target, b.prog) {
		b.emitBranch("__joss_socket_read_cancellable")
		b.emitDarwinCancellableSocketRead()
		b.emitDarwinCancellableSocketOps()
	} else {
		b.emitBranch("__joss_socket_wait_read")
	}

	b.emitNativeWaitSafepointArgs("__joss_socket_wait_tls_read", "__joss_socket_tls_read_platform", 4)
	b.emitProlog(16)
	b.emitInst(0xD63F0060) // blr x3
	b.emitInst(0x93407C00) // sxtw x0, w0
	b.emitEpilog(16)
}

// Winsock and SSL_read take a signed 32-bit size. Reserve one byte for NUL.
const nativeSocketMaxReceive = 1<<31 - 2

// The platform writes only bytes into receive buffers. Outside an arena they
// are managed leaf objects, so the collector can retain them without reading
// their payload while another thread is blocked in the platform read.
func (b *MachineCodeBuilder) emitSocketReceiveBuffer() {
	b.defineLabel("__joss_socket_alloc_receive_buffer")
	b.emitMovRAXData(dataOffActiveArena)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0x83, 0xF9, 16)
	b.emitJgeLabel(".socket_buffer_align")
	b.emitBytes(0xB9, 16, 0, 0, 0)
	b.defineLabel(".socket_buffer_align")
	b.emitBytes(0x48, 0x83, 0xC1, 7, 0x48, 0x83, 0xE1, 0xF8) // align size to eight bytes
	b.emitBytes(0x48, 0x83, 0xEC, 0x28)
	b.emitCallLabel("__joss_gc_alloc")
	b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x48, 0x85, 0xC0)
	b.emitJeLabel(".socket_buffer_alloc_done")
	b.emitBytes(0x48, 0x83, 0x48, 0xF8, nativeGCBytesFlag) // or qword ptr [rax-8], flag
	b.defineLabel(".socket_buffer_alloc_done")
	b.emitBytes(0xC3)
}

func (b *ARM64Builder) emitSocketReceiveBuffer() {
	b.defineLabel("__joss_socket_alloc_receive_buffer")
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitLdr(regX1, regX1, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_socket_buffer_managed")
	b.emitBranch("__joss_os_alloc")
	b.defineLabel(".arm_socket_buffer_managed")
	b.emitCmpImm(regX0, 16)
	b.emitBranchCond(condGE, ".arm_socket_buffer_align")
	b.emitLoadImm64(regX0, 16)
	b.defineLabel(".arm_socket_buffer_align")
	b.emitAddImm(regX0, regX0, 7)
	b.emitInst(0x927DF000) // and x0, x0, #-8
	b.emitProlog(16)
	b.emitCall("__joss_gc_alloc")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_socket_buffer_alloc_done")
	b.emitSubImm(regX1, regX0, 8)
	b.emitLdr(regX2, regX1, 0)
	b.emitLoadImm64(regX3, nativeGCBytesFlag)
	b.emitInst(0xAA030042) // orr x2, x2, x3
	b.emitStr(regX2, regX1, 0)
	b.defineLabel(".arm_socket_buffer_alloc_done")
	b.emitEpilog(16)
}
