package native

func (b *ARM64Builder) emitSocketBindAddress(failure, hostReady string) {
	b.emitLdr(regX0, regX29, 48)
	b.emitCall("joss_unbox_value")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, failure)
	b.emitMovReg(regX20, regX0)
	b.emitLoadStringAddr(regX1, "localhost")
	b.emitCall("__joss_rt_strcmp")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, hostReady)
	b.emitLoadStringAddr(regX20, "127.0.0.1")
	b.defineLabel(hostReady)
	b.emitMovReg(regX0, regX20)
	b.emitAddImm(regX1, regX29, 68)
	b.emitCall("__joss_socket_ipv4")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, failure)
}

// x0 is the input string and x1 is the address's four-byte destination.
func (b *ARM64Builder) emitSocketIPv4() {
	b.defineLabel("__joss_socket_ipv4")
	b.emitLoadImm64(regX2, 0) // octet index
	b.emitLoadImm64(regX7, 10)
	b.defineLabel(".arm_ipv4_octet")
	b.emitLoadImm64(regX3, 0) // value
	b.emitLoadImm64(regX4, 0) // digit count
	b.defineLabel(".arm_ipv4_digit")
	b.emitLdrb(regX5, regX0, 0)
	b.emitSubImm(regX6, regX5, '0')
	b.emitCmpImm(regX6, 9)
	b.emitBranchCond(condHI, ".arm_ipv4_separator")
	b.emitMul(regX3, regX3, regX7)
	b.emitAdd(regX3, regX3, regX6)
	b.emitCmpImm(regX3, 255)
	b.emitBranchCond(condHI, ".arm_ipv4_invalid")
	b.emitAddImm(regX4, regX4, 1)
	b.emitCmpImm(regX4, 3)
	b.emitBranchCond(condHI, ".arm_ipv4_invalid")
	b.emitAddImm(regX0, regX0, 1)
	b.emitBranch(".arm_ipv4_digit")
	b.defineLabel(".arm_ipv4_separator")
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".arm_ipv4_invalid")
	b.emitAdd(regX6, regX1, regX2)
	b.emitStrb(regX3, regX6, 0)
	b.emitAddImm(regX2, regX2, 1)
	b.emitCmpImm(regX2, 4)
	b.emitBranchCond(condEQ, ".arm_ipv4_end")
	b.emitCmpImm(regX5, '.')
	b.emitBranchCond(condNE, ".arm_ipv4_invalid")
	b.emitAddImm(regX0, regX0, 1)
	b.emitBranch(".arm_ipv4_octet")
	b.defineLabel(".arm_ipv4_end")
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condNE, ".arm_ipv4_invalid")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
	b.defineLabel(".arm_ipv4_invalid")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)
}

func (b *ARM64Builder) emitUnboxX0IfBoxed(skipLabel string) {
	b.emitLoadImm64(regX9, 0x10000)
	b.emitCmp(regX0, regX9)
	b.emitBranchCond(condLT, skipLabel)
	b.emitLdr(regX9, regX0, 0)
	b.emitInst(uint32(0xD360FC00) | (regX9 << 5) | regX9) // lsr x9, x9, #32
	b.emitLoadImm64(regX10, 0x8192A3B4)
	b.emitCmp(regX9, regX10)
	b.emitBranchCond(condNE, skipLabel)
	b.emitLdr(regX0, regX0, 8)
	b.defineLabel(skipLabel)
}

func (b *ARM64Builder) emitUnboxX1IfBoxed(skipLabel string) {
	b.emitLoadImm64(regX9, 0x10000)
	b.emitCmp(regX1, regX9)
	b.emitBranchCond(condLT, skipLabel)
	b.emitLdr(regX9, regX1, 0)
	b.emitInst(uint32(0xD360FC00) | (regX9 << 5) | regX9) // lsr x9, x9, #32
	b.emitLoadImm64(regX10, 0x8192A3B4)
	b.emitCmp(regX9, regX10)
	b.emitBranchCond(condNE, skipLabel)
	b.emitLdr(regX1, regX1, 8)
	b.defineLabel(skipLabel)
}

