package native

import "github.com/jossecurity/joss/pkg/ir"

const (
	futureFailureOffset = 24
	futureJoinLock      = 32
	futureCancelOffset  = 40
	futureWaitEvent     = 48
	futureCompleted     = 56
	futureWaiters       = 64
	futureBytes         = 72
	futureIOEvent       = futureBytes
	futureIOBytes       = futureIOEvent + 8
	futureThrown        = 2

	futexWaitPrivate = 128
	futexWakePrivate = 129
)

const futureCancelArgument = "JOSS-TYPE-002: cancel expects a Future"
const futureCancelled = "ExecutionCancelled: task cancelled"

func usesFutureCompletion(prog *ir.Program) bool {
	return programUsesAny(prog, "async") && programUsesAny(prog, "await")
}

func usesCancellableTimers(prog *ir.Program) bool {
	return programUsesAny(prog, "async") && programUsesAny(prog, "cancel") && programUsesAny(prog, "sleep", "usleep")
}

func usesLinuxIOCancellation(target Target, prog *ir.Program) bool {
	return target.OS == "linux" && programUsesAny(prog, "async") && programUsesAny(prog, "cancel")
}

func usesWindowsIOCancellation(target Target, prog *ir.Program) bool {
	return target.OS == "windows" && programUsesAny(prog, "async") && programUsesAny(prog, "cancel")
}

func usesDarwinIOCancellation(target Target, prog *ir.Program) bool {
	return target.OS == "darwin" && programUsesAny(prog, "async") && programUsesAny(prog, "cancel")
}

func usesSocketIOCancellation(target Target, prog *ir.Program) bool {
	return usesLinuxIOCancellation(target, prog) || usesWindowsIOCancellation(target, prog) || usesDarwinIOCancellation(target, prog)
}

// Compare the argument with managed allocation addresses before dereferencing
// it. A numeric value passed through mixed must never become a write address.
// A lookup holds the allocator lock and runs without parking the current task.
func (b *MachineCodeBuilder) emitFutureCancellation() {
	b.defineLabel("fn_cancel")
	b.emitFutureCancelLock(".future_cancel")
	b.emitMovRAXData(dataOffGCHead)
	b.defineLabel(".future_cancel_find")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".future_cancel_bad_argument")
	b.emitBytes(0x4C, 0x8D, 0x40, nativeGCHeaderBytes, 0x49, 0x39, 0xC8) // compare payload with rcx
	b.emitJeLabel(".future_cancel_found")
	b.emitBytes(0x48, 0x8B, 0x00) // next allocation
	b.emitJmpLabel(".future_cancel_find")
	b.defineLabel(".future_cancel_found")
	b.emitBytes(0xF6, 0x40, 16, nativeGCFutureFlag)
	b.emitJeLabel(".future_cancel_bad_argument")
	b.emitBytes(0x83, 0x79, futureCancelOffset, 0)
	b.emitJneLabel(".future_cancel_release")
	b.emitBytes(0xC7, 0x41, futureCancelOffset, 1, 0, 0, 0) // release-store
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitBytes(0x48, 0x8B, 0x41, futureIOEvent, 0x48, 0x85, 0xC0)
		if usesDarwinProcessCancellation(b.target, b.prog) {
			b.emitJlLabel("__joss_darwin_cancel_process_io")
		}
		b.emitJneLabel("__joss_cancel_socket_io")
	}
	if b.programUsesAny("joss_channel_event_register") || usesFutureCompletion(b.prog) || usesCancellableTimers(b.prog) {
		b.emitBytes(0x48, 0x8B, 0x49, futureWaitEvent) // rcx = registered event
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".future_cancel_release")
		if b.target.OS != "windows" {
			b.emitBytes(0x57, 0x56, 0x48, 0x83, 0xEC, 8, 0x48, 0x89, 0xCF) // preserve rdi/rsi; SysV arg 1
		} else {
			b.emitBytes(0x48, 0x83, 0xEC, 40)
		}
		b.emitCallLabel("joss_channel_event_signal")
		if b.target.OS != "windows" {
			b.emitBytes(0x48, 0x83, 0xC4, 8, 0x5E, 0x5F)
		} else {
			b.emitBytes(0x48, 0x83, 0xC4, 40)
		}
		b.emitLeaRDXData(dataOffGCAllocLock)
	}
	b.defineLabel(".future_cancel_release")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0, 0x31, 0xC0, 0xC3) // unlock; return
	b.defineLabel(".future_cancel_bad_argument")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.emitLeaRCXString(futureCancelArgument)
	b.emitJmpLabel("__joss_rt_throw")

	b.defineLabel("fn_check_cancellation")
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".future_cancel_check_done")
	b.emitBytes(0x83, 0x78, futureCancelOffset, 0)
	b.emitJeLabel(".future_cancel_check_done")
	b.emitLeaRCXString(futureCancelled)
	b.emitJmpLabel("__joss_rt_throw")
	b.defineLabel(".future_cancel_check_done")
	b.emitBytes(0x31, 0xC0, 0xC3)
	if usesLinuxIOCancellation(b.target, b.prog) {
		b.emitLinuxIOCancelSignal()
	}
	if usesWindowsIOCancellation(b.target, b.prog) {
		b.emitWindowsIOCancelSignal()
	}
	if usesDarwinIOCancellation(b.target, b.prog) {
		b.emitDarwinIOCancelSignal()
	}
}

