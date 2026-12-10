package native

// emitSocketTLS emits fn_Socket_tls / Socket_tls for x86_64 across Windows,
// Linux, Android, and Darwin. It builds on Socket_tcp for transport and loads
// the platform OpenSSL library dynamically (LoadLibraryA/dlopen) so binaries
// that never invoke HTTPS do not fail at OS loader time if libssl is absent.
func (b *MachineCodeBuilder) emitSocketTLS() {
	b.defineLabel("fn_Socket_tls")
	b.defineLabel("Socket_tls")
	if !b.hasRelocTarget("fn_Socket_tls", "Socket_tls") {
		b.emitBytes(0x31, 0xC0, 0xC3)
		return
	}

	// Prologue: 6 pushes (48B) + retaddr (8B) + 0x48 (72B) = 128B (16-byte aligned).
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57)
	b.emitBytes(0x48, 0x83, 0xEC, 0x48)

	// Internal Joss functions on x86_64 always receive args in rcx, rdx, r8, r9.
	b.emitBytes(0x49, 0x89, 0xCC) // r12 = host
	b.emitBytes(0x49, 0x89, 0xD5) // r13 = portStr
	b.emitBytes(0x4C, 0x89, 0xE1) // rcx = host
	b.emitBytes(0x4C, 0x89, 0xEA) // rdx = portStr
	b.emitCallLabel("fn_Socket_tcp")
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".sock_tls_fail")
	b.emitBytes(0x49, 0x89, 0xC6) // r14 = sockObj

	// Load libssl dynamically into r15.
	var candidates []string
	switch b.target.OS {
	case "windows":
		candidates = []string{"libssl-3-x64.dll", "libssl-3.dll"}
	case "darwin":
		candidates = []string{
			"/opt/homebrew/opt/openssl@3/lib/libssl.3.dylib",
			"/usr/local/opt/openssl@3/lib/libssl.3.dylib",
			"/usr/lib/libssl.dylib",
		}
	default:
		candidates = []string{"libssl.so.3", "libssl.so.1.1", "libssl.so"}
	}
	for _, libName := range candidates {
		if b.target.OS == "windows" {
			b.emitLeaRCXString(libName)
			b.emitPlatformImportCall("KERNEL32.dll", "LoadLibraryA")
		} else {
			b.emitLeaRDIString(libName)
			b.emitBytes(0xBE, 0x01, 0x00, 0x00, 0x00) // mov esi, 1 (RTLD_LAZY)
			b.emitPlatformImportCall("c", "dlopen")
		}
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJneLabel(".sock_tls_have_lib")
	}
	b.emitJmpLabel(".sock_tls_close_fail")

	b.defineLabel(".sock_tls_have_lib")
	b.emitBytes(0x49, 0x89, 0xC7) // r15 = libHandle

	resolveSym := func(symbol string) {
		if b.target.OS == "windows" {
			b.emitBytes(0x4C, 0x89, 0xF9) // mov rcx, r15
			b.emitLeaRDXString(symbol)
			b.emitPlatformImportCall("KERNEL32.dll", "GetProcAddress")
		} else {
			b.emitBytes(0x4C, 0x89, 0xFF) // mov rdi, r15
			b.emitLeaRSIString(symbol)
			b.emitPlatformImportCall("c", "dlsym")
		}
	}

	// Resolve and store the 5 persistent TLS callbacks in sockObj+32..64.
	persistentSyms := []struct {
		name   string
		offset byte
	}{
		{"SSL_read", 32},
		{"SSL_write", 40},
		{"SSL_shutdown", 48},
		{"SSL_free", 56},
		{"SSL_CTX_free", 64},
		{"SSL_get_error", 72},
	}
	for _, sym := range persistentSyms {
		resolveSym(sym.name)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".sock_tls_close_fail")
		b.emitBytes(0x49, 0x89, 0x46, sym.offset) // mov [r14 + offset], rax
	}

	// method = TLS_client_method()
	resolveSym("TLS_client_method")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_close_fail")
	b.emitBytes(0xFF, 0xD0) // call rax
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_close_fail")
	b.emitBytes(0x48, 0x89, 0xC3) // rbx = method

	// ctx = SSL_CTX_new(method)
	resolveSym("SSL_CTX_new")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_close_fail")
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x89, 0xD9) // mov rcx, rbx
	} else {
		b.emitBytes(0x48, 0x89, 0xDF) // mov rdi, rbx
	}
	b.emitBytes(0xFF, 0xD0)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_close_fail")
	b.emitBytes(0x49, 0x89, 0x46, 16) // [r14 + 16] = ctx

	// SSL_CTX_set_default_verify_paths(ctx)
	resolveSym("SSL_CTX_set_default_verify_paths")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_skip_verify_paths")
	if b.target.OS == "windows" {
		b.emitBytes(0x49, 0x8B, 0x4E, 16) // mov rcx, [r14 + 16]
	} else {
		b.emitBytes(0x49, 0x8B, 0x7E, 16) // mov rdi, [r14 + 16]
	}
	b.emitBytes(0xFF, 0xD0)
	b.defineLabel(".sock_tls_skip_verify_paths")

	// SSL_CTX_set_verify(ctx, SSL_VERIFY_PEER=1, NULL)
	resolveSym("SSL_CTX_set_verify")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_ctx_fail")
	if b.target.OS == "windows" {
		b.emitBytes(0x49, 0x8B, 0x4E, 16)         // mov rcx, [r14 + 16]
		b.emitBytes(0xBA, 0x01, 0x00, 0x00, 0x00) // mov edx, 1
		b.emitBytes(0x45, 0x31, 0xC0)             // xor r8d, r8d
	} else {
		b.emitBytes(0x49, 0x8B, 0x7E, 16)         // mov rdi, [r14 + 16]
		b.emitBytes(0xBE, 0x01, 0x00, 0x00, 0x00) // mov esi, 1
		b.emitBytes(0x31, 0xD2)                   // xor edx, edx
	}
	b.emitBytes(0xFF, 0xD0)

	// ssl = SSL_new(ctx)
	resolveSym("SSL_new")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_ctx_fail")
	if b.target.OS == "windows" {
		b.emitBytes(0x49, 0x8B, 0x4E, 16) // mov rcx, [r14 + 16]
	} else {
		b.emitBytes(0x49, 0x8B, 0x7E, 16) // mov rdi, [r14 + 16]
	}
	b.emitBytes(0xFF, 0xD0)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_ctx_fail")
	b.emitBytes(0x49, 0x89, 0x46, 24) // [r14 + 24] = ssl

	// SSL_ctrl(ssl, SSL_CTRL_SET_TLSEXT_HOSTNAME=55, TLSEXT_NAMETYPE_host_name=0, host)
	resolveSym("SSL_ctrl")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_ssl_fail")
	if b.target.OS == "windows" {
		b.emitBytes(0x49, 0x8B, 0x4E, 24)       // mov rcx, [r14 + 24]
		b.emitBytes(0xBA, 55, 0x00, 0x00, 0x00) // mov edx, 55
		b.emitBytes(0x45, 0x31, 0xC0)           // xor r8d, r8d
		b.emitBytes(0x4D, 0x89, 0xE1)           // mov r9, r12 (host)
	} else {
		b.emitBytes(0x49, 0x8B, 0x7E, 24)       // mov rdi, [r14 + 24]
		b.emitBytes(0xBE, 55, 0x00, 0x00, 0x00) // mov esi, 55
		b.emitBytes(0x31, 0xD2)                 // xor edx, edx
		b.emitBytes(0x4C, 0x89, 0xE1)           // mov rcx, r12 (host)
	}
	b.emitBytes(0xFF, 0xD0)

	// SSL_set1_host(ssl, host)
	resolveSym("SSL_set1_host")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_skip_set1_host")
	if b.target.OS == "windows" {
		b.emitBytes(0x49, 0x8B, 0x4E, 24) // mov rcx, [r14 + 24]
		b.emitBytes(0x4C, 0x89, 0xE2)     // mov rdx, r12
	} else {
		b.emitBytes(0x49, 0x8B, 0x7E, 24) // mov rdi, [r14 + 24]
		b.emitBytes(0x4C, 0x89, 0xE6)     // mov rsi, r12
	}
	b.emitBytes(0xFF, 0xD0)
	b.emitBytes(0x85, 0xC0)
	b.emitJleLabel(".sock_tls_ssl_fail")
	b.defineLabel(".sock_tls_skip_set1_host")

	// SSL_set_fd(ssl, fd)
	resolveSym("SSL_set_fd")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_ssl_fail")
	if b.target.OS == "windows" {
		b.emitBytes(0x49, 0x8B, 0x4E, 24) // mov rcx, [r14 + 24]
		b.emitBytes(0x49, 0x8B, 0x56, 8)  // mov rdx, [r14 + 8]
	} else {
		b.emitBytes(0x49, 0x8B, 0x7E, 24) // mov rdi, [r14 + 24]
		b.emitBytes(0x49, 0x8B, 0x76, 8)  // mov rsi, [r14 + 8]
	}
	b.emitBytes(0xFF, 0xD0)
	b.emitBytes(0x85, 0xC0)
	b.emitJleLabel(".sock_tls_ssl_fail")

	// SSL_connect(ssl) == 1
	resolveSym("SSL_connect")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sock_tls_ssl_fail")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitBytes(0x4C, 0x89, 0xF1) // rcx = sockObj
		b.emitBytes(0x48, 0x89, 0xC2) // rdx = SSL_connect
		b.emitBytes(0x45, 0x31, 0xC0) // r8d = 0
		b.emitBytes(0x45, 0x31, 0xC9) // r9d = 0
		b.emitCallLabel("__joss_socket_tls_op_cancellable")
		b.emitBytes(0x48, 0x83, 0xF8, 0xFE) // cmp rax, -2
		b.emitJeLabel(".sock_tls_cancelled")
		b.emitBytes(0x83, 0xF8, 0x01)
		b.emitJneLabel(".sock_tls_ssl_fail")
	} else {
		if b.target.OS == "windows" {
			b.emitBytes(0x49, 0x8B, 0x4E, 24)
		} else {
			b.emitBytes(0x49, 0x8B, 0x7E, 24)
		}
		b.emitBytes(0xFF, 0xD0)
		b.emitBytes(0x83, 0xF8, 0x01) // cmp eax, 1
		b.emitJneLabel(".sock_tls_ssl_fail")
	}

	// Success: return sockObj
	b.emitBytes(0x4C, 0x89, 0xF0) // mov rax, r14
	b.emitJmpLabel(".sock_tls_ret")

	b.defineLabel(".sock_tls_cancelled")
	b.emitBytes(0x49, 0x8B, 0x4E, 24)
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xCF)
	}
	b.emitBytes(0x49, 0x8B, 0x46, 56) // SSL_free
	b.emitBytes(0xFF, 0xD0)
	b.emitBytes(0x49, 0xC7, 0x46, 24, 0, 0, 0, 0)
	b.emitBytes(0x49, 0x8B, 0x4E, 16)
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xCF)
	}
	b.emitBytes(0x49, 0x8B, 0x46, 64) // SSL_CTX_free
	b.emitBytes(0xFF, 0xD0)
	b.emitBytes(0x49, 0xC7, 0x46, 16, 0, 0, 0, 0)
	b.emitBytes(0x4C, 0x89, 0xF1)
	b.emitCallLabel("fn_Socket_close")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitCallLabel("fn_check_cancellation")
	}
	b.emitJmpLabel(".sock_tls_fail")

	b.defineLabel(".sock_tls_ssl_fail")
	if b.target.OS == "windows" {
		b.emitBytes(0x49, 0x8B, 0x4E, 24)
	} else {
		b.emitBytes(0x49, 0x8B, 0x7E, 24)
	}
	b.emitBytes(0x49, 0x8B, 0x46, 56) // mov rax, [r14 + 56] (SSL_free)
	b.emitBytes(0xFF, 0xD0)
	b.emitBytes(0x49, 0xC7, 0x46, 24, 0, 0, 0, 0) // mov qword ptr [r14 + 24], 0

	b.defineLabel(".sock_tls_ctx_fail")
	if b.target.OS == "windows" {
		b.emitBytes(0x49, 0x8B, 0x4E, 16)
	} else {
		b.emitBytes(0x49, 0x8B, 0x7E, 16)
	}
	b.emitBytes(0x49, 0x8B, 0x46, 64) // mov rax, [r14 + 64] (SSL_CTX_free)
	b.emitBytes(0xFF, 0xD0)
	b.emitBytes(0x49, 0xC7, 0x46, 16, 0, 0, 0, 0) // mov qword ptr [r14 + 16], 0

	b.defineLabel(".sock_tls_close_fail")
	b.emitBytes(0x4C, 0x89, 0xF1) // mov rcx, r14
	b.emitCallLabel("fn_Socket_close")

	b.defineLabel(".sock_tls_fail")
	b.emitBytes(0x31, 0xC0)

	b.defineLabel(".sock_tls_ret")
	b.emitBytes(0x48, 0x83, 0xC4, 0x48)
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)
}
