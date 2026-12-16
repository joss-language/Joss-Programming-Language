package native

// emitSocketTLS supplies the loader and OpenSSL ABI to the Joss TLS client.
func (b *ARM64Builder) emitSocketTLS() {
	if !b.hasRelocTarget("fn_Socket_tls", "Socket_tls") {
		return
	}
	windows := b.target.OS == "windows"
	b.defineLabel("joss_tls_open")
	b.emitProlog(16)
	for _, name := range tlsLibraryCandidates(b.target) {
		b.emitLoadStringAddr(regX0, name)
		if windows {
			b.emitDynamicImportCall("KERNEL32.dll", "LoadLibraryA")
		} else {
			b.emitLoadImm64(regX1, 1) // RTLD_LAZY
			b.emitDynamicImportCall("c", "dlopen")
		}
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_tls_open_ret")
	}
	b.emitLoadImm64(regX0, 0)
	b.defineLabel(".arm_tls_open_ret")
	b.emitEpilog(16)

	b.defineLabel("joss_tls_unload")
	b.emitProlog(16)
	if windows {
		b.emitDynamicImportCall("KERNEL32.dll", "FreeLibrary")
	} else {
		b.emitDynamicImportCall("c", "dlclose")
	}
	b.emitEpilog(16)

	// X0 holds the library handle. A missing symbol leaves zero in X0.
	resolve := func(symbol, missing string) {
		b.emitLoadStringAddr(regX1, symbol)
		if windows {
			b.emitDynamicImportCall("KERNEL32.dll", "GetProcAddress")
		} else {
			b.emitDynamicImportCall("c", "dlsym")
		}
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, missing)
	}

	b.defineLabel("joss_tls_bind")
	b.emitProlog(32)
	b.emitStr(regX0, regX29, 16)
	b.emitStr(regX1, regX29, 24)
	for _, sym := range tlsBoundSymbols {
		b.emitLdr(regX0, regX29, 16)
		resolve(sym.name, ".arm_tls_bind_ret")
		b.emitLdr(regX1, regX29, 24)
		b.emitStr(regX0, regX1, sym.offset)
	}
	b.emitLoadImm64(regX0, 1)
	b.defineLabel(".arm_tls_bind_ret")
	b.emitEpilog(32)

	for _, call := range tlsPhysicalCalls {
		ret := ".arm_" + call.label + "_ret"
		b.defineLabel(call.label)
		b.emitProlog(32)
		// Preserve only the OpenSSL arguments across the loader call.
		for i := 0; i < call.args; i++ {
			b.emitStr(regX1+uint32(i), regX29, 16+8*uint32(i))
		}
		resolve(call.symbol, ret)
		b.emitMovReg(regX16, regX0)
		for i := 0; i < call.args; i++ {
			b.emitLdr(regX0+uint32(i), regX29, 16+8*uint32(i))
		}
		switch call.symbol {
		case "SSL_CTX_set_verify":
			b.emitMovReg(regX2, regXZR) // default verification callback
		case "SSL_ctrl":
			b.emitMovReg(regX3, regX1) // hostname
			b.emitLoadImm64(regX1, 55) // SSL_CTRL_SET_TLSEXT_HOSTNAME
			b.emitMovReg(regX2, regXZR)
		}
		b.registers.write(&b.text, "arm64.Blr", regX16)
		switch call.result {
		case "int":
			b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0)
		case "void":
			b.emitLoadImm64(regX0, 1)
		case "ptr":
			// X0 already holds the full pointer.
		default:
			panic("unsupported TLS result for " + call.symbol)
		}
		b.defineLabel(ret)
		b.emitEpilog(32)
	}
}

func (b *ARM64Builder) emitTLSAttempts() {
	cancellable := usesFutureIOCancellation(b.target, b.prog)
	for _, entry := range tlsBoundSymbols {
		if entry.attempt == "" {
			continue
		}
		if !cancellable {
			if entry.name != "SSL_connect" || !b.hasRelocTarget("fn_Socket_tls", "Socket_tls") {
				continue
			}
			b.defineLabel("joss_tls_connect")
		}
		b.defineLabel(entry.attempt)
		b.emitLdr(regX3, regX0, entry.offset)
		b.emitLdr(regX0, regX0, 24)
		b.emitBranch(".arm_socket_ssl_call")
	}
}

func (b *ARM64Builder) emitTLSStep() {
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX20)
	b.emitMovReg(regX2, regX21)
	b.emitMovReg(regX3, regX25)
	b.emitCall("fn___joss_tls_step")
}

func (b *ARM64Builder) emitSocketTLSWait(pollfds uint32) {
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX20)
	b.emitMovReg(regX2, regX21)
	b.emitMovReg(regX3, regX25)
	b.emitAddImm(regX4, regSP, pollfds)
	b.emitCall("fn___joss_socket_tls_wait")
}
