package native

const (
	dataOffGCParkedHead   uint32 = 0x0038
	dataOffGCParkedLock   uint32 = 0x0040
	dataOffGCParkedCount  uint32 = 0x0048
	dataOffGCWorkerFuture uint32 = 0x0050
)

const (
	parkedNext = iota * 8
	parkedStackLow
	parkedStackHigh
	parkedFuture
	parkedException
	parkedRootsLow
	parkedRootsHigh
	parkedRecordBytes
)

// Native waits have no Joss callbacks or reference writes. A read may write
// to a pointer-free buffer. Saved arguments and registers stay stable until
// the wait completes.
// The record stays on this stack and must be unlinked before the wrapper returns.
func (b *MachineCodeBuilder) emitNativeWaitSafepoint(entry, platform string) {
	b.emitNativeWaitSafepointArgs(entry, platform, 1)
}

func (b *MachineCodeBuilder) emitNativeWaitSafepointArgs(entry, platform string, argc int) {
	b.defineLabel(entry)
	if !b.usesAsync {
		return
	}
	const record = 32
	const argument = record + parkedRecordBytes
	locals := byte((argument+argc*8+7)&^15 + 8)
	b.emitBytes(0x53, 0x55, 0x56, 0x57, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57)
	b.emitBytes(0x48, 0x83, 0xEC, locals) // shadow space, record, argument, alignment
	b.emitBytes(0x48, 0x89, 0x4C, 0x24, argument)
	if argc >= 2 {
		b.emitBytes(0x48, 0x89, 0x54, 0x24, argument+8)
	}
	if argc >= 3 {
		b.emitBytes(0x4C, 0x89, 0x44, 0x24, argument+16)
	}
	if argc == 4 {
		b.emitBytes(0x4C, 0x89, 0x4C, 0x24, argument+24)
	}
	b.emitBytes(0x48, 0xC7, 0x44, 0x24, record+parkedFuture, 0, 0, 0, 0)
	b.emitBytes(0x48, 0x8D, 0x4C, 0x24, record)
	b.emitCallLabel("__joss_gc_park_worker")
	b.emitBytes(0x48, 0x8B, 0x4C, 0x24, argument)
	if argc >= 2 {
		b.emitBytes(0x48, 0x8B, 0x54, 0x24, argument+8)
	}
	if argc >= 3 {
		b.emitBytes(0x4C, 0x8B, 0x44, 0x24, argument+16)
	}
	if argc == 4 {
		b.emitBytes(0x4C, 0x8B, 0x4C, 0x24, argument+24)
	}
	b.emitCallLabel(platform)
	b.emitBytes(0x49, 0x89, 0xC4) // mov r12, rax without touching the published stack
	b.emitBytes(0x48, 0x8D, 0x4C, 0x24, record)
	b.emitCallLabel("__joss_gc_unpark_worker")
	b.emitBytes(0x4C, 0x89, 0xE0, 0x48, 0x83, 0xC4, locals) // mov rax, r12; add rsp, locals
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E, 0x5D, 0x5B, 0xC3)
	b.defineLabel(platform)
}

