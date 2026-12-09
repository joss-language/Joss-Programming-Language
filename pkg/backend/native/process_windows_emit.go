package native

// The signed value -2147483649 cannot be a Windows process exit code.
const processWaitCancelledBits = ^uint64(2147483648)

// Process creation uses an absolute system-directory path to avoid resolving
// cmd.exe through the project's current directory or PATH.
func (b *MachineCodeBuilder) emitWindowsProcess() {
	// Outgoing parameters: 0..79. STARTUPINFOA: 80. PROCESS_INFORMATION: 184.
	// Exit code: 208. Command line: 216. System directory buffer: 224.
	b.emitBytes(0x48, 0x81, 0xEC)
	b.emitU32(488)
	b.emitBytes(0x48, 0x89, 0x8C, 0x24)
	b.emitU32(216) // save command line
	b.emitBytes(0x48, 0x8D, 0x8C, 0x24)
	b.emitU32(224)
	b.emitBytes(0xBA)
	b.emitU32(260)
	b.emitKernel32Call("GetSystemDirectoryA")
	b.emitBytes(0x85, 0xC0) // test eax, eax
	b.emitJeLabel(".process_windows_failure")
	b.emitBytes(0x3D) // cmp eax, largest prefix that fits with suffix and NUL
	b.emitU32(251)
	b.emitJaLabel(".process_windows_failure")
	b.emitBytes(0x4C, 0x8D, 0x84, 0x24)
	b.emitU32(224)
	b.emitBytes(0x48, 0xBA, '\\', 'c', 'm', 'd', '.', 'e', 'x', 'e')
	b.emitBytes(0x49, 0x89, 0x14, 0x00)       // mov [r8+rax], rdx
	b.emitBytes(0x41, 0xC6, 0x44, 0x00, 8, 0) // NUL terminator
	b.emitBytes(0x31, 0xC0)
	for offset := uint32(80); offset < 184; offset += 8 {
		b.emitBytes(0x48, 0x89, 0x84, 0x24)
		b.emitU32(offset)
	}
	b.emitBytes(0xC7, 0x44, 0x24, 80, 104, 0, 0, 0) // startup.cb
	b.emitBytes(0x4C, 0x89, 0xC1)                   // rcx = application path
	b.emitBytes(0x48, 0x8B, 0x94, 0x24)
	b.emitU32(216)                                      // rdx = mutable command line
	b.emitBytes(0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9)     // no security descriptors
	b.emitBytes(0x48, 0xC7, 0x44, 0x24, 32, 1, 0, 0, 0) // inherit handles
	for _, offset := range []byte{40, 48, 56} {
		b.emitBytes(0x48, 0x89, 0x44, 0x24, offset) // zero flags, env and cwd
	}
	b.emitBytes(0x48, 0x8D, 0x44, 0x24, 80)
	b.emitBytes(0x48, 0x89, 0x44, 0x24, 64) // argument 9 = &startup
	b.emitBytes(0x48, 0x8D, 0x84, 0x24)
	b.emitU32(184)
	b.emitBytes(0x48, 0x89, 0x44, 0x24, 72) // argument 10 = &process
	b.emitKernel32Call("CreateProcessA")
	b.emitBytes(0x85, 0xC0)
	b.emitJeLabel(".process_windows_failure")
	b.emitBytes(0x48, 0x8B, 0x8C, 0x24)
	b.emitU32(192)
	b.emitKernel32Call("CloseHandle") // close thread handle
	b.emitBytes(0x48, 0x8B, 0x8C, 0x24)
	b.emitU32(184)
	cancellable := usesWindowsIOCancellation(b.target, b.prog)
	if cancellable {
		b.emitCallLabel("__joss_win_wait_process")
		b.emitBytes(0x83, 0xF8, 1)
		b.emitJeLabel(".process_windows_cancelled")
	} else {
		b.emitBytes(0xBA, 0xFF, 0xFF, 0xFF, 0xFF)
		b.emitKernel32Call("WaitForSingleObject")
	}
	b.emitBytes(0x85, 0xC0)
	b.emitJneLabel(".process_windows_wait_failure")
	b.emitBytes(0x48, 0x8B, 0x8C, 0x24)
	b.emitU32(184)
	b.emitBytes(0x48, 0x8D, 0x94, 0x24)
	b.emitU32(208)
	b.emitKernel32Call("GetExitCodeProcess")
	b.emitBytes(0x85, 0xC0)
	b.emitJneLabel(".process_windows_close")
	b.defineLabel(".process_windows_wait_failure")
	b.emitBytes(0xC7, 0x84, 0x24)
	b.emitU32(208)
	b.emitU32(^uint32(0))
	b.defineLabel(".process_windows_close")
	b.emitBytes(0x48, 0x8B, 0x8C, 0x24)
	b.emitU32(184)
	b.emitKernel32Call("CloseHandle")
	b.emitBytes(0x48, 0x63, 0x84, 0x24)
	b.emitU32(208)
	b.emitJmpLabel(".process_windows_done")
	if cancellable {
		b.defineLabel(".process_windows_cancelled")
		b.emitBytes(0x48, 0x8B, 0x8C, 0x24)
		b.emitU32(184)
		b.emitKernel32Call("CloseHandle")
		b.emitBytes(0x48, 0xB8)
		b.emitU64(processWaitCancelledBits)
		b.emitJmpLabel(".process_windows_done")
	}
	b.defineLabel(".process_windows_failure")
	b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF)
	b.defineLabel(".process_windows_done")
	b.emitBytes(0x48, 0x81, 0xC4)
	b.emitU32(488)
	b.emitBytes(0xC3)
	if cancellable {
		b.emitWindowsCancellableProcessWait()
	}
}