func (b *ARM64Builder) emitFutureCancellation() {
	b.defineLabel("fn_cancel")
	b.emitFutureCancelLock(".arm_future_cancel")
	b.emitLoadDataAddr(regX3, dataOffGCHead)
	b.emitLdr(regX3, regX3, 0)
	b.defineLabel(".arm_future_cancel_find")
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_cancel_bad_argument")
	b.emitAddImm(regX4, regX3, nativeGCHeaderBytes)
	b.emitCmp(regX4, regX0)
	b.emitBranchCond(condEQ, ".arm_future_cancel_found")
	b.emitLdr(regX3, regX3, 0)
	b.emitBranch(".arm_future_cancel_find")
	b.defineLabel(".arm_future_cancel_found")
	b.emitLdr(regX3, regX3, 16)
	b.emitLoadImm64(regX4, nativeGCFutureFlag)
	b.emitInst(0x8A040063) // and x3,x3,x4
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_cancel_bad_argument")
	b.emitAddImm(regX0, regX0, futureCancelOffset)
	b.emitLdr(regX3, regX0, 0)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_future_cancel_release")
	b.emitInst(0x889FFC02) // stlr w2,[x0]
	if usesSocketIOCancellation(b.target, b.prog) {
		b.emitLdr(regX3, regX0, futureIOEvent-futureCancelOffset)
		b.emitCmp(regX3, regXZR)
		if usesDarwinProcessCancellation(b.target, b.prog) {
			b.emitBranchCond(condLT, "__joss_darwin_cancel_process_io")
		}
		b.emitBranchCond(condNE, "__joss_cancel_socket_io")
	}
	if programUsesAny(b.prog, "joss_channel_event_register") || usesFutureCompletion(b.prog) || usesCancellableTimers(b.prog) {
		b.emitLdr(regX0, regX0, futureWaitEvent-futureCancelOffset)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_future_cancel_release")
		b.emitProlog(16)
		b.emitCall("joss_channel_event_signal")
		b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
		b.emitInst(0x889FFC3F) // stlr wzr,[x1]
		b.emitMovReg(regX0, regXZR)
		b.emitEpilog(16)
	}
	b.defineLabel(".arm_future_cancel_release")
	b.emitInst(0x889FFC3F) // stlr wzr,[x1] (unlock)
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)
	b.defineLabel(".arm_future_cancel_bad_argument")
	b.emitInst(0x889FFC3F) // stlr wzr,[x1] (unlock)
	b.emitLoadStringAddr(regX0, futureCancelArgument)
	b.emitBranch("__joss_rt_throw")

	b.defineLabel("fn_check_cancellation")
	b.emitLoadDataAddr(regX0, dataOffGCWorkerFuture)
	b.emitLdr(regX0, regX0, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_cancel_check_done")
	b.emitAddImm(regX0, regX0, futureCancelOffset)
	b.emitInst(0x88DFFC00) // ldar w0,[x0]
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_cancel_check_done")
	b.emitLoadStringAddr(regX0, futureCancelled)
	b.emitBranch("__joss_rt_throw")
	b.defineLabel(".arm_future_cancel_check_done")
	b.emitRet(regX30)
	if usesLinuxIOCancellation(b.target, b.prog) {
		b.emitLinuxIOCancelSignal()
	}
	if usesWindowsIOCancellation(b.target, b.prog) {
		b.emitWindowsIOCancelSignal()
	}
	if usesDarwinIOCancellation(b.target, b.prog) {
		b.emitDarwinIOCancelSignal()
	}
}

func (b *MachineCodeBuilder) emitFutureCancelLock(label string) {
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.defineLabel(label + "_lock")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0x87, 0x02, 0x85, 0xC0)
	b.emitJeLabel(label + "_locked")
	b.emitBytes(0xF3, 0x90) // pause
	b.emitJmpLabel(label + "_lock")
	b.defineLabel(label + "_locked")
}

