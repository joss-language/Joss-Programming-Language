package native

const (
	desktopModeSymbol = "joss_desktop_mode_raw"
	desktopOpenSymbol = "joss_desktop_open_raw"
	desktopBrowser    = "msedge.exe"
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
	b.emitBytes(0x48, 0x83, 0xEC, 56)                     // shadow space and two stack arguments
	b.emitBytes(0x49, 0x89, 0xC9, 0x31, 0xC9, 0x31, 0xD2) // r9 = parameters; hwnd and verb = NULL
	b.emitLeaR8String(desktopBrowser)
	b.emitBytes(0x48, 0xC7, 0x44, 0x24, 32, 0, 0, 0, 0) // directory = NULL
	b.emitBytes(0xC7, 0x44, 0x24, 40, 1, 0, 0, 0)       // SW_SHOWNORMAL
	b.emitPlatformImportCall("SHELL32.dll", "ShellExecuteA")
	b.emitBytes(0x48, 0x83, 0xF8, 32, 0x0F, 0x97, 0xC0, 0x0F, 0xB6, 0xC0) // return result > 32
	b.emitBytes(0x48, 0x83, 0xC4, 56, 0xC3)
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
	b.emitProlog(16)
	b.emitMovReg(regX3, regX0) // parameters
	b.emitMovReg(regX0, regXZR)
	b.emitMovReg(regX1, regXZR)
	b.emitLoadStringAddr(regX2, desktopBrowser)
	b.emitMovReg(regX4, regXZR)
	b.emitLoadImm64(regX5, 1) // SW_SHOWNORMAL
	b.emitDynamicImportCall("SHELL32.dll", "ShellExecuteA")
	b.emitCmpImm(regX0, 32)
	b.emitBranchCond(condHI, ".desktop_open_ok")
	b.emitMovReg(regX0, regXZR)
	b.emitEpilog(16)
	b.defineLabel(".desktop_open_ok")
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(16)
}
