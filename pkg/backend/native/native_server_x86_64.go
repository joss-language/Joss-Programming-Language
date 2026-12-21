package native

// emitSocketSyscall selects the native x86_64 syscall namespace. Darwin uses
// the BSD syscall number with the 0x2000000 class prefix; Linux uses the raw
// syscall number.
func (b *MachineCodeBuilder) emitSocketSyscall(linux, darwin uint32) {
	number := linux
	if b.target.OS == "darwin" {
		number = 0x02000000 | darwin
	}
	b.emitX64MoveInt(x64RAX, number)
}

func (b *MachineCodeBuilder) emitPlatformImportCall(library, symbol string) {
	if b.target.OS == "windows" {
		library = normalizeWindowsDLL(library)
	} else if b.target.OS == "darwin" {
		library = normalizeMachODylib(library)
	} else if library == "" || library == "c" || library == "libc" {
		library = "libc.so.6"
	}
	key := b.registerDynamicImport(library, symbol)
	if b.target.OS == "linux" || b.target.OS == "android" {
		b.elfImport(symbol)
		return
	}
	b.ripReference("import", 0, machineReloc{kind: relocDynamicIAT, dynamicIATKey: key})
}

// emitNativeServer emits the Socket networking primitives for x86_64 (Windows Winsock2 & POSIX syscalls)
func (b *MachineCodeBuilder) emitNativeServer() {
	if _, exists := b.labels["joss_socket_accept_fd"]; exists {
		return
	}

	b.defineLabel("joss_socket_type_id")
	b.emitLeaRAXString("Socket")
	b.emitX64Form("Return")
	if b.needsSocketClose() {
		for _, cb := range socketTLSCallbacks {
			b.defineLabel(cb.name)
			b.emitX64Form("SubtractSmall", x64RSP, 40)
			b.emitX64Memory("Load", x64RAX, x64RCX, int32(cb.offset))
			arg := x64RCX
			if b.target.OS != "windows" {
				arg = x64RDI
			}
			b.emitX64Form("Mov", arg, x64RDX)
			b.emitX64Register("Call", x64RAX)
			b.emitX64Form("AddSmall", x64RSP, 40)
			b.emitX64Form("Return")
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
		if b.target.OS == "windows" {
			b.emitX64Form("SubtractSmall", x64RSP, 40)
			b.emitMovRAXData(dataOffClosesocket)
			b.emitX64Register("Call", x64RAX)
			b.emitX64Form("AddSmall", x64RSP, 40)
		} else {
			b.emitX64Form("Mov", x64RDI, x64RCX)
			b.emitSocketSyscall(3, 6)
			b.emitX64Form("Syscall")
		}
		b.emitX64Form("Return")
	}
	if b.hasRelocTarget("fn_Socket_listen", "Socket_listen") {
		b.emitSocketListen()
	}

	// Return the physical descriptor. The Joss owner retains the listener
	// across this wait and adopts the accepted socket.
	b.defineLabel("joss_socket_accept_fd")
	accept := "__joss_socket_wait_accept"
	if usesFutureIOCancellation(b.target, b.prog) {
		accept = "__joss_socket_accept_cancellable"
	}
	if b.target.OS != "darwin" {
		b.emitJmpLabel(accept)
	} else {
		b.emitX64Register("Push", x64R14)
		b.emitX64Form("SubtractSmall", x64RSP, 48)
		b.emitCallLabel(accept)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJlLabel(".sock_posix_acc_fail")
		b.emitX64Form("Mov", x64R14, x64RAX)
		// setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof(one))
		b.emitX64Form("Write32MemoryStack", x64RSP, 1) // mov dword [rsp], 1
		b.emitX64Form("Mov", x64RDI, x64R14)           // mov rdi, r14
		b.emitX64MoveInt(x64RSI, 0xffff)               // mov esi, SOL_SOCKET
		b.emitX64MoveInt(x64RDX, 0x1022)               // mov edx, SO_NOSIGPIPE
		b.emitX64Form("Mov", x64R10, x64RSP)           // mov r10, rsp
		b.emitX64MoveInt(x64R8, 4)                     // mov r8d, 4
		b.emitSocketSyscall(54, 105)
		b.emitX64Form("Syscall")
		b.emitJaeLabel(".sock_posix_acc_configured")
		b.emitX64Form("Mov", x64RCX, x64R14)
		b.emitCallLabel("joss_socket_release")
		b.emitJmpLabel(".sock_posix_acc_fail")
		b.defineLabel(".sock_posix_acc_configured")

		b.emitX64Form("Mov", x64RAX, x64R14)
		b.emitJmpLabel(".sock_posix_acc_ret")
		b.defineLabel(".sock_posix_acc_fail")
		b.emitX64Form("Set64", x64RAX, ^uint32(0))
		b.defineLabel(".sock_posix_acc_ret")
		b.emitX64Form("AddSmall", x64RSP, 48)
		b.emitX64Register("Pop", x64R14)
		b.emitX64Form("Return")
	}
	b.emitNativeWaitSafepoint("__joss_socket_wait_accept", "__joss_socket_accept_platform")
	if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40) // shadow space and stack alignment
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitX64Pair32("Xor32", x64R8, x64R8)
		b.emitMovRAXData(dataOffAccept)
		b.emitX64Register("Call", x64RAX)
		b.emitX64Form("AddSmall", x64RSP, 40)
	} else {
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Pair32("Xor32", x64RSI, x64RSI)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX) // save rdi/rsi, pass fd and two nulls
		b.emitSocketSyscall(43, 30)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI, x64RDI)
		if b.target.OS == "darwin" {
			b.emitJaeLabel(".sock_platform_accepted")
			b.emitX64Form("Set64", x64RAX, 0xffffffff) // normalize Darwin errno to -1
			b.defineLabel(".sock_platform_accepted")
		}
	}
	b.emitX64Form("Return")

	b.emitSocketReceiveWait()
	b.emitNativeWaitSafepointArgs("__joss_socket_wait_read", "__joss_socket_read_platform", 3)
	if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40)
		b.emitX64Pair32("Xor32", x64R9, x64R9) // shadow space; flags = 0
		b.emitMovRAXData(dataOffRecv)
		b.emitX64Register("Call", x64RAX)
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Form("SignExtend32", x64RAX, x64RAX) // sign-extend recv's int result
	} else {
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Form("Mov", x64RSI, x64RDX)
		b.emitX64Form("Mov", x64RDX, x64R8) // save rdi/rsi and pass fd, buffer, size
		b.emitSocketSyscall(0, 3)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI, x64RDI)
		if b.target.OS == "darwin" {
			b.emitJaeLabel(".sock_platform_read_done")
			b.emitX64Form("Set64", x64RAX, 0xffffffff) // normalize Darwin errno to -1
			b.defineLabel(".sock_platform_read_done")
		}
	}
	b.emitX64Form("Return")

	// Joss selects the transport before entering a physical adapter.
	if !usesFutureIOCancellation(b.target, b.prog) {
		b.defineLabel("joss_socket_tls_send")
		b.emitX64Memory("Load", x64R9, x64RCX, 40) // SSL_write
		b.emitX64Memory("Load", x64RCX, x64RCX, 24)
		b.emitJmpLabel(".socket_ssl_call")
	}
	b.defineLabel("joss_socket_send_platform") // fd, buffer, size
	if usesFutureIOCancellation(b.target, b.prog) {
		b.emitJmpLabel("__joss_socket_send_cancellable")
	} else if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40)
		b.emitX64Pair32("Xor32", x64R9, x64R9)
		b.emitMovRAXData(dataOffSend)
		b.emitX64Register("Call", x64RAX)
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Form("SignExtend32", x64RAX, x64RAX)
		b.emitX64Form("Return")
	} else {
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Form("Mov", x64RSI, x64RDX)
		b.emitX64Form("Mov", x64RDX, x64R8)
		b.emitSocketSyscall(1, 4)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI, x64RDI)
		if b.target.OS == "darwin" {
			b.emitJaeLabel(".socket_send_done")
			b.emitX64Form("Set64", x64RAX, 0xffffffff)
			b.defineLabel(".socket_send_done")
		}
		b.emitX64Form("Return")
	}

	if b.hasRelocTarget("fn_Socket_tcp", "Socket_tcp", "fn_Socket_tls", "Socket_tls") {
		b.emitSocketDial()
	}

	b.emitSocketTLS()
}