// emitNativeServer emits the Socket networking primitives for AArch64 (Linux POSIX & Darwin syscalls)
// and delegates Server::start to Pure Joss Standard Library (fn_HttpServer_start).
func (b *ARM64Builder) emitNativeServer() {
	if b.target.OS == "windows" {
		b.emitNativeServerWindowsARM64()
		return
	}
	// Server::start is only a thin ABI adapter when its Pure Joss owner is part
	// of the program. Socket primitives alone must not create a fake server path.
	if b.hasRelocTarget("fn_Server_start", "Server_start") {
		if _, exists := b.labels["fn_Server_start"]; !exists {
			b.defineLabel("fn_Server_start")
			b.defineLabel("Server_start")
			b.defineLabel(".srv_accept_loop")
			b.emitBranch("fn_HttpServer_start")
		}
	}
	if _, exists := b.labels["fn_Socket_listen"]; exists {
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
		sysConnect = 0x2000062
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

	b.emitSocketIPv4()
	// 2. fn_Socket_listen(x0 = host, x1 = portStr) -> x0 = Socket Object
	b.defineLabel("fn_Socket_listen")
	b.defineLabel("Socket_listen")
	b.emitProlog(128)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)
	b.emitStr(regX0, regX29, 48)

	// Save port into x19
	b.emitMovReg(regX19, regX1)

	// Default port = 80 in x22
	b.emitLoadImm64(regX22, 80)
	b.emitCmp(regX19, regXZR)
	b.emitBranchCond(condEQ, ".arm_sock_have_port")
	b.emitLoadImm64(regX3, 0x10000)
	b.emitCmp(regX19, regX3)
	b.emitBranchCond(condCS, ".arm_sock_parse_str")
	// Integer port
	b.emitMovReg(regX22, regX19)
	b.emitBranch(".arm_sock_have_port")

	b.defineLabel(".arm_sock_parse_str")
	// Parse ASCII integer from x19 into x22
	b.emitLoadImm64(regX21, 0) // acc = 0
	b.defineLabel(".arm_sock_parse_port")
	b.emitLdrb(regX2, regX19, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_sock_parsed")
	b.emitSubImm(regX2, regX2, 48) // sub '0'
	b.emitLoadImm64(regX3, 10)
	b.emitMul(regX21, regX21, regX3)
	b.emitAdd(regX21, regX21, regX2)
	b.emitAddImm(regX19, regX19, 1)
	b.emitBranch(".arm_sock_parse_port")
	b.defineLabel(".arm_sock_parsed")
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condEQ, ".arm_sock_have_port")
	b.emitMovReg(regX22, regX21)
	b.defineLabel(".arm_sock_have_port")

	// socket(AF_INET=2, SOCK_STREAM=1, 0)
	b.emitLoadImm64(regX0, 2)
	b.emitLoadImm64(regX1, 1)
	b.emitLoadImm64(regX2, 0)
	emitSyscallNum(sysSocket)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCS, ".arm_sock_fail") // Darwin reports errno with carry set.
	} else {
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, ".arm_sock_fail")
	}
	b.emitMovReg(regX19, regX0) // x19 = sockFd

	// setsockopt(sockFd, SOL_SOCKET=1, SO_REUSEADDR=2, &optval=1, 4)
	b.emitLoadImm64(regX0, 1)
	b.emitStr(regX0, regX29, 80) // [x29, #80] = 1
	b.emitMovReg(regX0, regX19)
	if b.target.OS == "darwin" {
		b.emitLoadImm64(regX1, 0xFFFF) // SOL_SOCKET
		b.emitLoadImm64(regX2, 4)      // SO_REUSEADDR
	} else {
		b.emitLoadImm64(regX1, 1) // SOL_SOCKET
		b.emitLoadImm64(regX2, 2) // SO_REUSEADDR
	}
	b.emitAddImm(regX3, regX29, 80)
	b.emitLoadImm64(regX4, 4)
	emitSyscallNum(sysSetsockopt)

	// Prepare sockaddr_in at [x29, #64]
	b.emitStr(regXZR, regX29, 64)
	b.emitStr(regXZR, regX29, 72)
	if b.target.OS == "darwin" {
		b.emitLoadImm64(regX0, 16) // sin_len
		b.emitStrb(regX0, regX29, 64)
		b.emitLoadImm64(regX0, 2) // sin_family = AF_INET
		b.emitStrb(regX0, regX29, 65)
	} else {
		b.emitLoadImm64(regX0, 2) // sin_family = AF_INET
		b.emitStrb(regX0, regX29, 64)
	}

	// htons(x22)
	b.emitLoadImm64(regX3, 256)
	b.emitSDiv(regX4, regX22, regX3) // high byte
	b.emitMul(regX5, regX4, regX3)
	b.emitSub(regX6, regX22, regX5) // low byte
	b.emitStrb(regX4, regX29, 66)   // high byte (network order)
	b.emitStrb(regX6, regX29, 67)   // low byte (network order)
	b.emitSocketBindAddress(".arm_sock_close_fail", ".arm_sock_host_ready")

	// bind(sockFd, &sockaddr, 16)
	b.emitMovReg(regX0, regX19)
	b.emitAddImm(regX1, regX29, 64)
	b.emitLoadImm64(regX2, 16)
	emitSyscallNum(sysBind)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCS, ".arm_sock_close_fail")
	} else {
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_sock_close_fail")
	}

	// listen(sockFd, 128)
	b.emitMovReg(regX0, regX19)
	b.emitLoadImm64(regX1, 128)
	emitSyscallNum(sysListen)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCS, ".arm_sock_close_fail")
	} else {
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_sock_close_fail")
	}

	// Allocate Socket Object (72 bytes: [0]=className, [8]=fd, [16..64]=TLS state)
	b.emitLoadImm64(regX0, 72)
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX20, regX0) // x20 = obj
	b.emitLoadStringAddr(regX1, "Socket")
	b.emitStr(regX1, regX20, 0)
	b.emitStr(regX19, regX20, 8)
	b.emitMovReg(regX0, regX20)
	b.emitBranch(".arm_sock_ret")

	b.defineLabel(".arm_sock_close_fail")
	b.emitMovReg(regX0, regX19)
	emitSyscallNum(sysClose)

	b.defineLabel(".arm_sock_fail")
	b.emitLoadImm64(regX0, 0)

	b.defineLabel(".arm_sock_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitEpilog(128)

	// 3. fn_Socket_accept(sockObj) -> x0 = clientObj
	b.defineLabel("fn_Socket_accept")
	b.defineLabel("Socket_accept")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)

	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_acc_fail")
	b.emitMovReg(regX20, regX0) // keep listener rooted while waiting
	b.emitLdr(regX19, regX0, 8) // x19 = listenSock
	b.emitCmp(regX19, regXZR)
	b.emitBranchCond(condEQ, ".arm_acc_fail")

	b.emitMovReg(regX0, regX19)
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitCall("__joss_socket_accept_cancellable")
	} else {
		b.emitCall("__joss_socket_wait_accept")
	}
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLT, ".arm_acc_fail")
	b.emitMovReg(regX19, regX0) // clientFd
	if b.target.OS == "darwin" {
		// A peer that closes before the response must fail the write, not
		// terminate the listener with SIGPIPE.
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
		emitSyscallNum(sysClose)
		b.emitBranch(".arm_acc_fail")
		b.defineLabel(".arm_acc_configured")
	}

	// Allocate client object
	b.emitLoadImm64(regX0, 72)
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX20, regX0)
	b.emitLoadStringAddr(regX1, "Socket")
	b.emitStr(regX1, regX20, 0)
	b.emitStr(regX19, regX20, 8)
	b.emitMovReg(regX0, regX20)
	b.emitBranch(".arm_acc_ret")

	b.defineLabel(".arm_acc_fail")
	b.emitLoadImm64(regX0, 0)

	b.defineLabel(".arm_acc_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitEpilog(64)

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

	b.emitSocketReceiveBuffer()
	b.emitSocketReceiveWait()
	// 4. fn_Socket_receive(clientObj, maxBytes) -> x0 = string
	b.defineLabel("fn_Socket_receive")
	b.defineLabel("Socket_receive")
	b.defineLabel("fn_receive")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitUnboxX0IfBoxed(".arm_recv_unbox_done")

	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_recv_empty")
	b.emitMovReg(regX19, regX0) // sockObj
	b.emitLdr(regX2, regX19, 8) // clientFd
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_recv_empty")

	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condGT, ".arm_recv_have_max")
	b.emitLoadImm64(regX1, 4096)
	b.defineLabel(".arm_recv_have_max")
	b.emitLoadImm64(regX2, nativeSocketMaxReceive)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condHI, ".arm_recv_empty")
	b.emitMovReg(regX20, regX1) // maxBytes

	// Allocate buffer (maxBytes + 1)
	b.emitAddImm(regX0, regX20, 1)
	b.emitCall("__joss_socket_alloc_receive_buffer")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_recv_empty")
	b.emitMovReg(regX21, regX0) // bufPtr

	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX21)
	b.emitMovReg(regX2, regX20)
	b.emitCall("__joss_socket_receive_into")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLE, ".arm_recv_zero")
	b.emitMovReg(regX20, regX0) // received length
	b.emitAdd(regX2, regX21, regX0)
	b.emitStrb(regXZR, regX2, 0) // buf[n] = 0
	b.emitLoadImm64(regX3, 0)
	b.defineLabel(".arm_recv_scan_nul")
	b.emitCmp(regX3, regX20)
	b.emitBranchCond(condGE, ".arm_recv_text")
	b.emitAdd(regX4, regX21, regX3)
	b.emitLdrb(regX5, regX4, 0)
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condEQ, ".arm_recv_binary")
	b.emitAddImm(regX3, regX3, 1)
	b.emitBranch(".arm_recv_scan_nul")
	b.defineLabel(".arm_recv_binary")
	b.emitLoadImm64(regX0, 24)
	b.emitCall("__joss_os_alloc")
	b.emitLoadImm64(regX1, 0x8192A3B400000008)
	b.emitStr(regX1, regX0, 0)
	b.emitStr(regX21, regX0, 8)
	b.emitStr(regX20, regX0, 16)
	b.emitBranch(".arm_recv_ret")
	b.defineLabel(".arm_recv_text")
	b.emitMovReg(regX0, regX21)
	b.emitBranch(".arm_recv_ret")

	b.defineLabel(".arm_recv_zero")
	b.emitStrb(regXZR, regX21, 0)
	b.emitMovReg(regX0, regX21)
	b.emitBranch(".arm_recv_ret")

	b.defineLabel(".arm_recv_empty")
	b.emitLoadStringAddr(regX0, "")

	b.defineLabel(".arm_recv_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitEpilog(64)

	b.emitNativeWaitSafepointArgs("__joss_socket_wait_read", "__joss_socket_read_platform", 3)
	emitSyscallNum(sysRead)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCS, ".arm_platform_read_failed")
		b.emitRet(regX30)
		b.defineLabel(".arm_platform_read_failed")
		b.emitLoadImm64(regX0, ^uint64(0))
	}
	b.emitRet(regX30)

	// 5. fn_Socket_send(clientObj, strPtr) -> x0 = bytesSent
	b.defineLabel("fn_Socket_send")
	b.defineLabel("Socket_send")
	b.defineLabel("fn_send")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitUnboxX0IfBoxed(".arm_send_unbox_done")

	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_send_zero")
	b.emitMovReg(regX19, regX0) // sockObj
	b.emitLdr(regX2, regX19, 8) // clientFd
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_send_zero")
	b.emitMovReg(regX20, regX1) // strPtr

	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_rt_strlen")
	b.emitMovReg(regX21, regX0) // len
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condEQ, ".arm_send_zero")
	b.emitLoadImm64(regX2, 0x400000)
	b.emitCmp(regX20, regX2)
	b.emitBranchCond(condLT, ".arm_send_zero")
	b.emitInst(0xD370FE90) // lsr x16, x20, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm_send_zero")
	b.emitLdr(regX2, regX20, 0)
	b.emitLoadImm64(regX3, 0x8192A3B400000008)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condNE, ".arm_send_payload_ready")
	b.emitLdr(regX20, regX20, 8)
	b.defineLabel(".arm_send_payload_ready")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitMovReg(regX0, regX19)
		b.emitMovReg(regX1, regX20)
		b.emitMovReg(regX2, regX21)
		b.emitCall("__joss_socket_send_cancellable")
		b.emitBranch(".arm_send_ret")
	} else {
		// If [x19 + 24] (tlsSsl) != 0, call SSL_write(ssl, strPtr, len)
		b.emitLdr(regX0, regX19, 24)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_send_plain")
		b.emitMovReg(regX1, regX20)
		b.emitMovReg(regX2, regX21)
		b.emitLdr(regX16, regX19, 40)
		b.emitInst(0xD63F0200) // blr x16
		b.emitInst(0x93407C00) // sxtw x0, w0
		b.emitBranch(".arm_send_ret")

		b.defineLabel(".arm_send_plain")
		// sysWrite = 64 (clientFd, strPtr, len)
		b.emitLdr(regX0, regX19, 8)
		b.emitMovReg(regX1, regX20)
		b.emitMovReg(regX2, regX21)
		emitSyscallNum(sysWrite)
		if b.target.OS == "darwin" {
			b.emitBranchCond(condCS, ".arm_send_zero")
		}
		b.emitBranch(".arm_send_ret")
	}

	b.defineLabel(".arm_send_zero")
	b.emitLoadImm64(regX0, 0)

	b.defineLabel(".arm_send_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitEpilog(64)

	// 5b. fn___joss_socket_send_raw(clientObj, bufPtr, len) -> x0 = bytesSent
	b.defineLabel("fn___joss_socket_send_raw")
	b.emitProlog(32)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_send_raw_zero")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_send_raw_zero")
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condLE, ".arm_send_raw_zero")
	b.emitLdr(regX3, regX0, 8) // clientFd
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, ".arm_send_raw_zero")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitCall("__joss_socket_send_cancellable")
		b.emitBranch(".arm_send_raw_ret")
	} else {
		b.emitLdr(regX4, regX0, 24) // tlsSsl
		b.emitCmp(regX4, regXZR)
		b.emitBranchCond(condEQ, ".arm_send_raw_plain")
		b.emitLdr(regX16, regX0, 40) // SSL_write
		b.emitMovReg(regX0, regX4)
		b.emitInst(0xD63F0200) // blr x16
		b.emitInst(0x93407C00) // sxtw x0, w0
		b.emitBranch(".arm_send_raw_ret")
		b.defineLabel(".arm_send_raw_plain")
		b.emitMovReg(regX0, regX3)
		emitSyscallNum(sysWrite)
		if b.target.OS == "darwin" {
			b.emitBranchCond(condCS, ".arm_send_raw_zero")
		}
		b.emitBranch(".arm_send_raw_ret")
	}
	b.defineLabel(".arm_send_raw_zero")
	b.emitLoadImm64(regX0, 0)
	b.defineLabel(".arm_send_raw_ret")
	b.emitEpilog(32)

	// 6. fn_Socket_close(sockObj) -> void
	b.defineLabel("fn_Socket_close")
	b.defineLabel("Socket_close")
	b.defineLabel("fn_close")
	b.emitProlog(32)
	b.emitStr(regX19, regX29, 16)
	b.emitUnboxX0IfBoxed(".arm_close_unbox_done")

	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_close_done")
	b.emitMovReg(regX19, regX0)
	b.emitLdr(regX0, regX19, 24) // tlsSsl
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_close_check_ctx")
	b.emitLdr(regX16, regX19, 48) // SSL_shutdown
	b.emitInst(0xD63F0200)
	b.emitLdr(regX0, regX19, 24)
	b.emitLdr(regX16, regX19, 56) // SSL_free
	b.emitInst(0xD63F0200)
	b.emitStr(regXZR, regX19, 24)
	b.defineLabel(".arm_close_check_ctx")
	b.emitLdr(regX0, regX19, 16) // ctx
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_close_plain")
	b.emitLdr(regX16, regX19, 64) // SSL_CTX_free
	b.emitInst(0xD63F0200)
	b.emitStr(regXZR, regX19, 16)
	b.defineLabel(".arm_close_plain")
	b.emitLdr(regX0, regX19, 8) // fd
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_close_done")
	emitSyscallNum(sysClose)

	b.defineLabel(".arm_close_done")
	b.emitLdr(regX19, regX29, 16)
	b.emitEpilog(32)

	// 6b. fn___joss_socket_recv_bytes(sockObj, maxBytes) -> x0 = array<int>
	b.defineLabel("fn___joss_socket_recv_bytes")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)
	b.emitStr(regX23, regX29, 48)
	b.emitStr(regX24, regX29, 56)
	b.emitUnboxX0IfBoxed(".arm_rb_unbox_done")

	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_rb_empty")
	b.emitMovReg(regX19, regX0) // sockObj
	b.emitLdr(regX2, regX19, 8) // clientFd
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_rb_empty")

	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condGT, ".arm_rb_have_max")
	b.emitLoadImm64(regX1, 4096)
	b.defineLabel(".arm_rb_have_max")
	b.emitLoadImm64(regX2, nativeSocketMaxReceive)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condHI, ".arm_rb_empty")
	b.emitMovReg(regX20, regX1)
	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_socket_alloc_receive_buffer")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_rb_empty")
	b.emitMovReg(regX21, regX0)
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX21)
	b.emitMovReg(regX2, regX20)
	b.emitCall("__joss_socket_receive_into")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLE, ".arm_rb_empty")
	b.emitMovReg(regX22, regX0) // bytesRead
	b.emitCall("joss_arr_new")
	b.emitMovReg(regX24, regX0) // arr
	b.emitLoadImm64(regX23, 0)  // i = 0
	b.defineLabel(".arm_rb_loop")
	b.emitCmp(regX23, regX22)
	b.emitBranchCond(condGE, ".arm_rb_done")
	b.emitAdd(regX2, regX21, regX23)
	b.emitLdrb(regX1, regX2, 0)
	b.emitMovReg(regX0, regX24)
	b.emitCall("joss_arr_push_i64")
	b.emitAddImm(regX23, regX23, 1)
	b.emitBranch(".arm_rb_loop")

	b.defineLabel(".arm_rb_done")
	b.emitMovReg(regX0, regX24)
	b.emitBranch(".arm_rb_ret")

	b.defineLabel(".arm_rb_empty")
	b.emitLoadImm64(regX0, 16)
	b.emitCall("joss_arr_new")

	b.defineLabel(".arm_rb_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitLdr(regX23, regX29, 48)
	b.emitLdr(regX24, regX29, 56)
	b.emitEpilog(64)

	// 6c. fn___joss_socket_send_bytes(sockObj, byteArr) -> x0 = bytesSent
	b.defineLabel("fn___joss_socket_send_bytes")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)
	b.emitStr(regX23, regX29, 48)
	b.emitStr(regX24, regX29, 56)
	b.emitUnboxX0IfBoxed(".arm_sb_unbox_x0_done")
	b.emitUnboxX1IfBoxed(".arm_sb_unbox_x1_done")

	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_sb_zero")
	b.emitMovReg(regX19, regX0) // sockObj
	b.emitLdr(regX2, regX19, 8)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_sb_zero")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_sb_zero")
	b.emitLdr(regX20, regX1, 0) // len
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condLE, ".arm_sb_zero")
	b.emitLdr(regX22, regX1, 16) // dataPtr
	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX21, regX0) // buf
	b.emitLoadImm64(regX23, 0)  // i = 0
	b.emitLoadImm64(regX24, 3)  // shift 3 for *8
	b.defineLabel(".arm_sb_loop")
	b.emitCmp(regX23, regX20)
	b.emitBranchCond(condGE, ".arm_sb_send")
	b.emitLslv(regX2, regX23, regX24)
	b.emitAdd(regX2, regX22, regX2)
	b.emitLdr(regX0, regX2, 0)
	b.emitAdd(regX2, regX21, regX23)
	b.emitStrb(regX0, regX2, 0)
	b.emitAddImm(regX23, regX23, 1)
	b.emitBranch(".arm_sb_loop")

	b.defineLabel(".arm_sb_send")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitMovReg(regX0, regX19)
		b.emitMovReg(regX1, regX21)
		b.emitMovReg(regX2, regX20)
		b.emitCall("__joss_socket_send_cancellable")
		b.emitBranch(".arm_sb_ret")
	} else {
		b.emitLdr(regX0, regX19, 24) // tlsSsl
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_sb_plain")
		b.emitMovReg(regX1, regX21)
		b.emitMovReg(regX2, regX20)
		b.emitLdr(regX16, regX19, 40) // SSL_write
		b.emitInst(0xD63F0200)
		b.emitInst(0x93407C00)
		b.emitBranch(".arm_sb_ret")

		b.defineLabel(".arm_sb_plain")
		b.emitLdr(regX0, regX19, 8)
		b.emitMovReg(regX1, regX21)
		b.emitMovReg(regX2, regX20)
		emitSyscallNum(sysWrite)
		if b.target.OS == "darwin" {
			b.emitBranchCond(condCS, ".arm_sb_zero")
		}
		b.emitBranch(".arm_sb_ret")
	}

	b.defineLabel(".arm_sb_zero")
	b.emitLoadImm64(regX0, 0)

	b.defineLabel(".arm_sb_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitLdr(regX23, regX29, 48)
	b.emitLdr(regX24, regX29, 56)
	b.emitEpilog(64)

	// 7. fn_Socket_tcp(host, portStr) -> x0 = Socket Object or 0
	if b.hasRelocTarget("fn_Socket_tcp", "Socket_tcp", "fn_Socket_tls", "Socket_tls") {
		b.defineLabel("fn_Socket_tcp")
		b.defineLabel("Socket_tcp")
		b.emitProlog(160)
		b.emitStr(regX19, regX29, 16)
		b.emitStr(regX20, regX29, 24)
		b.emitStr(regX21, regX29, 32)
		b.emitStr(regX22, regX29, 40)
		b.emitStr(regX23, regX29, 48)
		b.emitMovReg(regX19, regX0) // host
		b.emitMovReg(regX20, regX1) // service
		// result pointer at x29+56, addrinfo hints at x29+64.
		for offset := uint32(56); offset <= 104; offset += 8 {
			b.emitStr(regXZR, regX29, offset)
		}
		b.emitLoadImm64(regX0, 0x0000000600000001) // SOCK_STREAM + IPPROTO_TCP
		b.emitStr(regX0, regX29, 72)
		b.emitMovReg(regX0, regX19)
		b.emitMovReg(regX1, regX20)
		b.emitAddImm(regX2, regX29, 64)
		b.emitAddImm(regX3, regX29, 56)
		b.emitDynamicImportCall("c", "getaddrinfo")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_tcp_fail")
		b.emitLdr(regX21, regX29, 56)
		b.emitCmp(regX21, regXZR)
		b.emitBranchCond(condEQ, ".arm_tcp_fail")

		b.defineLabel(".arm_tcp_try_node")
		b.emitLdrb(regX0, regX21, 4)  // ai_family
		b.emitLdrb(regX1, regX21, 8)  // ai_socktype
		b.emitLdrb(regX2, regX21, 12) // ai_protocol
		emitSyscallNum(sysSocket)
		if b.target.OS == "darwin" {
			b.emitBranchCond(condCS, ".arm_tcp_next_node")
		} else {
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condLT, ".arm_tcp_next_node")
		}
		b.emitMovReg(regX22, regX0)
		b.emitMovReg(regX0, regX22)
		if b.target.OS == "darwin" || b.target.OS == "android" {
			b.emitLdr(regX1, regX21, 32)
		} else {
			b.emitLdr(regX1, regX21, 24)
		}
		b.emitLdr(regX2, regX21, 16)
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitCall("__joss_socket_connect_cancellable")
			b.emitLoadImm64(regX3, ^uint64(1))
			b.emitCmp(regX0, regX3)
			b.emitBranchCond(condEQ, ".arm_tcp_cancelled")
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condNE, ".arm_tcp_close_next")
		} else {
			emitSyscallNum(sysConnect)
			if b.target.OS == "darwin" {
				b.emitBranchCond(condCS, ".arm_tcp_close_next")
			} else {
				b.emitCmp(regX0, regXZR)
				b.emitBranchCond(condNE, ".arm_tcp_close_next")
			}
		}
		b.emitLdr(regX0, regX29, 56)
		b.emitDynamicImportCall("c", "freeaddrinfo")
		b.emitLoadImm64(regX0, 80)
		b.emitCall("__joss_os_alloc")
		b.emitMovReg(regX23, regX0)
		b.emitLoadStringAddr(regX1, "Socket")
		b.emitStr(regX1, regX23, 0)
		b.emitStr(regX22, regX23, 8)
		b.emitMovReg(regX0, regX23)
		b.emitBranch(".arm_tcp_ret")

		b.defineLabel(".arm_tcp_cancelled")
		b.emitMovReg(regX0, regX22)
		emitSyscallNum(sysClose)
		b.emitLdr(regX0, regX29, 56)
		b.emitDynamicImportCall("c", "freeaddrinfo")
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitCall("fn_check_cancellation")
		}
		b.emitBranch(".arm_tcp_fail")

		b.defineLabel(".arm_tcp_close_next")
		b.emitMovReg(regX0, regX22)
		emitSyscallNum(sysClose)
		b.defineLabel(".arm_tcp_next_node")
		b.emitLdr(regX21, regX21, 40) // ai_next
		b.emitCmp(regX21, regXZR)
		b.emitBranchCond(condNE, ".arm_tcp_try_node")
		b.emitLdr(regX0, regX29, 56)
		b.emitDynamicImportCall("c", "freeaddrinfo")
		b.defineLabel(".arm_tcp_fail")
		b.emitLoadImm64(regX0, 0)
		b.defineLabel(".arm_tcp_ret")
		b.emitLdr(regX19, regX29, 16)
		b.emitLdr(regX20, regX29, 24)
		b.emitLdr(regX21, regX29, 32)
		b.emitLdr(regX22, regX29, 40)
		b.emitLdr(regX23, regX29, 48)
		b.emitEpilog(160)
	}

	b.emitSocketTLS()
}