func (b *ARM64Builder) emitFutureCancelLock(label string) {
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitLoadImm64(regX2, 1)
	b.defineLabel(label + "_lock")
	b.emitInst(0x885FFC23) // ldaxr w3,[x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, label+"_contended")
	b.emitInst(0x88037C22) // stxr w3,w2,[x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, label+"_locked")
	b.defineLabel(label + "_contended")
	b.emitInst(0xD503203F) // yield
	b.emitBranch(label + "_lock")
	b.defineLabel(label + "_locked")
}

// The worker publishes the original thrown value as the Future's result.
// Task completion makes the outcome visible to all awaiters. The collector
// traces the result slot independently of the worker's thread handle.
func (b *MachineCodeBuilder) emitFutureInvoke() {
	const record = 32
	const locals = record + x64TryFrameBytes + 8 // shadow space and alignment
	b.defineLabel("__joss_future_invoke")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x53) // push rbp; mov rbp,rsp; push rbx
	b.emitBytes(0x48, 0x81, 0xEC)
	b.emitU32(locals)
	b.emitMovX64(3, 1)                          // rbx = Future
	b.emitBytes(0x4C, 0x8D, 0x44, 0x24, record) // lea r8,[rsp+record]
	b.emitPushTryFrame(".future_invoke_catch")
	if b.hasRelocTarget("fn_cancel") {
		b.emitCallLabel("fn_check_cancellation")
	}
	b.emitBytes(0x48, 0x8B, 0x0B) // mov rcx,[rbx] (closure)
	b.emitCallLabel("joss_closure_prepare_call")
	b.emitCallPreparedClosureNoArgs()
	b.emitBytes(0x48, 0x89, 0x43, 8) // Future.result
	b.emitPopTryFrames(1, 0)
	b.emitJmpLabel(".future_invoke_done")
	b.defineLabel(".future_invoke_catch")
	b.emitMovRAXData(dataOffExceptionVal)
	b.emitBytes(0x48, 0x89, 0x43, 8)
	b.emitBytes(0x48, 0xC7, 0x43, futureFailureOffset, futureThrown, 0, 0, 0)
	b.emitBytes(0x31, 0xC0)
	b.emitMovDataRAX(dataOffExceptionVal)
	b.defineLabel(".future_invoke_done")
	b.emitBytes(0x48, 0x81, 0xC4)
	b.emitU32(locals)
	b.emitBytes(0x5B, 0x5D, 0xC3)
}

func (b *ARM64Builder) emitFutureInvoke() {
	const record = 32
	const locals = record + armTryFrameBytes
	b.defineLabel("__joss_future_invoke")
	b.emitProlog(locals)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0) // Future
	b.emitAddImm(regX9, regSP, record)
	b.emitPushTryFrame(".arm_future_invoke_catch")
	if b.hasRelocTarget("fn_cancel") {
		b.emitCall("fn_check_cancellation")
	}
	b.emitLdr(regX0, regX19, 0)
	b.emitCall("joss_closure_prepare_call")
	b.emitInst(0xD63F0000) // blr x0
	b.emitStr(regX0, regX19, 8)
	b.emitPopTryFrames(1, 0)
	b.emitBranch(".arm_future_invoke_done")
	b.defineLabel(".arm_future_invoke_catch")
	b.emitLoadDataAddr(regX1, dataOffExceptionVal)
	b.emitLdr(regX0, regX1, 0)
	b.emitStr(regX0, regX19, 8)
	b.emitLoadImm64(regX0, futureThrown)
	b.emitStr(regX0, regX19, futureFailureOffset)
	b.emitStr(regXZR, regX1, 0)
	b.defineLabel(".arm_future_invoke_done")
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(locals)
}