func (b *MachineCodeBuilder) emitGCParkedWorkers() {
	b.defineLabel("__joss_gc_park_worker") // rcx = record
	for _, offset := range []uint32{dataOffActiveArena, dataOffRequestState} {
		b.emitMovRAXData(offset)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJneLabel(".gc_park_ret")
	}
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".gc_park_ret")
	b.emitLeaRDXData(dataOffStackBottom)
	b.emitBytes(0x48, 0x8B, 0x12) // mov rdx, [rdx]
	b.emitBytes(0x48, 0x89, 0x41, parkedFuture, 0x48, 0x89, 0x49, parkedStackLow, 0x48, 0x89, 0x51, parkedStackHigh)
	b.emitMovRAXData(dataOffExceptionVal)
	b.emitBytes(0x48, 0x89, 0x41, parkedException)
	b.emitLeaRDXData(dataOffTaskRoots)
	b.emitBytes(0x48, 0x89, 0x51, parkedRootsLow)
	b.emitLeaRDXData(dataOffTaskRootsEnd)
	b.emitBytes(0x48, 0x89, 0x51, parkedRootsHigh)
	b.emitGCParkedLock(".gc_park_lock")
	b.emitMovRAXData(dataOffGCParkedHead)
	b.emitBytes(0x48, 0x89, 0x01) // record.next = head
	b.emitMovDataRCX(dataOffGCParkedHead)
	b.emitLeaRDXData(dataOffGCParkedCount)
	b.emitBytes(0xF0, 0x48, 0xFF, 0x02) // increment the published count
	b.emitGCParkedUnlock()
	b.defineLabel(".gc_park_ret")
	b.emitBytes(0xC3)

	b.defineLabel("__joss_gc_unpark_worker") // rcx = record
	b.emitBytes(0x48, 0x83, 0x79, parkedFuture, 0)
	b.emitJeLabel(".gc_unpark_ret")
	b.emitGCParkedLock(".gc_unpark_lock")
	b.emitLeaRDXData(dataOffGCParkedHead)
	b.defineLabel(".gc_unpark_find")
	b.emitBytes(0x48, 0x8B, 0x02, 0x48, 0x39, 0xC8) // current = *link, compare with record
	b.emitJeLabel(".gc_unpark_unlink")
	b.emitBytes(0x48, 0x89, 0xC2) // link = &current.next
	b.emitJmpLabel(".gc_unpark_find")
	b.defineLabel(".gc_unpark_unlink")
	b.emitBytes(0x48, 0x8B, 0x01, 0x48, 0x89, 0x02) // *link = record.next
	b.emitLeaRDXData(dataOffGCParkedCount)
	b.emitBytes(0xF0, 0x48, 0xFF, 0x0A)
	b.emitGCParkedUnlock()
	b.defineLabel(".gc_unpark_ret")
	b.emitBytes(0xC3)
}

func (b *ARM64Builder) emitNativeWaitSafepoint(entry, platform string) {
	b.emitNativeWaitSafepointArgs(entry, platform, 1)
}

func (b *ARM64Builder) emitNativeWaitSafepointArgs(entry, platform string, argc int) {
	b.defineLabel(entry)
	if !b.usesAsync {
		return
	}
	const record = 96
	const argument = record + parkedRecordBytes
	locals := int32(argument + argc*8)
	registers := [...]uint32{regX19, regX20, regX21, regX22, regX23, regX24, regX25, regX26, regX27, regX28}
	b.emitProlog(locals)
	for i, reg := range registers {
		b.emitStr(reg, regSP, uint32(16+i*8))
	}
	for i := range argc {
		b.emitStr(uint32(i), regSP, uint32(argument+i*8))
	}
	b.emitStr(regXZR, regSP, record+parkedFuture)
	// Include the saved registers, not just the descriptor, in the stack range.
	b.emitAddImm(regX1, regSP, 0)
	b.emitAddImm(regX0, regSP, record)
	b.emitCall("__joss_gc_park_worker")
	for i := range argc {
		b.emitLdr(uint32(i), regSP, uint32(argument+i*8))
	}
	b.emitCall(platform)
	b.emitMovReg(regX19, regX0)
	b.emitAddImm(regX0, regSP, record)
	b.emitCall("__joss_gc_unpark_worker")
	b.emitMovReg(regX0, regX19)
	for i, reg := range registers {
		b.emitLdr(reg, regSP, uint32(16+i*8))
	}
	b.emitEpilog(locals)
	b.defineLabel(platform)
}