func (b *ARM64Builder) emitNativeServerWindowsARM64() {
	if b.hasRelocTarget("fn_Server_start", "Server_start") {
		if _, exists := b.labels["fn_Server_start"]; !exists {
			b.defineLabel("fn_Server_start")
			b.defineLabel("Server_start")
			b.defineLabel(".srv_accept_loop")
			b.emitBranch("fn_HttpServer_start")
		}
	}
	if _, exists := b.labels["fn_Socket_listen"]; exists {
		return
	}

	b.emitSocketIPv4()
	// Socket::listen(host, port): Winsock is the Windows ABI primitive; HTTP
	// parsing, routing and request policy remain in pure Joss.
	b.defineLabel("fn_Socket_listen")
	b.defineLabel("Socket_listen")
	b.emitProlog(512)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)
	b.emitStr(regX0, regX29, 48) // bind host before parsing the port
	b.emitMovReg(regX19, regX1)
	b.emitLoadImm64(regX22, 80)
	b.emitCmp(regX19, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_sock_have_port")
	b.emitLoadImm64(regX3, 0x10000)
	b.emitCmp(regX19, regX3)
	b.emitBranchCond(condCS, ".arm_win_sock_parse_str")
	b.emitMovReg(regX22, regX19)
	b.emitBranch(".arm_win_sock_have_port")
	b.defineLabel(".arm_win_sock_parse_str")
	b.emitLoadImm64(regX21, 0)
	b.defineLabel(".arm_win_sock_parse_port")
	b.emitLdrb(regX2, regX19, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_sock_parsed")
	b.emitSubImm(regX2, regX2, 48)
	b.emitLoadImm64(regX3, 10)
	b.emitMul(regX21, regX21, regX3)
	b.emitAdd(regX21, regX21, regX2)
	b.emitAddImm(regX19, regX19, 1)
	b.emitBranch(".arm_win_sock_parse_port")
	b.defineLabel(".arm_win_sock_parsed")
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_sock_have_port")
	b.emitMovReg(regX22, regX21)
	b.defineLabel(".arm_win_sock_have_port")

	// WSAStartup(MAKEWORD(2,2), &WSADATA)
	b.emitLoadImm64(regX0, 0x0202)
	b.emitAddImm(regX1, regX29, 96)
	b.emitDynamicImportCall("ws2_32.dll", "WSAStartup")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_win_sock_fail")

	b.emitLoadImm64(regX0, 2) // AF_INET
	b.emitLoadImm64(regX1, 1) // SOCK_STREAM
	b.emitLoadImm64(regX2, 6) // IPPROTO_TCP
	b.emitDynamicImportCall("ws2_32.dll", "socket")
	b.emitLoadImm64(regX1, ^uint64(0))
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condEQ, ".arm_win_sock_fail")
	b.emitMovReg(regX19, regX0)

	// setsockopt(socket, SOL_SOCKET, SO_REUSEADDR, &one, sizeof(one))
	b.emitLoadImm64(regX0, 1)
	b.emitStr(regX0, regX29, 80)
	b.emitMovReg(regX0, regX19)
	b.emitLoadImm64(regX1, 0xFFFF)
	b.emitLoadImm64(regX2, 4)
	b.emitAddImm(regX3, regX29, 80)
	b.emitLoadImm64(regX4, 4)
	b.emitDynamicImportCall("ws2_32.dll", "setsockopt")

	// sockaddr_in { AF_INET, htons(port), parsed IPv4 address }
	b.emitStr(regXZR, regX29, 64)
	b.emitStr(regXZR, regX29, 72)
	b.emitLoadImm64(regX0, 2)
	b.emitStrb(regX0, regX29, 64)
	b.emitLoadImm64(regX3, 256)
	b.emitSDiv(regX4, regX22, regX3)
	b.emitMul(regX5, regX4, regX3)
	b.emitSub(regX6, regX22, regX5)
	b.emitStrb(regX4, regX29, 66)
	b.emitStrb(regX6, regX29, 67)

	b.emitSocketBindAddress(".arm_win_sock_close_fail", ".arm_win_sock_host_ready")

	b.emitMovReg(regX0, regX19)
	b.emitAddImm(regX1, regX29, 64)
	b.emitLoadImm64(regX2, 16)
	b.emitDynamicImportCall("ws2_32.dll", "bind")
	b.emitInst(0x2A0003E0) // mov w0, w0
	b.emitLoadImm64(regX1, 0xFFFFFFFF)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condEQ, ".arm_win_sock_close_fail")

	b.emitMovReg(regX0, regX19)
	b.emitLoadImm64(regX1, 128)
	b.emitDynamicImportCall("ws2_32.dll", "listen")
	b.emitInst(0x2A0003E0)
	b.emitLoadImm64(regX1, 0xFFFFFFFF)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condEQ, ".arm_win_sock_close_fail")

	b.emitLoadImm64(regX0, 72)
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX20, regX0)
	b.emitLoadStringAddr(regX1, "Socket")
	b.emitStr(regX1, regX20, 0)
	b.emitStr(regX19, regX20, 8)
	b.emitMovReg(regX0, regX20)
	b.emitBranch(".arm_win_sock_ret")
	b.defineLabel(".arm_win_sock_close_fail")
	b.emitMovReg(regX0, regX19)
	b.emitDynamicImportCall("ws2_32.dll", "closesocket")
	b.defineLabel(".arm_win_sock_fail")
	b.emitLoadImm64(regX0, 0)
	b.defineLabel(".arm_win_sock_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitEpilog(512)

	// Socket::accept(listener)
	b.defineLabel("fn_Socket_accept")
	b.defineLabel("Socket_accept")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_acc_fail")
	b.emitMovReg(regX20, regX0) // keep listener rooted while waiting
	b.emitLdr(regX19, regX0, 8)
	b.emitMovReg(regX0, regX19)
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitCall("__joss_socket_accept_cancellable")
	} else {
		b.emitCall("__joss_socket_wait_accept")
	}
	b.emitLoadImm64(regX1, ^uint64(0))
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condEQ, ".arm_win_acc_fail")
	b.emitMovReg(regX19, regX0)
	b.emitLoadImm64(regX0, 72)
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX20, regX0)
	b.emitLoadStringAddr(regX1, "Socket")
	b.emitStr(regX1, regX20, 0)
	b.emitStr(regX19, regX20, 8)
	b.emitMovReg(regX0, regX20)
	b.emitBranch(".arm_win_acc_ret")
	b.defineLabel(".arm_win_acc_fail")
	b.emitLoadImm64(regX0, 0)
	b.defineLabel(".arm_win_acc_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitEpilog(64)

	b.emitNativeWaitSafepoint("__joss_socket_wait_accept", "__joss_socket_accept_platform")
	b.emitProlog(16)
	b.emitLoadImm64(regX1, 0)
	b.emitLoadImm64(regX2, 0)
	b.emitDynamicImportCall("ws2_32.dll", "accept")
	b.emitEpilog(16)

	b.emitSocketReceiveBuffer()
	b.emitSocketReceiveWait()
	// Socket::receive(client, maxBytes)
	b.defineLabel("fn_Socket_receive")
	b.defineLabel("Socket_receive")
	b.defineLabel("fn_receive")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitUnboxX0IfBoxed(".arm_win_recv_unbox_done")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_recv_empty")
	b.emitMovReg(regX19, regX0) // sockObj
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condGT, ".arm_win_recv_have_max")
	b.emitLoadImm64(regX1, 4096)
	b.defineLabel(".arm_win_recv_have_max")
	b.emitLoadImm64(regX2, nativeSocketMaxReceive)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condHI, ".arm_win_recv_empty")
	b.emitMovReg(regX20, regX1)
	b.emitAddImm(regX0, regX20, 1)
	b.emitCall("__joss_socket_alloc_receive_buffer")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_recv_empty")
	b.emitMovReg(regX21, regX0)
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX21)
	b.emitMovReg(regX2, regX20)
	b.emitCall("__joss_socket_receive_into")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLE, ".arm_win_recv_zero")
	b.emitMovReg(regX20, regX0) // received length
	b.emitAdd(regX2, regX21, regX0)
	b.emitStrb(regXZR, regX2, 0)
	b.emitLoadImm64(regX3, 0)
	b.defineLabel(".arm_win_recv_scan_nul")
	b.emitCmp(regX3, regX20)
	b.emitBranchCond(condGE, ".arm_win_recv_text")
	b.emitAdd(regX4, regX21, regX3)
	b.emitLdrb(regX5, regX4, 0)
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_recv_binary")
	b.emitAddImm(regX3, regX3, 1)
	b.emitBranch(".arm_win_recv_scan_nul")
	b.defineLabel(".arm_win_recv_binary")
	b.emitLoadImm64(regX0, 24)
	b.emitCall("__joss_os_alloc")
	b.emitLoadImm64(regX1, 0x8192A3B400000008)
	b.emitStr(regX1, regX0, 0)
	b.emitStr(regX21, regX0, 8)
	b.emitStr(regX20, regX0, 16)
	b.emitBranch(".arm_win_recv_ret")
	b.defineLabel(".arm_win_recv_text")
	b.emitMovReg(regX0, regX21)
	b.emitBranch(".arm_win_recv_ret")
	b.defineLabel(".arm_win_recv_zero")
	b.emitStrb(regXZR, regX21, 0)
	b.emitMovReg(regX0, regX21)
	b.emitBranch(".arm_win_recv_ret")
	b.defineLabel(".arm_win_recv_empty")
	b.emitLoadStringAddr(regX0, "")
	b.defineLabel(".arm_win_recv_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitEpilog(64)

	b.emitNativeWaitSafepointArgs("__joss_socket_wait_read", "__joss_socket_read_platform", 3)
	b.emitProlog(16)
	b.emitLoadImm64(regX3, 0)
	b.emitDynamicImportCall("ws2_32.dll", "recv")
	b.emitInst(0x93407C00) // sign-extend recv's int result
	b.emitEpilog(16)

	// Socket::send(client, string)
	b.defineLabel("fn_Socket_send")
	b.defineLabel("Socket_send")
	b.defineLabel("fn_send")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitUnboxX0IfBoxed(".arm_win_send_unbox_done")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_send_zero")
	b.emitMovReg(regX19, regX0) // sockObj
	b.emitMovReg(regX20, regX1)
	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_rt_strlen")
	b.emitMovReg(regX21, regX0)
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_send_zero")
	b.emitLoadImm64(regX2, 0x400000)
	b.emitCmp(regX20, regX2)
	b.emitBranchCond(condLT, ".arm_win_send_zero")
	b.emitLdr(regX2, regX20, 0)
	b.emitLoadImm64(regX3, 0x8192A3B400000008)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condNE, ".arm_win_send_payload_ready")
	b.emitLdr(regX20, regX20, 8)
	b.defineLabel(".arm_win_send_payload_ready")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitMovReg(regX0, regX19)
		b.emitMovReg(regX1, regX20)
		b.emitMovReg(regX2, regX21)
		b.emitCall("__joss_socket_send_cancellable")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, ".arm_win_send_zero")
		b.emitBranch(".arm_win_send_ret")
	} else {
		b.emitLdr(regX0, regX19, 24) // tlsSsl
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_win_send_plain")
		b.emitMovReg(regX1, regX20)
		b.emitMovReg(regX2, regX21)
		b.emitLdr(regX16, regX19, 40) // SSL_write
		b.emitInst(0xD63F0200)
		b.emitInst(0x93407C00) // sxtw x0, w0
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, ".arm_win_send_zero")
		b.emitBranch(".arm_win_send_ret")
		b.defineLabel(".arm_win_send_plain")
		b.emitLdr(regX0, regX19, 8)
		b.emitMovReg(regX1, regX20)
		b.emitMovReg(regX2, regX21)
		b.emitLoadImm64(regX3, 0)
		b.emitDynamicImportCall("ws2_32.dll", "send")
		b.emitInst(0x2A0003E0)
		b.emitLoadImm64(regX1, 0xFFFFFFFF)
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condNE, ".arm_win_send_ret")
	}
	b.defineLabel(".arm_win_send_zero")
	b.emitLoadImm64(regX0, 0)
	b.defineLabel(".arm_win_send_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitEpilog(64)

	// Binary-safe send primitive.
	b.defineLabel("fn___joss_socket_send_raw")
	b.emitProlog(32)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_send_raw_zero")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitCall("__joss_socket_send_cancellable")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, ".arm_win_send_raw_zero")
		b.emitBranch(".arm_win_send_raw_ret")
	} else {
		b.emitLdr(regX4, regX0, 24) // tlsSsl
		b.emitCmp(regX4, regXZR)
		b.emitBranchCond(condEQ, ".arm_win_send_raw_plain")
		b.emitLdr(regX16, regX0, 40) // SSL_write
		b.emitMovReg(regX0, regX4)
		b.emitInst(0xD63F0200)
		b.emitInst(0x93407C00)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, ".arm_win_send_raw_zero")
		b.emitBranch(".arm_win_send_raw_ret")
		b.defineLabel(".arm_win_send_raw_plain")
		b.emitLdr(regX0, regX0, 8)
		b.emitLoadImm64(regX3, 0)
		b.emitDynamicImportCall("ws2_32.dll", "send")
		b.emitInst(0x2A0003E0)
		b.emitLoadImm64(regX1, 0xFFFFFFFF)
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condNE, ".arm_win_send_raw_ret")
	}
	b.defineLabel(".arm_win_send_raw_zero")
	b.emitLoadImm64(regX0, 0)
	b.defineLabel(".arm_win_send_raw_ret")
	b.emitEpilog(32)

	// Socket::close(socket)
	b.defineLabel("fn_Socket_close")
	b.defineLabel("Socket_close")
	b.defineLabel("fn_close")
	b.emitProlog(32)
	b.emitStr(regX19, regX29, 16)
	b.emitUnboxX0IfBoxed(".arm_win_close_unbox_done")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_close_done")
	b.emitMovReg(regX19, regX0)
	b.emitLdr(regX0, regX19, 24)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_close_check_ctx")
	b.emitLdr(regX16, regX19, 48) // SSL_shutdown
	b.emitInst(0xD63F0200)
	b.emitLdr(regX0, regX19, 24)
	b.emitLdr(regX16, regX19, 56) // SSL_free
	b.emitInst(0xD63F0200)
	b.emitStr(regXZR, regX19, 24)
	b.defineLabel(".arm_win_close_check_ctx")
	b.emitLdr(regX0, regX19, 16)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_close_plain")
	b.emitLdr(regX16, regX19, 64) // SSL_CTX_free
	b.emitInst(0xD63F0200)
	b.emitStr(regXZR, regX19, 16)
	b.defineLabel(".arm_win_close_plain")
	b.emitLdr(regX0, regX19, 8)
	b.emitDynamicImportCall("ws2_32.dll", "closesocket")
	b.defineLabel(".arm_win_close_done")
	b.emitLdr(regX19, regX29, 16)
	b.emitEpilog(32)

	// fn___joss_socket_recv_bytes(sockObj, maxBytes) -> x0 = array<int>
	b.defineLabel("fn___joss_socket_recv_bytes")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)
	b.emitStr(regX23, regX29, 48)
	b.emitStr(regX24, regX29, 56)
	b.emitUnboxX0IfBoxed(".arm_win_rb_unbox_done")

	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_rb_empty")
	b.emitMovReg(regX19, regX0)
	b.emitLdr(regX2, regX19, 8)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_rb_empty")

	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condGT, ".arm_win_rb_have_max")
	b.emitLoadImm64(regX1, 4096)
	b.defineLabel(".arm_win_rb_have_max")
	b.emitLoadImm64(regX2, nativeSocketMaxReceive)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condHI, ".arm_win_rb_empty")
	b.emitMovReg(regX20, regX1)
	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_socket_alloc_receive_buffer")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_rb_empty")
	b.emitMovReg(regX21, regX0)
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX21)
	b.emitMovReg(regX2, regX20)
	b.emitCall("__joss_socket_receive_into")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLE, ".arm_win_rb_empty")
	b.emitMovReg(regX22, regX0)
	b.emitCall("joss_arr_new")
	b.emitMovReg(regX24, regX0)
	b.emitLoadImm64(regX23, 0)
	b.defineLabel(".arm_win_rb_loop")
	b.emitCmp(regX23, regX22)
	b.emitBranchCond(condGE, ".arm_win_rb_done")
	b.emitAdd(regX2, regX21, regX23)
	b.emitLdrb(regX1, regX2, 0)
	b.emitMovReg(regX0, regX24)
	b.emitCall("joss_arr_push_i64")
	b.emitAddImm(regX23, regX23, 1)
	b.emitBranch(".arm_win_rb_loop")

	b.defineLabel(".arm_win_rb_done")
	b.emitMovReg(regX0, regX24)
	b.emitBranch(".arm_win_rb_ret")

	b.defineLabel(".arm_win_rb_empty")
	b.emitLoadImm64(regX0, 16)
	b.emitCall("joss_arr_new")

	b.defineLabel(".arm_win_rb_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitLdr(regX23, regX29, 48)
	b.emitLdr(regX24, regX29, 56)
	b.emitEpilog(64)

	// fn___joss_socket_send_bytes(sockObj, byteArr) -> x0 = bytesSent
	b.defineLabel("fn___joss_socket_send_bytes")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)
	b.emitStr(regX23, regX29, 48)
	b.emitStr(regX24, regX29, 56)
	b.emitUnboxX0IfBoxed(".arm_win_sb_unbox_x0_done")
	b.emitUnboxX1IfBoxed(".arm_win_sb_unbox_x1_done")

	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_sb_zero")
	b.emitMovReg(regX19, regX0)
	b.emitLdr(regX2, regX19, 8)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_sb_zero")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_sb_zero")
	b.emitLdr(regX20, regX1, 0)
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condLE, ".arm_win_sb_zero")
	b.emitLdr(regX22, regX1, 16)
	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX21, regX0)
	b.emitLoadImm64(regX23, 0)
	b.emitLoadImm64(regX24, 3)
	b.defineLabel(".arm_win_sb_loop")
	b.emitCmp(regX23, regX20)
	b.emitBranchCond(condGE, ".arm_win_sb_send")
	b.emitLslv(regX2, regX23, regX24)
	b.emitAdd(regX2, regX22, regX2)
	b.emitLdr(regX0, regX2, 0)
	b.emitAdd(regX2, regX21, regX23)
	b.emitStrb(regX0, regX2, 0)
	b.emitAddImm(regX23, regX23, 1)
	b.emitBranch(".arm_win_sb_loop")

	b.defineLabel(".arm_win_sb_send")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitMovReg(regX0, regX19)
		b.emitMovReg(regX1, regX21)
		b.emitMovReg(regX2, regX20)
		b.emitCall("__joss_socket_send_cancellable")
		b.emitBranch(".arm_win_sb_ret")
	} else {
		b.emitLdr(regX0, regX19, 24)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_win_sb_plain")
		b.emitMovReg(regX1, regX21)
		b.emitMovReg(regX2, regX20)
		b.emitLdr(regX16, regX19, 40)
		b.emitInst(0xD63F0200)
		b.emitInst(0x93407C00)
		b.emitBranch(".arm_win_sb_ret")

		b.defineLabel(".arm_win_sb_plain")
		b.emitLdr(regX0, regX19, 8)
		b.emitMovReg(regX1, regX21)
		b.emitMovReg(regX2, regX20)
		b.emitLoadImm64(regX3, 0)
		b.emitDynamicImportCall("ws2_32.dll", "send")
		b.emitInst(0x93407C00)
		b.emitBranch(".arm_win_sb_ret")
	}

	b.defineLabel(".arm_win_sb_zero")
	b.emitLoadImm64(regX0, 0)

	b.defineLabel(".arm_win_sb_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitLdr(regX23, regX29, 48)
	b.emitLdr(regX24, regX29, 56)
	b.emitEpilog(64)

	// Outbound hostname resolution and connect via Winsock.
	if b.hasRelocTarget("fn_Socket_tcp", "Socket_tcp", "fn_Socket_tls", "Socket_tls") {
		b.defineLabel("fn_Socket_tcp")
		b.defineLabel("Socket_tcp")
		b.emitProlog(160)
		b.emitStr(regX19, regX29, 16)
		b.emitStr(regX20, regX29, 24)
		b.emitStr(regX21, regX29, 32)
		b.emitStr(regX22, regX29, 40)
		b.emitStr(regX23, regX29, 48)
		b.emitMovReg(regX19, regX0)
		b.emitMovReg(regX20, regX1)
		for offset := uint32(56); offset <= 104; offset += 8 {
			b.emitStr(regXZR, regX29, offset)
		}
		b.emitLoadImm64(regX0, 0x0000000600000001)
		b.emitStr(regX0, regX29, 72)
		b.emitMovReg(regX0, regX19)
		b.emitMovReg(regX1, regX20)
		b.emitAddImm(regX2, regX29, 64)
		b.emitAddImm(regX3, regX29, 56)
		b.emitDynamicImportCall("ws2_32.dll", "getaddrinfo")
		b.emitInst(0x2A0003E0) // zero-extend W0
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_win_tcp_fail")
		b.emitLdr(regX21, regX29, 56)
		b.emitCmp(regX21, regXZR)
		b.emitBranchCond(condEQ, ".arm_win_tcp_fail")
		b.defineLabel(".arm_win_tcp_try_node")
		b.emitLdrb(regX0, regX21, 4)
		b.emitLdrb(regX1, regX21, 8)
		b.emitLdrb(regX2, regX21, 12)
		b.emitDynamicImportCall("ws2_32.dll", "socket")
		b.emitLoadImm64(regX1, 0xFFFFFFFFFFFFFFFF)
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condEQ, ".arm_win_tcp_next_node")
		b.emitMovReg(regX22, regX0)
		b.emitMovReg(regX0, regX22)
		b.emitLdr(regX1, regX21, 32)
		b.emitLdr(regX2, regX21, 16)
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitCall("__joss_socket_connect_cancellable")
			b.emitLoadImm64(regX3, ^uint64(1))
			b.emitCmp(regX0, regX3)
			b.emitBranchCond(condEQ, ".arm_win_tcp_cancelled")
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condNE, ".arm_win_tcp_close_next")
		} else {
			b.emitDynamicImportCall("ws2_32.dll", "connect")
			b.emitInst(0x2A0003E0)
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condNE, ".arm_win_tcp_close_next")
		}
		b.emitLdr(regX0, regX29, 56)
		b.emitDynamicImportCall("ws2_32.dll", "freeaddrinfo")
		b.emitLoadImm64(regX0, 80)
		b.emitCall("__joss_os_alloc")
		b.emitMovReg(regX23, regX0)
		b.emitLoadStringAddr(regX1, "Socket")
		b.emitStr(regX1, regX23, 0)
		b.emitStr(regX22, regX23, 8)
		b.emitMovReg(regX0, regX23)
		b.emitBranch(".arm_win_tcp_ret")
		b.defineLabel(".arm_win_tcp_cancelled")
		b.emitMovReg(regX0, regX22)
		b.emitDynamicImportCall("ws2_32.dll", "closesocket")
		b.emitLdr(regX0, regX29, 56)
		b.emitDynamicImportCall("ws2_32.dll", "freeaddrinfo")
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitCall("fn_check_cancellation")
		}
		b.emitBranch(".arm_win_tcp_fail")
		b.defineLabel(".arm_win_tcp_close_next")
		b.emitMovReg(regX0, regX22)
		b.emitDynamicImportCall("ws2_32.dll", "closesocket")
		b.defineLabel(".arm_win_tcp_next_node")
		b.emitLdr(regX21, regX21, 40)
		b.emitCmp(regX21, regXZR)
		b.emitBranchCond(condNE, ".arm_win_tcp_try_node")
		b.emitLdr(regX0, regX29, 56)
		b.emitDynamicImportCall("ws2_32.dll", "freeaddrinfo")
		b.defineLabel(".arm_win_tcp_fail")
		b.emitLoadImm64(regX0, 0)
		b.defineLabel(".arm_win_tcp_ret")
		b.emitLdr(regX19, regX29, 16)
		b.emitLdr(regX20, regX29, 24)
		b.emitLdr(regX21, regX29, 32)
		b.emitLdr(regX22, regX29, 40)
		b.emitLdr(regX23, regX29, 48)
		b.emitEpilog(160)
	}

	b.emitSocketTLS()
}
