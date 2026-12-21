package native

// emitNativeServer emits the Socket networking primitives for AArch64 (Linux POSIX & Darwin syscalls)
func (b *ARM64Builder) emitNativeServer() {
	if _, exists := b.labels["joss_socket_accept_fd"]; exists {
		return
	}

	var (
		sysSocket     uint64 = 198
		sysSetsockopt uint64 = 208
		sysBind       uint64 = 200
		sysListen     uint64 = 201
		sysAccept     uint64 = 242 // __NR_accept4 on Linux AArch64
		sysConnect    uint64 = 203
		sysRead       uint64 = 63
		sysWrite      uint64 = 64
		sysClose      uint64 = 57
	)
	if b.target.OS == "darwin" {
		sysSocket = 0x2000061
		sysSetsockopt = 0x2000069
		sysBind = 0x2000068
		sysListen = 0x200006A
		sysAccept = 0x200001E // SYS_accept on Darwin
		sysRead = 0x2000003
		sysWrite = 0x2000004
		sysClose = 0x2000006
	}

	emitSyscallNum := func(num uint64) {
		if b.target.OS == "darwin" {
			b.emitLoadImm64(regX16, num)
			b.emitSyscall()
		} else {
			b.emitLoadImm64(regX8, num)
			b.emitSyscall()
		}
	}

	windows := b.target.OS == "windows"
	darwin := b.target.OS == "darwin"
	call := func(name string, num uint64) {
		if windows {
			b.emitDynamicImportCall("ws2_32.dll", name)
		} else {
			emitSyscallNum(num)
		}
	}

	// Winsock returns a signed int. Darwin signals errno via carry.
	status := func(name string, num uint64, failure string, size int32) {
		call(name, num)
		if windows {
			b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
		} else if darwin {
			b.emitBranchCond(condCS, failure)
			b.emitEpilog(size)
			b.defineLabel(failure)
			b.emitLoadImm64(regX0, ^uint64(0))
		}
		b.emitEpilog(size)
	}
	b.defineLabel("joss_socket_type_id")
	b.emitLoadStringAddr(regX0, "Socket")
	b.emitRet(regX30)
	if b.needsSocketClose() {
		for _, cb := range socketTLSCallbacks {
			b.defineLabel(cb.name)
			b.emitProlog(16)
			b.emitLdr(regX16, regX0, cb.offset)
			b.emitMovReg(regX0, regX1)
			b.registers.write(&b.text, "arm64.Blr", regX16)
			b.emitEpilog(16)
		}
	}
	if b.needsSocketRuntime() {
		if usesLinuxIOCancellation(b.target, b.prog) || usesDarwinIOCancellation(b.target, b.prog) {
			b.defineLabel("__joss_socket_event_close")
			b.defineLabel("__joss_socket_close_fd")
		}
		b.defineLabel("joss_socket_release")
		b.defineLabel("joss_dial_release")
		b.defineLabel("joss_listener_release")
		b.emitProlog(16)
		status("closesocket", sysClose, ".arm_listener_release_fail", 16)
	}
	if b.hasRelocTarget("fn_Socket_listen", "Socket_listen") {
		// The descriptor belongs to std/net until it returns a listening socket.
		b.defineLabel("joss_listener_open")
		const frame = 32
		b.emitProlog(frame)
		b.emitStr(regX19, regX29, 16)
		b.emitLoadImm64(regX0, 2) // AF_INET
		b.emitLoadImm64(regX1, 1) // SOCK_STREAM
		if windows {
			b.emitLoadImm64(regX2, 6) // IPPROTO_TCP
		} else {
			b.emitLoadImm64(regX2, 0)
		}
		call("socket", sysSocket)
		if darwin {
			b.emitBranchCond(condCS, ".arm_listener_open_fail")
		} else {
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condLT, ".arm_listener_open_fail")
		}
		b.emitMovReg(regX19, regX0)
		b.emitLoadImm64(regX3, 1)
		b.emitStr(regX3, regX29, 24)
		if darwin || windows {
			b.emitLoadImm64(regX1, 0xFFFF) // SOL_SOCKET
			b.emitLoadImm64(regX2, 4)      // SO_REUSEADDR
		} else {
			b.emitLoadImm64(regX1, 1)
			b.emitLoadImm64(regX2, 2)
		}
		b.emitAddImm(regX3, regX29, 24)
		b.emitLoadImm64(regX4, 4)
		call("setsockopt", sysSetsockopt) // best effort
		b.emitMovReg(regX0, regX19)
		b.emitBranch(".arm_listener_open_ret")
		b.defineLabel(".arm_listener_open_fail")
		b.emitLoadImm64(regX0, ^uint64(0))
		b.defineLabel(".arm_listener_open_ret")
		b.emitLdr(regX19, regX29, 16)
		b.emitEpilog(frame)

		b.defineLabel("joss_listener_bind")
		b.emitProlog(32)
		b.emitStr(regXZR, regX29, 16)
		b.emitStr(regXZR, regX29, 24)
		if darwin {
			b.emitLoadImm64(regX2, 16) // sin_len
			b.emitStrb(regX2, regX29, 16)
			b.emitLoadImm64(regX2, 2)
			b.emitStrb(regX2, regX29, 17)
		} else {
			b.emitLoadImm64(regX2, 2)
			b.emitStrb(regX2, regX29, 16)
		}
		b.emitAddImm(regX3, regX29, 18)
		b.emitStr(regX1, regX3, 0) // sin_port, sin_addr, padding
		b.emitAddImm(regX1, regX29, 16)
		b.emitLoadImm64(regX2, 16)
		status("bind", sysBind, ".arm_listener_bind_fail", 32)

		b.defineLabel("joss_listener_start")
		b.emitProlog(16)
		status("listen", sysListen, ".arm_listener_start_fail", 16)

	}

	if b.hasRelocTarget("fn_Socket_tcp", "Socket_tcp", "fn_Socket_tls", "Socket_tls") {
		cancellable := usesFutureIOCancellation(b.target, b.prog)
		resolver := "c"
		if windows {
			resolver = "ws2_32.dll"
		}

		b.defineLabel("joss_dial_resolve")
		b.emitProlog(80)
		// Result pointer at x29+24, zero-initialized addrinfo at x29+32.
		for offset := uint32(24); offset <= 72; offset += 8 {
			b.emitStr(regXZR, regX29, offset)
		}
		b.emitLoadImm64(regX2, 0x0000000600000001) // SOCK_STREAM + IPPROTO_TCP
		b.emitStr(regX2, regX29, 40)
		b.emitAddImm(regX2, regX29, 32)
		b.emitAddImm(regX3, regX29, 24)
		b.emitDynamicImportCall(resolver, "getaddrinfo")
		b.registers.write(&b.text, "arm64.MovW", regX0, regX0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_dial_resolve_fail")
		b.emitLdr(regX0, regX29, 24)
		b.emitBranch(".arm_dial_resolve_ret")
		b.defineLabel(".arm_dial_resolve_fail")
		b.emitLoadImm64(regX0, 0)
		b.defineLabel(".arm_dial_resolve_ret")
		b.emitEpilog(80)

		b.defineLabel("joss_dial_next")
		b.emitLdr(regX0, regX0, 40) // ai_next
		b.emitRet(regX30)

		b.defineLabel("joss_dial_free")
		b.emitProlog(16)
		b.emitDynamicImportCall(resolver, "freeaddrinfo")
		b.emitEpilog(16)

		b.defineLabel("joss_dial_open")
		b.emitProlog(16)
		b.emitLdrb(regX2, regX0, 12) // ai_protocol
		b.emitLdrb(regX1, regX0, 8)  // ai_socktype
		b.emitLdrb(regX0, regX0, 4)  // ai_family
		call("socket", sysSocket)
		if darwin {
			b.emitBranchCond(condCS, ".arm_dial_open_fail")
		} else {
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condLT, ".arm_dial_open_fail")
		}
		b.emitBranch(".arm_dial_open_ret")
		b.defineLabel(".arm_dial_open_fail")
		b.emitLoadImm64(regX0, ^uint64(0))
		b.defineLabel(".arm_dial_open_ret")
		b.emitEpilog(16)

		if darwin && !cancellable {
			b.emitDarwinSocketPoll()
			b.emitDarwinSocketModeOps()
		}
		b.defineLabel("joss_dial_connect")
		b.emitProlog(32)
		b.emitStr(regX21, regX29, 16)
		b.emitMovReg(regX21, regX1)
		if windows || darwin || b.target.OS == "android" {
			b.emitLdr(regX1, regX21, 32)
		} else {
			b.emitLdr(regX1, regX21, 24)
		}
		b.emitLdr(regX2, regX21, 16)
		if !windows {
			b.registers.write(&b.text, "arm64.MovW", regX2, regX2) // socklen_t
		}
		if cancellable {
			b.emitCall("__joss_socket_connect_cancellable")
		} else if darwin {
			// The second pollfd is disabled when there is no cancellation pipe.
			b.emitSubImm(regSP, regSP, 16)
			b.emitLoadImm64(regX3, 4<<32)
			b.registers.write(&b.text, "arm64.Orr", regX4, regX3, regX0)
			b.emitStr(regX4, regSP, 0)
			b.emitLoadImm64(regX4, 0xffffffff)
			b.emitStr(regX4, regSP, 8)
			b.emitAddImm(regX0, regSP, 0)
			b.emitLoadImm64(regX3, darwinInProgress)
			b.emitCall("fn___joss_socket_connect_wait")
			b.emitAddImm(regSP, regSP, 16)
		} else {
			call("connect", sysConnect)
			if windows {
				b.registers.write(&b.text, "arm64.MovW", regX0, regX0)
			}
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condNE, ".arm_dial_connect_fail")
			b.emitBranch(".arm_dial_connect_ret")
			b.defineLabel(".arm_dial_connect_fail")
			b.emitLoadImm64(regX0, ^uint64(0))
			b.defineLabel(".arm_dial_connect_ret")
		}
		b.emitLdr(regX21, regX29, 16)
		b.emitEpilog(32)

	}
	b.defineLabel("joss_socket_accept_fd")
	accept := "__joss_socket_wait_accept"
	if usesFutureIOCancellation(b.target, b.prog) {
		accept = "__joss_socket_accept_cancellable"
	}
	if darwin {
		b.emitProlog(48)
		b.emitStr(regX19, regX29, 16)
		b.emitCall(accept)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, ".arm_acc_fail")
		b.emitMovReg(regX19, regX0)
		// Configure SO_NOSIGPIPE before publishing a Darwin descriptor.
		b.emitLoadImm64(regX0, 1)
		b.emitStr(regX0, regX29, 32)
		b.emitMovReg(regX0, regX19)
		b.emitLoadImm64(regX1, 0xFFFF) // SOL_SOCKET
		b.emitLoadImm64(regX2, 0x1022) // SO_NOSIGPIPE
		b.emitAddImm(regX3, regX29, 32)
		b.emitLoadImm64(regX4, 4)
		emitSyscallNum(sysSetsockopt)
		b.emitBranchCond(condCC, ".arm_acc_configured")
		b.emitMovReg(regX0, regX19)
		b.emitCall("joss_socket_release")
		b.emitBranch(".arm_acc_fail")
		b.defineLabel(".arm_acc_configured")
		b.emitMovReg(regX0, regX19)
		b.emitBranch(".arm_acc_ret")
		b.defineLabel(".arm_acc_fail")
		b.emitLoadImm64(regX0, ^uint64(0))
		b.defineLabel(".arm_acc_ret")
		b.emitLdr(regX19, regX29, 16)
		b.emitEpilog(48)
	} else {
		b.emitBranch(accept)
	}
	if windows {
		b.emitNativeServerWindowsARM64()
		return
	}
	b.emitNativeWaitSafepoint("__joss_socket_wait_accept", "__joss_socket_accept_platform")
	b.emitLoadImm64(regX1, 0)
	b.emitLoadImm64(regX2, 0)
	b.emitLoadImm64(regX3, 0)
	emitSyscallNum(sysAccept)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCS, ".arm_platform_accept_failed")
		b.emitRet(regX30)
		b.defineLabel(".arm_platform_accept_failed")
		b.emitLoadImm64(regX0, ^uint64(0))
	}
	b.emitRet(regX30)

	b.emitSocketReceiveWait()
	b.emitNativeWaitSafepointArgs("__joss_socket_wait_read", "__joss_socket_read_platform", 3)
	emitSyscallNum(sysRead)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCS, ".arm_platform_read_failed")
		b.emitRet(regX30)
		b.defineLabel(".arm_platform_read_failed")
		b.emitLoadImm64(regX0, ^uint64(0))
	}
	b.emitRet(regX30)

	b.defineLabel("joss_socket_send_platform")
	if usesFutureIOCancellation(b.target, b.prog) {
		b.emitBranch("__joss_socket_send_cancellable")
	} else {
		emitSyscallNum(sysWrite)
		if b.target.OS == "darwin" {
			b.emitBranchCond(condCS, ".arm_send_raw_zero")
			b.emitRet(regX30)
			b.defineLabel(".arm_send_raw_zero")
			b.emitLoadImm64(regX0, ^uint64(0))
		}
		b.emitRet(regX30)
	}
	b.emitSocketTLSSend()
	b.emitSocketTLS()
}