func (b *ARM64Builder) emitGCParkedWorkers() {
	b.defineLabel("__joss_gc_park_worker") // x0 = record, x1 = stack low
	for _, offset := range []uint32{dataOffActiveArena, dataOffRequestState} {
		b.emitLoadDataAddr(regX2, offset)
		b.emitLdr(regX2, regX2, 0)
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condNE, ".arm_gc_park_ret")
	}
	b.emitLoadDataAddr(regX2, dataOffGCWorkerFuture)
	b.emitLdr(regX2, regX2, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_park_ret")
	b.emitStr(regX2, regX0, parkedFuture)
	b.emitStr(regX1, regX0, parkedStackLow)
	b.emitLoadDataAddr(regX2, dataOffStackBottom)
	b.emitLdr(regX2, regX2, 0)
	b.emitStr(regX2, regX0, parkedStackHigh)
	b.emitLoadDataAddr(regX2, dataOffExceptionVal)
	b.emitLdr(regX2, regX2, 0)
	b.emitStr(regX2, regX0, parkedException)
	b.emitLoadDataAddr(regX2, dataOffTaskRoots)
	b.emitStr(regX2, regX0, parkedRootsLow)
	b.emitLoadDataAddr(regX2, dataOffTaskRootsEnd)
	b.emitStr(regX2, regX0, parkedRootsHigh)
	b.emitGCParkedLock(".arm_gc_park_lock")
	b.emitLoadDataAddr(regX1, dataOffGCParkedHead)
	b.emitLdr(regX2, regX1, 0)
	b.emitStr(regX2, regX0, parkedNext)
	b.emitStr(regX0, regX1, 0)
	b.emitAtomicCountChange(dataOffGCParkedCount, ".arm_gc_park_count", true)
	b.emitGCParkedUnlock()
	b.defineLabel(".arm_gc_park_ret")
	b.emitRet(regX30)

	b.defineLabel("__joss_gc_unpark_worker") // x0 = record
	b.emitLdr(regX1, regX0, parkedFuture)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_unpark_ret")
	b.emitGCParkedLock(".arm_gc_unpark_lock")
	b.emitLoadDataAddr(regX1, dataOffGCParkedHead)
	b.defineLabel(".arm_gc_unpark_find")
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regX0)
	b.emitBranchCond(condEQ, ".arm_gc_unpark_unlink")
	b.emitMovReg(regX1, regX2) // link = &current.next
	b.emitBranch(".arm_gc_unpark_find")
	b.defineLabel(".arm_gc_unpark_unlink")
	b.emitLdr(regX2, regX0, parkedNext)
	b.emitStr(regX2, regX1, 0)
	b.emitAtomicCountChange(dataOffGCParkedCount, ".arm_gc_unpark_count", false)
	b.emitGCParkedUnlock()
	b.defineLabel(".arm_gc_unpark_ret")
	b.emitRet(regX30)
}

func (b *ARM64Builder) emitGCParkedLock(label string) {
	b.emitLoadDataAddr(regX1, dataOffGCParkedLock)
	b.emitLoadImm64(regX2, 1)
	b.defineLabel(label)
	b.emitInst(0x885FFC23) // ldaxr w3, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, label)
	b.emitInst(0x88037C22) // stxr w3, w2, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, label)
}

func (b *ARM64Builder) emitGCParkedUnlock() {
	b.emitLoadDataAddr(regX1, dataOffGCParkedLock)
	b.emitInst(0x889FFC3F) // stlr wzr, [x1]
}

func (b *MachineCodeBuilder) emitGCParkedLock(label string) {
	b.emitLeaRDXData(dataOffGCParkedLock)
	b.defineLabel(label)
	b.emitBytes(0xB8, 1, 0, 0, 0, 0x87, 0x02, 0x85, 0xC0) // xchg eax,[rdx]; test eax,eax
	b.emitJeLabel(label + "_acquired")
	b.emitBytes(0xF3, 0x90) // pause
	b.emitJmpLabel(label)
	b.defineLabel(label + "_acquired")
}

func (b *MachineCodeBuilder) emitGCParkedUnlock() {
	b.emitLeaRDXData(dataOffGCParkedLock)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0) // mov dword ptr [rdx], 0
}
