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
		b.emitBytes(0xB8, 1, 0, 0, 0, 0xC3)
	} else {
		b.emitBytes(0x31, 0xC0, 0xC3)
	}
	b.defineLabel(desktopOpenSymbol)
	if !desktop {
		b.emitBytes(0x31, 0xC0, 0xC3)
		return
	}
	const shellOffset = 48
	const frameBytes = 168
	b.emitBytes(0x48, 0x81, 0xEC)
	b.emitU32(frameBytes)
	b.emitBytes(0x31, 0xC0) // zero the SHELLEXECUTEINFOA
	for offset := shellOffset; offset < shellOffset+desktopShellSize; offset += 8 {
		b.emitBytes(0x48, 0x89, 0x84, 0x24)
		b.emitU32(uint32(offset))
	}
	b.emitBytes(0x48, 0x89, 0x4C, 0x24, shellOffset+32) // lpParameters
	b.emitBytes(0xC7, 0x44, 0x24, shellOffset)
	b.emitU32(desktopShellSize)
	b.emitBytes(0xC7, 0x44, 0x24, shellOffset+4)
	b.emitU32(desktopShellFlags)
	b.emitLeaRAXString(desktopBrowser)
	b.emitBytes(0x48, 0x89, 0x44, 0x24, shellOffset+24)
	b.emitBytes(0xC7, 0x44, 0x24, shellOffset+48, 1, 0, 0, 0) // SW_SHOWNORMAL
	b.emitBytes(0x48, 0x8D, 0x4C, 0x24, shellOffset)
	b.emitPlatformImportCall("SHELL32.dll", "ShellExecuteExA")
	b.emitBytes(0x85, 0xC0)
	b.emitJeLabel(".desktop_open_failed")
	b.emitBytes(0x48, 0x8B, 0x8C, 0x24)
	b.emitU32(shellOffset + 104) // hProcess
	b.emitBytes(0x48, 0x85, 0xC9)
	b.emitJeLabel(".desktop_open_failed")
	b.emitPlatformImportCall("KERNEL32.dll", "GetProcessId")
	b.emitBytes(0x85, 0xC0)
	b.emitJeLabel(".desktop_close_process")
	b.emitBytes(0x89, 0x44, 0x24, shellOffset+8) // scratch process ID
	b.emitPlatformImportCall("KERNEL32.dll", "GetProcessHeap")
	b.emitBytes(0x48, 0x89, 0x44, 0x24, shellOffset+16) // process heap
	b.emitBytes(0x48, 0x89, 0xC1, 0xBA, 8, 0, 0, 0)     // HEAP_ZERO_MEMORY
	b.emitBytes(0x41, 0xB8)
	b.emitU32(desktopWatchBytes)
	b.emitPlatformImportCall("KERNEL32.dll", "HeapAlloc")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".desktop_close_process")
	b.emitBytes(0x8B, 0x4C, 0x24, shellOffset+8, 0x89, 0x08) // store process ID
	b.emitBytes(0x48, 0x89, 0x44, 0x24, shellOffset+32)      // retain context on registration failure
	b.emitBytes(0x49, 0x89, 0xC1)                            // callback context
	b.emitBytes(0x48, 0x8D, 0x4C, 0x24, shellOffset)         // output wait handle
	b.emitBytes(0x48, 0x8B, 0x94, 0x24)
	b.emitU32(shellOffset + 104)
	b.emitLeaR8Label(desktopWatch)
	b.emitBytes(0xC7, 0x44, 0x24, 32)
	b.emitU32(desktopWaitMS)
	b.emitBytes(0xC7, 0x44, 0x24, 40)
	b.emitU32(desktopWaitFlags)
	b.emitPlatformImportCall("KERNEL32.dll", "RegisterWaitForSingleObject")
	b.emitBytes(0x85, 0xC0)
	b.emitJneLabel(".desktop_open_done")
	b.emitBytes(0x48, 0x8B, 0x4C, 0x24, shellOffset+16, 0x31, 0xD2)
	b.emitBytes(0x4C, 0x8B, 0x44, 0x24, shellOffset+32)
	b.emitPlatformImportCall("KERNEL32.dll", "HeapFree")
	b.defineLabel(".desktop_close_process")
	b.emitBytes(0x48, 0x8B, 0x8C, 0x24)
	b.emitU32(shellOffset + 104)
	b.emitPlatformImportCall("KERNEL32.dll", "CloseHandle")
	b.defineLabel(".desktop_open_failed")
	b.emitBytes(0x31, 0xC0)
	b.defineLabel(".desktop_open_done")
	b.emitBytes(0x48, 0x81, 0xC4)
	b.emitU32(frameBytes)
	b.emitBytes(0xC3)
	// A browser may keep background processes after its app window closes.
	// Observe its window while it lives and exit on window or process shutdown.
	b.defineLabel(desktopWatch)
	b.emitBytes(0x48, 0x83, 0xEC, 40, 0x84, 0xD2) // test timedOut
	b.emitJeLabel(".desktop_exit")
	b.emitBytes(0x48, 0x8B, 0x41, 8, 0x48, 0x85, 0xC0) // observed HWND
	b.emitJeLabel(".desktop_discover")
	b.emitBytes(0x48, 0x89, 0xC1)
	b.emitPlatformImportCall("USER32.dll", "IsWindowVisible")
	b.emitBytes(0x85, 0xC0)
	b.emitJneLabel(".desktop_watch_return")
	b.defineLabel(".desktop_exit")
	b.emitBytes(0x31, 0xC9)
	b.emitPlatformImportCall("KERNEL32.dll", "ExitProcess")
	b.defineLabel(".desktop_discover")
	b.emitBytes(0x48, 0x89, 0xCA)
	b.emitLeaRCXLabel(desktopFindWindow)
	b.emitPlatformImportCall("USER32.dll", "EnumWindows")
	b.defineLabel(".desktop_watch_return")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0xC3)
	b.defineLabel(desktopFindWindow)
	b.emitBytes(0x48, 0x83, 0xEC, 56)
	b.emitBytes(0x48, 0x89, 0x4C, 0x24, 32, 0x48, 0x89, 0x54, 0x24, 40)
	b.emitBytes(0x48, 0x8D, 0x54, 0x24, 48)
	b.emitPlatformImportCall("USER32.dll", "GetWindowThreadProcessId")
	b.emitBytes(0x85, 0xC0)
	b.emitJeLabel(".desktop_enum_next")
	b.emitBytes(0x48, 0x8B, 0x54, 0x24, 40, 0x8B, 0x44, 0x24, 48, 0x3B, 0x02)
	b.emitJneLabel(".desktop_enum_next")
	b.emitBytes(0x48, 0x8B, 0x4C, 0x24, 32)
	b.emitPlatformImportCall("USER32.dll", "IsWindowVisible")
	b.emitBytes(0x85, 0xC0)
	b.emitJeLabel(".desktop_enum_next")
	b.emitBytes(0x48, 0x8B, 0x4C, 0x24, 32)
	b.emitPlatformImportCall("USER32.dll", "GetWindowTextLengthW")
	b.emitBytes(0x85, 0xC0)
	b.emitJeLabel(".desktop_enum_next")
	b.emitBytes(0x48, 0x8B, 0x54, 0x24, 40, 0x48, 0x8B, 0x44, 0x24, 32, 0x48, 0x89, 0x42, 8)
	b.emitBytes(0x31, 0xC0, 0x48, 0x83, 0xC4, 56, 0xC3)
	b.defineLabel(".desktop_enum_next")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0x48, 0x83, 0xC4, 56, 0xC3)
}

func (b *ARM64Builder) emitDesktopHost() {
	if !programUsesAny(b.prog, desktopModeSymbol, desktopOpenSymbol) {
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