func (b *MachineCodeBuilder) emitSocketListen() {
	// Keep the Windows shadow area separate from optval and sockaddr_in.
	b.defineLabel("joss_listener_open")
	b.emitX64Register("Push", x64R14)
	b.emitX64Form("SubtractSmall", x64RSP, 48)
	if b.target.OS == "windows" {
		// socket(AF_INET=2, SOCK_STREAM=1, IPPROTO_TCP=6)
		b.emitX64MoveInt(x64RCX, 2) // mov ecx, 2
		b.emitX64MoveInt(x64RDX, 1) // mov edx, 1
		b.emitX64MoveInt(x64R8, 6)  // mov r8d, 6
		b.emitMovRAXData(dataOffSocket)
		b.emitX64Register("Call", x64RAX)           // call socket
		b.emitX64Form("Compare64Imm8", x64RAX, 255) // cmp rax, -1
		b.emitJeLabel(".listener_open_failed")
		b.emitX64Form("Mov", x64R14, x64RAX) // mov r14, rax (listenSock)

		// setsockopt(listenSock, SOL_SOCKET=0xFFFF, SO_REUSEADDR=4, &optval=1, 4)
		b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 40, 1) // mov dword ptr [rsp + 40], 1 (optval)
		b.emitX64Form("Mov", x64RCX, x64R14)                      // mov rcx, r14 (listenSock)
		b.emitX64MoveInt(x64RDX, 0xffff)                          // mov edx, 0xFFFF (SOL_SOCKET)
		b.emitX64MoveInt(x64R8, 4)                                // mov r8d, 4 (SO_REUSEADDR)
		b.emitX64Memory("Address", x64R9, x64RSP, 40)             // lea r9, [rsp + 40] (&optval)
		b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 32, 4) // mov dword ptr [rsp + 32], 4 (optlen)
		b.emitMovRAXData(dataOffSetsockopt)
		b.emitX64Register("Call", x64RAX) // call setsockopt

	} else {
		// socket(AF_INET=2, SOCK_STREAM=1, 0): Linux 41, Darwin 97.
		b.emitX64MoveInt(x64RDI, 2)              // mov edi, 2
		b.emitX64MoveInt(x64RSI, 1)              // mov esi, 1
		b.emitX64Pair32("Xor32", x64RDX, x64RDX) // xor edx, edx
		b.emitSocketSyscall(41, 97)
		b.emitX64Form("Syscall") // syscall
		if b.target.OS == "darwin" {
			b.emitJbLabel(".listener_open_failed") // Darwin reports syscall errors in CF.
		} else {
			b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
			b.emitJlLabel(".listener_open_failed")
		}
		b.emitX64Form("Mov", x64R14, x64RAX) // mov r14, rax (fd)

		// setsockopt(fd, SOL_SOCKET=1, SO_REUSEADDR=2, &opt=1, 4)
		b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 40, 1) // mov dword ptr [rsp+40], 1
		b.emitX64Form("Mov", x64RDI, x64R14)                      // mov rdi, r14
		if b.target.OS == "darwin" {
			b.emitX64MoveInt(x64RSI, 0xffff) // mov esi, 0xffff (SOL_SOCKET)
			b.emitX64MoveInt(x64RDX, 4)      // mov edx, 4 (SO_REUSEADDR)
		} else {
			b.emitX64MoveInt(x64RSI, 1) // mov esi, 1 (SOL_SOCKET)
			b.emitX64MoveInt(x64RDX, 2) // mov edx, 2 (SO_REUSEADDR)
		}
		b.emitX64Memory("Address", x64RCX, x64RSP, 40) // lea rcx, [rsp+40]
		b.emitX64Form("Mov", x64R10, x64RCX)           // mov r10, rcx
		b.emitX64MoveInt(x64R8, 4)                     // mov r8d, 4
		b.emitSocketSyscall(54, 105)
		b.emitX64Form("Syscall")

	}
	b.emitX64Form("Mov", x64RAX, x64R14)
	b.emitJmpLabel(".listener_open_return")
	b.defineLabel(".listener_open_failed")
	b.emitX64Form("Set64", x64RAX, ^uint32(0))
	b.defineLabel(".listener_open_return")
	b.emitX64Form("AddSmall", x64RSP, 48)
	b.emitX64Register("Pop", x64R14)
	b.emitX64Form("Return")

	// Internal ABI: rcx is the descriptor, rdx is the packed endpoint or backlog.
	b.defineLabel("joss_listener_bind")
	b.emitX64Form("SubtractSmall", x64RSP, 56)
	b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 32)
	b.emitX64Form("Word32", 0)
	b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 40)
	b.emitX64Form("Word32", 0)
	if b.target.OS == "darwin" {
		b.emitX64Form("WriteWordStackOffset8", 32, 528)
	} else {
		b.emitX64Form("WriteWordStackOffset8", 32, 2)
	}
	b.emitX64Memory("Store", x64RDX, x64RSP, 34)
	if b.target.OS == "windows" {
		b.emitX64Memory("Address", x64RDX, x64RSP, 32)
		b.emitX64MoveInt(x64R8, 16)
		b.emitMovRAXData(dataOffBind)
		b.emitX64Register("Call", x64RAX)
	} else {
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Memory("Address", x64RSI, x64RSP, 32)
		b.emitX64MoveInt(x64RDX, 16)
		b.emitSocketSyscall(49, 104)
		b.emitX64Form("Syscall")
	}
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Form("Return")

	b.defineLabel("joss_listener_start")
	if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40)
		b.emitMovRAXData(dataOffListen)
		b.emitX64Register("Call", x64RAX)
		b.emitX64Form("AddSmall", x64RSP, 40)
	} else {
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Form("Mov", x64RSI, x64RDX)
		b.emitSocketSyscall(50, 106)
		b.emitX64Form("Syscall")
	}
	b.emitX64Form("Return")

}

