package native

// Process creation uses an absolute system-directory path to avoid resolving
// cmd.exe through the project's current directory or PATH.
func (b *MachineCodeBuilder) emitWindowsProcess() {
	// Outgoing parameters: 0..79. STARTUPINFOA: 80. PROCESS_INFORMATION: 184.
	// Exit code: 208. Command line: 216. System directory buffer: 224.
	b.emitX64Form("Subtract64Imm32", x64RSP, 488)
	b.emitX64Memory("Store", x64RCX, x64RSP, 216) // save command line
	b.emitX64Memory("Address", x64RCX, x64RSP, 224)
	b.emitX64MoveInt(x64RDX, 260)
	b.emitKernel32Call("GetSystemDirectoryA")
	b.emitX64Pair32("Test32", x64RAX, x64RAX) // test eax, eax
	b.emitJeLabel(".process_windows_failure")
	b.emitX64Form("CompareAccumulator32", 251) // cmp eax, largest prefix that fits with suffix and NUL
	b.emitJaLabel(".process_windows_failure")
	b.emitX64Memory("Address", x64R8, x64RSP, 224)
	b.emitWideConstant(x64RDX, 0x6578652e646d635c)
	b.emitX64Form("StoreIndexed1", x64RDX, x64R8, x64RAX)        // mov [r8+rax], rdx
	b.emitX64Form("StoreOctetIndexedExtAt", x64R8, x64RAX, 8, 0) // NUL terminator
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	for offset := uint32(80); offset < 184; offset += 8 {
		b.emitX64Form("StoreStackOffset32", x64RAX, x64RSP, offset)
	}
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 80, 104) // startup.cb
	b.emitX64Form("Mov", x64RCX, x64R8)                         // rcx = application path
	b.emitX64Memory("Load", x64RDX, x64RSP, 216)                // rdx = mutable command line
	b.emitX64Pair32("Xor32", x64R8, x64R8)
	b.emitX64Pair32("Xor32", x64R9, x64R9) // no security descriptors
	b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 32)
	b.emitX64Form("Word32", 1) // inherit handles
	for _, offset := range []byte{40, 48, 56} {
		b.emitX64Form("StoreStackOffset8", x64RAX, x64RSP, uint32(offset)) // zero flags, env and cwd
	}
	b.emitX64Memory("Address", x64RAX, x64RSP, 80)
	b.emitX64Memory("Store", x64RAX, x64RSP, 64) // argument 9 = &startup
	b.emitX64Memory("Address", x64RAX, x64RSP, 184)
	b.emitX64Memory("Store", x64RAX, x64RSP, 72) // argument 10 = &process
	b.emitKernel32Call("CreateProcessA")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".process_windows_failure")
	b.emitX64Memory("Load", x64RCX, x64RSP, 192)
	b.emitKernel32Call("CloseHandle") // close thread handle
	b.emitX64Memory("Load", x64RCX, x64RSP, 184)
	cancellable := usesWindowsIOCancellation(b.target, b.prog)
	if cancellable {
		b.emitCallLabel("__joss_win_wait_process")
		b.emitX64Form("Compare32Imm8", x64RAX, 1)
		b.emitJeLabel(".process_windows_cancelled")
	} else {
		b.emitX64MoveInt(x64RDX, 0xffffffff)
		b.emitKernel32Call("WaitForSingleObject")
	}
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".process_windows_wait_failure")
	b.emitX64Memory("Load", x64RCX, x64RSP, 184)
	b.emitX64Memory("Address", x64RDX, x64RSP, 208)
	b.emitKernel32Call("GetExitCodeProcess")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".process_windows_close")
	b.defineLabel(".process_windows_wait_failure")
	b.emitX64Form("Write32MemoryStackOffset32", 208)
	b.emitX64Form("Word32", ^uint32(0))
	b.defineLabel(".process_windows_close")
	b.emitX64Memory("Load", x64RCX, x64RSP, 184)
	b.emitKernel32Call("CloseHandle")
	b.emitX64Form("SignExtend64StackOffset32", x64RAX, x64RSP, uint32(208))
	b.emitJmpLabel(".process_windows_done")
	if cancellable {
		b.defineLabel(".process_windows_cancelled")
		b.emitX64Memory("Load", x64RCX, x64RSP, 184)
		b.emitKernel32Call("CloseHandle")
		b.emitWideConstant(x64RAX, processWaitCancelledBits)
		b.emitJmpLabel(".process_windows_done")
	}
	b.defineLabel(".process_windows_failure")
	b.emitX64Form("Set64", x64RAX, 0xffffffff)
	b.defineLabel(".process_windows_done")
	b.emitX64Form("Add64Imm32", x64RSP, 488)
	b.emitX64Form("Return")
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
	b.registers.write(&b.text, "arm64.Sxtw", regX0, regX0) // sxtw x0, w0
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
