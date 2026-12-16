package native

import "os"

const auxPageSize = 6 // Linux AT_PAGESZ in the ELF auxiliary vector.

// emitRoundUpToNativePage rounds RCX up to a page boundary and clobbers RAX
// and RDX. The supported kernels report power-of-two page sizes.
func (b *MachineCodeBuilder) emitRoundUpToNativePage() {
	b.emitMovRAXData(dataOffPageBytes)
	b.emitX64Form("AddressIndexed1At", x64RDX, x64RCX, x64RAX, 255) // lea rdx, [rcx + rax - 1]
	b.emitX64Form("Negate", x64RAX)                                 // neg rax (page mask)
	b.emitX64Form("Mov", x64RCX, x64RDX)                            // mov rcx, rdx
	b.emitX64Form("And", x64RCX, x64RAX)                            // and rcx, rax
}

func (b *MachineCodeBuilder) emitNativePageSize() {
	pageBytes := 4096
	if b.isJITMode {
		pageBytes = os.Getpagesize()
	}
	b.emitX64MoveInt(x64RDX, uint32(pageBytes)) // mov edx, pageBytes
	if !b.isJITMode && (b.target.OS == "linux" || b.target.OS == "android") {
		b.emitX64Memory("Load", x64RAX, x64RBP, 8)                    // mov rax, [rbp + 8] (argc, above the entry frame)
		b.emitX64Form("AddressIndexed8At", x64R8, x64RBP, x64RAX, 24) // lea r8, [rbp + rax*8 + 24] (envp)
		b.defineLabel(".page_size_env")
		b.emitX64Form("Compare64Memory", x64R8, 0) // cmp qword ptr [r8], 0
		b.emitJeLabel(".page_size_aux_start")
		b.emitX64Form("AddSmall", x64R8, 8)
		b.emitJmpLabel(".page_size_env")
		b.defineLabel(".page_size_aux_start")
		b.emitX64Form("AddSmall", x64R8, 8)
		b.defineLabel(".page_size_aux")
		b.emitX64Memory("Load", x64RCX, x64R8, 0) // mov rcx, [r8] (type)
		b.emitX64Form("Test", x64RCX, x64RCX)
		b.emitJeLabel(".page_size_ready")
		b.emitX64Form("Compare64Imm8", x64RCX, uint32(auxPageSize))
		b.emitJeLabel(".page_size_read")
		b.emitX64Form("AddSmall", x64R8, 16)
		b.emitJmpLabel(".page_size_aux")
		b.defineLabel(".page_size_read")
		b.emitX64Memory("Load", x64RDX, x64R8, 8) // mov rdx, [r8 + 8] (value)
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