// The Joss owner iterates the borrowed addrinfo list and transfers only a
// connected descriptor. The adapter publishes a Socket or raises cancellation.
func (b *MachineCodeBuilder) emitSocketDial() {
	b.defineLabel("joss_dial_resolve")
	b.emitX64Form("SubtractSmall", x64RSP, 104)
	// addrinfo hints [rsp+48], result pointer [rsp+40].
	for offset := byte(0x28); offset <= 0x58; offset += 8 {
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, uint32(offset))
		b.emitX64Form("Word32", 0)
	}
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 56, 1) // ai_socktype = SOCK_STREAM
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 60, 6) // ai_protocol = IPPROTO_TCP
	if b.target.OS == "windows" {
		b.emitX64Memory("Address", x64R8, x64RSP, 48) // r8 = &hints
		b.emitX64Memory("Address", x64R9, x64RSP, 40) // r9 = &result
		b.emitPlatformImportCall("ws2_32.dll", "getaddrinfo")
	} else {
		b.emitX64Form("Mov", x64RDI, x64RCX)           // rdi = host
		b.emitX64Form("Mov", x64RSI, x64RDX)           // rsi = service
		b.emitX64Memory("Address", x64RDX, x64RSP, 48) // rdx = &hints
		b.emitX64Memory("Address", x64RCX, x64RSP, 40) // rcx = &result
		b.emitPlatformImportCall("c", "getaddrinfo")
	}
	b.emitX64Pair32("Test32", x64RAX, x64RAX)

	b.emitJneLabel(".dial_resolve_fail")
	b.emitX64Memory("Load", x64RAX, x64RSP, 40)
	b.emitJmpLabel(".dial_resolve_return")
	b.defineLabel(".dial_resolve_fail")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.defineLabel(".dial_resolve_return")
	b.emitX64Form("AddSmall", x64RSP, 104)
	b.emitX64Form("Return")

	b.defineLabel("joss_dial_next")
	b.emitX64Memory("Load", x64RAX, x64RCX, 40)
	b.emitX64Form("Return")
	b.defineLabel("joss_dial_free")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	if b.target.OS == "windows" {
		b.emitPlatformImportCall("ws2_32.dll", "freeaddrinfo")
	} else {
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitPlatformImportCall("c", "freeaddrinfo")
	}
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")

	b.defineLabel("joss_dial_open")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitX64Form("Mov", x64R10, x64RCX)
	// socket(ai_family, ai_socktype, ai_protocol)
	if b.target.OS == "windows" {
		b.emitX64Form("ReadRegister32ExtOffset8", x64RCX, x64R10, 4)
		b.emitX64Form("ReadRegister32ExtOffset8", x64RDX, x64R10, 8)
		b.emitX64Form("ReadRegister32ExtOffset8", x64R8, x64R10, 12)
		b.emitPlatformImportCall("ws2_32.dll", "socket")
		b.emitX64Form("Compare64Imm8", x64RAX, 255)
		b.emitJeLabel(".dial_open_fail")
	} else {
		b.emitX64Form("ReadRegister32ExtOffset8", x64RDI, x64R10, 4)
		b.emitX64Form("ReadRegister32ExtOffset8", x64RSI, x64R10, 8)
		b.emitX64Form("ReadRegister32ExtOffset8", x64RDX, x64R10, 12)
		b.emitSocketSyscall(41, 97)
		b.emitX64Form("Syscall")
		if b.target.OS == "darwin" {
			b.emitJbLabel(".dial_open_fail")
		} else {
			b.emitX64Form("Test", x64RAX, x64RAX)
			b.emitJlLabel(".dial_open_fail")
		}
	}

	b.emitJmpLabel(".dial_open_return")
	b.defineLabel(".dial_open_fail")
	b.emitX64Form("Set64", x64RAX, ^uint32(0))
	b.defineLabel(".dial_open_return")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")

	if b.target.OS == "darwin" && !usesFutureIOCancellation(b.target, b.prog) {
		b.emitDarwinSocketPoll()
		b.emitDarwinSocketModeOps()
	}
	b.defineLabel("joss_dial_connect")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitX64Form("Mov", x64R10, x64RDX)
	// connect(fd, ai_addr, ai_addrlen)
	addrOffset := byte(24)
	if b.target.OS == "windows" || b.target.OS == "darwin" || b.target.OS == "android" {
		addrOffset = 32
	}
	if usesFutureIOCancellation(b.target, b.prog) {
		b.emitX64Memory("Load", x64RDX, x64R10, int32(addrOffset))   // rdx = ai_addr
		b.emitX64Form("ReadRegister32ExtOffset8", x64R8, x64R10, 16) // r8d = ai_addrlen
		b.emitCallLabel("__joss_socket_connect_cancellable")
	} else if b.target.OS == "windows" {
		b.emitX64Memory("Load", x64RDX, x64R10, int32(addrOffset))
		b.emitX64Form("ReadRegister32ExtOffset8", x64R8, x64R10, 16)
		b.emitPlatformImportCall("ws2_32.dll", "connect")
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJneLabel(".dial_connect_fail")
	} else {
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Memory("Load", x64RSI, x64R10, int32(addrOffset))
		b.emitX64Form("ReadRegister32ExtOffset8", x64RDX, x64R10, 16)
		if b.target.OS == "darwin" {
			b.emitX64Form("SubtractSmall", x64RSP, 16)
			b.emitX64Form("WriteRegister32StackOffset8", x64RDI, x64RSP, 32)
			b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 36, 4)
			b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 40, 0xffffffff)
			b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 44, 0)
			b.emitX64Memory("Address", x64RCX, x64RSP, 32)
			b.emitMovX64(8, 2)
			b.emitMovX64(2, 6)
			b.emitX64MoveInt(x64R9, darwinInProgress)
			b.emitCallLabel("fn___joss_socket_connect_wait")
			b.emitX64Form("AddSmall", x64RSP, 16)
		} else {
			b.emitSocketSyscall(42, 98)
			b.emitX64Form("Syscall")
			b.emitX64Form("Test", x64RAX, x64RAX)
			b.emitJneLabel(".dial_connect_fail")
		}
	}

	b.emitJmpLabel(".dial_connect_return")
	b.defineLabel(".dial_connect_fail")
	b.emitX64Form("Set64", x64RAX, ^uint32(0))
	b.defineLabel(".dial_connect_return")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
}
