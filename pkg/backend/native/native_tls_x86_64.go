package native

// The Joss socket owner chooses the handshake sequence and owns all resources.
// These adapters expose only fixed OpenSSL calls, using the target's C ABI.
func (b *MachineCodeBuilder) emitSocketTLS() {
	if !b.hasRelocTarget("fn_Socket_tls", "Socket_tls") {
		return
	}
	windows := b.target.OS == "windows"
	first, second, third, fourth := x64RDI, x64RSI, x64RDX, x64RCX
	if windows {
		first, second, third, fourth = x64RCX, x64RDX, x64R8, x64R9
	}
	start := func(name string) {
		b.defineLabel(name)
		b.emitX64Register("Push", x64R12, x64R13, x64R14, x64RDI, x64RSI)
		b.emitX64Form("SubtractSmall", x64RSP, 32)
	}
	done := func(label string) {
		b.defineLabel(label)
		b.emitX64Form("AddSmall", x64RSP, 32)
		b.emitX64Register("Pop", x64RSI, x64RDI, x64R14, x64R13, x64R12)
		b.emitX64Form("Return")
	}
	start("joss_tls_open")
	for _, name := range tlsLibraryCandidates(b.target) {
		if windows {
			b.emitLeaRCXString(name)
			b.emitPlatformImportCall("KERNEL32.dll", "LoadLibraryA")
		} else {
			b.emitLeaRDIString(name)
			b.emitX64MoveInt(x64RSI, 1)
			b.emitPlatformImportCall("c", "dlopen")
		}
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJneLabel(".tls_open_ret")
	}
	done(".tls_open_ret")

	start("joss_tls_unload")
	if windows {
		b.emitPlatformImportCall("KERNEL32.dll", "FreeLibrary")
	} else {
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitPlatformImportCall("c", "dlclose")
	}
	done(".tls_unload_ret")

	resolve := func(symbol, missing string) {
		b.emitX64Form("Mov", first, x64R12)
		if windows {
			b.emitLeaRDXString(symbol)
			b.emitPlatformImportCall("KERNEL32.dll", "GetProcAddress")
		} else {
			b.emitLeaRSIString(symbol)
			b.emitPlatformImportCall("c", "dlsym")
		}
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(missing)
	}
	start("joss_tls_bind")
	b.emitX64Form("Mov", x64R12, x64RCX)
	b.emitX64Form("Mov", x64R13, x64RDX)
	for _, sym := range tlsBoundSymbols {
		resolve(sym.name, ".tls_bind_ret")
		b.emitX64Memory("Store", x64RAX, x64R13, int32(sym.offset))
	}
	b.emitX64MoveInt(x64RAX, 1)
	done(".tls_bind_ret")

	for _, call := range tlsPhysicalCalls {
		ret := "." + call.label + "_ret"
		start(call.label)
		b.emitX64Form("Mov", x64R12, x64RCX)
		if call.args >= 1 {
			b.emitX64Form("Mov", x64R13, x64RDX)
		}
		if call.args >= 2 {
			b.emitX64Form("Mov", x64R14, x64R8)
		}
		resolve(call.symbol, ret)
		if call.args >= 1 {
			b.emitX64Form("Mov", first, x64R13)
		}
		if call.args >= 2 {
			b.emitX64Form("Mov", second, x64R14)
		}
		switch call.symbol {
		case "SSL_CTX_set_verify":
			b.emitX64Pair32("Xor32", third, third)
		case "SSL_ctrl":
			b.emitX64Form("Mov", fourth, x64R14)
			b.emitX64MoveInt(second, 55) // SSL_CTRL_SET_TLSEXT_HOSTNAME
			b.emitX64Pair32("Xor32", third, third)
		}
		b.emitX64Register("Call", x64RAX)
		switch call.result {
		case "int":
			b.emitX64Form("SignExtend32", x64RAX, x64RAX)
		case "void":
			b.emitX64MoveInt(x64RAX, 1)
		case "ptr": // already in RAX
		default:
			panic("unsupported TLS result for " + call.symbol)
		}
		done(ret)
	}
}

func (b *MachineCodeBuilder) emitTLSAttempts() {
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
		b.emitX64Memory("Load", x64R9, x64RCX, int32(entry.offset))
		b.emitX64Memory("Load", x64RCX, x64RCX, 24)
		b.emitJmpLabel(".socket_ssl_call")
	}
}

func (b *MachineCodeBuilder) emitTLSStep() {
	b.emitX64Form("Mov", x64RCX, x64R12)
	b.emitX64Form("Mov", x64RDX, x64R13)
	b.emitX64Form("Mov", x64R8, x64R14)
	b.emitX64Form("Mov", x64R9, x64RBP)
	b.emitCallLabel("fn___joss_tls_step")
}

func (b *MachineCodeBuilder) emitSocketTLSWait(pollfds int32) {
	b.emitX64Form("Mov", x64RCX, x64R12)
	b.emitX64Form("Mov", x64RDX, x64R13)
	b.emitX64Form("Mov", x64R8, x64R14)
	b.emitX64Form("Mov", x64R9, x64RBP)
	// Preserve the caller's poll pair beyond the outgoing fifth argument.
	b.emitX64Memory("Address", x64RAX, x64RSP, pollfds)
	b.emitX64Form("SubtractSmall", x64RSP, 16)
	b.emitX64Form("StoreStackOffset32", x64RAX, x64RSP, 32)
	b.emitCallLabel("fn___joss_socket_tls_wait")
	b.emitX64Form("AddSmall", x64RSP, 16)
}
