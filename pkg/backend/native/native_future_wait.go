package native

const futureWaitUnavailable = "unable to allocate a task wait event"

// Await subscribes a stack-resident record to the target task. The allocator
// lock serializes subscription, completion, and cancellation signals. The
// waiting task unlinks its record before it destroys the event. Joining the OS
// thread is still separate and happens only after the outcome is published.
func (b *MachineCodeBuilder) emitCancellableAwait() {
	const next = 32
	const event = 40
	const backlink = 48
	b.defineLabel("__joss_future_await_ready")
	b.emitBytes(0x53, 0x56, 0x57, 0x41, 0x54, 0x48, 0x83, 0xEC, 56) // save rbx, rsi, rdi, r12
	b.emitMovX64(3, 1)                                              // rbx = target
	b.emitCallLabel("fn_check_cancellation")
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".future_await_ready")              // the entry task cannot be cancelled
	b.emitBytes(0x48, 0x83, 0x7B, futureCompleted, 0) // acquire load on x86-64
	b.emitJneLabel(".future_await_ready")
	b.emitCallLabel("joss_channel_event_new")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".future_await_no_event")
	b.emitMovX64(12, 0) // r12 = event
	b.emitBytes(0x4C, 0x89, 0x64, 0x24, event)
	b.emitFutureCancelLock(".future_await_subscribe")
	b.emitBytes(0x48, 0x83, 0x7B, futureCompleted, 0)
	b.emitJneLabel(".future_await_already_complete")
	b.emitBytes(0x4C, 0x8D, 0x43, futureWaiters, 0x49, 0x8B, 0x00) // r8 = &head, rax = old head
	b.emitBytes(0x48, 0x89, 0x44, 0x24, next, 0x4C, 0x89, 0x44, 0x24, backlink)
	b.emitBytes(0x48, 0x8D, 0x4C, 0x24, next, 0x49, 0x89, 0x08) // head = record
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".future_await_subscribed")
	b.emitBytes(0x48, 0x89, 0x48, backlink-next) // old head backlink = &record.next
	b.defineLabel(".future_await_subscribed")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0) // unlock
	b.emitMovX64(1, 12)
	b.emitCallLabel("__joss_event_register")
	b.emitBytes(0x85, 0xC0)
	b.emitJeLabel(".future_await_unregister")
	b.emitMovX64(1, 12)
	b.emitCallLabel(".channel_event_wait")
	b.defineLabel(".future_await_unregister")
	b.emitBytes(0x31, 0xC9)
	b.emitCallLabel("__joss_event_register")
	b.emitFutureCancelLock(".future_await_unsubscribe")
	b.emitBytes(0x48, 0x8B, 0x44, 0x24, next, 0x48, 0x8B, 0x4C, 0x24, backlink)
	b.emitBytes(0x48, 0x89, 0x01, 0x48, 0x85, 0xC0) // *backlink = next
	b.emitJeLabel(".future_await_already_complete")
	b.emitBytes(0x48, 0x89, 0x48, backlink-next)
	b.defineLabel(".future_await_already_complete")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.emitMovX64(1, 12)
	if b.target.OS != "windows" {
		b.emitMovX64(7, 12)
	}
	b.emitCallLabel("joss_channel_event_destroy")
	b.emitCallLabel("fn_check_cancellation")
	b.defineLabel(".future_await_ready")
	b.emitBytes(0x48, 0x83, 0xC4, 56, 0x41, 0x5C, 0x5F, 0x5E, 0x5B, 0xC3)
	b.defineLabel(".future_await_no_event")
	b.emitLeaRCXString(futureWaitUnavailable)
	b.emitCallLabel("__joss_rt_throw")

	b.defineLabel("__joss_future_complete")
	b.emitBytes(0x53, 0x56, 0x57, 0x48, 0x83, 0xEC, 32)
	b.emitFutureCancelLock(".future_complete")
	b.emitBytes(0x48, 0xC7, 0x41, futureCompleted, 1, 0, 0, 0)
	b.emitBytes(0x48, 0x8B, 0x59, futureWaiters) // rbx = first waiter
	b.defineLabel(".future_complete_notify")
	b.emitBytes(0x48, 0x85, 0xDB)
	b.emitJeLabel(".future_complete_release")
	b.emitBytes(0x48, 0x8B, 0x4B, 8) // rcx = event
	if b.target.OS != "windows" {
		b.emitMovX64(7, 1)
	}
	b.emitCallLabel("joss_channel_event_signal")
	b.emitBytes(0x48, 0x8B, 0x1B)
	b.emitJmpLabel(".future_complete_notify")
	b.defineLabel(".future_complete_release")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0, 0x48, 0x83, 0xC4, 32, 0x5F, 0x5E, 0x5B, 0xC3)
}

