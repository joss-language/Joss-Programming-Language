package native

// These private std/sys symbols use the platform C calling convention, but
// resolve directly to emitted code. Ownership and resize policy live in Joss.
func (b *MachineCodeBuilder) emitRawMemoryPrimitives() {
	b.defineLabel("joss_raw_map")
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
	}
	b.emitJmpLabel("__joss_os_alloc_pages")

	b.defineLabel("joss_raw_unmap")
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
		b.emitBytes(0x48, 0x89, 0xF2) // mov rdx, rsi
	}
	b.emitJmpLabel("__joss_os_free_pages")

	b.defineLabel("joss_raw_zero")
	b.emitBytes(0x57) // push rdi
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x89, 0xCF) // mov rdi, rcx
		b.emitBytes(0x48, 0x89, 0xD1) // mov rcx, rdx
	} else {
		b.emitBytes(0x48, 0x89, 0xF1) // mov rcx, rsi
	}
	b.emitBytes(0x31, 0xC0) // xor eax, eax
	b.emitBytes(0xF3, 0xAA) // rep stosb
	b.emitBytes(0x5F, 0xC3) // pop rdi; ret

	b.defineLabel("joss_raw_copy")
	b.emitBytes(0x57, 0x56) // push rdi; push rsi
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x89, 0xCF) // mov rdi, rcx
		b.emitBytes(0x48, 0x89, 0xD6) // mov rsi, rdx
		b.emitBytes(0x4C, 0x89, 0xC1) // mov rcx, r8
	} else {
		b.emitBytes(0x48, 0x89, 0xD1) // mov rcx, rdx
	}
	b.emitBytes(0xF3, 0xA4)       // rep movsb
	b.emitBytes(0x5E, 0x5F, 0xC3) // pop rsi; pop rdi; ret
}

func (b *ARM64Builder) emitRawMemoryPrimitives() {
	b.defineLabel("joss_raw_map")
	b.emitBranch("__joss_os_alloc_pages")
	b.defineLabel("joss_raw_unmap")
	b.emitBranch("__joss_os_free_pages")

	b.defineLabel("joss_raw_zero")
	b.emitLoadImm64(regX2, 8)
	b.defineLabel(".raw_zero_words")
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condCC, ".raw_zero_bytes")
	b.emitStr(regXZR, regX0, 0)
	b.emitAddImm(regX0, regX0, 8)
	b.emitSubImm(regX1, regX1, 8)
	b.emitBranch(".raw_zero_words")
	b.defineLabel(".raw_zero_bytes")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".raw_zero_done")
	b.emitStrb(regXZR, regX0, 0)
	b.emitAddImm(regX0, regX0, 1)
	b.emitSubImm(regX1, regX1, 1)
	b.emitBranch(".raw_zero_bytes")
	b.defineLabel(".raw_zero_done")
	b.emitRet(regX30)

	b.defineLabel("joss_raw_copy")
	b.emitLoadImm64(regX4, 8)
	b.defineLabel(".raw_copy_words")
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condCC, ".raw_copy_bytes")
	b.emitLdr(regX3, regX1, 0)
	b.emitStr(regX3, regX0, 0)
	b.emitAddImm(regX0, regX0, 8)
	b.emitAddImm(regX1, regX1, 8)
	b.emitSubImm(regX2, regX2, 8)
	b.emitBranch(".raw_copy_words")
	b.defineLabel(".raw_copy_bytes")
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".raw_copy_done")
	b.emitLdrb(regX3, regX1, 0)
	b.emitStrb(regX3, regX0, 0)
	b.emitAddImm(regX0, regX0, 1)
	b.emitAddImm(regX1, regX1, 1)
	b.emitSubImm(regX2, regX2, 1)
	b.emitBranch(".raw_copy_bytes")
	b.defineLabel(".raw_copy_done")
	b.emitRet(regX30)
}
