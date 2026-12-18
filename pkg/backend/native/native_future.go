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
	return programUsesAny(prog, "fn_async") && programUsesAny(prog, "fn_await")
}

func usesCancellableTasks(prog *ir.Program) bool {
	return programUsesAny(prog, "fn_async") && programUsesAny(prog, "fn_cancel")
}

func usesLinuxIOCancellation(target Target, prog *ir.Program) bool {
	return target.OS == "linux" && usesCancellableTasks(prog)
}

func usesWindowsIOCancellation(target Target, prog *ir.Program) bool {
	return target.OS == "windows" && usesCancellableTasks(prog)
}

func usesDarwinIOCancellation(target Target, prog *ir.Program) bool {
	return target.OS == "darwin" && usesCancellableTasks(prog)
}

func usesFutureIOCancellation(target Target, prog *ir.Program) bool {
	return usesLinuxIOCancellation(target, prog) || usesWindowsIOCancellation(target, prog) || usesDarwinIOCancellation(target, prog)
}

// Compare the argument with managed allocation addresses before dereferencing
// it. A numeric value passed through mixed must never become a write address.
// A lookup holds the allocator lock and runs without parking the current task.
func (b *MachineCodeBuilder) emitFutureCancellation() {
	if b.hasRelocTarget("fn_cancel") {
		b.emitFutureCancelRequest()
	}
	b.defineLabel("fn_check_cancellation")
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".future_cancel_check_done")
	b.emitX64Form("CompareAt", x64RAX, uint32(futureCancelOffset), 0)
	b.emitJeLabel(".future_cancel_check_done")
	b.emitLeaRCXString(futureCancelled)
	b.emitJmpLabel("__joss_rt_throw")
	b.defineLabel(".future_cancel_check_done")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Return")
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

func (b *MachineCodeBuilder) emitFutureCancelRequest() {
	b.defineLabel("fn_cancel")
	b.emitFutureCancelLock(".future_cancel")
	b.emitMovRDXData(dataOffGCHead)
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitCallLabel("fn___joss_future_for_cancel")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".future_cancel_bad_argument")
	b.emitJlLabel(".future_cancel_release")
	b.emitMovX64(1, 0)
	b.emitX64Form("Write32At", x64RCX, uint32(futureCancelOffset), 1) // release-store
	if usesFutureIOCancellation(b.target, b.prog) {
		b.emitX64Memory("Load", x64RAX, x64RCX, int32(futureIOEvent))
		b.emitX64Form("Test", x64RAX, x64RAX)
		if usesDarwinProcessCancellation(b.target, b.prog) {
			b.emitJlLabel("__joss_darwin_cancel_process_io")
		}
		b.emitJneLabel("__joss_cancel_socket_io")
	}
	if b.programUsesAny("joss_channel_event_register") || usesFutureCompletion(b.prog) {
		b.emitX64Memory("Load", x64RCX, x64RCX, int32(futureWaitEvent)) // rcx = registered event
		b.emitX64Form("Test", x64RCX, x64RCX)
		b.emitJeLabel(".future_cancel_release")
		if b.target.OS != "windows" {
			b.emitX64Register("Push", x64RDI, x64RSI)
			b.emitX64Form("SubtractSmall", x64RSP, 8)
			b.emitX64Form("Mov", x64RDI, x64RCX) // preserve rdi/rsi; SysV arg 1
		} else {
			b.emitX64Form("SubtractSmall", x64RSP, 40)
		}
		b.emitCallLabel("joss_channel_event_signal")
		if b.target.OS != "windows" {
			b.emitX64Form("AddSmall", x64RSP, 8)
			b.emitX64Register("Pop", x64RSI, x64RDI)
		} else {
			b.emitX64Form("AddSmall", x64RSP, 40)
		}
		b.emitLeaRDXData(dataOffGCAllocLock)
	}
	b.defineLabel(".future_cancel_release")
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Return") // unlock; return
	b.defineLabel(".future_cancel_bad_argument")
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitLeaRCXString(futureCancelArgument)
	b.emitJmpLabel("__joss_rt_throw")
}

