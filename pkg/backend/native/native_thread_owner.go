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
	b.emitBytes(0x31, 0xD2)
	b.emitMovDataRDX(dataOffRequestState)
	b.emitBytes(0x48, 0x83, 0xF8, nativeRequestShared)
	b.emitJneLabel(".req_promote_done")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.defineLabel(".req_promote_lock")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0x87, 0x02) // mov eax,1; xchg [rdx],eax
	b.emitBytes(0x85, 0xC0)
	b.emitJneLabel(".req_promote_retry")
	b.emitLeaRDXData(dataOffReqArena)
	b.emitBytes(0x4C, 0x8B, 0x02) // mov r8, [rdx] (chunk)
	for _, offset := range []byte{0, 8, 16, 24} {
		b.emitBytes(0x48, 0xC7, 0x42, offset, 0, 0, 0, 0)
	}
	b.defineLabel(".req_promote_loop")
	b.emitBytes(0x4D, 0x85, 0xC0)
	b.emitJeLabel(".req_promote_unlock")
	b.emitBytes(0x4D, 0x8D, 0x48, 0xE8) // lea r9, [r8-24] (managed header)
	b.emitBytes(0x4D, 0x8B, 0x50, 0x18) // mov r10, [r8+24] (mapping size)
	b.emitBytes(0x4D, 0x8B, 0x18)       // mov r11, [r8] (next arena chunk)
	b.emitBytes(0x49, 0xC7, 0x00, 0, 0, 0, 0)
	b.emitMovRAXData(dataOffGCHead)
	b.emitBytes(0x49, 0x89, 0x01) // mov [r9], rax
	b.emitBytes(0x4C, 0x89, 0xCA) // mov rdx, r9
	b.emitMovDataRDX(dataOffGCHead)
	b.emitBytes(0x49, 0xC7, 0x41, 0x10, 2, 0, 0, 0) // dedicated pages
	b.emitMovRDXData(dataOffGCBytesReserved)
	b.emitBytes(0x4C, 0x01, 0xD2) // add rdx, r10
	b.emitMovDataRDX(dataOffGCBytesReserved)
	b.emitBytes(0x49, 0x83, 0xEA, nativeGCHeaderBytes)
	b.emitBytes(0x4D, 0x89, 0x51, 0x08) // mov [r9+8], r10 (payload size)
	for _, offset := range []uint32{dataOffGCBytesLive, dataOffGCBytesAllocated} {
		b.emitMovRDXData(offset)
		b.emitBytes(0x4C, 0x01, 0xD2)
		b.emitMovDataRDX(offset)
	}
	for _, offset := range []uint32{dataOffGCObjectsLive, dataOffGCTotalAllocs} {
		b.emitMovRDXData(offset)
		b.emitBytes(0x48, 0xFF, 0xC2)
		b.emitMovDataRDX(offset)
	}
	b.emitBytes(0x4D, 0x89, 0xD8) // mov r8, r11
	b.emitJmpLabel(".req_promote_loop")
	b.defineLabel(".req_promote_unlock")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.defineLabel(".req_promote_done")
	b.emitBytes(0xC3)
	b.defineLabel(".req_promote_retry")
	b.emitBytes(0xF3, 0x90) // pause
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
	b.emitInst(0x885FFC23) // ldaxr w3, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_req_promote_retry")
	b.emitInst(0x88047C22) // stxr w4, w2, [x1]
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
	b.emitInst(0x889FFC3F) // stlr wzr, [x1]
	b.defineLabel(".arm_req_promote_done")
	b.emitRet(regX30)
	b.defineLabel(".arm_req_promote_retry")
	b.emitInst(0xD503203F) // yield
	b.emitBranch(".arm_req_promote_lock")
}
