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
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x53, 0x41, 0x54) // save rbp, rbx, r12; align the stack
	b.emitBytes(0x49, 0x89, 0xCC)                         // r12 = symbol (Joss ABI)
	b.emitMovRAXData(lib.handle)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(lib.resolver + "_lookup")
	b.emitLeaRDIString(lib.library)
	b.emitBytes(0xBE)
	b.emitU32(linuxLibraryLoadNow)
	b.emitPlatformImportCall("c", "dlopen")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(lib.resolver + "_unavailable")
	b.emitBytes(0x48, 0x89, 0xC3) // rbx = newly opened handle
	b.emitLeaRDXData(lib.handle)
	b.emitBytes(0x31, 0xC0, 0xF0, 0x48, 0x0F, 0xB1, 0x1A) // lock cmpxchg [rdx], rbx
	b.emitJneLabel(lib.resolver + "_release_extra")
	b.emitBytes(0x48, 0x89, 0xD8) // rax = retained handle
	b.emitJmpLabel(lib.resolver + "_lookup")
	b.defineLabel(lib.resolver + "_release_extra")
	b.emitBytes(0x48, 0x89, 0xDF) // rdi = competing dlopen reference
	b.emitPlatformImportCall("c", "dlclose")
	b.emitMovRAXData(lib.handle)
	b.defineLabel(lib.resolver + "_lookup")
	b.emitBytes(0x48, 0x89, 0xC7, 0x4C, 0x89, 0xE6) // dlsym(handle, symbol)
	b.emitPlatformImportCall("c", "dlsym")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(lib.resolver + "_unavailable")
	b.emitBytes(0x41, 0x5C, 0x5B, 0x5D, 0xC3)
	b.defineLabel(lib.resolver + "_unavailable")
	b.emitLeaRCXString(lib.error)
	b.emitCallLabel("__joss_rt_throw")
	b.emitBytes(0x0F, 0x0B) // ud2: throw does not return
}

func (b *ARM64Builder) emitLinuxLibraryResolver(lib linuxLazyLibrary) {
	b.defineLabel(lib.resolver)
	b.emitProlog(32)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitMovReg(regX19, regX0) // symbol
	b.emitLoadDataAddr(regX16, lib.handle)
	b.emitInst(0xC8DFFE00) // ldar x0, [x16]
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
	b.emitInst(0xC85FFE00) // ldaxr x0, [x16]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, lib.resolver+"_release_extra")
	b.emitInst(0xC811FE14) // stlxr w17, x20, [x16]
	b.emitCmp(regX17, regXZR)
	b.emitBranchCond(condNE, lib.resolver+"_publish")
	b.emitMovReg(regX0, regX20)
	b.emitBranch(lib.resolver + "_lookup")
	b.defineLabel(lib.resolver + "_release_extra")
	b.emitInst(0xD5033F5F) // clrex
	b.emitMovReg(regX0, regX20)
	b.emitDynamicImportCall("c", "dlclose")
	b.emitLoadDataAddr(regX16, lib.handle)
	b.emitInst(0xC8DFFE00) // ldar x0, [x16]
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
	b.emitInst(0xD4200000) // brk: throw does not return
}