func (b *ARM64Builder) emitFutureCancellation() {
	if b.hasRelocTarget("fn_cancel") {
		b.emitFutureCancelRequest()
	}
	b.defineLabel("fn_check_cancellation")
	b.emitLoadDataAddr(regX0, dataOffGCWorkerFuture)
	b.emitLdr(regX0, regX0, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_cancel_check_done")
	b.emitAddImm(regX0, regX0, futureCancelOffset)
	b.registers.write(&b.text, "arm64.LdarW", regX0, regX0) // ldar w0,[x0]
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

func (b *ARM64Builder) emitFutureCancelRequest() {
	b.defineLabel("fn_cancel")
	b.emitFutureCancelLock(".arm_future_cancel")
	b.emitLoadDataAddr(regX1, dataOffGCHead)
	b.emitLdr(regX1, regX1, 0)
	b.emitSubImm(regSP, regSP, 16)
	b.emitStr(regX30, regSP, 8)
	b.emitCall("fn___joss_future_for_cancel")
	b.emitLdr(regX30, regSP, 8)
	b.emitAddImm(regSP, regSP, 16)
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_future_cancel_bad_argument")
	b.emitBranchCond(condLT, ".arm_future_cancel_release")
	b.emitAddImm(regX0, regX0, futureCancelOffset)
	b.emitLoadImm64(regX2, 1)
	b.registers.write(&b.text, "arm64.StlrW", regX2, regX0) // stlr w2,[x0]
	if usesFutureIOCancellation(b.target, b.prog) {
		b.emitLdr(regX3, regX0, futureIOEvent-futureCancelOffset)
		b.emitCmp(regX3, regXZR)
		if usesDarwinProcessCancellation(b.target, b.prog) {
			b.emitBranchCond(condLT, "__joss_darwin_cancel_process_io")
		}
		b.emitBranchCond(condNE, "__joss_cancel_socket_io")
	}
	if b.programUsesAny("joss_channel_event_register") || usesFutureCompletion(b.prog) {
		b.emitLdr(regX0, regX0, futureWaitEvent-futureCancelOffset)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_future_cancel_release")
		b.emitProlog(16)
		b.emitCall("joss_channel_event_signal")
		b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
		b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // stlr wzr,[x1]
		b.emitMovReg(regX0, regXZR)
		b.emitEpilog(16)
	}
	b.defineLabel(".arm_future_cancel_release")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // stlr wzr,[x1] (unlock)
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)
	b.defineLabel(".arm_future_cancel_bad_argument")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // stlr wzr,[x1] (unlock)
	b.emitLoadStringAddr(regX0, futureCancelArgument)
	b.emitBranch("__joss_rt_throw")
}

func (b *MachineCodeBuilder) emitFutureCancelLock(label string) {
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.defineLabel(label + "_lock")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Exchange32", x64RAX, x64RDX)
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(label + "_locked")
	b.emitX64Form("Pause") // pause
	b.emitJmpLabel(label + "_lock")
	b.defineLabel(label + "_locked")
}

func (b *ARM64Builder) emitFutureCancelLock(label string) {
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitLoadImm64(regX2, 1)
	b.defineLabel(label + "_lock")
	b.registers.write(&b.text, "arm64.LdaxrW", regX3, regX1) // ldaxr w3,[x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, label+"_contended")
	b.registers.write(&b.text, "arm64.StxrW", regX3, regX2, regX1) // stxr w3,w2,[x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, label+"_locked")
	b.defineLabel(label + "_contended")
	b.registers.write(&b.text, "arm64.Yield") // yield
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
	b.emitX64Register("Push", x64RBP)
	b.emitX64Form("Mov", x64RBP, x64RSP)
	b.emitX64Register("Push", x64RBX) // push rbp; mov rbp,rsp; push rbx
	b.emitX64Form("Subtract64Imm32", x64RSP, locals)
	b.emitMovX64(3, 1)                                       // rbx = Future
	b.emitX64Memory("Address", x64R8, x64RSP, int32(record)) // lea r8,[rsp+record]
	b.emitPushTryFrame(".future_invoke_catch")
	if b.hasRelocTarget("fn_cancel") {
		b.emitCallLabel("fn_check_cancellation")
	}
	b.emitX64Memory("Load", x64RCX, x64RBX, 0) // mov rcx,[rbx] (closure)
	b.registers.invokeWorker(&b.text, "amd64", b.emitCallLabel)
	b.invalidateRegCache()
	b.emitX64Memory("Store", x64RAX, x64RBX, 8) // Future.result
	b.emitX64Memory("Load", x64RCX, x64RSP, record+tryFramePrev)
	b.emitMovDataRCX(dataOffTryFrame)
	b.invalidateRegCache()
	b.emitJmpLabel(".future_invoke_done")
	b.defineLabel(".future_invoke_catch")
	b.emitMovRAXData(dataOffExceptionVal)
	b.emitX64Memory("Store", x64RAX, x64RBX, 8)
	b.emitX64Form("Write64At", x64RBX, uint32(futureFailureOffset), uint32(futureThrown))
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitMovDataRAX(dataOffExceptionVal)
	b.defineLabel(".future_invoke_done")
	b.emitX64Form("Add64Imm32", x64RSP, locals)
	b.emitX64Register("Pop", x64RBX, x64RBP)
	b.emitX64Form("Return")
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
	b.registers.invokeWorker(&b.text, "arm64", b.emitCall)
	b.emitStr(regX0, regX19, 8)
	b.emitLdr(regX2, regSP, record+tryFramePrev)
	b.emitLoadDataAddr(regX1, dataOffTryFrame)
	b.emitStr(regX2, regX1, 0)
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
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64MoveInt(x64RDX, 1)                              // xor eax,eax; mov edx,1
	b.emitX64Form("AtomicCompareExchange32", x64RDX, x64RCX) // lock cmpxchg [rcx],edx
	b.emitJeLabel(".future_lock_fast_return")
	b.emitX64Register("Push", x64RDI, x64RSI)
	b.emitX64Form("Mov", x64RDI, x64RCX) // save rdi/rsi; mov rdi,rcx
	b.defineLabel(".future_lock_contended")
	b.emitX64MoveInt(x64RAX, 2)
	b.emitX64Form("Exchange32", x64RAX, x64RDI)
	b.emitX64Pair32("Test32", x64RAX, x64RAX) // xchg eax,[rdi]; test eax,eax
	b.emitJeLabel(".future_lock_slow_return")
	b.emitX64MoveInt(x64RSI, uint32(futexWaitPrivate))
	b.emitX64MoveInt(x64RDX, 2)
	b.emitX64Pair32("Xor32", x64R10, x64R10)
	b.emitX64Pair32("Xor32", x64R8, x64R8)
	b.emitX64Pair32("Xor32", x64R9, x64R9) // no timeout or secondary address
	b.emitX64MoveInt(x64RAX, 202)
	b.emitX64Form("Syscall") // Linux x86-64 futex
	b.emitJmpLabel(".future_lock_contended")
	b.defineLabel(".future_lock_slow_return")
	b.emitX64Register("Pop", x64RSI, x64RDI)
	b.defineLabel(".future_lock_fast_return")
	b.emitX64Form("Return")

	b.defineLabel("__joss_future_join_unlock")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Exchange32", x64RAX, x64RCX)
	b.emitX64Form("Compare32Imm8", x64RAX, 2) // xchg eax,[rcx]; cmp eax,2
	b.emitJneLabel(".future_unlock_return")
	b.emitX64Register("Push", x64RDI, x64RSI)
	b.emitX64Form("Mov", x64RDI, x64RCX)
	b.emitX64MoveInt(x64RSI, uint32(futexWakePrivate))
	b.emitX64MoveInt(x64RDX, 1)
	b.emitX64MoveInt(x64RAX, 202)
	b.emitX64Form("Syscall")
	b.emitX64Register("Pop", x64RSI)
	b.emitX64Register("Pop", x64RDI)
	b.defineLabel(".future_unlock_return")
	b.emitX64Form("Return")
}

func (b *MachineCodeBuilder) emitPlatformFutureJoinLock(windows, darwin string) {
	if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40)
		b.emitPlatformImportCall("KERNEL32.dll", windows)
		b.emitX64Form("AddSmall", x64RSP, 40)
	} else {
		b.emitX64Register("Push", x64RDI)
		b.emitX64Form("Mov", x64RDI, x64RCX) // push rdi; mov rdi,rcx
		b.emitPlatformImportCall("c", darwin)
		b.emitX64Register("Pop", x64RDI)
	}
	b.emitX64Form("Return")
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
	b.registers.write(&b.text, "arm64.LdaxrW", regX2, regX0) // ldaxr w2,[x0]
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_future_lock_contended")
	b.registers.write(&b.text, "arm64.StxrW", regX3, regX1, regX0) // stxr w3,w1,[x0]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_future_lock_fast")
	b.emitRet(regX30)
	b.defineLabel(".arm_future_lock_contended")
	b.emitLoadImm64(regX1, 2)
	b.defineLabel(".arm_future_lock_exchange")
	b.registers.write(&b.text, "arm64.LdaxrW", regX2, regX0)       // ldaxr w2,[x0]
	b.registers.write(&b.text, "arm64.StxrW", regX3, regX1, regX0) // stxr w3,w1,[x0]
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
	b.registers.write(&b.text, "arm64.LdxrW", regX2, regX0)          // ldxr w2,[x0]
	b.registers.write(&b.text, "arm64.StlxrW", regX3, regXZR, regX0) // stlxr w3,wzr,[x0]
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

// The native adapters hold the cancellation lock. Pass the live worker
// Future and the encoded event to Joss, then restore the lock address for
// both the success and the cancellation paths.
func (b *MachineCodeBuilder) emitIOWaitUpdate(cancelledLabel string) {
	b.emitMovX64(1, 3)
	b.emitMovX64(2, 0)
	b.emitCallLabel("fn___joss_future_io_update")
	b.emitLeaRDXData(dataOffGCAllocLock)
	if cancelledLabel != "" {
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(cancelledLabel)
	}
}

func (b *MachineCodeBuilder) emitIOWaitClear() {
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitIOWaitUpdate("")
}

func (b *ARM64Builder) emitIOWaitUpdate(future uint32, cancelledLabel string) {
	b.emitMovReg(regX0, future)
	b.emitMovReg(regX1, regX3)
	b.emitCall("fn___joss_future_io_update")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	if cancelledLabel != "" {
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, cancelledLabel)
	}
}

func (b *ARM64Builder) emitIOWaitClear(future uint32) {
	b.emitMovReg(regX3, regXZR)
	b.emitIOWaitUpdate(future, "")
}
