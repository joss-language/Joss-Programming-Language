package native

const (
	dataOffRequestState         uint32 = 0x0710
	nativeRequestShared                = 2
	nativeGCHeaderBytes                = 24
	nativeArenaChunkHeaderBytes        = 32
)

// The thread-local decision returns the shared arena or zero.
// Keep the allocation lock across the entire transfer.
func (b *MachineCodeBuilder) emitPromoteSharedRequestArena() {
	b.defineLabel("__joss_req_promote_if_shared")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitLeaRDXData(dataOffRequestState)
	b.emitMovX64(1, 2)
	b.emitLeaRDXData(dataOffReqArena)
	b.emitCallLabel("fn___joss_managed_request_take")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".req_promote_done")
	b.emitMovX64(1, 0)
	b.emitFutureCancelLock(".req_promote")
	b.emitLeaRDXData(dataOffGCHead)
	b.ripReference("address", x64R8, machineReloc{kind: relocData, targetOff: dataOffGCBytesAllocated})
	b.emitCallLabel("fn___joss_managed_heap_promote")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0)
	b.defineLabel(".req_promote_done")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitPromoteSharedRequestArena() {
	b.defineLabel("__joss_req_promote_if_shared")
	b.emitProlog(16)
	b.emitLoadDataAddr(regX0, dataOffRequestState)
	b.emitLoadDataAddr(regX1, dataOffReqArena)
	b.emitCall("fn___joss_managed_request_take")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_req_promote_done")
	b.emitFutureCancelLock(".arm_req_promote")
	b.emitLoadDataAddr(regX1, dataOffGCHead)
	b.emitLoadDataAddr(regX2, dataOffGCBytesAllocated)
	b.emitCall("fn___joss_managed_heap_promote")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.defineLabel(".arm_req_promote_done")
	b.emitEpilog(16)
}