func (b *ARM64Builder) emitCancellableAwait() {
	const next = 32
	const event = 40
	const backlink = 48
	b.defineLabel("__joss_future_await_ready")
	b.emitProlog(64)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0)
	b.emitCall("fn_check_cancellation")
	b.emitLoadDataAddr(regX0, dataOffGCWorkerFuture)
	b.emitLdr(regX0, regX0, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_await_ready")
	b.emitAddImm(regX0, regX19, futureCompleted)
	b.emitInst(0xC8DFFC00) // ldar x0,[x0]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_future_await_ready")
	b.emitCall("joss_channel_event_new")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_await_no_event")
	b.emitMovReg(regX20, regX0)
	b.emitStr(regX20, regSP, event)
	b.emitFutureCancelLock(".arm_future_await_subscribe")
	b.emitLdr(regX0, regX19, futureCompleted)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_future_await_already_complete")
	b.emitAddImm(regX2, regX19, futureWaiters)
	b.emitLdr(regX0, regX2, 0)
	b.emitStr(regX0, regSP, next)
	b.emitStr(regX2, regSP, backlink)
	b.emitAddImm(regX3, regSP, next)
	b.emitStr(regX3, regX2, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_await_subscribed")
	b.emitStr(regX3, regX0, backlink-next)
	b.defineLabel(".arm_future_await_subscribed")
	b.emitInst(0x889FFC3F) // unlock
	b.emitMovReg(regX0, regX20)
	b.emitCall("joss_channel_event_register")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_await_unregister")
	b.emitMovReg(regX0, regX20)
	b.emitCall("joss_channel_event_wait")
	b.defineLabel(".arm_future_await_unregister")
	b.emitMovReg(regX0, regXZR)
	b.emitCall("joss_channel_event_register")
	b.emitFutureCancelLock(".arm_future_await_unsubscribe")
	b.emitLdr(regX2, regSP, next)
	b.emitLdr(regX3, regSP, backlink)
	b.emitStr(regX2, regX3, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_await_already_complete")
	b.emitStr(regX3, regX2, backlink-next)
	b.defineLabel(".arm_future_await_already_complete")
	b.emitInst(0x889FFC3F) // unlock
	b.emitMovReg(regX0, regX20)
	b.emitCall("joss_channel_event_destroy")
	b.emitCall("fn_check_cancellation")
	b.defineLabel(".arm_future_await_ready")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(64)
	b.defineLabel(".arm_future_await_no_event")
	b.emitLoadStringAddr(regX0, futureWaitUnavailable)
	b.emitCall("__joss_rt_throw")

	b.defineLabel("__joss_future_complete")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitFutureCancelLock(".arm_future_complete")
	b.emitAddImm(regX3, regX0, futureCompleted)
	b.emitInst(0xC89FFC62) // stlr x2,[x3]
	b.emitLdr(regX19, regX0, futureWaiters)
	b.defineLabel(".arm_future_complete_notify")
	b.emitCmp(regX19, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_complete_release")
	b.emitLdr(regX0, regX19, 8)
	b.emitCall("joss_channel_event_signal")
	b.emitLdr(regX19, regX19, 0)
	b.emitBranch(".arm_future_complete_notify")
	b.defineLabel(".arm_future_complete_release")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitInst(0x889FFC3F)
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
}