func (b *ARM64Builder) emitNativeServerWindowsARM64() {
	b.emitNativeWaitSafepoint("__joss_socket_wait_accept", "__joss_socket_accept_platform")
	b.emitProlog(16)
	b.emitLoadImm64(regX1, 0)
	b.emitLoadImm64(regX2, 0)
	b.emitDynamicImportCall("ws2_32.dll", "accept")
	b.emitEpilog(16)

	b.emitSocketReceiveWait()
	b.emitNativeWaitSafepointArgs("__joss_socket_wait_read", "__joss_socket_read_platform", 3)
	b.emitProlog(16)
	b.emitLoadImm64(regX3, 0)
	b.emitDynamicImportCall("ws2_32.dll", "recv")
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0) // sign-extend recv's int result
	b.emitEpilog(16)

	b.defineLabel("joss_socket_send_platform")
	if usesFutureIOCancellation(b.target, b.prog) {
		b.emitBranch("__joss_socket_send_cancellable")
	} else {
		b.emitProlog(16)
		b.emitLoadImm64(regX3, 0)
		b.emitDynamicImportCall("ws2_32.dll", "send")
		b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
		b.emitEpilog(16)
	}
	b.emitSocketTLSSend()
	b.emitSocketTLS()
}

func (b *ARM64Builder) emitSocketTLSSend() {
	if usesFutureIOCancellation(b.target, b.prog) {
		return
	}
	b.defineLabel("joss_socket_tls_send")
	b.emitProlog(16)
	b.emitLdr(regX16, regX0, 40) // SSL_write
	b.emitLdr(regX0, regX0, 24)  // SSL*
	b.registers.write(&b.text, "arm64.Blr", regX16)
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
	b.emitEpilog(16)
}
