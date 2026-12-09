package native

// emitSocketTLS emits fn_Socket_tls / Socket_tls for AArch64 across Windows,
// Linux, Android, and Darwin. It uses Socket_tcp for transport and loads the
// platform OpenSSL library dynamically (LoadLibraryA/dlopen) so binaries that
// never invoke HTTPS do not fail at OS loader time if libssl is absent.
func (b *ARM64Builder) emitSocketTLS() {
	b.defineLabel("fn_Socket_tls")
	b.defineLabel("Socket_tls")
	if !b.hasRelocTarget("fn_Socket_tls", "Socket_tls") {
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
		return
	}

	b.emitProlog(80)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)
	b.emitStr(regX23, regX29, 48)

	b.emitMovReg(regX19, regX0) // host
	b.emitMovReg(regX20, regX1) // portStr
	b.emitCall("fn_Socket_tcp")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_fail")
	b.emitMovReg(regX21, regX0) // x21 = sockObj

	// Load libssl dynamically into x22.
	var candidates []string
	switch b.target.OS {
	case "windows":
		candidates = []string{"libssl-3-arm64.dll", "libssl-3.dll"}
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
		b.emitLoadStringAddr(regX0, libName)
		if b.target.OS == "windows" {
			b.emitDynamicImportCall("KERNEL32.dll", "LoadLibraryA")
		} else {
			b.emitLoadImm64(regX1, 1) // RTLD_LAZY
			b.emitDynamicImportCall("c", "dlopen")
		}
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_tls_have_lib")
	}
	b.emitBranch(".arm_tls_close_fail")

	b.defineLabel(".arm_tls_have_lib")
	b.emitMovReg(regX22, regX0) // x22 = libHandle

	resolveSym := func(symbol string) {
		b.emitMovReg(regX0, regX22)
		b.emitLoadStringAddr(regX1, symbol)
		if b.target.OS == "windows" {
			b.emitDynamicImportCall("KERNEL32.dll", "GetProcAddress")
		} else {
			b.emitDynamicImportCall("c", "dlsym")
		}
	}
	callX16 := func() {
		b.emitMovReg(regX16, regX0)
		b.emitInst(0xD63F0200) // blr x16
	}

	// Resolve and store the 5 persistent TLS callbacks in sockObj+32..64.
	for _, sym := range []struct {
		name   string
		offset uint32
	}{
		{"SSL_read", 32},
		{"SSL_write", 40},
		{"SSL_shutdown", 48},
		{"SSL_free", 56},
		{"SSL_CTX_free", 64},
		{"SSL_get_error", 72},
	} {
		resolveSym(sym.name)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_tls_close_fail")
		b.emitStr(regX0, regX21, sym.offset)
	}

	// method = TLS_client_method()
	resolveSym("TLS_client_method")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_close_fail")
	callX16()
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_close_fail")
	b.emitMovReg(regX23, regX0) // method

	// ctx = SSL_CTX_new(method)
	resolveSym("SSL_CTX_new")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_close_fail")
	b.emitMovReg(regX16, regX0)
	b.emitMovReg(regX0, regX23)
	b.emitInst(0xD63F0200)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_close_fail")
	b.emitStr(regX0, regX21, 16) // ctx

	// SSL_CTX_set_default_verify_paths(ctx)
	resolveSym("SSL_CTX_set_default_verify_paths")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_skip_verify_paths")
	b.emitMovReg(regX16, regX0)
	b.emitLdr(regX0, regX21, 16)
	b.emitInst(0xD63F0200)
	b.defineLabel(".arm_tls_skip_verify_paths")

	// SSL_CTX_set_verify(ctx, SSL_VERIFY_PEER=1, NULL)
	resolveSym("SSL_CTX_set_verify")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_ctx_fail")
	b.emitMovReg(regX16, regX0)
	b.emitLdr(regX0, regX21, 16)
	b.emitLoadImm64(regX1, 1)
	b.emitLoadImm64(regX2, 0)
	b.emitInst(0xD63F0200)

	// ssl = SSL_new(ctx)
	resolveSym("SSL_new")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_ctx_fail")
	b.emitMovReg(regX16, regX0)
	b.emitLdr(regX0, regX21, 16)
	b.emitInst(0xD63F0200)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_ctx_fail")
	b.emitStr(regX0, regX21, 24) // ssl

	// SSL_ctrl(ssl, SSL_CTRL_SET_TLSEXT_HOSTNAME=55, 0, host)
	resolveSym("SSL_ctrl")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_ssl_fail")
	b.emitMovReg(regX16, regX0)
	b.emitLdr(regX0, regX21, 24)
	b.emitLoadImm64(regX1, 55)
	b.emitLoadImm64(regX2, 0)
	b.emitMovReg(regX3, regX19)
	b.emitInst(0xD63F0200)

	// SSL_set1_host(ssl, host)
	resolveSym("SSL_set1_host")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_skip_set1_host")
	b.emitMovReg(regX16, regX0)
	b.emitLdr(regX0, regX21, 24)
	b.emitMovReg(regX1, regX19)
	b.emitInst(0xD63F0200)
	b.emitInst(0x2A0003E0) // sign/zero check as 32-bit int
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_ssl_fail")
	b.defineLabel(".arm_tls_skip_set1_host")

	// SSL_set_fd(ssl, fd)
	resolveSym("SSL_set_fd")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_ssl_fail")
	b.emitMovReg(regX16, regX0)
	b.emitLdr(regX0, regX21, 24)
	b.emitLdr(regX1, regX21, 8)
	b.emitInst(0xD63F0200)
	b.emitInst(0x2A0003E0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_ssl_fail")

	// SSL_connect(ssl) == 1
	resolveSym("SSL_connect")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_tls_ssl_fail")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitMovReg(regX1, regX0)
		b.emitMovReg(regX0, regX21)
		b.emitMovReg(regX2, regXZR)
		b.emitMovReg(regX3, regXZR)
		b.emitCall("__joss_socket_tls_op_cancellable")
		b.emitLoadImm64(regX3, ^uint64(1))
		b.emitCmp(regX0, regX3)
		b.emitBranchCond(condEQ, ".arm_tls_cancelled")
		b.emitCmpImm(regX0, 1)
		b.emitBranchCond(condNE, ".arm_tls_ssl_fail")
	} else {
		b.emitMovReg(regX16, regX0)
		b.emitLdr(regX0, regX21, 24)
		b.emitInst(0xD63F0200)
		b.emitInst(0x2A0003E0)
		b.emitCmpImm(regX0, 1)
		b.emitBranchCond(condNE, ".arm_tls_ssl_fail")
	}

	b.emitMovReg(regX0, regX21)
	b.emitBranch(".arm_tls_ret")

	b.defineLabel(".arm_tls_cancelled")
	b.emitLdr(regX0, regX21, 24)
	b.emitLdr(regX16, regX21, 56) // SSL_free
	b.emitInst(0xD63F0200)
	b.emitStr(regXZR, regX21, 24)
	b.emitLdr(regX0, regX21, 16)
	b.emitLdr(regX16, regX21, 64) // SSL_CTX_free
	b.emitInst(0xD63F0200)
	b.emitStr(regXZR, regX21, 16)
	b.emitMovReg(regX0, regX21)
	b.emitCall("fn_Socket_close")
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitCall("fn_check_cancellation")
	}
	b.emitBranch(".arm_tls_fail")

	b.defineLabel(".arm_tls_ssl_fail")
	b.emitLdr(regX0, regX21, 24)
	b.emitLdr(regX16, regX21, 56) // SSL_free
	b.emitInst(0xD63F0200)
	b.emitStr(regXZR, regX21, 24)

	b.defineLabel(".arm_tls_ctx_fail")
	b.emitLdr(regX0, regX21, 16)
	b.emitLdr(regX16, regX21, 64) // SSL_CTX_free
	b.emitInst(0xD63F0200)
	b.emitStr(regXZR, regX21, 16)

	b.defineLabel(".arm_tls_close_fail")
	b.emitMovReg(regX0, regX21)
	b.emitCall("fn_Socket_close")

	b.defineLabel(".arm_tls_fail")
	b.emitLoadImm64(regX0, 0)

	b.defineLabel(".arm_tls_ret")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitLdr(regX23, regX29, 48)
	b.emitEpilog(80)
}
