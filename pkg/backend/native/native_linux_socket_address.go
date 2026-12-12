package native

// Bind Linux file descriptors to the existing Socket ABI. The Joss caller
// owns the descriptor until adoption returns a non-null object.
func (b *MachineCodeBuilder) emitLinuxSocketAddressPrimitives() {
	if !b.programUsesAny("joss_linux_socket_adopt", "joss_linux_socket_connect") {
		return
	}
	if b.programUsesAny("joss_linux_socket_adopt") {
		b.defineLabel("joss_linux_socket_adopt")                    // SysV rdi = fd.
		b.emitBytes(0x53, 0x48, 0x89, 0xFB, 0x48, 0x83, 0xEC, 0x20) // save rbx, copy fd, align
		b.emitBytes(0xB9)
		b.emitU32(80) // Socket object, including the optional TLS fields.
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".linux_socket_adopt_return")
		b.emitLeaRDXString("Socket")
		b.emitBytes(0x48, 0x89, 0x10, 0x48, 0x89, 0x58, 8)
		b.emitBytes(0x31, 0xD2)
		for offset := byte(16); offset < 80; offset += 8 {
			b.emitBytes(0x48, 0x89, 0x50, offset)
		}
		b.defineLabel(".linux_socket_adopt_return")
		b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x5B, 0xC3)
	}
	if b.programUsesAny("joss_linux_socket_connect") {
		b.defineLabel("joss_linux_socket_connect") // SysV rdi = fd, rsi = sockaddr, rdx = size.
		if usesLinuxIOCancellation(b.target, b.prog) {
			b.emitBytes(0x48, 0x89, 0xF9, 0x49, 0x89, 0xD0, 0x48, 0x89, 0xF2)
			b.emitJmpLabel("__joss_socket_connect_cancellable")
		} else {
			b.emitSocketSyscall(42, 98)
			b.emitBytes(0x0F, 0x05, 0xC3)
		}
	}
}

func (b *ARM64Builder) emitLinuxSocketAddressPrimitives() {
	if programUsesAny(b.prog, "joss_linux_socket_adopt") {
		b.defineLabel("joss_linux_socket_adopt")
		b.emitProlog(32)
		b.emitStr(regX19, regX29, 16)
		b.emitMovReg(regX19, regX0)
		b.emitLoadImm64(regX0, 80)
		b.emitCall("__joss_os_alloc")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_linux_socket_adopt_return")
		b.emitLoadStringAddr(regX1, "Socket")
		b.emitStr(regX1, regX0, 0)
		b.emitStr(regX19, regX0, 8)
		for offset := uint32(16); offset < 80; offset += 8 {
			b.emitStr(regXZR, regX0, offset)
		}
		b.defineLabel(".arm_linux_socket_adopt_return")
		b.emitLdr(regX19, regX29, 16)
		b.emitEpilog(32)
	}
	if programUsesAny(b.prog, "joss_linux_socket_connect") {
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
