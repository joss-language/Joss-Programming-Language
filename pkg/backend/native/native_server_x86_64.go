package native

func (b *MachineCodeBuilder) emitUnboxRCXIfBoxed(skipLabel string) {
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x01, 0x00) // cmp rcx, 0x10000
	b.emitJlLabel(skipLabel)
	b.emitBytes(0x4C, 0x8B, 0x11)                         // mov r10, [rcx]
	b.emitBytes(0x49, 0xC1, 0xEA, 0x20)                   // shr r10, 32
	b.emitBytes(0x41, 0x81, 0xFA, 0xB4, 0xA3, 0x92, 0x81) // cmp r10d, 0x8192A3B4
	b.emitJneLabel(skipLabel)
	b.emitBytes(0x48, 0x8B, 0x49, 0x08) // mov rcx, [rcx + 8]
	b.defineLabel(skipLabel)
}

func (b *MachineCodeBuilder) emitUnboxRDXIfBoxed(skipLabel string) {
	b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x01, 0x00) // cmp rdx, 0x10000
	b.emitJlLabel(skipLabel)
	b.emitBytes(0x4C, 0x8B, 0x12)                         // mov r10, [rdx]
	b.emitBytes(0x49, 0xC1, 0xEA, 0x20)                   // shr r10, 32
	b.emitBytes(0x41, 0x81, 0xFA, 0xB4, 0xA3, 0x92, 0x81) // cmp r10d, 0x8192A3B4
	b.emitJneLabel(skipLabel)
	b.emitBytes(0x48, 0x8B, 0x52, 0x08) // mov rdx, [rdx + 8]
	b.defineLabel(skipLabel)
}

// emitSocketSyscall selects the native x86_64 syscall namespace. Darwin uses
// the BSD syscall number with the 0x2000000 class prefix; Linux uses the raw
// syscall number.
func (b *MachineCodeBuilder) emitSocketSyscall(linux, darwin uint32) {
	b.emitBytes(0xB8) // mov eax, imm32
	if b.target.OS == "darwin" {
		b.emitU32(0x02000000 | darwin)
		return
	}
	b.emitU32(linux)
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
	b.emitBytes(0xFF, 0x15)
	patchOffset := b.text.Len()
	b.emitU32(0)
	if b.target.OS == "linux" || b.target.OS == "android" {
		b.elfRelocs = append(b.elfRelocs, ELFRelocPatch{TextOffset: uint32(patchOffset), Symbol: symbol})
		return
	}
	b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOffset, dynamicIATKey: key})
}