func (b *ARM64Builder) emitWindowsProcess() {
	// STARTUPINFOA: 16. PROCESS_INFORMATION: 120. Exit code: 144.
	// Command line: 152. System directory buffer: 160.
	b.emitProlog(432)
	b.emitStr(regX0, regSP, 152)
	b.emitAddImm(regX0, regSP, 160)
	b.emitLoadImm64(regX1, 260)
	b.emitDynamicImportCall("KERNEL32.dll", "GetSystemDirectoryA")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".process_windows_failure")
	b.emitCmpImm(regX0, 251)
	b.emitBranchCond(condHI, ".process_windows_failure")
	b.emitAddImm(regX8, regSP, 160)
	b.emitAdd(regX9, regX8, regX0)
	b.emitLoadImm64(regX10, 0x6578652E646D635C) // "\\cmd.exe"
	b.emitStr(regX10, regX9, 0)
	b.emitStrb(regXZR, regX9, 8)
	for offset := uint32(16); offset < 120; offset += 8 {
		b.emitStr(regXZR, regSP, offset)
	}
	b.emitLoadImm64(regX9, 104)
	b.emitStr(regX9, regSP, 16) // startup.cb and zeroed following DWORD
	b.emitMovReg(regX0, regX8)
	b.emitLdr(regX1, regSP, 152)
	b.emitMovReg(regX2, regXZR)
	b.emitMovReg(regX3, regXZR)
	b.emitLoadImm64(regX4, 1)
	b.emitMovReg(regX5, regXZR)
	b.emitMovReg(regX6, regXZR)
	b.emitMovReg(regX7, regXZR)
	b.emitAddImm(regX8, regSP, 16)
	b.emitAddImm(regX9, regSP, 120)
	b.emitSubImm(regSP, regSP, 16) // two outgoing stack arguments
	b.emitStr(regX8, regSP, 0)
	b.emitStr(regX9, regSP, 8)
	b.emitDynamicImportCall("KERNEL32.dll", "CreateProcessA")
	b.emitAddImm(regSP, regSP, 16)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".process_windows_failure")
	b.emitLdr(regX0, regSP, 128)
	b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
	b.emitLdr(regX0, regSP, 120)
	cancellable := usesWindowsIOCancellation(b.target, b.prog)
	if cancellable {
		b.emitCall("__joss_win_wait_process")
		b.emitCmpImm(regX0, 1)
		b.emitBranchCond(condEQ, ".process_windows_cancelled")
	} else {
		b.emitLoadImm64(regX1, uint64(^uint32(0)))
		b.emitDynamicImportCall("KERNEL32.dll", "WaitForSingleObject")
	}
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".process_windows_wait_failure")
	b.emitLdr(regX0, regSP, 120)
	b.emitAddImm(regX1, regSP, 144)
	b.emitDynamicImportCall("KERNEL32.dll", "GetExitCodeProcess")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".process_windows_close")
	b.defineLabel(".process_windows_wait_failure")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.emitStr(regX0, regSP, 144)
	b.defineLabel(".process_windows_close")
	b.emitLdr(regX0, regSP, 120)
	b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
	b.emitLdr(regX0, regSP, 144)
	b.emitInst(0x93407C00) // sxtw x0, w0
	b.emitBranch(".process_windows_done")
	if cancellable {
		b.defineLabel(".process_windows_cancelled")
		b.emitLdr(regX0, regSP, 120)
		b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
		b.emitLoadImm64(regX0, processWaitCancelledBits)
		b.emitBranch(".process_windows_done")
	}
	b.defineLabel(".process_windows_failure")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.defineLabel(".process_windows_done")
	b.emitEpilog(432)
	if cancellable {
		b.emitWindowsCancellableProcessWait()
	}
}
