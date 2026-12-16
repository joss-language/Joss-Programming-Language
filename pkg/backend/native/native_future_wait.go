package native

const futureWaitUnavailable = "unable to allocate a task wait event"

// Await subscribes a stack-resident record to the target task. The allocator
// lock serializes subscription, completion, and cancellation signals. The
// waiting task unlinks its record before it destroys the event. The caller
// can then release any dedicated thread handle as a separate operation.
func (b *MachineCodeBuilder) emitFutureAwait(cancellable bool) {
	const next = 32
	const event = 40
	b.defineLabel("__joss_future_await_ready")
	b.emitX64Register("Push", x64RBX, x64RSI, x64RDI, x64R12)
	b.emitX64Form("SubtractSmall", x64RSP, 56) // save rbx, rsi, rdi, r12
	b.emitMovX64(3, 1)                         // rbx = target
	if cancellable {
		b.emitCallLabel("fn_check_cancellation")
	}
	b.emitX64Form("Compare64MemoryOffset8", x64RBX, uint32(futureCompleted), 0) // acquire load on x86-64
	b.emitJneLabel(".future_await_ready")
	b.emitCallLabel("joss_channel_event_new")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".future_await_no_event")
	b.emitMovX64(12, 0) // r12 = event
	b.emitX64Memory("Store", x64R12, x64RSP, int32(event))
	b.emitFutureCancelLock(".future_await_subscribe")
	b.emitMovX64(1, 3)
	b.emitX64Memory("Address", x64RDX, x64RSP, int32(next))
	b.emitCallLabel("fn___joss_future_subscribe")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".future_await_already_complete")
	b.emitX64Form("Write32", x64RDX, 0) // unlock
	if cancellable {
		b.emitMovX64(1, 12)
		b.emitCallLabel("__joss_event_register")
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJeLabel(".future_await_unregister")
	}
	b.emitMovX64(1, 12)
	b.emitCallLabel(".channel_event_wait")
	if cancellable {
		b.defineLabel(".future_await_unregister")
		b.emitX64Pair32("Xor32", x64RCX, x64RCX)
		b.emitCallLabel("__joss_event_register")
	}
	b.emitFutureCancelLock(".future_await_unsubscribe")
	b.emitX64Memory("Address", x64RCX, x64RSP, int32(next))
	b.emitCallLabel("fn___joss_future_unsubscribe")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.defineLabel(".future_await_already_complete")
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitMovX64(1, 12)
	if b.target.OS != "windows" {
		b.emitMovX64(7, 12)
	}
	b.emitCallLabel("joss_channel_event_destroy")
	if cancellable {
		b.emitCallLabel("fn_check_cancellation")
	}
	b.defineLabel(".future_await_ready")
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Register("Pop", x64R12, x64RDI, x64RSI, x64RBX)
	b.emitX64Form("Return")
	b.defineLabel(".future_await_no_event")
	b.emitLeaRCXString(futureWaitUnavailable)
	b.emitCallLabel("__joss_rt_throw")

	b.defineLabel("__joss_future_complete")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitFutureCancelLock(".future_complete")
	b.emitX64Form("Write64At", x64RCX, uint32(futureCompleted), 1)
	b.emitCallLabel("fn___joss_future_notify")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitFutureAwait(cancellable bool) {
	const next = 32
	const event = 40
	b.defineLabel("__joss_future_await_ready")
	b.emitProlog(64)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0)
	if cancellable {
		b.emitCall("fn_check_cancellation")
	}
	b.emitAddImm(regX0, regX19, futureCompleted)
	b.registers.write(&b.text, "arm64.Ldar", regX0, regX0) // ldar x0,[x0]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_future_await_ready")
	b.emitCall("joss_channel_event_new")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_await_no_event")
	b.emitMovReg(regX20, regX0)
	b.emitStr(regX20, regSP, event)
	b.emitFutureCancelLock(".arm_future_await_subscribe")
	b.emitMovReg(regX0, regX19)
	b.emitAddImm(regX1, regSP, next)
	b.emitCall("fn___joss_future_subscribe")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_await_already_complete")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // unlock
	if cancellable {
		b.emitMovReg(regX0, regX20)
		b.emitCall("joss_channel_event_register")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_future_await_unregister")
	}
	b.emitMovReg(regX0, regX20)
	b.emitCall("joss_channel_event_wait")
	if cancellable {
		b.defineLabel(".arm_future_await_unregister")
		b.emitMovReg(regX0, regXZR)
		b.emitCall("joss_channel_event_register")
	}
	b.emitFutureCancelLock(".arm_future_await_unsubscribe")
	b.emitAddImm(regX0, regSP, next)
	b.emitCall("fn___joss_future_unsubscribe")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.defineLabel(".arm_future_await_already_complete")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // unlock
	b.emitMovReg(regX0, regX20)
	b.emitCall("joss_channel_event_destroy")
	if cancellable {
		b.emitCall("fn_check_cancellation")
	}
	b.defineLabel(".arm_future_await_ready")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(64)
	b.defineLabel(".arm_future_await_no_event")
	b.emitLoadStringAddr(regX0, futureWaitUnavailable)
	b.emitCall("__joss_rt_throw")

	b.defineLabel("__joss_future_complete")
	b.emitProlog(16)
	b.emitFutureCancelLock(".arm_future_complete")
	b.emitAddImm(regX3, regX0, futureCompleted)
	b.registers.write(&b.text, "arm64.Stlr", regX2, regX3) // stlr x2,[x3]
	b.emitCall("fn___joss_future_notify")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitEpilog(16)
}
