package native

// Publish a staged file in the same directory without replacing the destination.
// Return 1 if the source was moved, 0 if linked, or -1 on failure.
func (b *MachineCodeBuilder) emitFileInstallNew() {
	const name = "joss_file_install_new"
	b.defineLabel(name)
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 40)   // shadow space
		b.emitBytes(0x41, 0xB8, 8, 0, 0, 0) // MOVEFILE_WRITE_THROUGH
		b.emitKernel32Call("MoveFileExA")
		b.emitBytes(0x48, 0x83, 0xC4, 40)
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(name + "_fail")
		b.emitBytes(0xB8, 1, 0, 0, 0, 0xC3)
	} else {
		b.emitStreamSyscall(86, 9) // link
		b.emitStreamErrorBranch(name + "_fail")
		b.emitBytes(0x31, 0xC0, 0xC3)
	}
	b.defineLabel(name + "_fail")
	b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF, 0xC3)
}

func (b *ARM64Builder) emitFileInstallNew() {
	const name = "joss_file_install_new"
	b.defineLabel(name)
	if b.target.OS == "windows" {
		b.emitProlog(16)
		b.emitLoadImm64(regX2, 8) // MOVEFILE_WRITE_THROUGH
		b.emitDynamicImportCall("KERNEL32.dll", "MoveFileExA")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, name+"_win_fail")
		b.emitLoadImm64(regX0, 1)
		b.emitEpilog(16)
		b.defineLabel(name + "_win_fail")
		b.emitLoadImm64(regX0, ^uint64(0))
		b.emitEpilog(16)
		return
	}
	atFDCWD := ^uint64(99)
	if b.target.OS == "darwin" {
		atFDCWD = ^uint64(1)
	}
	b.emitMovReg(regX3, regX1) // destination
	b.emitMovReg(regX1, regX0) // source
	b.emitLoadImm64(regX0, atFDCWD)
	b.emitMovReg(regX2, regX0)
	b.emitMovReg(regX4, regXZR)
	b.emitStreamSyscall(37, 471) // linkat
	b.emitStreamErrorBranch(name + "_fail")
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)
	b.defineLabel(name + "_fail")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.emitRet(regX30)
}