// Only the owner of this per-Future lock may join or close its thread handle.
// The lock stays at a fixed address for the lifetime of the Future.
func (b *MachineCodeBuilder) emitFutureJoinLock() {
	b.emitNativeWaitSafepoint("__joss_future_join_lock", "__joss_future_join_lock_platform")
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitPlatformFutureJoinLock("AcquireSRWLockExclusive", "os_unfair_lock_lock")
		b.defineLabel("__joss_future_join_unlock")
		b.emitPlatformFutureJoinLock("ReleaseSRWLockExclusive", "os_unfair_lock_unlock")
		return
	}

	// A private futex word is zero when free, one when held, and two when contended.
	b.emitBytes(0x31, 0xC0, 0xBA, 1, 0, 0, 0) // xor eax,eax; mov edx,1
	b.emitBytes(0xF0, 0x0F, 0xB1, 0x11)       // lock cmpxchg [rcx],edx
	b.emitJeLabel(".future_lock_fast_return")
	b.emitBytes(0x57, 0x56, 0x48, 0x89, 0xCF) // save rdi/rsi; mov rdi,rcx
	b.defineLabel(".future_lock_contended")
	b.emitBytes(0xB8, 2, 0, 0, 0, 0x87, 0x07, 0x85, 0xC0) // xchg eax,[rdi]; test eax,eax
	b.emitJeLabel(".future_lock_slow_return")
	b.emitBytes(0xBE, futexWaitPrivate, 0, 0, 0, 0xBA, 2, 0, 0, 0)
	b.emitBytes(0x45, 0x31, 0xD2, 0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9) // no timeout or secondary address
	b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05)                       // Linux x86-64 futex
	b.emitJmpLabel(".future_lock_contended")
	b.defineLabel(".future_lock_slow_return")
	b.emitBytes(0x5E, 0x5F)
	b.defineLabel(".future_lock_fast_return")
	b.emitBytes(0xC3)

	b.defineLabel("__joss_future_join_unlock")
	b.emitBytes(0x31, 0xC0, 0x87, 0x01, 0x83, 0xF8, 2) // xchg eax,[rcx]; cmp eax,2
	b.emitJneLabel(".future_unlock_return")
	b.emitBytes(0x57, 0x56, 0x48, 0x89, 0xCF)
	b.emitBytes(0xBE, futexWakePrivate, 0, 0, 0, 0xBA, 1, 0, 0, 0)
	b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05, 0x5E, 0x5F)
	b.defineLabel(".future_unlock_return")
	b.emitBytes(0xC3)
}

func (b *MachineCodeBuilder) emitPlatformFutureJoinLock(windows, darwin string) {
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 0x28)
		b.emitPlatformImportCall("KERNEL32.dll", windows)
		b.emitBytes(0x48, 0x83, 0xC4, 0x28)
	} else {
		b.emitBytes(0x57, 0x48, 0x89, 0xCF) // push rdi; mov rdi,rcx
		b.emitPlatformImportCall("c", darwin)
		b.emitBytes(0x5F)
	}
	b.emitBytes(0xC3)
}

func (b *ARM64Builder) emitFutureJoinLock() {
	b.emitNativeWaitSafepoint("__joss_future_join_lock", "__joss_future_join_lock_platform")
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitPlatformFutureJoinLock("AcquireSRWLockExclusive", "os_unfair_lock_lock")
		b.defineLabel("__joss_future_join_unlock")
		b.emitPlatformFutureJoinLock("ReleaseSRWLockExclusive", "os_unfair_lock_unlock")
		return
	}

	b.emitLoadImm64(regX1, 1)
	b.defineLabel(".arm_future_lock_fast")
	b.emitInst(0x885FFC02) // ldaxr w2,[x0]
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_future_lock_contended")
	b.emitInst(0x88037C01) // stxr w3,w1,[x0]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_future_lock_fast")
	b.emitRet(regX30)
	b.defineLabel(".arm_future_lock_contended")
	b.emitLoadImm64(regX1, 2)
	b.defineLabel(".arm_future_lock_exchange")
	b.emitInst(0x885FFC02) // ldaxr w2,[x0]
	b.emitInst(0x88037C01) // stxr w3,w1,[x0]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_future_lock_exchange")
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_lock_return")
	b.emitMovReg(regX6, regX0)
	b.emitLoadImm64(regX1, futexWaitPrivate)
	b.emitLoadImm64(regX2, 2)
	b.emitMovReg(regX3, regXZR)
	b.emitMovReg(regX4, regXZR)
	b.emitMovReg(regX5, regXZR)
	b.emitLoadImm64(regX8, 98) // Linux AArch64 futex
	b.emitSyscall()
	b.emitMovReg(regX0, regX6)
	b.emitBranch(".arm_future_lock_contended")
	b.defineLabel(".arm_future_lock_return")
	b.emitRet(regX30)

	b.defineLabel("__joss_future_join_unlock")
	b.defineLabel(".arm_future_unlock_exchange")
	b.emitInst(0x885F7C02) // ldxr w2,[x0]
	b.emitInst(0x8803FC1F) // stlxr w3,wzr,[x0]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_future_unlock_exchange")
	b.emitCmpImm(regX2, 2)
	b.emitBranchCond(condNE, ".arm_future_unlock_return")
	b.emitLoadImm64(regX1, futexWakePrivate)
	b.emitLoadImm64(regX2, 1)
	b.emitLoadImm64(regX8, 98)
	b.emitSyscall()
	b.defineLabel(".arm_future_unlock_return")
	b.emitRet(regX30)
}

func (b *ARM64Builder) emitPlatformFutureJoinLock(windows, darwin string) {
	b.emitProlog(16)
	if b.target.OS == "windows" {
		b.emitDynamicImportCall("KERNEL32.dll", windows)
	} else {
		b.emitDynamicImportCall("c", darwin)
	}
	b.emitEpilog(16)
}
