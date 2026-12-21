package native

// The native frame lends Joss a record of three words until the wait returns.
// Only acquire/release, register preservation and the stack ABI are ISA-specific.
func (b *MachineCodeBuilder) emitFutureAwait(cancellable bool) {
	const next = 32
	b.defineLabel("__joss_future_await_ready")
	b.emitX64Register("Push", x64RBX)
	b.emitX64Form("SubtractSmall", x64RSP, 64)
	b.emitMovX64(3, 1) // rbx = target
	if cancellable {
		b.emitCallLabel("fn_check_cancellation")
	}
	b.emitX64Form("Compare64MemoryOffset8", x64RBX, uint32(futureCompleted), 0) // acquire load on x86-64
	b.emitJneLabel(".future_await_ready")
	b.emitMovX64(1, 3)
	b.emitX64Memory("Address", x64RDX, x64RSP, int32(next))
	b.emitCallLabel("fn___joss_future_wait")

	if cancellable {
		b.emitCallLabel("fn_check_cancellation")
	}
	b.defineLabel(".future_await_ready")
	b.emitX64Form("AddSmall", x64RSP, 64)
	b.emitX64Register("Pop", x64RBX)
	b.emitX64Form("Return")
	// Publish completion and retire the worker as one transition with
	// respect to the collector. No Future access after releasing this lock.
	b.defineLabel("joss_future_publish")
	b.emitGCParkedLock(".future_publish_gc")
	b.emitLeaRDXData(dataOffGCActiveThreads)
	b.emitX64Form("AtomicDecrement64", x64RDX)
	b.emitX64Form("Write64At", x64RCX, uint32(futureCompleted), 1)
	b.emitGCParkedUnlock()
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitFutureAwait(cancellable bool) {
	const next = 32
	b.defineLabel("__joss_future_await_ready")
	b.emitProlog(64)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0)
	if cancellable {
		b.emitCall("fn_check_cancellation")
	}
	b.emitAddImm(regX0, regX19, futureCompleted)
	b.registers.write(&b.text, "arm64.Ldar", regX0, regX0) // ldar x0,[x0]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_future_await_ready")
	b.emitMovReg(regX0, regX19)
	b.emitAddImm(regX1, regSP, next)
	b.emitCall("fn___joss_future_wait")

	if cancellable {
		b.emitCall("fn_check_cancellation")
	}
	b.defineLabel(".arm_future_await_ready")
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(64)
	b.defineLabel("joss_future_publish")
	b.emitGCParkedLock(".arm_future_publish_gc")
	b.emitGCWorkerCountChange(".arm_future_retire", false)
	b.emitLoadImm64(regX2, 1)
	b.emitAddImm(regX3, regX0, futureCompleted)
	b.registers.write(&b.text, "arm64.Stlr", regX2, regX3)
	b.emitGCParkedUnlock()
	b.emitRet(regX30)
}

func (b *MachineCodeBuilder) emitFutureWaitLock() {
	b.defineLabel("joss_future_wait_lock")
	b.emitFutureCancelLock(".future_wait")
	b.emitMovRAXData(dataOffGCHead)
	b.emitX64Form("Return")
	b.defineLabel("joss_future_wait_unlock")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitFutureWaitLock() {
	b.defineLabel("joss_future_wait_lock")
	b.emitFutureCancelLock(".arm_future_wait")
	b.emitLoadDataAddr(regX0, dataOffGCHead)
	b.emitLdr(regX0, regX0, 0)
	b.emitRet(regX30)
	b.defineLabel("joss_future_wait_unlock")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitRet(regX30)
}
