package native

const (
	dataOffRequestState         uint32 = 0x0710
	nativeRequestOpen                  = 1
	nativeRequestShared                = 2
	nativeGCHeaderBytes                = 24
	nativeArenaChunkHeaderBytes        = 32
)

// Transfer request pages in place. Their reserved prefix becomes a GC header
// so any interior pointer held by a closure or result can keep a page alive.
// A request with no async work still uses the ordinary reset path.
func (b *MachineCodeBuilder) emitPromoteSharedRequestArena() {
	b.defineLabel("__joss_req_promote_if_shared")
	b.emitMovRAXData(dataOffRequestState)
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitMovDataRDX(dataOffRequestState)
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(nativeRequestShared))
	b.emitJneLabel(".req_promote_done")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.defineLabel(".req_promote_lock")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Exchange32", x64RAX, x64RDX) // mov eax,1; xchg [rdx],eax
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".req_promote_retry")
	b.emitLeaRDXData(dataOffReqArena)
	b.emitX64Memory("Load", x64R8, x64RDX, 0) // mov r8, [rdx] (chunk)
	for _, offset := range []byte{0, 8, 16, 24} {
		b.emitX64Form("Write64At", x64RDX, uint32(offset), 0)
	}
	b.defineLabel(".req_promote_loop")
	b.emitX64Form("Test", x64R8, x64R8)
	b.emitJeLabel(".req_promote_unlock")
	b.emitX64Memory("Address", x64R9, x64R8, -24) // lea r9, [r8-24] (managed header)
	b.emitX64Memory("Load", x64R10, x64R8, 24)    // mov r10, [r8+24] (mapping size)
	b.emitX64Memory("Load", x64R11, x64R8, 0)     // mov r11, [r8] (next arena chunk)
	b.emitX64Form("Write64", x64R8, 0)
	b.emitMovRAXData(dataOffGCHead)
	b.emitX64Memory("Store", x64RAX, x64R9, 0) // mov [r9], rax
	b.emitX64Form("Mov", x64RDX, x64R9)        // mov rdx, r9
	b.emitMovDataRDX(dataOffGCHead)
	b.emitX64Form("Write64At", x64R9, 16, 2) // dedicated pages
	b.emitMovRDXData(dataOffGCBytesReserved)
	b.emitX64Form("Add", x64RDX, x64R10) // add rdx, r10
	b.emitMovDataRDX(dataOffGCBytesReserved)
	b.emitX64Form("Subtract64Imm8", x64R10, uint32(nativeGCHeaderBytes))
	b.emitX64Memory("Store", x64R10, x64R9, 8) // mov [r9+8], r10 (payload size)
	for _, offset := range []uint32{dataOffGCBytesLive, dataOffGCBytesAllocated} {
		b.emitMovRDXData(offset)
		b.emitX64Form("Add", x64RDX, x64R10)
		b.emitMovDataRDX(offset)
	}
	for _, offset := range []uint32{dataOffGCObjectsLive, dataOffGCTotalAllocs} {
		b.emitMovRDXData(offset)
		b.emitX64Form("Increment", x64RDX)
		b.emitMovDataRDX(offset)
	}
	b.emitX64Form("Mov", x64R8, x64R11) // mov r8, r11
	b.emitJmpLabel(".req_promote_loop")
	b.defineLabel(".req_promote_unlock")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0)
	b.defineLabel(".req_promote_done")
	b.emitX64Form("Return")
	b.defineLabel(".req_promote_retry")
	b.emitX64Form("Pause") // pause
	b.emitJmpLabel(".req_promote_lock")
}

func (b *ARM64Builder) emitPromoteSharedRequestArena() {
	b.defineLabel("__joss_req_promote_if_shared")
	b.emitLoadDataAddr(regX1, dataOffRequestState)
	b.emitLdr(regX2, regX1, 0)
	b.emitStr(regXZR, regX1, 0)
	b.emitCmpImm(regX2, nativeRequestShared)
	b.emitBranchCond(condNE, ".arm_req_promote_done")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitLoadImm64(regX2, 1)
	b.defineLabel(".arm_req_promote_lock")
	b.registers.write(&b.text, "arm64.LdaxrW", regX3, regX1) // ldaxr w3, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_req_promote_retry")
	b.registers.write(&b.text, "arm64.StxrW", regX4, regX2, regX1) // stxr w4, w2, [x1]
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condNE, ".arm_req_promote_lock")
	b.emitLoadDataAddr(regX2, dataOffReqArena)
	b.emitLdr(regX4, regX2, 0)
	for _, offset := range []uint32{0, 8, 16, 24} {
		b.emitStr(regXZR, regX2, offset)
	}
	b.defineLabel(".arm_req_promote_loop")
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".arm_req_promote_unlock")
	b.emitSubImm(regX5, regX4, nativeGCHeaderBytes)
	b.emitLdr(regX6, regX4, 24)
	b.emitLdr(regX7, regX4, 0)
	b.emitStr(regXZR, regX4, 0)
	b.emitLoadDataAddr(regX2, dataOffGCHead)
	b.emitLdr(regX3, regX2, 0)
	b.emitStr(regX3, regX5, 0)
	b.emitStr(regX5, regX2, 0)
	b.emitLoadImm64(regX3, 2)
	b.emitStr(regX3, regX5, 16)
	b.emitLoadDataAddr(regX2, dataOffGCBytesReserved)
	b.emitLdr(regX3, regX2, 0)
	b.emitAdd(regX3, regX3, regX6)
	b.emitStr(regX3, regX2, 0)
	b.emitSubImm(regX6, regX6, nativeGCHeaderBytes)
	b.emitStr(regX6, regX5, 8)
	for _, offset := range []uint32{dataOffGCBytesLive, dataOffGCBytesAllocated} {
		b.emitLoadDataAddr(regX2, offset)
		b.emitLdr(regX3, regX2, 0)
		b.emitAdd(regX3, regX3, regX6)
		b.emitStr(regX3, regX2, 0)
	}
	for _, offset := range []uint32{dataOffGCObjectsLive, dataOffGCTotalAllocs} {
		b.emitLoadDataAddr(regX2, offset)
		b.emitLdr(regX3, regX2, 0)
		b.emitAddImm(regX3, regX3, 1)
		b.emitStr(regX3, regX2, 0)
	}
	b.emitMovReg(regX4, regX7)
	b.emitBranch(".arm_req_promote_loop")
	b.defineLabel(".arm_req_promote_unlock")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // stlr wzr, [x1]
	b.defineLabel(".arm_req_promote_done")
	b.emitRet(regX30)
	b.defineLabel(".arm_req_promote_retry")
	b.registers.write(&b.text, "arm64.Yield") // yield
	b.emitBranch(".arm_req_promote_lock")
}
