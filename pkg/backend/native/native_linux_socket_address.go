package native

// Bind Linux file descriptors to the existing Socket ABI. The Joss caller
// owns the descriptor until adoption returns a non-null object.
func (b *MachineCodeBuilder) emitLinuxSocketAddressPrimitives() {
	if b.programUsesAny("joss_linux_socket_connect") {
		b.defineLabel("joss_linux_socket_connect") // SysV rdi = fd, rsi = sockaddr, rdx = size.
		if usesLinuxIOCancellation(b.target, b.prog) {
			b.emitX64Form("Mov", x64RCX, x64RDI)
			b.emitX64Form("Mov", x64R8, x64RDX)
			b.emitX64Form("Mov", x64RDX, x64RSI)
			b.emitJmpLabel("__joss_socket_connect_cancellable")
		} else {
			b.emitSocketSyscall(42, 98)
			b.emitX64Form("Syscall")
			b.emitX64Form("Return")
		}
	}
}

func (b *ARM64Builder) emitLinuxSocketAddressPrimitives() {
	if b.programUsesAny("joss_linux_socket_connect") {
		b.defineLabel("joss_linux_socket_connect")
		if usesLinuxIOCancellation(b.target, b.prog) {
			b.emitBranch("__joss_socket_connect_cancellable")
		} else {
			b.emitLoadImm64(regX8, 203)
			b.emitSyscall()
			b.emitRet(regX30)
		}
	}
}
