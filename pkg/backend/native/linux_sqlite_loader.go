package native

const (
	linuxSQLiteResolver = "__joss_linux_sqlite_symbol"
	linuxSQLiteLibrary  = "libsqlite3.so.0"
	linuxSQLiteLoadNow  = 2      // RTLD_NOW
	dataOffLinuxSQLite  = 0x01A0 // Process-wide dlopen handle.
)

func usesLinuxSQLiteLoader(target Target, library string) bool {
	return target.OS == "linux" && (library == "sqlite3" || library == "libsqlite3")
}

func linuxSQLiteResolveError() string {
	return "SQLite: no se pudo cargar " + linuxSQLiteLibrary + " o resolver la función solicitada"
}

func (b *MachineCodeBuilder) emitLinuxSQLiteResolver() {
	b.defineLabel(linuxSQLiteResolver)
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x53, 0x41, 0x54) // save rbp, rbx, r12; align the stack
	b.emitBytes(0x49, 0x89, 0xCC)                         // r12 = symbol (Joss ABI)
	b.emitMovRAXData(dataOffLinuxSQLite)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".linux_sqlite_lookup")
	b.emitLeaRDIString(linuxSQLiteLibrary)
	b.emitBytes(0xBE)
	b.emitU32(linuxSQLiteLoadNow)
	b.emitPlatformImportCall("c", "dlopen")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".linux_sqlite_unavailable")
	b.emitBytes(0x48, 0x89, 0xC3) // rbx = newly opened handle
	b.emitLeaRDXData(dataOffLinuxSQLite)
	b.emitBytes(0x31, 0xC0, 0xF0, 0x48, 0x0F, 0xB1, 0x1A) // lock cmpxchg [rdx], rbx
	b.emitJneLabel(".linux_sqlite_release_extra")
	b.emitBytes(0x48, 0x89, 0xD8) // rax = retained handle
	b.emitJmpLabel(".linux_sqlite_lookup")
	b.defineLabel(".linux_sqlite_release_extra")
	b.emitBytes(0x48, 0x89, 0xDF) // rdi = competing dlopen reference
	b.emitPlatformImportCall("c", "dlclose")
	b.emitMovRAXData(dataOffLinuxSQLite)
	b.defineLabel(".linux_sqlite_lookup")
	b.emitBytes(0x48, 0x89, 0xC7, 0x4C, 0x89, 0xE6) // dlsym(handle, symbol)
	b.emitPlatformImportCall("c", "dlsym")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".linux_sqlite_unavailable")
	b.emitBytes(0x41, 0x5C, 0x5B, 0x5D, 0xC3)
	b.defineLabel(".linux_sqlite_unavailable")
	b.emitLeaRCXString(linuxSQLiteResolveError())
	b.emitCallLabel("__joss_rt_throw")
	b.emitBytes(0x0F, 0x0B) // ud2: throw does not return
}

func (b *ARM64Builder) emitLinuxSQLiteResolver() {
	b.defineLabel(linuxSQLiteResolver)
	b.emitProlog(32)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitMovReg(regX19, regX0) // symbol
	b.emitLoadDataAddr(regX16, dataOffLinuxSQLite)
	b.emitInst(0xC8DFFE00) // ldar x0, [x16]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".linux_sqlite_lookup")
	b.emitLoadStringAddr(regX0, linuxSQLiteLibrary)
	b.emitLoadImm64(regX1, linuxSQLiteLoadNow)
	b.emitDynamicImportCall("c", "dlopen")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".linux_sqlite_unavailable")
	b.emitMovReg(regX20, regX0) // newly opened handle
	b.emitLoadDataAddr(regX16, dataOffLinuxSQLite)
	b.defineLabel(".linux_sqlite_publish")
	b.emitInst(0xC85FFE00) // ldaxr x0, [x16]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".linux_sqlite_release_extra")
	b.emitInst(0xC811FE14) // stlxr w17, x20, [x16]
	b.emitCmp(regX17, regXZR)
	b.emitBranchCond(condNE, ".linux_sqlite_publish")
	b.emitMovReg(regX0, regX20)
	b.emitBranch(".linux_sqlite_lookup")
	b.defineLabel(".linux_sqlite_release_extra")
	b.emitInst(0xD5033F5F) // clrex
	b.emitMovReg(regX0, regX20)
	b.emitDynamicImportCall("c", "dlclose")
	b.emitLoadDataAddr(regX16, dataOffLinuxSQLite)
	b.emitInst(0xC8DFFE00) // ldar x0, [x16]
	b.defineLabel(".linux_sqlite_lookup")
	b.emitMovReg(regX1, regX19)
	b.emitDynamicImportCall("c", "dlsym")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".linux_sqlite_unavailable")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitEpilog(32)
	b.defineLabel(".linux_sqlite_unavailable")
	b.emitLoadStringAddr(regX0, linuxSQLiteResolveError())
	b.emitCall("__joss_rt_throw")
	b.emitInst(0xD4200000) // brk: throw does not return
}
