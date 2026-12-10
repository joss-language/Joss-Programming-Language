package native

import "os"

const auxPageSize = 6 // Linux AT_PAGESZ in the ELF auxiliary vector.

// emitRoundUpToNativePage rounds RCX up to a page boundary and clobbers RAX
// and RDX. The supported kernels report power-of-two page sizes.
func (b *MachineCodeBuilder) emitRoundUpToNativePage() {
	b.emitMovRAXData(dataOffPageBytes)
	b.emitBytes(0x48, 0x8D, 0x54, 0x01, 0xFF) // lea rdx, [rcx + rax - 1]
	b.emitBytes(0x48, 0xF7, 0xD8)             // neg rax (page mask)
	b.emitBytes(0x48, 0x89, 0xD1)             // mov rcx, rdx
	b.emitBytes(0x48, 0x21, 0xC1)             // and rcx, rax
}

func (b *MachineCodeBuilder) emitNativePageSize() {
	pageBytes := 4096
	if b.isJITMode {
		pageBytes = os.Getpagesize()
	}
	b.emitBytes(0xBA) // mov edx, pageBytes
	b.emitU32(uint32(pageBytes))
	if !b.isJITMode && (b.target.OS == "linux" || b.target.OS == "android") {
		b.emitBytes(0x48, 0x8B, 0x45, 0x08)       // mov rax, [rbp + 8] (argc, above the entry frame)
		b.emitBytes(0x4C, 0x8D, 0x44, 0xC5, 0x18) // lea r8, [rbp + rax*8 + 24] (envp)
		b.defineLabel(".page_size_env")
		b.emitBytes(0x49, 0x83, 0x38, 0) // cmp qword ptr [r8], 0
		b.emitJeLabel(".page_size_aux_start")
		b.emitBytes(0x49, 0x83, 0xC0, 8)
		b.emitJmpLabel(".page_size_env")
		b.defineLabel(".page_size_aux_start")
		b.emitBytes(0x49, 0x83, 0xC0, 8)
		b.defineLabel(".page_size_aux")
		b.emitBytes(0x49, 0x8B, 0x08) // mov rcx, [r8] (type)
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".page_size_ready")
		b.emitBytes(0x48, 0x83, 0xF9, auxPageSize)
		b.emitJeLabel(".page_size_read")
		b.emitBytes(0x49, 0x83, 0xC0, 16)
		b.emitJmpLabel(".page_size_aux")
		b.defineLabel(".page_size_read")
		b.emitBytes(0x49, 0x8B, 0x50, 8) // mov rdx, [r8 + 8] (value)
		b.defineLabel(".page_size_ready")
	}
	b.emitMovDataRDX(dataOffPageBytes)
}

func (b *ARM64Builder) emitNativePageSize() {
	b.emitLoadImm64(regX9, b.arenaPageBytes())
	if !b.isJITMode && (b.target.OS == "linux" || b.target.OS == "android") {
		b.emitLdr(regX0, regX29, arm64EntryFrameBytes) // argc above the entry frame
		b.emitLoadImm64(regX1, 3)
		b.emitLslv(regX0, regX0, regX1)
		b.emitAddImm(regX2, regX29, arm64EntryFrameBytes+16)
		b.emitAdd(regX2, regX2, regX0) // envp
		b.defineLabel(".arm_page_size_env")
		b.emitLdr(regX0, regX2, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_page_size_aux_start")
		b.emitAddImm(regX2, regX2, 8)
		b.emitBranch(".arm_page_size_env")
		b.defineLabel(".arm_page_size_aux_start")
		b.emitAddImm(regX2, regX2, 8)
		b.defineLabel(".arm_page_size_aux")
		b.emitLdr(regX0, regX2, 0) // type
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_page_size_ready")
		b.emitCmpImm(regX0, auxPageSize)
		b.emitBranchCond(condEQ, ".arm_page_size_read")
		b.emitAddImm(regX2, regX2, 16)
		b.emitBranch(".arm_page_size_aux")
		b.defineLabel(".arm_page_size_read")
		b.emitLdr(regX9, regX2, 8) // value
		b.defineLabel(".arm_page_size_ready")
	}
	b.emitLoadDataAddr(regX10, dataOffPageBytes)
	b.emitStr(regX9, regX10, 0)
}