// emitNativeServer emits the Socket networking primitives for x86_64 (Windows Winsock2 & POSIX syscalls)
// and delegates Server::start to Pure Joss Standard Library (fn_HttpServer_start).
func (b *MachineCodeBuilder) emitNativeServer() {
	// Server::start is only a thin ABI adapter when its Pure Joss owner is part
	// of the program. Socket primitives alone must not create a fake server path.
	if b.hasRelocTarget("fn_Server_start", "Server_start") {
		if _, exists := b.labels["fn_Server_start"]; !exists {
			b.defineLabel("fn_Server_start")
			b.defineLabel("Server_start")
			b.defineLabel(".srv_accept_loop")
			b.emitJmpLabel("fn_HttpServer_start")
		}
	}
	if _, exists := b.labels["fn_Socket_listen"]; exists {
		return
	}

	// 2. Windows Winsock initializer helper (now initialized in __joss_os_init)
	if b.target.OS == "windows" {
		b.defineLabel("__joss_ws2_init")
		b.emitBytes(0xC3) // ret
	}

	b.emitSocketIPv4()

	// 3. fn_Socket_listen(rcx = host, rdx = portStr) -> rax = Socket Object
	b.defineLabel("fn_Socket_listen")
	b.defineLabel("Socket_listen")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                   // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56) // push rbx, r12..r14 (4 pushes = 32 bytes)
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 0x40) // sub rsp, 64 (shadow space and sockaddr)
		b.emitUnboxRCXIfBoxed(".sock_win_host_unboxed")
		b.emitBytes(0x49, 0x89, 0xCD) // mov r13, rcx (host)
		// rcx = host, rdx = port (can be integer or string pointer)
		b.emitBytes(0x41, 0xBC, 0x50, 0x00, 0x00, 0x00) // mov r12d, 80 (default)
		b.emitBytes(0x48, 0x85, 0xD2)                   // test rdx, rdx
		b.emitJeLabel(".sock_win_have_port")
		b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x01, 0x00) // cmp rdx, 0x10000
		b.emitJgeLabel(".sock_win_parse_str")
		// Integer port
		b.emitBytes(0x41, 0x89, 0xD4) // mov r12d, edx
		b.emitJmpLabel(".sock_win_have_port")

		b.defineLabel(".sock_win_parse_str")
		b.emitBytes(0x31, 0xDB) // xor ebx, ebx
		b.defineLabel(".sock_win_parse_port")
		b.emitBytes(0x0F, 0xB6, 0x02) // movzx eax, byte ptr [rdx]
		b.emitBytes(0x84, 0xC0)       // test al, al
		b.emitJeLabel(".sock_win_parsed")
		b.emitBytes(0x3C, 0x30) // cmp al, '0'
		b.emitJbLabel(".sock_win_parsed")
		b.emitBytes(0x3C, 0x39) // cmp al, '9'
		b.emitJaLabel(".sock_win_parsed")
		b.emitBytes(0x2C, 0x30)       // sub al, '0'
		b.emitBytes(0x6B, 0xDB, 0x0A) // imul ebx, ebx, 10
		b.emitBytes(0x01, 0xC3)       // add ebx, eax
		b.emitBytes(0x48, 0xFF, 0xC2) // inc rdx
		b.emitJmpLabel(".sock_win_parse_port")
		b.defineLabel(".sock_win_parsed")
		b.emitBytes(0x85, 0xDB) // test ebx, ebx
		b.emitJeLabel(".sock_win_have_port")
		b.emitBytes(0x41, 0x89, 0xDC) // mov r12d, ebx
		b.defineLabel(".sock_win_have_port")

		// socket(AF_INET=2, SOCK_STREAM=1, IPPROTO_TCP=6)
		b.emitBytes(0xB9, 0x02, 0x00, 0x00, 0x00)       // mov ecx, 2
		b.emitBytes(0xBA, 0x01, 0x00, 0x00, 0x00)       // mov edx, 1
		b.emitBytes(0x41, 0xB8, 0x06, 0x00, 0x00, 0x00) // mov r8d, 6
		b.emitMovRAXData(dataOffSocket)
		b.emitBytes(0xFF, 0xD0)             // call socket
		b.emitBytes(0x48, 0x83, 0xF8, 0xFF) // cmp rax, -1
		b.emitJeLabel(".sock_listen_fail")
		b.emitBytes(0x49, 0x89, 0xC6) // mov r14, rax (listenSock)

		// setsockopt(listenSock, SOL_SOCKET=0xFFFF, SO_REUSEADDR=4, &optval=1, 4)
		b.emitBytes(0xC7, 0x44, 0x24, 0x28, 0x01, 0x00, 0x00, 0x00) // mov dword ptr [rsp + 40], 1 (optval)
		b.emitBytes(0x4C, 0x89, 0xF1)                               // mov rcx, r14 (listenSock)
		b.emitBytes(0xBA, 0xFF, 0xFF, 0x00, 0x00)                   // mov edx, 0xFFFF (SOL_SOCKET)
		b.emitBytes(0x41, 0xB8, 0x04, 0x00, 0x00, 0x00)             // mov r8d, 4 (SO_REUSEADDR)
		b.emitBytes(0x4C, 0x8D, 0x4C, 0x24, 0x28)                   // lea r9, [rsp + 40] (&optval)
		b.emitBytes(0xC7, 0x44, 0x24, 0x20, 0x04, 0x00, 0x00, 0x00) // mov dword ptr [rsp + 32], 4 (optlen)
		b.emitMovRAXData(dataOffSetsockopt)
		b.emitBytes(0xFF, 0xD0) // call setsockopt

		// sockaddr_in at [rsp + 48]
		b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x30, 0x00, 0x00, 0x00, 0x00) // zero sockaddr[0..7]
		b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x38, 0x00, 0x00, 0x00, 0x00) // zero sockaddr[8..15]
		b.emitBytes(0x66, 0xC7, 0x44, 0x24, 0x30, 0x02, 0x00)             // sin_family = AF_INET (2)
		// htons(r12d) -> sin_port at [rsp + 50]
		b.emitBytes(0x41, 0x8B, 0xC4)             // mov eax, r12d
		b.emitBytes(0x86, 0xC4)                   // xchg al, ah
		b.emitBytes(0x66, 0x89, 0x44, 0x24, 0x32) // mov [rsp + 50], ax
		b.emitBytes(0x4D, 0x85, 0xED)             // test r13, r13
		b.emitJeLabel(".sock_listen_close_fail")
		b.emitBytes(0x4C, 0x89, 0xE9) // mov rcx, r13
		b.emitLeaRDXString("localhost")
		b.emitCallLabel("__joss_rt_strcmp")
		b.emitBytes(0x85, 0xC0)
		b.emitJneLabel(".sock_win_parse_host")
		b.emitLeaRDXString("127.0.0.1")
		b.emitBytes(0x49, 0x89, 0xD5) // mov r13, rdx
		b.defineLabel(".sock_win_parse_host")
		b.emitBytes(0x4C, 0x89, 0xE9)             // rcx = host
		b.emitBytes(0x48, 0x8D, 0x54, 0x24, 0x34) // rdx = sin_addr
		b.emitCallLabel("__joss_socket_ipv4")
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(".sock_listen_close_fail")

		// bind(listenSock, &sockaddr, 16)
		b.emitBytes(0x4C, 0x89, 0xF1)                   // mov rcx, r14
		b.emitBytes(0x48, 0x8D, 0x54, 0x24, 0x30)       // lea rdx, [rsp + 48]
		b.emitBytes(0x41, 0xB8, 0x10, 0x00, 0x00, 0x00) // mov r8d, 16
		b.emitMovRAXData(dataOffBind)
		b.emitBytes(0xFF, 0xD0) // call bind
		b.emitBytes(0x85, 0xC0) // test eax, eax
		b.emitJneLabel(".sock_listen_close_fail")

		// listen(listenSock, 128)
		b.emitBytes(0x4C, 0x89, 0xF1)             // mov rcx, r14
		b.emitBytes(0xBA, 0x80, 0x00, 0x00, 0x00) // mov edx, 128
		b.emitMovRAXData(dataOffListen)
		b.emitBytes(0xFF, 0xD0) // call listen
		b.emitBytes(0x85, 0xC0) // test eax, eax
		b.emitJneLabel(".sock_listen_close_fail")

		// Success: allocate Socket Object (72 bytes: [0]=className, [8]=fd, [16..64]=TLS state)
		b.emitBytes(0xB9, 0x48, 0x00, 0x00, 0x00) // mov ecx, 72
		b.emitCallLabel("__joss_os_alloc")
		b.emitLeaRDXString("Socket")
		b.emitBytes(0x48, 0x89, 0x10)       // mov [rax], rdx
		b.emitBytes(0x4C, 0x89, 0x70, 0x08) // mov [rax + 8], r14 (sockFd)
		b.emitJmpLabel(".sock_listen_ret")

		b.defineLabel(".sock_listen_close_fail")
		b.emitBytes(0x4C, 0x89, 0xF1) // mov rcx, r14
		b.emitMovRAXData(dataOffClosesocket)
		b.emitBytes(0xFF, 0xD0) // call closesocket

		b.defineLabel(".sock_listen_fail")
		b.emitBytes(0x48, 0x31, 0xC0) // xor rax, rax (null)

		b.defineLabel(".sock_listen_ret")
		b.emitBytes(0x48, 0x83, 0xC4, 0x40)                               // add rsp, 64
		b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3) // pop r14..r12, rbx, rbp; ret
	} else {
		// POSIX (x86_64): rcx = host, rdx = port (int or string)
		b.emitBytes(0x48, 0x81, 0xEC, 0x80, 0x00, 0x00, 0x00) // sub rsp, 128 (matches the POSIX epilogue)
		b.emitUnboxRCXIfBoxed(".sock_posix_host_unboxed")
		b.emitBytes(0x49, 0x89, 0xCD)                   // mov r13, rcx
		b.emitBytes(0x41, 0xBC, 0x50, 0x00, 0x00, 0x00) // mov r12d, 80 (default)
		b.emitBytes(0x48, 0x85, 0xD2)                   // test rdx, rdx
		b.emitJeLabel(".sock_posix_have_port")
		b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x01, 0x00) // cmp rdx, 0x10000
		b.emitJgeLabel(".sock_posix_parse_str")
		// Integer port
		b.emitBytes(0x41, 0x89, 0xD4) // mov r12d, edx
		b.emitJmpLabel(".sock_posix_have_port")

		b.defineLabel(".sock_posix_parse_str")
		// rdx already holds port string cursor
		b.emitBytes(0x31, 0xDB) // xor ebx, ebx (port acc)
		b.defineLabel(".sock_posix_parse_port")
		b.emitBytes(0x0F, 0xB6, 0x02) // movzx eax, byte ptr [rdx]
		b.emitBytes(0x84, 0xC0)       // test al, al
		b.emitJeLabel(".sock_posix_parsed")
		b.emitBytes(0x3C, 0x30) // cmp al, '0'
		b.emitJbLabel(".sock_posix_parsed")
		b.emitBytes(0x3C, 0x39) // cmp al, '9'
		b.emitJaLabel(".sock_posix_parsed")
		b.emitBytes(0x2C, 0x30)       // sub al, '0'
		b.emitBytes(0x6B, 0xDB, 0x0A) // imul ebx, ebx, 10
		b.emitBytes(0x01, 0xC3)       // add ebx, eax
		b.emitBytes(0x48, 0xFF, 0xC2) // inc rdx
		b.emitJmpLabel(".sock_posix_parse_port")
		b.defineLabel(".sock_posix_parsed")
		b.emitBytes(0x85, 0xDB) // test ebx, ebx
		b.emitJeLabel(".sock_posix_have_port")
		b.emitBytes(0x41, 0x89, 0xDC) // mov r12d, ebx
		b.defineLabel(".sock_posix_have_port")

		// socket(AF_INET=2, SOCK_STREAM=1, 0): Linux 41, Darwin 97.
		b.emitBytes(0xBF, 0x02, 0x00, 0x00, 0x00) // mov edi, 2
		b.emitBytes(0xBE, 0x01, 0x00, 0x00, 0x00) // mov esi, 1
		b.emitBytes(0x31, 0xD2)                   // xor edx, edx
		b.emitSocketSyscall(41, 97)
		b.emitBytes(0x0F, 0x05) // syscall
		if b.target.OS == "darwin" {
			b.emitJbLabel(".sock_posix_fail") // Darwin reports syscall errors in CF.
		} else {
			b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
			b.emitJlLabel(".sock_posix_fail")
		}
		b.emitBytes(0x49, 0x89, 0xC6) // mov r14, rax (fd)

		// setsockopt(fd, SOL_SOCKET=1, SO_REUSEADDR=2, &opt=1, 4)
		b.emitBytes(0xC7, 0x45, 0x90, 0x01, 0x00, 0x00, 0x00) // mov dword ptr [rbp-112], 1
		b.emitBytes(0x4C, 0x89, 0xF7)                         // mov rdi, r14
		if b.target.OS == "darwin" {
			b.emitBytes(0xBE, 0xFF, 0xFF, 0x00, 0x00) // mov esi, 0xffff (SOL_SOCKET)
			b.emitBytes(0xBA, 0x04, 0x00, 0x00, 0x00) // mov edx, 4 (SO_REUSEADDR)
		} else {
			b.emitBytes(0xBE, 0x01, 0x00, 0x00, 0x00) // mov esi, 1 (SOL_SOCKET)
			b.emitBytes(0xBA, 0x02, 0x00, 0x00, 0x00) // mov edx, 2 (SO_REUSEADDR)
		}
		b.emitBytes(0x48, 0x8D, 0x4D, 0x90)             // lea rcx, [rbp-112]
		b.emitBytes(0x49, 0x89, 0xCA)                   // mov r10, rcx
		b.emitBytes(0x41, 0xB8, 0x04, 0x00, 0x00, 0x00) // mov r8d, 4
		b.emitSocketSyscall(54, 105)
		b.emitBytes(0x0F, 0x05)

		// sockaddr_in at [rbp - 96]
		b.emitBytes(0x48, 0xC7, 0x45, 0xA0, 0x00, 0x00, 0x00, 0x00)
		b.emitBytes(0x48, 0xC7, 0x45, 0xA8, 0x00, 0x00, 0x00, 0x00)
		if b.target.OS == "darwin" {
			b.emitBytes(0x66, 0xC7, 0x45, 0xA0, 0x10, 0x02) // sin_len=16, sin_family=AF_INET
		} else {
			b.emitBytes(0x66, 0xC7, 0x45, 0xA0, 0x02, 0x00) // sin_family = AF_INET
		}
		b.emitBytes(0x41, 0x8B, 0xC4)       // mov eax, r12d
		b.emitBytes(0x86, 0xC4)             // xchg al, ah
		b.emitBytes(0x66, 0x89, 0x45, 0xA2) // sin_port
		b.emitBytes(0x4D, 0x85, 0xED)
		b.emitJeLabel(".sock_posix_close_fail")
		b.emitBytes(0x4C, 0x89, 0xE9) // rcx = host
		b.emitLeaRDXString("localhost")
		b.emitCallLabel("__joss_rt_strcmp")
		b.emitBytes(0x85, 0xC0)
		b.emitJneLabel(".sock_posix_parse_host")
		b.emitLeaRDXString("127.0.0.1")
		b.emitBytes(0x49, 0x89, 0xD5)
		b.defineLabel(".sock_posix_parse_host")
		b.emitBytes(0x4C, 0x89, 0xE9)       // rcx = host
		b.emitBytes(0x48, 0x8D, 0x55, 0xA4) // rdx = sin_addr
		b.emitCallLabel("__joss_socket_ipv4")
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(".sock_posix_close_fail")

		// sysBind = 49 (fd, &sockaddr, 16)
		b.emitBytes(0x4C, 0x89, 0xF7)             // mov rdi, r14
		b.emitBytes(0x48, 0x8D, 0x75, 0xA0)       // lea rsi, [rbp - 96]
		b.emitBytes(0xBA, 0x10, 0x00, 0x00, 0x00) // mov edx, 16
		b.emitSocketSyscall(49, 104)
		b.emitBytes(0x0F, 0x05) // syscall
		if b.target.OS == "darwin" {
			b.emitJbLabel(".sock_posix_close_fail")
		} else {
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJneLabel(".sock_posix_close_fail")
		}

		// sysListen = 50 (fd, 128)
		b.emitBytes(0x4C, 0x89, 0xF7)             // mov rdi, r14
		b.emitBytes(0xBE, 0x80, 0x00, 0x00, 0x00) // mov esi, 128
		b.emitSocketSyscall(50, 106)
		b.emitBytes(0x0F, 0x05)
		if b.target.OS == "darwin" {
			b.emitJbLabel(".sock_posix_close_fail")
		} else {
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJneLabel(".sock_posix_close_fail")
		}

		// Allocate Socket Object
		b.emitBytes(0xB9, 0x48, 0x00, 0x00, 0x00) // mov ecx, 72
		b.emitCallLabel("__joss_os_alloc")
		b.emitLeaRDXString("Socket")
		b.emitBytes(0x48, 0x89, 0x10)       // [rax] = "Socket"
		b.emitBytes(0x4C, 0x89, 0x70, 0x08) // [rax+8] = fd
		b.emitJmpLabel(".sock_posix_ret")

		b.defineLabel(".sock_posix_close_fail")
		b.emitBytes(0x4C, 0x89, 0xF7) // mov rdi, r14
		b.emitSocketSyscall(3, 6)
		b.emitBytes(0x0F, 0x05)

		b.defineLabel(".sock_posix_fail")
		b.emitBytes(0x48, 0x31, 0xC0)

		b.defineLabel(".sock_posix_ret")
		b.emitBytes(0x48, 0x81, 0xC4, 0x80, 0x00, 0x00, 0x00)
		b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3) // pop r14..r12, rbx, rbp; ret
	}

	// 4. fn_Socket_accept(sockObj) -> rax = client Socket Object (or 0)
	b.defineLabel("fn_Socket_accept")
	b.defineLabel("Socket_accept")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                   // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56) // push rbx, r12..r14
	b.emitBytes(0x48, 0x83, 0xEC, 0x30)                   // sub rsp, 48

	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".sock_accept_fail")
		b.emitBytes(0x49, 0x89, 0xCE)       // keep listener in r14 while waiting
		b.emitBytes(0x48, 0x8B, 0x49, 0x08) // mov rcx, [rcx + 8] (listenSock)
		b.emitBytes(0x48, 0x85, 0xC9)       // test rcx, rcx
		b.emitJeLabel(".sock_accept_fail")
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitCallLabel("__joss_socket_accept_cancellable")
		} else {
			b.emitCallLabel("__joss_socket_wait_accept")
		}
		b.emitBytes(0x48, 0x83, 0xF8, 0xFF) // cmp rax, -1
		b.emitJeLabel(".sock_accept_fail")
		b.emitBytes(0x49, 0x89, 0xC6) // mov r14, rax (clientSock)

		// Allocate client Socket Object
		b.emitBytes(0xB9, 0x48, 0x00, 0x00, 0x00) // mov ecx, 72
		b.emitCallLabel("__joss_os_alloc")
		b.emitLeaRDXString("Socket")
		b.emitBytes(0x48, 0x89, 0x10)       // [rax] = "Socket"
		b.emitBytes(0x4C, 0x89, 0x70, 0x08) // [rax+8] = clientSock
		b.emitJmpLabel(".sock_accept_ret")

		b.defineLabel(".sock_accept_fail")
		b.emitBytes(0x48, 0x31, 0xC0)

		b.defineLabel(".sock_accept_ret")
		b.emitBytes(0x48, 0x83, 0xC4, 0x30)
		b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)
	} else {
		// POSIX (x86_64): rcx = sockObj
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".sock_posix_acc_fail")
		b.emitBytes(0x49, 0x89, 0xCE)       // keep listener in r14 while waiting
		b.emitBytes(0x48, 0x8B, 0x49, 0x08) // mov rcx, [rcx + 8]
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".sock_posix_acc_fail")
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitCallLabel("__joss_socket_accept_cancellable")
		} else {
			b.emitCallLabel("__joss_socket_wait_accept")
		}
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJlLabel(".sock_posix_acc_fail")
		b.emitBytes(0x49, 0x89, 0xC6) // mov r14, rax
		if b.target.OS == "darwin" {
			// setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof(one))
			b.emitBytes(0xC7, 0x04, 0x24, 0x01, 0x00, 0x00, 0x00) // mov dword [rsp], 1
			b.emitBytes(0x4C, 0x89, 0xF7)                         // mov rdi, r14
			b.emitBytes(0xBE, 0xFF, 0xFF, 0x00, 0x00)             // mov esi, SOL_SOCKET
			b.emitBytes(0xBA, 0x22, 0x10, 0x00, 0x00)             // mov edx, SO_NOSIGPIPE
			b.emitBytes(0x49, 0x89, 0xE2)                         // mov r10, rsp
			b.emitBytes(0x41, 0xB8, 0x04, 0x00, 0x00, 0x00)       // mov r8d, 4
			b.emitSocketSyscall(54, 105)
			b.emitBytes(0x0F, 0x05)
			b.emitJaeLabel(".sock_posix_acc_configured")
			b.emitBytes(0x4C, 0x89, 0xF7) // mov rdi, r14
			b.emitSocketSyscall(3, 6)
			b.emitBytes(0x0F, 0x05)
			b.emitJmpLabel(".sock_posix_acc_fail")
			b.defineLabel(".sock_posix_acc_configured")
		}

		b.emitBytes(0xB9, 0x48, 0x00, 0x00, 0x00) // mov ecx, 72
		b.emitCallLabel("__joss_os_alloc")
		b.emitLeaRDXString("Socket")
		b.emitBytes(0x48, 0x89, 0x10)
		b.emitBytes(0x4C, 0x89, 0x70, 0x08)
		b.emitJmpLabel(".sock_posix_acc_ret")

		b.defineLabel(".sock_posix_acc_fail")
		b.emitBytes(0x48, 0x31, 0xC0)

		b.defineLabel(".sock_posix_acc_ret")
		b.emitBytes(0x48, 0x83, 0xC4, 0x30)
		b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)
	}

	b.emitNativeWaitSafepoint("__joss_socket_wait_accept", "__joss_socket_accept_platform")
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // shadow space and stack alignment
		b.emitBytes(0x31, 0xD2, 0x45, 0x31, 0xC0)
		b.emitMovRAXData(dataOffAccept)
		b.emitBytes(0xFF, 0xD0, 0x48, 0x83, 0xC4, 0x28)
	} else {
		b.emitBytes(0x57, 0x56, 0x48, 0x89, 0xCF, 0x31, 0xF6, 0x31, 0xD2) // save rdi/rsi, pass fd and two nulls
		b.emitSocketSyscall(43, 30)
		b.emitBytes(0x0F, 0x05, 0x5E, 0x5F)
		if b.target.OS == "darwin" {
			b.emitJaeLabel(".sock_platform_accepted")
			b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF) // normalize Darwin errno to -1
			b.defineLabel(".sock_platform_accepted")
		}
	}
	b.emitBytes(0xC3)

	b.emitSocketReceiveBuffer()
	b.emitSocketReceiveWait()
	// 5. fn_Socket_receive(clientObj, maxBytes) -> rax = string buffer
	b.defineLabel("fn_Socket_receive")
	b.defineLabel("Socket_receive")
	b.defineLabel("fn_receive")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                   // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56) // push rbx, r12..r14
	b.emitBytes(0x48, 0x83, 0xEC, 0x30)                   // sub rsp, 48
	b.emitUnboxRCXIfBoxed(".sock_recv_unbox_done")

	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".sock_recv_empty")
		b.emitBytes(0x48, 0x83, 0x79, 0x08, 0x00) // cmp qword ptr [rcx + 8], 0
		b.emitJeLabel(".sock_recv_empty")
		b.emitBytes(0x49, 0x89, 0xCE) // mov r14, rcx (sockObj)

		// Clamp maxBytes to 4096 if 0
		b.emitBytes(0x48, 0x85, 0xD2)
		b.emitJgLabel(".sock_win_have_max")
		b.emitBytes(0xBA, 0x00, 0x10, 0x00, 0x00) // mov edx, 4096
		b.defineLabel(".sock_win_have_max")
		b.emitBytes(0x48, 0x81, 0xFA)
		b.emitU32(nativeSocketMaxReceive)
		b.emitJgLabel(".sock_recv_empty")
		b.emitBytes(0x41, 0x89, 0xD4) // mov r12d, edx (maxBytes)

		// Allocate buffer (maxBytes + 1)
		b.emitBytes(0x8D, 0x4A, 0x01) // lea ecx, [rdx + 1]
		b.emitCallLabel("__joss_socket_alloc_receive_buffer")
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".sock_recv_empty")
		b.emitBytes(0x48, 0x89, 0xC3) // mov rbx, rax (bufPtr)

		b.emitBytes(0x4C, 0x89, 0xF1) // rcx = Socket
		b.emitBytes(0x48, 0x89, 0xDA) // rdx = buffer
		b.emitBytes(0x45, 0x89, 0xE0) // r8d = size
		b.emitCallLabel("__joss_socket_receive_into")
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJleLabel(".sock_recv_nullterm_zero")
		b.emitBytes(0x49, 0x89, 0xC4) // mov r12, rax (received length)
		// bufPtr[rax] = 0
		b.emitBytes(0xC6, 0x04, 0x03, 0x00) // mov byte ptr [rbx + rax], 0
		b.emitBytes(0x48, 0x31, 0xD2)       // xor rdx, rdx (scan index)
		b.defineLabel(".sock_win_recv_scan_nul")
		b.emitBytes(0x4C, 0x39, 0xE2) // cmp rdx, r12
		b.emitJaeLabel(".sock_win_recv_text")
		b.emitBytes(0x80, 0x3C, 0x13, 0x00) // cmp byte ptr [rbx+rdx], 0
		b.emitJeLabel(".sock_win_recv_binary")
		b.emitBytes(0x48, 0xFF, 0xC2) // inc rdx
		b.emitJmpLabel(".sock_win_recv_scan_nul")
		b.defineLabel(".sock_win_recv_binary")
		b.emitBytes(0xB9, 0x18, 0x00, 0x00, 0x00) // mov ecx, 24
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x48, 0xBA) // movabs rdx, JOSS_TAG_BYTES
		b.emitU64(0x8192A3B400000008)
		b.emitBytes(0x48, 0x89, 0x10)       // [rax] = tag
		b.emitBytes(0x48, 0x89, 0x58, 0x08) // [rax+8] = buf
		b.emitBytes(0x4C, 0x89, 0x60, 0x10) // [rax+16] = len
		b.emitJmpLabel(".sock_recv_ret")
		b.defineLabel(".sock_win_recv_text")
		b.emitBytes(0x48, 0x89, 0xD8) // mov rax, rbx
		b.emitJmpLabel(".sock_recv_ret")

		b.defineLabel(".sock_recv_nullterm_zero")
		b.emitBytes(0xC6, 0x03, 0x00) // mov byte ptr [rbx], 0
		b.emitBytes(0x48, 0x89, 0xD8) // mov rax, rbx
		b.emitJmpLabel(".sock_recv_ret")

		b.defineLabel(".sock_recv_empty")
		b.emitLeaRCXString("")
		b.emitBytes(0x48, 0x89, 0xC8)

		b.defineLabel(".sock_recv_ret")
		b.emitBytes(0x48, 0x83, 0xC4, 0x30)
		b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)
	} else {
		// POSIX (x86_64): rcx = sockObj, rdx = maxBytes
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".sock_posix_recv_empty")
		b.emitBytes(0x48, 0x83, 0x79, 0x08, 0x00) // cmp qword ptr [rcx + 8], 0
		b.emitJeLabel(".sock_posix_recv_empty")
		b.emitBytes(0x49, 0x89, 0xCE) // mov r14, rcx (sockObj)

		b.emitBytes(0x48, 0x85, 0xD2) // test rdx, rdx
		b.emitJgLabel(".sock_posix_have_max")
		b.emitBytes(0xBA, 0x00, 0x10, 0x00, 0x00) // mov edx, 4096
		b.defineLabel(".sock_posix_have_max")
		b.emitBytes(0x48, 0x81, 0xFA)
		b.emitU32(nativeSocketMaxReceive)
		b.emitJgLabel(".sock_posix_recv_empty")
		b.emitBytes(0x41, 0x89, 0xD4) // mov r12d, edx

		// Allocate (maxBytes + 1)
		b.emitBytes(0x8D, 0x4A, 0x01) // lea ecx, [rdx + 1]
		b.emitCallLabel("__joss_socket_alloc_receive_buffer")
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".sock_posix_recv_empty")
		b.emitBytes(0x49, 0x89, 0xC5) // mov r13, rax

		b.emitBytes(0x4C, 0x89, 0xF1) // rcx = Socket
		b.emitBytes(0x4C, 0x89, 0xEA) // rdx = buffer
		b.emitBytes(0x45, 0x89, 0xE0) // r8d = size
		b.emitCallLabel("__joss_socket_receive_into")
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJleLabel(".sock_posix_recv_zero")
		b.emitBytes(0x49, 0x89, 0xC4)                   // mov r12, rax (received length)
		b.emitBytes(0x41, 0xC6, 0x44, 0x05, 0x00, 0x00) // mov byte ptr [r13 + rax], 0
		b.emitBytes(0x48, 0x31, 0xD2)                   // xor rdx, rdx
		b.defineLabel(".sock_posix_recv_scan_nul")
		b.emitBytes(0x4C, 0x39, 0xE2) // cmp rdx, r12
		b.emitJaeLabel(".sock_posix_recv_text")
		b.emitBytes(0x41, 0x80, 0x7C, 0x15, 0x00, 0x00) // cmp byte ptr [r13+rdx], 0
		b.emitJeLabel(".sock_posix_recv_binary")
		b.emitBytes(0x48, 0xFF, 0xC2) // inc rdx
		b.emitJmpLabel(".sock_posix_recv_scan_nul")
		b.defineLabel(".sock_posix_recv_binary")
		b.emitBytes(0xB9, 0x18, 0x00, 0x00, 0x00) // mov ecx, 24
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x48, 0xBA) // movabs rdx, JOSS_TAG_BYTES
		b.emitU64(0x8192A3B400000008)
		b.emitBytes(0x48, 0x89, 0x10)       // [rax] = tag
		b.emitBytes(0x4C, 0x89, 0x68, 0x08) // [rax+8] = buf
		b.emitBytes(0x4C, 0x89, 0x60, 0x10) // [rax+16] = len
		b.emitJmpLabel(".sock_posix_recv_ret")
		b.defineLabel(".sock_posix_recv_text")
		b.emitBytes(0x4C, 0x89, 0xE8)
		b.emitJmpLabel(".sock_posix_recv_ret")

		b.defineLabel(".sock_posix_recv_zero")
		b.emitBytes(0x41, 0xC6, 0x45, 0x00, 0x00) // mov byte ptr [r13], 0
		b.emitBytes(0x4C, 0x89, 0xE8)
		b.emitJmpLabel(".sock_posix_recv_ret")

		b.defineLabel(".sock_posix_recv_empty")
		b.emitLeaRCXString("")
		b.emitBytes(0x48, 0x89, 0xC8)

		b.defineLabel(".sock_posix_recv_ret")
		b.emitBytes(0x48, 0x83, 0xC4, 0x30)
		b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)
	}

	b.emitNativeWaitSafepointArgs("__joss_socket_wait_read", "__joss_socket_read_platform", 3)
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 0x28, 0x45, 0x31, 0xC9) // shadow space; flags = 0
		b.emitMovRAXData(dataOffRecv)
		b.emitBytes(0xFF, 0xD0, 0x48, 0x83, 0xC4, 0x28)
		b.emitBytes(0x48, 0x63, 0xC0) // sign-extend recv's int result
	} else {
		b.emitBytes(0x57, 0x56, 0x48, 0x89, 0xCF, 0x48, 0x89, 0xD6, 0x4C, 0x89, 0xC2) // save rdi/rsi and pass fd, buffer, size
		b.emitSocketSyscall(0, 3)
		b.emitBytes(0x0F, 0x05, 0x5E, 0x5F)
		if b.target.OS == "darwin" {
			b.emitJaeLabel(".sock_platform_read_done")
			b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF) // normalize Darwin errno to -1
			b.defineLabel(".sock_platform_read_done")
		}
	}
	b.emitBytes(0xC3)

	// 6. fn_Socket_send(clientObj, strPtr) -> rax = bytesSent
	b.defineLabel("fn_Socket_send")
	b.defineLabel("Socket_send")
	b.defineLabel("fn_send")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                   // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56) // push rbx, r12..r14
	b.emitBytes(0x48, 0x83, 0xEC, 0x30)                   // sub rsp, 48
	b.emitUnboxRCXIfBoxed(".sock_send_unbox_done")

	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".sock_send_zero")
		b.emitBytes(0x48, 0x83, 0x79, 0x08, 0x00) // cmp qword ptr [rcx + 8], 0
		b.emitJeLabel(".sock_send_zero")
		b.emitBytes(0x49, 0x89, 0xCE) // mov r14, rcx (sockObj)
		b.emitBytes(0x49, 0x89, 0xD5) // mov r13, rdx (save strPtr)

		// Calculate strlen(strPtr)
		b.emitBytes(0x48, 0x89, 0xD1) // mov rcx, rdx
		b.emitCallLabel("__joss_rt_strlen")
		b.emitBytes(0x49, 0x89, 0xC4) // mov r12, rax (len)
		b.emitBytes(0x4D, 0x85, 0xE4) // test r12, r12
		b.emitJeLabel(".sock_send_zero")
		b.emitBytes(0x49, 0x81, 0xFD, 0x00, 0x00, 0x40, 0x00) // cmp r13, 0x400000
		b.emitJlLabel(".sock_send_zero")
		b.emitBytes(0x4D, 0x89, 0xEB)       // mov r11, r13
		b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
		b.emitJneLabel(".sock_send_zero")
		b.emitBytes(0x49, 0x8B, 0x45, 0x00) // mov rax, [r13]
		b.emitBytes(0x49, 0xBB)             // movabs r11, JOSS_TAG_BYTES
		b.emitU64(0x8192A3B400000008)
		b.emitBytes(0x4C, 0x39, 0xD8) // cmp rax, r11
		b.emitJneLabel(".sock_win_send_payload_ready")
		b.emitBytes(0x4D, 0x8B, 0x6D, 0x08) // mov r13, [r13+8]
		b.defineLabel(".sock_win_send_payload_ready")
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitBytes(0x4C, 0x89, 0xF1) // rcx = sockObj
			b.emitBytes(0x4C, 0x89, 0xEA) // rdx = strPtr
			b.emitBytes(0x4D, 0x89, 0xE0) // r8 = len
			b.emitCallLabel("__joss_socket_send_cancellable")
			b.emitJmpLabel(".sock_send_ret")
		} else {
			// If [r14 + 24] (tlsSsl) != 0, call SSL_write(ssl, strPtr, len)
			b.emitBytes(0x49, 0x8B, 0x46, 24)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".sock_win_plain_send")
			b.emitBytes(0x48, 0x89, 0xC1)     // mov rcx, rax (ssl)
			b.emitBytes(0x4C, 0x89, 0xEA)     // mov rdx, r13 (strPtr)
			b.emitBytes(0x45, 0x89, 0xE0)     // mov r8d, r12d (len)
			b.emitBytes(0x49, 0x8B, 0x46, 40) // mov rax, [r14 + 40] (SSL_write)
			b.emitBytes(0xFF, 0xD0)
			b.emitJmpLabel(".sock_send_ret")

			b.defineLabel(".sock_win_plain_send")
			// send(clientSock, strPtr, len, 0)
			b.emitBytes(0x49, 0x8B, 0x4E, 0x08) // mov rcx, [r14 + 8] (sock)
			b.emitBytes(0x4C, 0x89, 0xEA)       // mov rdx, r13 (strPtr)
			b.emitBytes(0x4D, 0x89, 0xE0)       // mov r8, r12 (len)
			b.emitBytes(0x45, 0x31, 0xC9)       // mov r9d, 0 (flags)
			b.emitMovRAXData(dataOffSend)
			b.emitBytes(0xFF, 0xD0) // call send
			b.emitJmpLabel(".sock_send_ret")
		}

		b.defineLabel(".sock_send_zero")
		b.emitBytes(0x48, 0x31, 0xC0)

		b.defineLabel(".sock_send_ret")
		b.emitBytes(0x48, 0x83, 0xC4, 0x30)
		b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)
	} else {
		// POSIX (x86_64): rcx = sockObj, rdx = strPtr
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".sock_posix_send_zero")
		b.emitBytes(0x48, 0x83, 0x79, 0x08, 0x00) // cmp qword ptr [rcx + 8], 0
		b.emitJeLabel(".sock_posix_send_zero")
		b.emitBytes(0x49, 0x89, 0xCE) // mov r14, rcx (sockObj)
		b.emitBytes(0x49, 0x89, 0xD5) // mov r13, rdx (strPtr)

		// strlen(rcx = strPtr)
		b.emitBytes(0x48, 0x89, 0xD1) // mov rcx, rdx
		b.emitCallLabel("__joss_rt_strlen")
		b.emitBytes(0x49, 0x89, 0xC4) // mov r12, rax
		b.emitBytes(0x4D, 0x85, 0xE4) // test r12, r12
		b.emitJeLabel(".sock_posix_send_zero")
		b.emitBytes(0x49, 0x81, 0xFD, 0x00, 0x00, 0x40, 0x00) // cmp r13, 0x400000
		b.emitJlLabel(".sock_posix_send_zero")
		b.emitBytes(0x4D, 0x89, 0xEB)       // mov r11, r13
		b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
		b.emitJneLabel(".sock_posix_send_zero")
		b.emitBytes(0x49, 0x8B, 0x45, 0x00) // mov rax, [r13]
		b.emitBytes(0x49, 0xBB)             // movabs r11, JOSS_TAG_BYTES
		b.emitU64(0x8192A3B400000008)
		b.emitBytes(0x4C, 0x39, 0xD8) // cmp rax, r11
		b.emitJneLabel(".sock_posix_send_payload_ready")
		b.emitBytes(0x4D, 0x8B, 0x6D, 0x08) // mov r13, [r13+8]
		b.defineLabel(".sock_posix_send_payload_ready")
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitBytes(0x4C, 0x89, 0xF1) // rcx = sockObj
			b.emitBytes(0x4C, 0x89, 0xEA) // rdx = strPtr
			b.emitBytes(0x4D, 0x89, 0xE0) // r8 = len
			b.emitCallLabel("__joss_socket_send_cancellable")
			b.emitJmpLabel(".sock_posix_send_ret")
		} else {
			// If [r14 + 24] (tlsSsl) != 0, call SSL_write(ssl, strPtr, len)
			b.emitBytes(0x49, 0x8B, 0x46, 24)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".sock_posix_plain_send")
			b.emitBytes(0x48, 0x89, 0xC7)     // mov rdi, rax (ssl)
			b.emitBytes(0x4C, 0x89, 0xEE)     // mov rsi, r13 (strPtr)
			b.emitBytes(0x44, 0x89, 0xE2)     // mov edx, r12d (len)
			b.emitBytes(0x49, 0x8B, 0x46, 40) // mov rax, [r14 + 40] (SSL_write)
			b.emitBytes(0xFF, 0xD0)
			b.emitJmpLabel(".sock_posix_send_ret")

			b.defineLabel(".sock_posix_plain_send")
			// sysWrite = 1 (clientSock, strPtr, len)
			b.emitBytes(0x49, 0x8B, 0x7E, 0x08) // mov rdi, [r14 + 8]
			b.emitBytes(0x4C, 0x89, 0xEE)       // mov rsi, r13
			b.emitBytes(0x4C, 0x89, 0xE2)       // mov rdx, r12
			b.emitSocketSyscall(1, 4)
			b.emitBytes(0x0F, 0x05)
			b.emitJmpLabel(".sock_posix_send_ret")
		}

		b.defineLabel(".sock_posix_send_zero")
		b.emitBytes(0x48, 0x31, 0xC0)

		b.defineLabel(".sock_posix_send_ret")
		b.emitBytes(0x48, 0x83, 0xC4, 0x30)
		b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)
	}

	// 6b. fn___joss_socket_send_raw(clientObj, bufPtr, len) -> rax = bytesSent
	b.defineLabel("fn___joss_socket_send_raw")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
	b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40 (Win64 shadow space + align)
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".sock_raw_zero")
		b.emitBytes(0x48, 0x85, 0xD2) // test rdx, rdx
		b.emitJeLabel(".sock_raw_zero")
		b.emitBytes(0x4D, 0x85, 0xC0) // test r8, r8
		b.emitJleLabel(".sock_raw_zero")
		b.emitBytes(0x48, 0x83, 0x79, 0x08, 0x00) // cmp qword ptr [rcx + 8], 0
		b.emitJeLabel(".sock_raw_zero")
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitCallLabel("__joss_socket_send_cancellable")
			b.emitJmpLabel(".sock_raw_ret")
		} else {
			b.emitBytes(0x48, 0x8B, 0x41, 24) // mov rax, [rcx + 24] (tlsSsl)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".sock_raw_plain")
			b.emitBytes(0x4C, 0x8B, 0x49, 40) // mov r9, [rcx + 40] (SSL_write)
			b.emitBytes(0x48, 0x89, 0xC1)     // mov rcx, rax (ssl)
			b.emitBytes(0x41, 0xFF, 0xD1)     // call r9
			b.emitJmpLabel(".sock_raw_ret")
			b.defineLabel(".sock_raw_plain")
			b.emitBytes(0x48, 0x8B, 0x49, 0x08) // mov rcx, [rcx + 8] (clientSock)
			b.emitBytes(0x45, 0x31, 0xC9)       // xor r9d, r9d (flags = 0)
			b.emitMovRAXData(dataOffSend)
			b.emitBytes(0xFF, 0xD0) // call send(clientSock, bufPtr, len, 0)
			b.emitJmpLabel(".sock_raw_ret")
		}
		b.defineLabel(".sock_raw_zero")
		b.emitBytes(0x48, 0x31, 0xC0)
		b.defineLabel(".sock_raw_ret")
	} else {
		// POSIX (x86_64): rcx = sockObj, rdx = bufPtr, r8 = len
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".sock_posix_raw_zero")
		b.emitBytes(0x48, 0x85, 0xD2) // test rdx, rdx
		b.emitJeLabel(".sock_posix_raw_zero")
		b.emitBytes(0x4D, 0x85, 0xC0) // test r8, r8
		b.emitJleLabel(".sock_posix_raw_zero")
		b.emitBytes(0x48, 0x83, 0x79, 0x08, 0x00) // cmp qword ptr [rcx + 8], 0
		b.emitJeLabel(".sock_posix_raw_zero")
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitCallLabel("__joss_socket_send_cancellable")
			b.emitJmpLabel(".sock_posix_raw_ret")
		} else {
			b.emitBytes(0x48, 0x8B, 0x41, 24) // mov rax, [rcx + 24] (tlsSsl)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".sock_posix_raw_plain")
			b.emitBytes(0x4C, 0x8B, 0x59, 40) // mov r11, [rcx + 40] (SSL_write)
			b.emitBytes(0x48, 0x89, 0xC7)     // mov rdi, rax (ssl)
			b.emitBytes(0x48, 0x89, 0xD6)     // mov rsi, rdx (bufPtr)
			b.emitBytes(0x4C, 0x89, 0xC2)     // mov rdx, r8 (len)
			b.emitBytes(0x41, 0xFF, 0xD3)     // call r11
			b.emitJmpLabel(".sock_posix_raw_ret")
			b.defineLabel(".sock_posix_raw_plain")
			b.emitBytes(0x48, 0x8B, 0x79, 0x08) // mov rdi, [rcx + 8] (clientFd)
			b.emitBytes(0x48, 0x89, 0xD6)       // mov rsi, rdx (bufPtr)
			b.emitBytes(0x4C, 0x89, 0xC2)       // mov rdx, r8 (len)
			b.emitSocketSyscall(1, 4)
			b.emitBytes(0x0F, 0x05) // syscall
			b.emitJmpLabel(".sock_posix_raw_ret")
		}
		b.defineLabel(".sock_posix_raw_zero")
		b.emitBytes(0x48, 0x31, 0xC0)
		b.defineLabel(".sock_posix_raw_ret")
	}
	b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x5D, 0xC3)

	// 7. fn_Socket_tcp(host, portStr) -> rax = Socket Object or 0
	if b.hasRelocTarget("fn_Socket_tcp", "Socket_tcp", "fn_Socket_tls", "Socket_tls") {
		b.defineLabel("fn_Socket_tcp")
		b.defineLabel("Socket_tcp")
		b.emitBytes(0x55, 0x48, 0x89, 0xE5)
		b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56) // rbx, r12-r14
		b.emitBytes(0x48, 0x81, 0xEC, 0x80, 0x00, 0x00, 0x00)
		// Internal Joss functions on x86_64 always receive args in rcx, rdx.
		b.emitBytes(0x49, 0x89, 0xCC) // r12 = host
		b.emitBytes(0x49, 0x89, 0xD5) // r13 = service/port string
		// addrinfo hints [rsp+48], result pointer [rsp+40].
		for offset := byte(0x28); offset <= 0x58; offset += 8 {
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, offset, 0, 0, 0, 0)
		}
		b.emitBytes(0xC7, 0x44, 0x24, 0x38, 0x01, 0, 0, 0) // ai_socktype = SOCK_STREAM
		b.emitBytes(0xC7, 0x44, 0x24, 0x3C, 0x06, 0, 0, 0) // ai_protocol = IPPROTO_TCP
		if b.target.OS == "windows" {
			b.emitBytes(0x4C, 0x89, 0xE1)             // rcx = host
			b.emitBytes(0x4C, 0x89, 0xEA)             // rdx = service
			b.emitBytes(0x4C, 0x8D, 0x44, 0x24, 0x30) // r8 = &hints
			b.emitBytes(0x4C, 0x8D, 0x4C, 0x24, 0x28) // r9 = &result
			b.emitPlatformImportCall("ws2_32.dll", "getaddrinfo")
		} else {
			b.emitBytes(0x4C, 0x89, 0xE7)             // rdi = host
			b.emitBytes(0x4C, 0x89, 0xEE)             // rsi = service
			b.emitBytes(0x48, 0x8D, 0x54, 0x24, 0x30) // rdx = &hints
			b.emitBytes(0x48, 0x8D, 0x4C, 0x24, 0x28) // rcx = &result
			b.emitPlatformImportCall("c", "getaddrinfo")
		}
		b.emitBytes(0x85, 0xC0)
		b.emitJneLabel(".sock_tcp_fail")
		b.emitBytes(0x4C, 0x8B, 0x74, 0x24, 0x28) // r14 = result
		b.emitBytes(0x4D, 0x85, 0xF6)
		b.emitJeLabel(".sock_tcp_fail")

		b.defineLabel(".sock_tcp_try_node")
		// socket(ai_family, ai_socktype, ai_protocol)
		if b.target.OS == "windows" {
			b.emitBytes(0x41, 0x8B, 0x4E, 0x04)
			b.emitBytes(0x41, 0x8B, 0x56, 0x08)
			b.emitBytes(0x45, 0x8B, 0x46, 0x0C)
			b.emitPlatformImportCall("ws2_32.dll", "socket")
			b.emitBytes(0x48, 0x83, 0xF8, 0xFF)
			b.emitJeLabel(".sock_tcp_next_node")
		} else {
			b.emitBytes(0x41, 0x8B, 0x7E, 0x04)
			b.emitBytes(0x41, 0x8B, 0x76, 0x08)
			b.emitBytes(0x41, 0x8B, 0x56, 0x0C)
			b.emitSocketSyscall(41, 97)
			b.emitBytes(0x0F, 0x05)
			if b.target.OS == "darwin" {
				b.emitJbLabel(".sock_tcp_next_node")
			} else {
				b.emitBytes(0x48, 0x85, 0xC0)
				b.emitJlLabel(".sock_tcp_next_node")
			}
		}
		b.emitBytes(0x48, 0x89, 0xC3) // rbx = fd

		// connect(fd, ai_addr, ai_addrlen)
		addrOffset := byte(24)
		if b.target.OS == "windows" || b.target.OS == "darwin" || b.target.OS == "android" {
			addrOffset = 32
		}
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitBytes(0x48, 0x89, 0xD9)             // rcx = fd
			b.emitBytes(0x49, 0x8B, 0x56, addrOffset) // rdx = ai_addr
			b.emitBytes(0x45, 0x8B, 0x46, 0x10)       // r8d = ai_addrlen
			b.emitCallLabel("__joss_socket_connect_cancellable")
			b.emitBytes(0x48, 0x83, 0xF8, 0xFE) // cmp rax, -2
			b.emitJeLabel(".sock_tcp_cancelled")
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJneLabel(".sock_tcp_close_next")
		} else if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x89, 0xD9)
			b.emitBytes(0x49, 0x8B, 0x56, addrOffset)
			b.emitBytes(0x45, 0x8B, 0x46, 0x10)
			b.emitPlatformImportCall("ws2_32.dll", "connect")
			b.emitBytes(0x85, 0xC0)
			b.emitJneLabel(".sock_tcp_close_next")
		} else {
			b.emitBytes(0x48, 0x89, 0xDF)
			b.emitBytes(0x49, 0x8B, 0x76, addrOffset)
			b.emitBytes(0x41, 0x8B, 0x56, 0x10)
			b.emitSocketSyscall(42, 98)
			b.emitBytes(0x0F, 0x05)
			if b.target.OS == "darwin" {
				b.emitJbLabel(".sock_tcp_close_next")
			} else {
				b.emitBytes(0x48, 0x85, 0xC0)
				b.emitJneLabel(".sock_tcp_close_next")
			}
		}

		// Free addrinfo head [rsp+0x28] before returning the connected socket object.
		b.emitBytes(0x4C, 0x8B, 0x74, 0x24, 0x28)
		if b.target.OS == "windows" {
			b.emitBytes(0x4C, 0x89, 0xF1)
			b.emitPlatformImportCall("ws2_32.dll", "freeaddrinfo")
		} else {
			b.emitBytes(0x4C, 0x89, 0xF7)
			b.emitPlatformImportCall("c", "freeaddrinfo")
		}
		b.emitBytes(0xB9, 0x50, 0x00, 0x00, 0x00) // mov ecx, 80 (includes SSL_get_error slot at +72)
		b.emitCallLabel("__joss_os_alloc")
		b.emitLeaRDXString("Socket")
		b.emitBytes(0x48, 0x89, 0x10)
		b.emitBytes(0x48, 0x89, 0x58, 0x08)
		b.emitJmpLabel(".sock_tcp_ret")

		b.defineLabel(".sock_tcp_cancelled")
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x89, 0xD9)
			b.emitPlatformImportCall("ws2_32.dll", "closesocket")
		} else {
			b.emitBytes(0x48, 0x89, 0xDF)
			b.emitSocketSyscall(3, 6)
			b.emitBytes(0x0F, 0x05)
		}
		b.emitBytes(0x4C, 0x8B, 0x74, 0x24, 0x28)
		if b.target.OS == "windows" {
			b.emitBytes(0x4C, 0x89, 0xF1)
			b.emitPlatformImportCall("ws2_32.dll", "freeaddrinfo")
		} else {
			b.emitBytes(0x4C, 0x89, 0xF7)
			b.emitPlatformImportCall("c", "freeaddrinfo")
		}
		if usesSocketIOCancellation(b.target, b.prog) {
			b.emitCallLabel("fn_check_cancellation")
		}
		b.emitJmpLabel(".sock_tcp_fail")

		b.defineLabel(".sock_tcp_close_next")
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x89, 0xD9)
			b.emitPlatformImportCall("ws2_32.dll", "closesocket")
		} else {
			b.emitBytes(0x48, 0x89, 0xDF)
			b.emitSocketSyscall(3, 6)
			b.emitBytes(0x0F, 0x05)
		}
		b.defineLabel(".sock_tcp_next_node")
		b.emitBytes(0x4D, 0x8B, 0x76, 40) // mov r14, [r14 + 40] (ai_next)
		b.emitBytes(0x4D, 0x85, 0xF6)
		b.emitJneLabel(".sock_tcp_try_node")

		b.defineLabel(".sock_tcp_free_fail")
		b.emitBytes(0x4C, 0x8B, 0x74, 0x24, 0x28)
		if b.target.OS == "windows" {
			b.emitBytes(0x4C, 0x89, 0xF1)
			b.emitPlatformImportCall("ws2_32.dll", "freeaddrinfo")
		} else {
			b.emitBytes(0x4C, 0x89, 0xF7)
			b.emitPlatformImportCall("c", "freeaddrinfo")
		}
		b.defineLabel(".sock_tcp_fail")
		b.emitBytes(0x31, 0xC0)
		b.defineLabel(".sock_tcp_ret")
		b.emitBytes(0x48, 0x81, 0xC4, 0x80, 0, 0, 0)
		b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)
	}

	// 8. fn_Socket_close(sockObj) -> void
	b.defineLabel("fn_Socket_close")
	b.defineLabel("Socket_close")
	b.defineLabel("fn_close")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
	b.emitBytes(0x53)                   // push rbx
	b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40 (Win64 shadow + 16-byte align)
	b.emitUnboxRCXIfBoxed(".sock_close_unbox_done")

	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".sock_close_done")
		b.emitBytes(0x48, 0x89, 0xCB)     // mov rbx, rcx (sockObj)
		b.emitBytes(0x48, 0x8B, 0x4B, 24) // mov rcx, [rbx + 24] (tlsSsl)
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".sock_close_plain")
		b.emitBytes(0x48, 0x8B, 0x43, 48) // mov rax, [rbx + 48] (SSL_shutdown)
		b.emitBytes(0xFF, 0xD0)
		b.emitBytes(0x48, 0x8B, 0x4B, 24) // mov rcx, [rbx + 24]
		b.emitBytes(0x48, 0x8B, 0x43, 56) // mov rax, [rbx + 56] (SSL_free)
		b.emitBytes(0xFF, 0xD0)
		b.emitBytes(0x48, 0xC7, 0x43, 24, 0, 0, 0, 0)
		b.emitBytes(0x48, 0x8B, 0x4B, 16) // mov rcx, [rbx + 16] (ctx)
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".sock_close_plain")
		b.emitBytes(0x48, 0x8B, 0x43, 64) // mov rax, [rbx + 64] (SSL_CTX_free)
		b.emitBytes(0xFF, 0xD0)
		b.emitBytes(0x48, 0xC7, 0x43, 16, 0, 0, 0, 0)
		b.defineLabel(".sock_close_plain")
		b.emitBytes(0x48, 0x8B, 0x4B, 0x08) // mov rcx, [rbx + 8] (fd)
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".sock_close_done")
		b.emitMovRAXData(dataOffClosesocket)
		b.emitBytes(0xFF, 0xD0) // call closesocket
		b.defineLabel(".sock_close_done")
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x5B, 0x5D, 0xC3)
	} else {
		// POSIX (x86_64): rcx = sockObj
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".sock_posix_close_done")
		b.emitBytes(0x48, 0x89, 0xCB)     // mov rbx, rcx (sockObj)
		b.emitBytes(0x48, 0x8B, 0x7B, 24) // mov rdi, [rbx + 24] (tlsSsl)
		b.emitBytes(0x48, 0x85, 0xFF)
		b.emitJeLabel(".sock_posix_close_plain")
		b.emitBytes(0x48, 0x8B, 0x43, 48) // mov rax, [rbx + 48] (SSL_shutdown)
		b.emitBytes(0xFF, 0xD0)
		b.emitBytes(0x48, 0x8B, 0x7B, 24) // mov rdi, [rbx + 24]
		b.emitBytes(0x48, 0x8B, 0x43, 56) // mov rax, [rbx + 56] (SSL_free)
		b.emitBytes(0xFF, 0xD0)
		b.emitBytes(0x48, 0xC7, 0x43, 24, 0, 0, 0, 0)
		b.emitBytes(0x48, 0x8B, 0x7B, 16) // mov rdi, [rbx + 16] (ctx)
		b.emitBytes(0x48, 0x85, 0xFF)
		b.emitJeLabel(".sock_posix_close_plain")
		b.emitBytes(0x48, 0x8B, 0x43, 64) // mov rax, [rbx + 64] (SSL_CTX_free)
		b.emitBytes(0xFF, 0xD0)
		b.emitBytes(0x48, 0xC7, 0x43, 16, 0, 0, 0, 0)
		b.defineLabel(".sock_posix_close_plain")
		b.emitBytes(0x48, 0x8B, 0x7B, 0x08) // mov rdi, [rbx + 8]
		b.emitBytes(0x48, 0x85, 0xFF)
		b.emitJeLabel(".sock_posix_close_done")
		b.emitSocketSyscall(3, 6)
		b.emitBytes(0x0F, 0x05)
		b.defineLabel(".sock_posix_close_done")
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x5B, 0x5D, 0xC3)
	}

	// 9. fn___joss_socket_recv_bytes(sockObj, maxBytes) -> rax = array<int>
	b.defineLabel("fn___joss_socket_recv_bytes")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                               // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push rbx, r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x28)                               // sub rsp, 40 (16-byte aligned)
	b.emitUnboxRCXIfBoxed(".sock_rb_unbox_done")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".sock_rb_empty")
	b.emitBytes(0x48, 0x83, 0x79, 0x08, 0x00) // cmp qword ptr [rcx + 8], 0
	b.emitJeLabel(".sock_rb_empty")
	b.emitBytes(0x49, 0x89, 0xCE) // mov r14, rcx (sockObj)
	b.emitBytes(0x48, 0x85, 0xD2) // test rdx, rdx
	b.emitJgLabel(".sock_rb_have_max")
	b.emitBytes(0xBA, 0x00, 0x10, 0x00, 0x00) // mov edx, 4096
	b.defineLabel(".sock_rb_have_max")
	b.emitBytes(0x48, 0x81, 0xFA)
	b.emitU32(nativeSocketMaxReceive)
	b.emitJgLabel(".sock_rb_empty")
	b.emitBytes(0x49, 0x89, 0xD4) // mov r12, rdx (maxBytes)
	b.emitBytes(0x4C, 0x89, 0xE1) // mov rcx, r12
	b.emitCallLabel("__joss_socket_alloc_receive_buffer")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_rb_empty")
	b.emitBytes(0x48, 0x89, 0xC3)                                     // rbx = buffer
	b.emitBytes(0x4C, 0x89, 0xF1, 0x48, 0x89, 0xDA, 0x45, 0x89, 0xE0) // Socket, buffer, size
	b.emitCallLabel("__joss_socket_receive_into")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJleLabel(".sock_rb_empty")
	b.emitBytes(0x49, 0x89, 0xC5) // mov r13, rax (bytesRead)
	b.emitBytes(0x4C, 0x89, 0xE9) // mov rcx, r13
	b.emitCallLabel("joss_arr_new")
	b.emitBytes(0x49, 0x89, 0xC7) // mov r15, rax (arr)
	b.emitBytes(0x45, 0x31, 0xE4) // xor r12d, r12d (i = 0)
	b.defineLabel(".sock_rb_loop")
	b.emitBytes(0x4D, 0x39, 0xEC) // cmp r12, r13
	b.emitJgeLabel(".sock_rb_done")
	b.emitBytes(0x42, 0x0F, 0xB6, 0x14, 0x23) // movzx edx, byte ptr [rbx + r12]
	b.emitBytes(0x4C, 0x89, 0xF9)             // mov rcx, r15
	b.emitCallLabel("joss_arr_push_i64")
	b.emitBytes(0x49, 0xFF, 0xC4) // inc r12
	b.emitJmpLabel(".sock_rb_loop")
	b.defineLabel(".sock_rb_done")
	b.emitBytes(0x4C, 0x89, 0xF8) // mov rax, r15
	b.emitJmpLabel(".sock_rb_ret")
	b.defineLabel(".sock_rb_empty")
	b.emitBytes(0xB9, 0x10, 0x00, 0x00, 0x00) // mov ecx, 16
	b.emitCallLabel("joss_arr_new")
	b.defineLabel(".sock_rb_ret")
	b.emitBytes(0x48, 0x83, 0xC4, 0x28)
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)

	// 10. fn___joss_socket_send_bytes(sockObj, byteArr) -> rax = bytesSent
	b.defineLabel("fn___joss_socket_send_bytes")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                               // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push rbx, r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x28)                               // sub rsp, 40
	b.emitUnboxRCXIfBoxed(".sock_sb_unbox_rcx_done")
	b.emitUnboxRDXIfBoxed(".sock_sb_unbox_rdx_done")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".sock_sb_zero")
	b.emitBytes(0x48, 0x83, 0x79, 0x08, 0x00) // cmp qword ptr [rcx + 8], 0
	b.emitJeLabel(".sock_sb_zero")
	b.emitBytes(0x48, 0x85, 0xD2) // test rdx, rdx
	b.emitJeLabel(".sock_sb_zero")
	b.emitBytes(0x4C, 0x8B, 0x22) // mov r12, [rdx + 0] (len)
	b.emitBytes(0x4D, 0x85, 0xE4) // test r12, r12
	b.emitJleLabel(".sock_sb_zero")
	b.emitBytes(0x49, 0x89, 0xCE)       // mov r14, rcx (sockObj)
	b.emitBytes(0x4C, 0x8B, 0x7A, 0x10) // mov r15, [rdx + 16] (dataPtr)
	b.emitBytes(0x4C, 0x89, 0xE1)       // mov rcx, r12
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0x89, 0xC3) // mov rbx, rax (buf)
	b.emitBytes(0x45, 0x31, 0xED) // xor r13d, r13d (i = 0)
	b.defineLabel(".sock_sb_loop")
	b.emitBytes(0x4D, 0x39, 0xE5) // cmp r13, r12
	b.emitJgeLabel(".sock_sb_send")
	b.emitBytes(0x43, 0x8A, 0x04, 0xEF) // mov al, byte ptr [r15 + r13*8]
	b.emitBytes(0x42, 0x88, 0x04, 0x2B) // mov byte ptr [rbx + r13], al
	b.emitBytes(0x49, 0xFF, 0xC5)       // inc r13
	b.emitJmpLabel(".sock_sb_loop")
	b.defineLabel(".sock_sb_send")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitBytes(0x4C, 0x89, 0xF1) // rcx = sockObj
		b.emitBytes(0x48, 0x89, 0xDA) // rdx = buf
		b.emitBytes(0x4D, 0x89, 0xE0) // r8 = len
		b.emitCallLabel("__joss_socket_send_cancellable")
		b.emitJmpLabel(".sock_sb_ret")
	} else {
		b.emitBytes(0x49, 0x8B, 0x46, 24) // mov rax, [r14 + 24] (tlsSsl)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".sock_sb_plain")
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x89, 0xC1)     // mov rcx, rax
			b.emitBytes(0x48, 0x89, 0xDA)     // mov rdx, rbx
			b.emitBytes(0x45, 0x89, 0xE0)     // mov r8d, r12d
			b.emitBytes(0x49, 0x8B, 0x46, 40) // SSL_write
			b.emitBytes(0xFF, 0xD0)
			b.emitBytes(0x48, 0x63, 0xC0) // movsxd rax, eax
			b.emitJmpLabel(".sock_sb_ret")
			b.defineLabel(".sock_sb_plain")
			b.emitBytes(0x49, 0x8B, 0x4E, 0x08) // mov rcx, [r14 + 8]
			b.emitBytes(0x48, 0x89, 0xDA)       // mov rdx, rbx
			b.emitBytes(0x45, 0x89, 0xE0)       // mov r8d, r12d
			b.emitBytes(0x45, 0x31, 0xC9)       // xor r9d, r9d
			b.emitMovRAXData(dataOffSend)
			b.emitBytes(0xFF, 0xD0)
			b.emitBytes(0x48, 0x63, 0xC0) // movsxd rax, eax
			b.emitJmpLabel(".sock_sb_ret")
		} else {
			b.emitBytes(0x48, 0x89, 0xC7)     // mov rdi, rax
			b.emitBytes(0x48, 0x89, 0xDE)     // mov rsi, rbx
			b.emitBytes(0x44, 0x89, 0xE2)     // mov edx, r12d
			b.emitBytes(0x49, 0x8B, 0x46, 40) // SSL_write
			b.emitBytes(0xFF, 0xD0)
			b.emitBytes(0x48, 0x63, 0xC0) // movsxd rax, eax
			b.emitJmpLabel(".sock_sb_ret")
			b.defineLabel(".sock_sb_plain")
			b.emitBytes(0x49, 0x8B, 0x7E, 0x08) // mov rdi, [r14 + 8]
			b.emitBytes(0x48, 0x89, 0xDE)       // mov rsi, rbx
			b.emitBytes(0x4C, 0x89, 0xE2)       // mov rdx, r12
			b.emitSocketSyscall(1, 4)
			b.emitBytes(0x0F, 0x05)
			if b.target.OS == "darwin" {
				b.emitJbLabel(".sock_sb_zero")
			}
			b.emitJmpLabel(".sock_sb_ret")
		}
	}
	b.defineLabel(".sock_sb_zero")
	b.emitBytes(0x31, 0xC0)
	b.defineLabel(".sock_sb_ret")
	b.emitBytes(0x48, 0x83, 0xC4, 0x28)
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)

	b.emitSocketTLS()
}

