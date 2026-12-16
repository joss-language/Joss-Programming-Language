package native

const linuxLibraryLoadNow = 2 // RTLD_NOW

type linuxLazyLibrary struct {
	resolver string
	library  string
	handle   uint32
	error    string
}

var (
	linuxSQLite = linuxLazyLibrary{
		resolver: "__joss_linux_sqlite_symbol",
		library:  "libsqlite3.so.0",
		handle:   0x01A0,
		error:    "SQLite: no se pudo cargar libsqlite3.so.0 o resolver la función solicitada",
	}
	linuxLibCrypto = linuxLazyLibrary{
		resolver: "__joss_linux_libcrypto_symbol",
		library:  "libcrypto.so.3",
		handle:   0x01A8,
		error:    "RSA: libcrypto.so.3 or a required signing function is unavailable",
	}
)

func linuxLibraryResolver(target Target, library string) string {
	if target.OS != "linux" {
		return ""
	}
	switch library {
	case "sqlite3", "libsqlite3":
		return linuxSQLite.resolver
	case linuxLibCrypto.library:
		return linuxLibCrypto.resolver
	default:
		return ""
	}
}

func (b *MachineCodeBuilder) emitLinuxLibraryResolver(lib linuxLazyLibrary) {
	b.defineLabel(lib.resolver)
	b.emitX64Register("Push", x64RBP)
	b.emitX64Form("Mov", x64RBP, x64RSP)
	b.emitX64Register("Push", x64RBX, x64R12) // save rbp, rbx, r12; align the stack
	b.emitX64Form("Mov", x64R12, x64RCX)      // r12 = symbol (Joss ABI)
	b.emitMovRAXData(lib.handle)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(lib.resolver + "_lookup")
	b.emitLeaRDIString(lib.library)
	b.emitX64MoveInt(x64RSI, linuxLibraryLoadNow)
	b.emitPlatformImportCall("c", "dlopen")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(lib.resolver + "_unavailable")
	b.emitX64Form("Mov", x64RBX, x64RAX) // rbx = newly opened handle
	b.emitLeaRDXData(lib.handle)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("AtomicCompareExchange64", x64RBX, x64RDX) // lock cmpxchg [rdx], rbx
	b.emitJneLabel(lib.resolver + "_release_extra")
	b.emitX64Form("Mov", x64RAX, x64RBX) // rax = retained handle
	b.emitJmpLabel(lib.resolver + "_lookup")
	b.defineLabel(lib.resolver + "_release_extra")
	b.emitX64Form("Mov", x64RDI, x64RBX) // rdi = competing dlopen reference
	b.emitPlatformImportCall("c", "dlclose")
	b.emitMovRAXData(lib.handle)
	b.defineLabel(lib.resolver + "_lookup")
	b.emitX64Form("Mov", x64RDI, x64RAX)
	b.emitX64Form("Mov", x64RSI, x64R12) // dlsym(handle, symbol)
	b.emitPlatformImportCall("c", "dlsym")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(lib.resolver + "_unavailable")
	b.emitX64Register("Pop", x64R12, x64RBX, x64RBP)
	b.emitX64Form("Return")
	b.defineLabel(lib.resolver + "_unavailable")
	b.emitLeaRCXString(lib.error)
	b.emitCallLabel("__joss_rt_throw")
	b.emitX64Form("Trap") // ud2: throw does not return
}

func (b *ARM64Builder) emitLinuxLibraryResolver(lib linuxLazyLibrary) {
	b.defineLabel(lib.resolver)
	b.emitProlog(32)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitMovReg(regX19, regX0) // symbol
	b.emitLoadDataAddr(regX16, lib.handle)
	b.registers.write(&b.text, "arm64.Ldar", regX0, regX16) // ldar x0, [x16]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, lib.resolver+"_lookup")
	b.emitLoadStringAddr(regX0, lib.library)
	b.emitLoadImm64(regX1, linuxLibraryLoadNow)
	b.emitDynamicImportCall("c", "dlopen")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, lib.resolver+"_unavailable")
	b.emitMovReg(regX20, regX0) // newly opened handle
	b.emitLoadDataAddr(regX16, lib.handle)
	b.defineLabel(lib.resolver + "_publish")
	b.registers.write(&b.text, "arm64.Ldaxr", regX0, regX16) // ldaxr x0, [x16]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, lib.resolver+"_release_extra")
	b.registers.write(&b.text, "arm64.Stlxr", regX17, regX20, regX16) // stlxr w17, x20, [x16]
	b.emitCmp(regX17, regXZR)
	b.emitBranchCond(condNE, lib.resolver+"_publish")
	b.emitMovReg(regX0, regX20)
	b.emitBranch(lib.resolver + "_lookup")
	b.defineLabel(lib.resolver + "_release_extra")
	b.registers.write(&b.text, "arm64.Clrex") // clrex
	b.emitMovReg(regX0, regX20)
	b.emitDynamicImportCall("c", "dlclose")
	b.emitLoadDataAddr(regX16, lib.handle)
	b.registers.write(&b.text, "arm64.Ldar", regX0, regX16) // ldar x0, [x16]
	b.defineLabel(lib.resolver + "_lookup")
	b.emitMovReg(regX1, regX19)
	b.emitDynamicImportCall("c", "dlsym")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, lib.resolver+"_unavailable")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitEpilog(32)
	b.defineLabel(lib.resolver + "_unavailable")
	b.emitLoadStringAddr(regX0, lib.error)
	b.emitCall("__joss_rt_throw")
	b.registers.write(&b.text, "arm64.Brk", 0) // brk: throw does not return
}
