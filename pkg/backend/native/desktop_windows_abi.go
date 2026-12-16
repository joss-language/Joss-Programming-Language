package native

const (
	desktopModeSymbol = "joss_desktop_mode_raw"
	desktopOpenSymbol = "joss_desktop_open_raw"
	desktopBrowser    = "msedge.exe"
	desktopShellSize  = 112
	desktopShellFlags = 0x140 // SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC
	desktopWatch      = "__joss_desktop_watch"
	desktopFindWindow = "__joss_desktop_find_window"
	desktopWaitMS     = 250
	desktopWatchBytes = 16 // process ID at 0, observed window at 8
	desktopWaitFlags  = 4  // WT_EXECUTEINWAITTHREAD serializes the observations.
)

// The GUI executable launches the loopback application through Windows App
// Paths. The argument is constructed from the bound port by the HTTP library.
func (b *MachineCodeBuilder) emitDesktopHost() {
	if !b.programUsesAny(desktopModeSymbol, desktopOpenSymbol) {
		return
	}
	desktop := b.guiMode && b.target.OS == "windows"
	b.defineLabel(desktopModeSymbol)
	if desktop {
		b.emitX64MoveInt(x64RAX, 1)
		b.emitX64Form("Return")
	} else {
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return")
	}
	b.defineLabel(desktopOpenSymbol)
	if !desktop {
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return")
		return
	}
	const shellOffset = 48
	const frameBytes = 168
	b.emitX64Form("Subtract64Imm32", x64RSP, frameBytes)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX) // zero the SHELLEXECUTEINFOA
	for offset := shellOffset; offset < shellOffset+desktopShellSize; offset += 8 {
		b.emitX64Form("StoreStackOffset32", x64RAX, x64RSP, uint32(offset))
	}
	b.emitX64Memory("Store", x64RCX, x64RSP, int32(shellOffset+32)) // lpParameters
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, uint32(shellOffset), uint32(desktopShellSize))
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, uint32(shellOffset+4), uint32(desktopShellFlags))
	b.emitLeaRAXString(desktopBrowser)
	b.emitX64Memory("Store", x64RAX, x64RSP, int32(shellOffset+24))
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, uint32(shellOffset+48), 1) // SW_SHOWNORMAL
	b.emitX64Memory("Address", x64RCX, x64RSP, int32(shellOffset))
	b.emitPlatformImportCall("SHELL32.dll", "ShellExecuteExA")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".desktop_open_failed")
	b.emitX64Form("LoadStackOffset32", x64RCX, x64RSP, shellOffset+104) // hProcess
	b.emitX64Form("Test", x64RCX, x64RCX)
	b.emitJeLabel(".desktop_open_failed")
	b.emitPlatformImportCall("KERNEL32.dll", "GetProcessId")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".desktop_close_process")
	b.emitX64Form("WriteRegister32StackOffset8", x64RAX, x64RSP, uint32(shellOffset+8)) // scratch process ID
	b.emitPlatformImportCall("KERNEL32.dll", "GetProcessHeap")
	b.emitX64Memory("Store", x64RAX, x64RSP, int32(shellOffset+16)) // process heap
	b.emitX64Form("Mov", x64RCX, x64RAX)
	b.emitX64MoveInt(x64RDX, 8) // HEAP_ZERO_MEMORY
	b.emitX64MoveInt(x64R8, desktopWatchBytes)
	b.emitPlatformImportCall("KERNEL32.dll", "HeapAlloc")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".desktop_close_process")
	b.emitX64Form("ReadRegister32StackOffset8", x64RCX, x64RSP, uint32(shellOffset+8))
	b.emitX64Form("WriteRegister32", x64RCX, x64RAX)                // store process ID
	b.emitX64Memory("Store", x64RAX, x64RSP, int32(shellOffset+32)) // retain context on registration failure
	b.emitX64Form("Mov", x64R9, x64RAX)                             // callback context
	b.emitX64Memory("Address", x64RCX, x64RSP, int32(shellOffset))  // output wait handle
	b.emitX64Form("LoadStackOffset32", x64RDX, x64RSP, shellOffset+104)
	b.emitLeaR8Label(desktopWatch)
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 32, uint32(desktopWaitMS))
	b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 40, uint32(desktopWaitFlags))
	b.emitPlatformImportCall("KERNEL32.dll", "RegisterWaitForSingleObject")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".desktop_open_done")
	b.emitX64Memory("Load", x64RCX, x64RSP, int32(shellOffset+16))
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitX64Memory("Load", x64R8, x64RSP, int32(shellOffset+32))
	b.emitPlatformImportCall("KERNEL32.dll", "HeapFree")
	b.defineLabel(".desktop_close_process")
	b.emitX64Form("LoadStackOffset32", x64RCX, x64RSP, shellOffset+104)
	b.emitPlatformImportCall("KERNEL32.dll", "CloseHandle")
	b.defineLabel(".desktop_open_failed")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.defineLabel(".desktop_open_done")
	b.emitX64Form("Add64Imm32", x64RSP, frameBytes)
	b.emitX64Form("Return")
	// A browser may keep background processes after its app window closes.
	// Observe its window while it lives and exit on window or process shutdown.
	b.defineLabel(desktopWatch)
	b.emitX64Form("Subtract64Imm8", x64RSP, 40)
	b.emitX64Form("TestByte32Pair", x64RDX, x64RDX) // test timedOut
	b.emitJeLabel(".desktop_exit")
	b.emitX64Memory("Load", x64RAX, x64RCX, 8)
	b.emitX64Form("Test", x64RAX, x64RAX) // observed HWND
	b.emitJeLabel(".desktop_discover")
	b.emitX64Form("Mov", x64RCX, x64RAX)
	b.emitPlatformImportCall("USER32.dll", "IsWindowVisible")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".desktop_watch_return")
	b.defineLabel(".desktop_exit")
	b.emitX64Pair32("Xor32", x64RCX, x64RCX)
	b.emitPlatformImportCall("KERNEL32.dll", "ExitProcess")
	b.defineLabel(".desktop_discover")
	b.emitX64Form("Mov", x64RDX, x64RCX)
	b.emitLeaRCXLabel(desktopFindWindow)
	b.emitPlatformImportCall("USER32.dll", "EnumWindows")
	b.defineLabel(".desktop_watch_return")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
	b.defineLabel(desktopFindWindow)
	b.emitX64Form("SubtractSmall", x64RSP, 56)
	b.emitX64Memory("Store", x64RCX, x64RSP, 32)
	b.emitX64Memory("Store", x64RDX, x64RSP, 40)
	b.emitX64Memory("Address", x64RDX, x64RSP, 48)
	b.emitPlatformImportCall("USER32.dll", "GetWindowThreadProcessId")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".desktop_enum_next")
	b.emitX64Memory("Load", x64RDX, x64RSP, 40)
	b.emitX64Form("ReadRegister32StackOffset8", x64RAX, x64RSP, 48)
	b.emitX64Form("CompareWithMemory32", x64RAX, x64RDX)
	b.emitJneLabel(".desktop_enum_next")
	b.emitX64Memory("Load", x64RCX, x64RSP, 32)
	b.emitPlatformImportCall("USER32.dll", "IsWindowVisible")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".desktop_enum_next")
	b.emitX64Memory("Load", x64RCX, x64RSP, 32)
	b.emitPlatformImportCall("USER32.dll", "GetWindowTextLengthW")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".desktop_enum_next")
	b.emitX64Memory("Load", x64RDX, x64RSP, 40)
	b.emitX64Memory("Load", x64RAX, x64RSP, 32)
	b.emitX64Memory("Store", x64RAX, x64RDX, 8)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Form("Return")
	b.defineLabel(".desktop_enum_next")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Add64Imm8", x64RSP, 56)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitDesktopHost() {
	if !b.programUsesAny(desktopModeSymbol, desktopOpenSymbol) {
		return
	}
	desktop := b.guiMode && b.target.OS == "windows"
	b.defineLabel(desktopModeSymbol)
	if desktop {
		b.emitLoadImm64(regX0, 1)
	} else {
		b.emitMovReg(regX0, regXZR)
	}
	b.emitRet(regX30)
	b.defineLabel(desktopOpenSymbol)
	if !desktop {
		b.emitMovReg(regX0, regXZR)
		b.emitRet(regX30)
		return
	}
	const shellOffset = 16
	const frameBytes = 128
	b.emitProlog(frameBytes)
	for offset := uint32(shellOffset); offset < shellOffset+desktopShellSize; offset += 8 {
		b.emitStr(regXZR, regSP, offset)
	}
	b.emitStr(regX0, regSP, shellOffset+32)
	b.emitLoadImm64(regX1, desktopShellSize|desktopShellFlags<<32)
	b.emitStr(regX1, regSP, shellOffset)
	b.emitLoadStringAddr(regX1, desktopBrowser)
	b.emitStr(regX1, regSP, shellOffset+24)
	b.emitLoadImm64(regX1, 1)
	b.emitStr(regX1, regSP, shellOffset+48)
	b.emitAddImm(regX0, regSP, shellOffset)
	b.emitDynamicImportCall("SHELL32.dll", "ShellExecuteExA")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".desktop_open_failed")
	b.emitLdr(regX0, regSP, shellOffset+104)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".desktop_open_failed")
	b.emitDynamicImportCall("KERNEL32.dll", "GetProcessId")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".desktop_close_process")
	b.emitStr(regX0, regSP, shellOffset+8)
	b.emitDynamicImportCall("KERNEL32.dll", "GetProcessHeap")
	b.emitStr(regX0, regSP, shellOffset+16)
	b.emitLoadImm64(regX1, 8) // HEAP_ZERO_MEMORY
	b.emitLoadImm64(regX2, desktopWatchBytes)
	b.emitDynamicImportCall("KERNEL32.dll", "HeapAlloc")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".desktop_close_process")
	b.emitLdr(regX1, regSP, shellOffset+8)
	b.emitStr(regX1, regX0, 0)
	b.emitStr(regX0, regSP, shellOffset+32)
	b.emitMovReg(regX3, regX0)
	b.emitAddImm(regX0, regSP, shellOffset)
	b.emitLdr(regX1, regSP, shellOffset+104)
	b.emitLoadCodeAddr(regX2, desktopWatch)
	b.emitLoadImm64(regX4, desktopWaitMS)
	b.emitLoadImm64(regX5, desktopWaitFlags)
	b.emitDynamicImportCall("KERNEL32.dll", "RegisterWaitForSingleObject")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".desktop_open_done")
	b.emitLdr(regX0, regSP, shellOffset+16)
	b.emitMovReg(regX1, regXZR)
	b.emitLdr(regX2, regSP, shellOffset+32)
	b.emitDynamicImportCall("KERNEL32.dll", "HeapFree")
	b.defineLabel(".desktop_close_process")
	b.emitLdr(regX0, regSP, shellOffset+104)
	b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
	b.defineLabel(".desktop_open_failed")
	b.emitMovReg(regX0, regXZR)
	b.defineLabel(".desktop_open_done")
	b.emitEpilog(frameBytes)
	b.defineLabel(desktopWatch)
	b.emitProlog(16)
	b.emitLoadImm64(regX2, 255)
	b.emitAndW(regX1, regX1, regX2) // BOOLEAN timedOut
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".desktop_exit")
	b.emitLdr(regX1, regX0, 8)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".desktop_discover")
	b.emitMovReg(regX0, regX1)
	b.emitDynamicImportCall("USER32.dll", "IsWindowVisible")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".desktop_watch_return")
	b.defineLabel(".desktop_exit")
	b.emitMovReg(regX0, regXZR)
	b.emitDynamicImportCall("KERNEL32.dll", "ExitProcess")
	b.defineLabel(".desktop_discover")
	b.emitMovReg(regX1, regX0)
	b.emitLoadCodeAddr(regX0, desktopFindWindow)
	b.emitDynamicImportCall("USER32.dll", "EnumWindows")
	b.defineLabel(".desktop_watch_return")
	b.emitEpilog(16)
	b.defineLabel(desktopFindWindow)
	const enumFrameBytes = 48
	b.emitProlog(enumFrameBytes)
	b.emitStr(regX0, regSP, 16)
	b.emitStr(regX1, regSP, 24)
	b.emitStr(regXZR, regSP, 32)
	b.emitAddImm(regX1, regSP, 32)
	b.emitDynamicImportCall("USER32.dll", "GetWindowThreadProcessId")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".desktop_enum_next")
	b.emitLdr(regX1, regSP, 24)
	b.emitLdr(regX1, regX1, 0)
	b.emitLdr(regX2, regSP, 32)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condNE, ".desktop_enum_next")
	b.emitLdr(regX0, regSP, 16)
	b.emitDynamicImportCall("USER32.dll", "IsWindowVisible")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".desktop_enum_next")
	b.emitLdr(regX0, regSP, 16)
	b.emitDynamicImportCall("USER32.dll", "GetWindowTextLengthW")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".desktop_enum_next")
	b.emitLdr(regX1, regSP, 24)
	b.emitLdr(regX2, regSP, 16)
	b.emitStr(regX2, regX1, 8)
	b.emitMovReg(regX0, regXZR)
	b.emitEpilog(enumFrameBytes)
	b.defineLabel(".desktop_enum_next")
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(enumFrameBytes)
}
