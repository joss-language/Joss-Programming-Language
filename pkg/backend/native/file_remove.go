package native

// joss_file_remove has the return convention of remove(3): zero on success,
// minus one on failure. POSIX also accepts empty directories.
func (b *MachineCodeBuilder) emitFileRemove() {
	b.defineLabel("joss_file_remove")
	if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
		key := b.registerDynamicImport("KERNEL32.dll", "DeleteFileA")
		b.ripReference("import", 0, machineReloc{kind: relocDynamicIAT, dynamicIATKey: key})
		b.emitX64Form("AddSmall", x64RSP, 40)     // add rsp, 40
		b.emitX64Pair32("Test32", x64RAX, x64RAX) // test eax, eax
		b.emitJneLabel(".file_remove_success")
	} else {
		// Both Linux and Darwin preserve the pathname in rdi across syscalls.
		unlink, rmdir := uint32(87), uint32(84)
		if b.target.OS == "darwin" {
			unlink, rmdir = 0x0200000A, 0x02000089
		}
		b.emitX64MoveInt(x64RAX, unlink)      // mov eax, SYS_unlink
		b.emitX64Form("Syscall")              // syscall
		b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
		b.emitJeLabel(".file_remove_success")
		if b.target.OS == "darwin" {
			b.emitX64Form("Compare64Imm8", x64RAX, 21) // cmp rax, EISDIR
			b.emitJeLabel(".file_remove_directory")
			b.emitX64Form("Compare64Imm8", x64RAX, 1) // cmp rax, EPERM
		} else {
			b.emitX64Form("Compare64Imm8", x64RAX, 235) // cmp rax, -EISDIR (-21)
		}
		b.emitJneLabel(".file_remove_failure")
		b.defineLabel(".file_remove_directory")
		b.emitX64MoveInt(x64RAX, rmdir)       // mov eax, SYS_rmdir
		b.emitX64Form("Syscall")              // syscall
		b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
		b.emitJeLabel(".file_remove_success")
	}
	b.defineLabel(".file_remove_failure")
	b.emitX64Form("Set64", x64RAX, 0xffffffff)
	b.emitX64Form("Return") // mov rax, -1; ret
	b.defineLabel(".file_remove_success")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Return") // xor eax, eax; ret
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