// emitSocketIPv4 parses four decimal octets directly into sin_addr.
// Only volatile registers are used (rcx = string, rdx = destination).
func (b *MachineCodeBuilder) emitSocketIPv4() {
	b.defineLabel("__joss_socket_ipv4")
	b.emitBytes(0x45, 0x31, 0xC0) // r8d = octet index
	b.defineLabel(".ipv4_octet")
	b.emitBytes(0x45, 0x31, 0xC9, 0x45, 0x31, 0xD2) // r9d = value, r10d = digits
	b.defineLabel(".ipv4_digit")
	b.emitBytes(0x0F, 0xB6, 0x01, 0x83, 0xE8, 0x30)
	b.emitBytes(0x83, 0xF8, 9)
	b.emitJaLabel(".ipv4_separator")
	b.emitBytes(0x45, 0x6B, 0xC9, 10, 0x41, 0x01, 0xC1) // value = value*10+digit
	b.emitBytes(0x41, 0x81, 0xF9, 255, 0, 0, 0)
	b.emitJaLabel(".ipv4_invalid")
	b.emitBytes(0x41, 0xFF, 0xC2, 0x41, 0x83, 0xFA, 3)
	b.emitJaLabel(".ipv4_invalid")
	b.emitBytes(0x48, 0xFF, 0xC1)
	b.emitJmpLabel(".ipv4_digit")
	b.defineLabel(".ipv4_separator")
	b.emitBytes(0x45, 0x85, 0xD2)
	b.emitJeLabel(".ipv4_invalid")
	b.emitBytes(0x46, 0x88, 0x0C, 0x02) // [rdx+r8] = r9b
	b.emitBytes(0x41, 0xFF, 0xC0, 0x41, 0x83, 0xF8, 4)
	b.emitJeLabel(".ipv4_end")
	b.emitBytes(0x80, 0x39, '.')
	b.emitJneLabel(".ipv4_invalid")
	b.emitBytes(0x48, 0xFF, 0xC1)
	b.emitJmpLabel(".ipv4_octet")
	b.defineLabel(".ipv4_end")
	b.emitBytes(0x80, 0x39, 0)
	b.emitJneLabel(".ipv4_invalid")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0xC3)
	b.defineLabel(".ipv4_invalid")
	b.emitBytes(0x31, 0xC0, 0xC3)
}
