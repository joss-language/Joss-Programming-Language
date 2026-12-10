package native

// joss_file_remove has the return convention of remove(3): zero on success,
// minus one on failure. POSIX also accepts empty directories.
func (b *MachineCodeBuilder) emitFileRemove() {
	b.defineLabel("joss_file_remove")
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
		key := b.registerDynamicImport("KERNEL32.dll", "DeleteFileA")
		b.emitBytes(0xFF, 0x15)
		patchOff := b.text.Len()
		b.emitU32(0)
		b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
		b.emitBytes(0x48, 0x83, 0xC4, 0x28) // add rsp, 40
		b.emitBytes(0x85, 0xC0)             // test eax, eax
		b.emitJneLabel(".file_remove_success")
	} else {
		// Both Linux and Darwin preserve the pathname in rdi across syscalls.
		unlink, rmdir := uint32(87), uint32(84)
		if b.target.OS == "darwin" {
			unlink, rmdir = 0x0200000A, 0x02000089
		}
		b.emitBytes(0xB8) // mov eax, SYS_unlink
		b.emitU32(unlink)
		b.emitBytes(0x0F, 0x05)       // syscall
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJeLabel(".file_remove_success")
		if b.target.OS == "darwin" {
			b.emitBytes(0x48, 0x83, 0xF8, 21) // cmp rax, EISDIR
			b.emitJeLabel(".file_remove_directory")
			b.emitBytes(0x48, 0x83, 0xF8, 1) // cmp rax, EPERM
		} else {
			b.emitBytes(0x48, 0x83, 0xF8, 0xEB) // cmp rax, -EISDIR (-21)
		}
		b.emitJneLabel(".file_remove_failure")
		b.defineLabel(".file_remove_directory")
		b.emitBytes(0xB8) // mov eax, SYS_rmdir
		b.emitU32(rmdir)
		b.emitBytes(0x0F, 0x05)       // syscall
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJeLabel(".file_remove_success")
	}
	b.defineLabel(".file_remove_failure")
	b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF, 0xC3) // mov rax, -1; ret
	b.defineLabel(".file_remove_success")
	b.emitBytes(0x31, 0xC0, 0xC3) // xor eax, eax; ret
}

func (b *ARM64Builder) emitFileRemove() {
	b.defineLabel("joss_file_remove")
	b.emitProlog(32)
	switch b.target.OS {
	case "windows":
		b.emitDynamicImportCall("KERNEL32.dll", "DeleteFileA")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".file_remove_success")
	case "darwin":
		b.emitStr(regX0, regSP, 16)
		b.emitLoadImm64(regX16, 10) // SYS_unlink
		b.emitSyscall()
		b.emitBranchCond(condCC, ".file_remove_success")
		b.emitLoadImm64(regX1, 21) // EISDIR
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condEQ, ".file_remove_directory")
		b.emitLoadImm64(regX1, 1) // EPERM
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condNE, ".file_remove_failure")
		b.defineLabel(".file_remove_directory")
		b.emitLdr(regX0, regSP, 16)
		b.emitLoadImm64(regX16, 137) // SYS_rmdir
		b.emitSyscall()
		b.emitBranchCond(condCC, ".file_remove_success")
	default:
		b.emitMovReg(regX1, regX0)
		const atFDCWD = ^uint64(99) // -100
		b.emitLoadImm64(regX0, atFDCWD)
		b.emitMovReg(regX2, regXZR)
		b.emitLoadImm64(regX8, 35) // SYS_unlinkat
		b.emitSyscall()
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".file_remove_success")
		b.emitLoadImm64(regX2, ^uint64(20)) // -EISDIR (-21)
		b.emitCmp(regX0, regX2)
		b.emitBranchCond(condNE, ".file_remove_failure")
		b.emitLoadImm64(regX0, atFDCWD)
		b.emitLoadImm64(regX2, 0x200) // AT_REMOVEDIR
		b.emitLoadImm64(regX8, 35)    // SYS_unlinkat
		b.emitSyscall()
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".file_remove_success")
	}
	b.defineLabel(".file_remove_failure")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.emitBranch(".file_remove_done")
	b.defineLabel(".file_remove_success")
	b.emitMovReg(regX0, regXZR)
	b.defineLabel(".file_remove_done")
	b.emitEpilog(32)
}
