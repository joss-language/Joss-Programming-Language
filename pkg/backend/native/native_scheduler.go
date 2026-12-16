package native

import "math"

// Offsets in .data (within the free 0x0068..0x0620 region) and per-task ThreadContext.
const (
	dataOffSchedLock           uint32 = 0x0068
	dataOffSchedRunHead        uint32 = 0x0070
	dataOffSchedRunTail        uint32 = 0x0078
	dataOffSchedWorkerCount    uint32 = 0x0080
	dataOffSchedIdleWorkers    uint32 = 0x0088
	dataOffSchedWorkSem        uint32 = 0x0090
	dataOffSchedFreeStacks     uint32 = 0x0098
	dataOffSchedFreeStackCount uint32 = 0x00A0
	dataOffSchedFreeEvents     uint32 = 0x00A8
	dataOffSchedTimerLock      uint32 = 0x00B0
	dataOffSchedTimerHead      uint32 = 0x00B8
	dataOffSchedTimerThread    uint32 = 0x00C0
	dataOffSchedTimerWake      uint32 = 0x00C8
	dataOffWinQPCFreq          uint32 = 0x00D8
	dataOffSchedShutdown       uint32 = 0x00F0

	// Stored inside each task's nativeThreadContextBytes (0x0900) block.
	dataOffSchedWorkerCtx   uint32 = 0x00E0
	dataOffSchedCurrentTask uint32 = 0x00E8
)

// TaskControlBlock (TCB) layout — shared between x86-64 and AArch64.
const (
	tcbNext          = 0x00
	tcbFuture        = 0x08
	tcbContext       = 0x10
	tcbStackBase     = 0x18
	tcbStackSize     = 0x20
	tcbStatus        = 0x28 // 0=runnable, 1=running, 2=parking, 3=parked, 4=woken, 5=done
	tcbSP            = 0x30
	tcbRegs          = 0x38 // x86-64: rbx,rbp,rdi,rsi,r12..r15 (64B); arm64: x19..x30 (96B)
	tcbFPRegs        = 0xA0 // 16B-aligned: x86-64 Win xmm6..xmm15 (160B); arm64 d8..d15 (64B)
	tcbParkedRecord  = 0x140
	tcbWinStackBase  = tcbParkedRecord + parkedRecordBytes // Windows TEB StackBase
	tcbWinStackLimit = tcbWinStackBase + 8                 // Windows TEB StackLimit
	nativeTCBBytes   = (tcbWinStackLimit + 8 + 15) &^ 15

	taskStatusRunnable = 0
	taskStatusRunning  = 1
	taskStatusParking  = 2
	taskStatusParked   = 3
	taskStatusWoken    = 4
	taskStatusDone     = 5

	nativeTaskStackSize = 64 * 1024
	maxPooledTaskStacks = 128

	// Return values of std/system/scheduler.joss.
	schedulerWakeWorker  = 1
	schedulerStartWorker = 2

	// JossEvent (32 bytes, 8-byte aligned)
	evState         = 0x00 // 0=unsignaled, 1=signaled, -1=entry OS thread, >1=TCB*
	evOSEvent       = 0x08 // lazily created OS handle / futex word
	evTimerNext     = 0x10 // intrusive link in timer list
	evTimerDeadline = 0x18 // monotonic deadline in ns
	nativeEventSize = 32
)

func (b *MachineCodeBuilder) emitSchedSpinLock(lockOff uint32, label string) {
	b.emitLeaRDXData(lockOff)
	b.defineLabel(label + "_lock")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Exchange32", x64RAX, x64RDX)
	b.emitX64Pair32("Test32", x64RAX, x64RAX) // mov eax,1; xchg [rdx],eax; test eax,eax
	b.emitJeLabel(label + "_locked")
	b.emitX64Form("Pause") // pause
	b.emitJmpLabel(label + "_lock")
	b.defineLabel(label + "_locked")
}

func (b *MachineCodeBuilder) emitSchedSpinUnlock(lockOff uint32) {
	b.emitLeaRDXData(lockOff)
	b.emitX64Form("Write32", x64RDX, 0) // mov dword ptr [rdx], 0
}

func (b *ARM64Builder) emitSchedSpinLock(lockOff uint32, label string) {
	b.emitLoadDataAddr(regX8, lockOff)
	b.emitLoadImm64(regX9, 1)
	b.defineLabel(label + "_lock")
	b.registers.write(&b.text, "arm64.LdaxrW", regX10, regX8) // ldaxr w10, [x8]
	b.emitCmp(regX10, regXZR)
	b.emitBranchCond(condNE, label+"_contended")
	b.registers.write(&b.text, "arm64.StxrW", regX10, regX9, regX8) // stxr w10, w9, [x8]
	b.emitCmp(regX10, regXZR)
	b.emitBranchCond(condEQ, label+"_locked")
	b.defineLabel(label + "_contended")
	b.registers.write(&b.text, "arm64.Yield") // yield
	b.emitBranch(label + "_lock")
	b.defineLabel(label + "_locked")
}

func (b *ARM64Builder) emitSchedSpinUnlock(lockOff uint32) {
	b.emitLoadDataAddr(regX8, lockOff)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX8) // stlr wzr, [x8]
}

// =============================================================================
// x86-64 M:N Task Scheduler
// =============================================================================

func (b *MachineCodeBuilder) emitSchedulerPrimitives() {
	b.emitX64ContextSwitch()
	b.emitX64TaskEntry()
	b.emitX64WorkerLoop()
	b.emitX64SchedEnqueueAndSpawn()
	b.emitX64SchedParkSwitch()
	b.emitX64SchedStackPool()
	b.emitX64MonotonicClockAndTimers()
	if b.isJITMode {
		b.emitX64SchedShutdown()
	}
}

// __joss_ctx_switch(rcx = old TCB or 0, rdx = new TCB)
func (b *MachineCodeBuilder) emitX64ContextSwitch() {
	b.defineLabel("__joss_ctx_switch")
	b.emitX64Form("Test", x64RCX, x64RCX) // test rcx, rcx
	b.emitJeLabel(".ctx_switch_load")
	b.emitX64Memory("Store", x64RSP, x64RCX, int32(tcbSP)) // mov [rcx+tcbSP], rsp
	regs := [...]uint32{x64RBX, x64RBP, x64RDI, x64RSI, x64R12, x64R13, x64R14, x64R15}
	for i, reg := range regs {
		b.emitX64Memory("Store", reg, x64RCX, int32(tcbRegs+i*8))
	}
	if b.target.OS == "windows" {
		for xmm := 0; xmm < 10; xmm++ {
			b.emitContextVector("Store", x64XMM6+uint32(xmm), x64RCX, uint32(tcbFPRegs+xmm*16))
		}
		b.emitX64Form("LoadGS", x64RAX)
		b.emitX64Form("Word32", 8) // mov rax, gs:[0x08]
		b.emitX64Form("StoreOffset32", x64RAX, x64RCX, tcbWinStackBase)
		b.emitX64Form("LoadGS", x64RAX)
		b.emitX64Form("Word32", 16) // mov rax, gs:[0x10]
		b.emitX64Form("StoreOffset32", x64RAX, x64RCX, tcbWinStackLimit)
	}
	b.defineLabel(".ctx_switch_load")
	b.emitX64Memory("Load", x64RSP, x64RDX, int32(tcbSP)) // mov rsp, [rdx+tcbSP]
	for i, reg := range regs {
		b.emitX64Memory("Load", reg, x64RDX, int32(tcbRegs+i*8))
	}
	if b.target.OS == "windows" {
		for xmm := 0; xmm < 10; xmm++ {
			b.emitContextVector("Load", x64XMM6+uint32(xmm), x64RDX, uint32(tcbFPRegs+xmm*16))
		}
		b.emitX64Form("LoadOffset32", x64RAX, x64RDX, tcbWinStackBase)
		b.emitX64Form("StoreGS", x64RAX)
		b.emitX64Form("Word32", 8) // mov gs:[0x08], rax
		b.emitX64Form("LoadOffset32", x64RAX, x64RDX, tcbWinStackLimit)
		b.emitX64Form("StoreGS", x64RAX)
		b.emitX64Form("Word32", 16) // mov gs:[0x10], rax
	}
	b.emitX64Form("Return")
}

// __joss_task_entry: entered with rbx = tcb, rsp = taskStackHigh - 8
func (b *MachineCodeBuilder) emitX64TaskEntry() {
	publishCompletion := usesFutureCompletion(b.prog)
	b.defineLabel("__joss_task_entry")
	b.emitX64Register("Push", x64RBP)
	b.emitX64Form("Mov", x64RBP, x64RSP)       // push rbp; mov rbp, rsp
	b.emitX64Form("SubtractSmall", x64RSP, 48) // sub rsp, 48 (shadow space + tcb save)
	if b.isJITMode {
		b.emitX64Memory("Store", x64RBX, x64RSP, 32) // mov [rsp+32], rbx
		b.emitJITAbortBoundary(".jit_worker_abort")
	}
	b.emitX64Memory("Load", x64RCX, x64RBX, int32(tcbFuture)) // mov rcx, [rbx+tcbFuture]
	b.emitCallLabel("__joss_future_invoke")
	b.defineLabel(".task_cleanup")
	if usesLinuxIOCancellation(b.target, b.prog) && hasProgramFunction(b.prog, "__joss_linux_file_ring_cleanup") {
		b.emitCallLabel("fn___joss_linux_file_ring_cleanup")
	}
	b.emitX64Memory("Load", x64RAX, x64RBX, int32(tcbContext))          // mov rax, [rbx+tcbContext]
	b.emitX64Form("Write64MemoryOffset32", x64RAX, dataOffRequestState) // mov qword ptr [rax+dataOffRequestState], nativeRequestShared
	b.emitX64Form("Word32", nativeRequestShared)
	b.emitCallLabel("joss_req_arena_release")
	b.emitX64Pair32("Xor32", x64RCX, x64RCX) // xor ecx, ecx
	b.emitCallLabel("__joss_thread_context_install")
	if publishCompletion {
		b.emitX64Memory("Load", x64RCX, x64RBX, int32(tcbFuture)) // mov rcx, [rbx+tcbFuture]
		b.emitCallLabel("__joss_future_complete")
	}
	b.emitLeaRDXData(dataOffGCActiveThreads)
	b.emitX64Form("AtomicDecrement64", x64RDX) // lock dec qword ptr [rdx]
	b.emitX64Form("Write64At", x64RBX, uint32(tcbStatus), uint32(taskStatusDone))
	b.emitX64Memory("Load", x64RAX, x64RBX, int32(tcbContext))           // mov rax, [rbx+tcbContext]
	b.emitX64Form("LoadOffset32", x64RDX, x64RAX, dataOffSchedWorkerCtx) // mov rdx, [rax+dataOffSchedWorkerCtx]
	b.emitX64Pair32("Xor32", x64RCX, x64RCX)                             // xor ecx, ecx
	b.emitJmpLabel("__joss_ctx_switch")

	if b.isJITMode {
		b.defineLabel(".jit_worker_abort")
		b.emitX64Memory("Address", x64RSP, x64RBP, -48) // lea rsp, [rbp-48]
		b.emitX64Memory("Load", x64RBX, x64RSP, 32)
		b.emitX64Memory("Load", x64RCX, x64RBX, int32(tcbFuture))
		b.emitX64Form("Write64At", x64RCX, uint32(futureFailureOffset), 1)
		b.emitJmpLabel(".task_cleanup")
	}
}

// __joss_worker_loop(rcx/rdi = unused) -> 0
func (b *MachineCodeBuilder) emitX64WorkerLoop() {
	b.defineLabel("__joss_worker_loop")
	b.emitX64Register("Push", x64RBP)
	b.emitX64Form("Mov", x64RBP, x64RSP)      // push rbp; mov rbp, rsp
	b.emitX64Register("Push", x64RBX, x64R12) // push rbx; push r12
	if b.isJITMode {
		b.emitX64Register("Push", x64RSI, x64RDI, x64R13, x64R14, x64R15)
	}
	// Align stack and reserve space for WorkerContext (nativeTCBBytes) + 64B shadow/locals
	b.emitX64Form("And64Imm8", x64RSP, 240) // and rsp, -16
	b.emitX64Form("Subtract64Imm32", x64RSP, 64+nativeTCBBytes)
	b.emitX64Memory("Address", x64R12, x64RSP, 64) // r12 = &workerCtx

	b.defineLabel(".worker_loop_next")
	b.emitSchedSpinLock(dataOffSchedLock, ".worker_pop")
	b.defineLabel(".worker_loop_locked")
	b.emitLeaRDXData(dataOffSchedRunHead)
	b.emitMovX64(1, 2)
	b.emitLeaRDXData(dataOffSchedRunTail)
	b.emitCallLabel("fn___joss_sched_queue_pop")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".worker_queue_empty")
	b.emitMovX64(3, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)

	// Run task in rbx
	b.defineLabel(".worker_run_task")
	b.emitX64Form("Write64", x64RBX, 0) // tcb->next = 0
	// Unpark from GC parked list if parkedFuture != 0
	b.emitX64Form("AddressOffset32", x64RCX, x64RBX, tcbParkedRecord)
	b.emitX64Form("Compare64MemoryOffset8", x64RCX, uint32(parkedFuture), 0)
	b.emitJeLabel(".worker_not_parked")
	b.emitCallLabel("__joss_gc_unpark_worker")
	b.emitX64Form("Write64MemoryOffset32", x64RBX, tcbParkedRecord+parkedFuture)
	b.emitX64Form("Word32", 0)
	b.defineLabel(".worker_not_parked")
	b.emitX64Form("Write64At", x64RBX, uint32(tcbStatus), uint32(taskStatusRunning))
	b.emitX64Memory("Load", x64RCX, x64RBX, int32(tcbContext))            // rcx = tcb->context
	b.emitX64Form("StoreOffset32", x64R12, x64RCX, dataOffSchedWorkerCtx) // mov [rcx+dataOffSchedWorkerCtx], r12
	b.emitCallLabel("__joss_thread_context_install")
	b.emitMovX64(1, 12) // rcx = &workerCtx
	b.emitMovX64(2, 3)  // rdx = tcb
	b.emitCallLabel("__joss_ctx_switch")

	// Back on worker OS stack after task yielded or finished!
	b.emitX64Pair32("Xor32", x64RCX, x64RCX)
	b.emitCallLabel("__joss_thread_context_install")
	b.emitX64Form("Compare64MemoryOffset8", x64RBX, uint32(tcbStatus), uint32(taskStatusDone))
	b.emitJneLabel(".worker_task_suspended")
	b.emitMovX64(1, 3) // rcx = tcb
	b.emitCallLabel("__joss_sched_free_stack")
	b.emitJmpLabel(".worker_loop_next")

	b.defineLabel(".worker_task_suspended")
	// Atomically transition tcbStatus -> TASK_PARKED; if it was already TASK_WOKEN, resume immediately!
	b.emitX64MoveInt(x64RAX, uint32(taskStatusParked))
	b.emitX64Form("Exchange64Offset8", x64RAX, x64RBX, uint32(tcbStatus)) // xchg [rbx+tcbStatus], rax
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(taskStatusWoken))
	b.emitJeLabel(".worker_run_task")
	b.emitJmpLabel(".worker_loop_next")

	b.defineLabel(".worker_queue_empty")
	b.emitMovRAXData(dataOffSchedShutdown)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".worker_exit")
	b.emitLeaRDXData(dataOffSchedIdleWorkers)
	b.emitX64Form("IncrementMemory64", x64RDX) // idleWorkers++ (under schedLock)
	if b.target.OS != "windows" && b.target.OS != "darwin" {
		b.emitMovRAXData(dataOffSchedWorkSem) // rax = current futex seq
		b.emitX64Form("Mov", x64RBX, x64RAX)  // rbx = seq
	}
	b.emitSchedSpinUnlock(dataOffSchedLock)
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedWorkSem)
		b.emitX64MoveInt(x64RDX, 0xffffffff) // INFINITE
		b.emitPlatformImportCall("KERNEL32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitX64Form("Mov", x64RDI, x64RAX)
		b.emitX64Form("Set64", x64RSI, 0xffffffff)
		b.emitPlatformImportCall("c", "dispatch_semaphore_wait")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	default:
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitLeaRDXData(dataOffSchedWorkSem)
		b.emitX64Form("Mov", x64RDI, x64RDX)
		b.emitX64MoveInt(x64RSI, uint32(futexWaitPrivate))
		b.emitX64Form("Mov", x64RDX, x64RBX)
		b.emitX64Pair32("Xor32", x64R10, x64R10)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	// Linux futex waits can return before a wake consumes a waiter, including
	// when the sequence changed just before entering the kernel. The worker
	// owns its idle count on that path.
	if b.target.OS != "windows" && b.target.OS != "darwin" {
		b.emitSchedSpinLock(dataOffSchedLock, ".worker_leave_idle")
		b.emitLeaRDXData(dataOffSchedIdleWorkers)
		b.emitX64Form("DecrementMemory64", x64RDX)
		b.emitJmpLabel(".worker_loop_locked")
	} else {
		b.emitJmpLabel(".worker_loop_next")
	}

	b.defineLabel(".worker_exit")
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitX64Form("Decrement", x64RAX)
	b.emitMovDataRAX(dataOffSchedWorkerCount)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
	if b.isJITMode {
		b.emitX64Memory("Address", x64RSP, x64RBP, -56) // lea rsp, [rbp-56]
		b.emitX64Register("Pop", x64R15, x64R14, x64R13, x64RDI, x64RSI)
	} else {
		b.emitX64Memory("Address", x64RSP, x64RBP, -16) // lea rsp, [rbp-16]
	}
	b.emitX64Register("Pop", x64R12, x64RBX, x64RBP)
	b.emitX64Form("Return")
}

// __joss_sched_enqueue(rcx = tcb)
func (b *MachineCodeBuilder) emitX64SchedEnqueueAndSpawn() {
	b.defineLabel("__joss_sched_enqueue")
	b.emitX64Register("Push", x64RBX, x64R12)
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitMovX64(3, 1) // rbx = tcb
	b.emitX64Form("Write64", x64RBX, 0)
	b.emitX64Form("Write64At", x64RBX, uint32(tcbStatus), uint32(taskStatusRunnable))
	b.emitCallLabel("joss_native_worker_capacity") // outside the queue lock
	b.emitMovX64(12, 0)
	b.emitMovX64(1, 3)
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_enq")
	b.emitLeaRDXData(dataOffSchedRunHead)
	b.emitMovX64(1, 2)
	b.emitLeaRDXData(dataOffSchedRunTail)
	b.emitMovX64(8, 3)
	b.emitCallLabel("fn___joss_sched_queue_push")

	b.emitMovRCXData(dataOffSchedIdleWorkers)
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitMovX64(2, 0)
	b.emitMovX64(8, 12)
	b.emitCallLabel("fn___joss_sched_worker_action")
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(schedulerWakeWorker))
	b.emitJeLabel(".sched_enq_wake")
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(schedulerStartWorker))
	b.emitJeLabel(".sched_enq_spawn")
	b.emitJmpLabel(".sched_enq_full")
	b.defineLabel(".sched_enq_wake")
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitMovRAXData(dataOffSchedIdleWorkers)
		b.emitX64Form("Decrement", x64RAX)
		b.emitMovDataRAX(dataOffSchedIdleWorkers)
	}
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitCallLabel("__joss_sched_wake_one")
	b.emitJmpLabel(".sched_enq_ok")

	b.defineLabel(".sched_enq_spawn")
	b.emitMovRCXData(dataOffSchedWorkerCount)
	b.emitX64Form("Increment", x64RCX) // workerCount++
	b.emitMovDataRCX(dataOffSchedWorkerCount)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitCallLabel("__joss_sched_start_worker")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".sched_enq_ok")
	// Worker spawn failed: decrement workerCount; succeed only if other workers already exist!
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_spawn_fail")
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitX64Form("Decrement", x64RAX)
	b.emitMovDataRAX(dataOffSchedWorkerCount)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitX64Form("Test", x64RAX, x64RAX) // any other workers?
	b.emitJneLabel(".sched_enq_ok")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitJmpLabel(".sched_enq_return")

	b.defineLabel(".sched_enq_full")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.defineLabel(".sched_enq_ok")
	b.emitX64MoveInt(x64RAX, 1)
	b.defineLabel(".sched_enq_return")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.emitX64Form("Return")

	// __joss_sched_wake_one()
	b.defineLabel("__joss_sched_wake_one")
	switch b.target.OS {
	case "windows":
		b.emitX64Form("SubtractSmall", x64RSP, 40)
		b.emitMovRCXData(dataOffSchedWorkSem)
		b.emitX64MoveInt(x64RDX, 1)
		b.emitX64Pair32("Xor32", x64R8, x64R8)
		b.emitPlatformImportCall("KERNEL32.dll", "ReleaseSemaphore")
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Form("Return")
	case "darwin":
		// Two saved registers plus one slot align the SysV call from entry.
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Form("SubtractSmall", x64RSP, 8)
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitX64Form("Mov", x64RDI, x64RAX)
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitX64Form("AddSmall", x64RSP, 8)
		b.emitX64Register("Pop", x64RSI, x64RDI)
		b.emitX64Form("Return")
	default:
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitLeaRDXData(dataOffSchedWorkSem)
		b.emitX64Form("AtomicIncrement64", x64RDX) // lock inc [rdx]
		b.emitX64Form("Mov", x64RDI, x64RDX)
		b.emitX64MoveInt(x64RSI, uint32(futexWakePrivate))
		b.emitX64MoveInt(x64RDX, 1)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI)
		b.emitX64Register("Pop", x64RDI)
		b.emitX64Form("Return")
	}

	// __joss_sched_start_worker() -> eax = 1 on success, 0 on failure
	b.defineLabel("__joss_sched_start_worker")
	b.emitX64Form("SubtractSmall", x64RSP, 56)
	// Lazily initialize schedWorkSem if Windows/Darwin
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJneLabel(".sched_sem_ready")
		b.emitSchedSpinLock(dataOffSchedLock, ".sched_sem_init")
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJneLabel(".sched_sem_unlock")
		if b.target.OS == "windows" {
			b.emitX64Pair32("Xor32", x64RCX, x64RCX)
			b.emitX64Pair32("Xor32", x64RDX, x64RDX)
			b.emitX64MoveInt(x64R8, 0x7fffffff)
			b.emitX64Pair32("Xor32", x64R9, x64R9)
			b.emitPlatformImportCall("KERNEL32.dll", "CreateSemaphoreW")
		} else {
			// The 56-byte worker frame is already aligned for libdispatch.
			b.emitX64Register("Push", x64RDI, x64RSI)
			b.emitX64Pair32("Xor32", x64RDI, x64RDI)
			b.emitPlatformImportCall("c", "dispatch_semaphore_create")
			b.emitX64Register("Pop", x64RSI, x64RDI)
		}
		b.emitMovDataRAX(dataOffSchedWorkSem)
		b.defineLabel(".sched_sem_unlock")
		b.emitSchedSpinUnlock(dataOffSchedLock)
		b.defineLabel(".sched_sem_ready")
	}
	if b.target.OS == "windows" {
		b.emitMovRAXData(dataOffCreateThread)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".sched_worker_fail")
		b.emitX64Pair32("Xor32", x64RCX, x64RCX)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitLeaR8Label("__joss_worker_loop")
		b.emitX64Pair32("Xor32", x64R9, x64R9) // arg = 0
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 32)
		b.emitX64Form("Word32", 0)
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 40)
		b.emitX64Form("Word32", 0)
		b.emitX64Register("Call", x64RAX)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".sched_worker_fail")
		b.emitX64Form("Mov", x64RCX, x64RAX)
		b.emitMovRAXData(dataOffCloseHandle)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".sched_worker_ok")
		b.emitX64Register("Call", x64RAX) // CloseHandle(hThread) - worker is pooled for process lifetime
	} else {
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Memory("Address", x64RDI, x64RSP, 48)
		b.emitX64Pair32("Xor32", x64RSI, x64RSI) // rdi = &tid, rsi = NULL
		b.emitLeaRDXLabel("__joss_worker_loop")
		b.emitX64Pair32("Xor32", x64RCX, x64RCX) // rcx = NULL
		pthreadLib := "libc.so.6"
		if b.target.OS == "darwin" {
			pthreadLib = "/usr/lib/libSystem.B.dylib"
		}
		key := b.registerDynamicImport(pthreadLib, "pthread_create")
		if b.target.OS == "darwin" {
			b.ripReference("import", 0, machineReloc{kind: relocDynamicIAT, dynamicIATKey: key})
		} else {
			b.elfImport("pthread_create")
		}
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJneLabel(".sched_worker_pthread_fail")
		b.emitX64Memory("Load", x64RDI, x64RSP, 48)
		b.emitPlatformImportCall("c", "pthread_detach")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	b.defineLabel(".sched_worker_ok")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Add64Imm8", x64RSP, 56)
	b.emitX64Form("Return")
	if b.target.OS != "windows" {
		b.defineLabel(".sched_worker_pthread_fail")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	b.defineLabel(".sched_worker_fail")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Form("Return")

	// __joss_sched_spawn(rcx = taskBox) -> rax = 1 on success, 0 on failure
	b.defineLabel("__joss_sched_spawn")
	b.emitX64Register("Push", x64RBX, x64R12)
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitMovX64(3, 1) // rbx = taskBox
	b.emitCallLabel("__joss_sched_alloc_stack")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".sched_spawn_oom")
	b.emitMovX64(12, 0) // r12 = tcb
	// tcb->tcbFuture = taskBox
	b.emitX64Memory("Store", x64RBX, x64R12, int32(tcbFuture))
	// Initialize tcb->tcbContext
	b.emitX64Memory("Load", x64RCX, x64R12, int32(tcbContext)) // rcx = ctx
	for _, offset := range nativeThreadZeroOffsets {
		b.emitX64Form("Write64MemoryOffset32", x64RCX, offset)
		b.emitX64Form("Word32", 0)
	}
	b.emitX64Form("StoreOffset32", x64R12, x64RCX, dataOffStackBottom)      // mov [rcx+dataOffStackBottom], r12
	b.emitX64Form("StoreOffset32", x64RBX, x64RCX, dataOffGCWorkerFuture)   // mov [rcx+dataOffGCWorkerFuture], rbx
	b.emitX64Form("StoreOffset32", x64R12, x64RCX, dataOffSchedCurrentTask) // mov [rcx+dataOffSchedCurrentTask], r12
	// Initial stack frame: push __joss_task_entry at [tcb - 16], tcbSP = tcb - 16, rbx = tcb
	b.emitLeaRAXLabel("__joss_task_entry")
	b.emitX64Memory("Address", x64RDX, x64R12, -16) // lea rdx, [r12-16]
	b.emitX64Memory("Store", x64RAX, x64RDX, 0)     // mov [rdx], rax
	b.emitX64Memory("Store", x64RDX, x64R12, int32(tcbSP))
	b.emitX64Memory("Store", x64R12, x64R12, int32(tcbRegs)) // rbx = tcb
	b.emitX64Form("Write64MemoryStackOffset32", x64R12, tcbParkedRecord+parkedFuture)
	b.emitX64Form("Word32", 0)
	b.emitMovX64(1, 12) // rcx = tcb
	b.emitCallLabel("__joss_sched_enqueue")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJneLabel(".sched_spawn_done")
	b.emitMovX64(1, 12)
	b.emitCallLabel("__joss_sched_free_stack")
	b.defineLabel(".sched_spawn_oom")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.defineLabel(".sched_spawn_done")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.emitX64Form("Return")
}

// __joss_sched_park_switch(rcx = tcb)
func (b *MachineCodeBuilder) emitX64SchedParkSwitch() {
	b.defineLabel("__joss_sched_park_switch")
	b.emitX64Register("Push", x64RBX)
	b.emitX64Form("SubtractSmall", x64RSP, 32)
	b.emitMovX64(3, 1) // rbx = tcb
	b.emitX64Memory("Load", x64RAX, x64RBX, int32(tcbContext))
	b.emitX64Form("Compare64MemoryOffset32", x64RAX, dataOffActiveArena, 0)
	b.emitJneLabel(".sched_park_switch_go")
	b.emitX64Form("Compare64MemoryOffset32", x64RAX, dataOffRequestState, 0)
	b.emitJneLabel(".sched_park_switch_go")
	// Populate tcbParkedRecord
	b.emitX64Memory("Load", x64RDX, x64RBX, int32(tcbFuture))
	b.emitX64Form("StoreOffset32", x64RDX, x64RBX, tcbParkedRecord+parkedFuture)
	b.emitX64Form("StoreOffset32", x64RSP, x64RBX, tcbParkedRecord+parkedStackLow)  // parkedStackLow = rsp (8-byte aligned)
	b.emitX64Form("StoreOffset32", x64RBX, x64RBX, tcbParkedRecord+parkedStackHigh) // parkedStackHigh = tcb
	b.emitX64Form("LoadOffset32", x64RDX, x64RAX, dataOffExceptionVal)              // rdx = ctx[dataOffExceptionVal]
	b.emitX64Form("StoreOffset32", x64RDX, x64RBX, tcbParkedRecord+parkedException)
	for _, root := range []struct{ offset, field uint32 }{
		{dataOffTaskRoots, parkedRootsLow},
		{dataOffTaskRootsEnd, parkedRootsHigh},
	} {
		b.emitX64Form("AddressOffset32", x64RDX, x64RAX, root.offset) // lea rdx, [context+offset]
		b.emitX64Form("StoreOffset32", x64RDX, x64RBX, tcbParkedRecord+root.field)
	}
	b.emitGCParkedLock(".sched_park_gc")
	b.emitX64Form("AddressOffset32", x64RCX, x64RBX, tcbParkedRecord) // rcx = &tcb->tcbParkedRecord
	b.emitMovRAXData(dataOffGCParkedHead)
	b.emitX64Memory("Store", x64RAX, x64RCX, 0)
	b.emitMovDataRCX(dataOffGCParkedHead)
	b.emitLeaRDXData(dataOffGCParkedCount)
	b.emitX64Form("AtomicIncrement64", x64RDX)
	b.emitGCParkedUnlock()
	b.defineLabel(".sched_park_switch_go")
	b.emitMovX64(1, 3) // rcx = tcb
	b.emitX64Memory("Load", x64RAX, x64RBX, int32(tcbContext))
	b.emitX64Form("LoadOffset32", x64RDX, x64RAX, dataOffSchedWorkerCtx) // rdx = ctx[dataOffSchedWorkerCtx]
	b.emitCallLabel("__joss_ctx_switch")
	b.emitX64Form("AddSmall", x64RSP, 32)
	b.emitX64Register("Pop", x64RBX)
	b.emitX64Form("Return")
}

func (b *MachineCodeBuilder) emitX64SchedStackPool() {
	// __joss_sched_alloc_stack() -> rax = tcb (or 0)
	b.defineLabel("__joss_sched_alloc_stack")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_stack_pop")
	b.emitMovRAXData(dataOffSchedFreeStacks)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".sched_stack_pop_miss")
	b.emitX64Memory("Load", x64RDX, x64RAX, 0) // rdx = tcb->next
	b.emitMovDataRDX(dataOffSchedFreeStacks)
	b.emitLeaRDXData(dataOffSchedFreeStackCount)
	b.emitX64Form("DecrementMemory64", x64RDX)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitX64Form("Write64", x64RAX, 0) // tcb->next = 0
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
	b.defineLabel(".sched_stack_pop_miss")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitX64MoveInt(x64RCX, nativeTaskStackSize)
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".sched_stack_alloc_fail")
	b.emitX64Form("Mov", x64RCX, x64RAX)                                                         // rcx = stackBase
	b.emitX64Form("AddAccumulator", nativeTaskStackSize-nativeThreadContextBytes-nativeTCBBytes) // rax = tcb
	b.emitX64Form("AddressOffset32", x64RDX, x64RAX, nativeTCBBytes)                             // rdx = ctx
	b.emitX64Memory("Store", x64RDX, x64RAX, int32(tcbContext))                                  // tcb->context = ctx
	b.emitX64Memory("Store", x64RCX, x64RAX, int32(tcbStackBase))
	b.emitX64Form("Write64At", x64RAX, uint32(tcbStackSize), uint32(nativeTaskStackSize))
	if b.target.OS == "windows" {
		b.emitX64Form("StoreOffset32", x64RCX, x64RAX, tcbWinStackLimit)      // limit = stackBase
		b.emitX64Form("AddressOffset32", x64RDX, x64RCX, nativeTaskStackSize) // rdx = stackBase + size
		b.emitX64Form("StoreOffset32", x64RDX, x64RAX, tcbWinStackBase)
	}
	b.defineLabel(".sched_stack_alloc_fail")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")

	// __joss_sched_free_stack(rcx = tcb)
	b.defineLabel("__joss_sched_free_stack")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_stack_push")
	b.emitMovRAXData(dataOffSchedFreeStackCount)
	b.emitX64Form("CompareAccumulator64", maxPooledTaskStacks)
	b.emitJgeLabel(".sched_stack_push_full")
	b.emitX64Form("Increment", x64RAX)
	b.emitMovDataRAX(dataOffSchedFreeStackCount)
	b.emitMovRAXData(dataOffSchedFreeStacks)
	b.emitX64Memory("Store", x64RAX, x64RCX, 0) // tcb->next = head
	b.emitMovDataRCX(dataOffSchedFreeStacks)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
	b.defineLabel(".sched_stack_push_full")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitX64Memory("Load", x64RDX, x64RCX, int32(tcbStackSize))
	b.emitX64Memory("Load", x64RCX, x64RCX, int32(tcbStackBase))
	b.emitCallLabel("__joss_os_free_pages")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
}

func (b *MachineCodeBuilder) emitX64MonotonicClock(label string) {
	b.defineLabel(label)
	switch b.target.OS {
	case "windows":
		b.emitX64Form("SubtractSmall", x64RSP, 56)
		b.emitMovRAXData(dataOffWinQPCFreq)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJneLabel(".win_qpc_freq_ready")
		b.emitX64Memory("Address", x64RCX, x64RSP, 32)
		b.emitPlatformImportCall("KERNEL32.dll", "QueryPerformanceFrequency")
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJeLabel(".win_qpc_unavailable")
		b.emitX64Memory("Load", x64RAX, x64RSP, 32)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".win_qpc_unavailable")
		b.emitMovDataRAX(dataOffWinQPCFreq)
		b.defineLabel(".win_qpc_freq_ready")
		b.emitX64Memory("Address", x64RCX, x64RSP, 40)
		b.emitPlatformImportCall("KERNEL32.dll", "QueryPerformanceCounter")
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJeLabel(".win_qpc_unavailable")
		b.emitX64Memory("Load", x64RAX, x64RSP, 40) // rax = counter
		b.emitMovRCXData(dataOffWinQPCFreq)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitX64Form("DivideUnsigned", x64RCX) // rax = sec, rdx = rem
		b.emitWideConstant(x64R8, nanosPerSecond)
		b.emitX64Form("Multiply", x64RAX, x64R8)  // imul rax, r8
		b.emitX64Form("Mov", x64RCX, x64RAX)      // rcx = sec * 1e9
		b.emitX64Form("Mov", x64RAX, x64R8)       // rax = 1e9
		b.emitX64Form("MultiplyUnsigned", x64RDX) // rdx:rax = rem * 1e9
		b.ripReference("load", x64R8, machineReloc{kind: relocData, targetOff: dataOffWinQPCFreq})
		b.emitX64Form("DivideUnsigned", x64R8) // div r8
		b.emitX64Form("Add", x64RAX, x64RCX)   // add rax, rcx
		b.emitJmpLabel(".win_qpc_done")
		b.defineLabel(".win_qpc_unavailable")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.defineLabel(".win_qpc_done")
		b.emitX64Form("AddSmall", x64RSP, 56)
		b.emitX64Form("Return")
	case "darwin":
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Form("SubtractSmall", x64RSP, 24)
		b.emitX64MoveInt(x64RDI, 6) // CLOCK_MONOTONIC = 6 on Darwin
		b.emitX64Form("Mov", x64RSI, x64RSP)
		b.emitPlatformImportCall("c", "clock_gettime")
		b.emitX64Memory("Load", x64RAX, x64RSP, 0)
		b.emitWideConstant(x64RDX, nanosPerSecond)
		b.emitX64Form("Multiply", x64RAX, x64RDX)
		b.emitX64Form("AddMemory64StackOffset8", x64RAX, x64RSP, 8)
		b.emitX64Form("AddSmall", x64RSP, 24)
		b.emitX64Register("Pop", x64RSI, x64RDI)
		b.emitX64Form("Return")
	default:
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Form("SubtractSmall", x64RSP, 24)
		b.emitX64MoveInt(x64RDI, uint32(clockMonotonic))
		b.emitX64Form("Mov", x64RSI, x64RSP)
		b.emitX64MoveInt(x64RAX, 228)
		b.emitX64Form("Syscall") // clock_gettime
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJneLabel(".linux_clock_unavailable")
		b.emitX64Memory("Load", x64RAX, x64RSP, 0)
		b.emitWideConstant(x64RDX, nanosPerSecond)
		b.emitX64Form("Multiply", x64RAX, x64RDX)
		b.emitX64Form("AddMemory64StackOffset8", x64RAX, x64RSP, 8)
		b.emitJmpLabel(".linux_clock_done")
		b.defineLabel(".linux_clock_unavailable")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.defineLabel(".linux_clock_done")
		b.emitX64Form("AddSmall", x64RSP, 24)
		b.emitX64Register("Pop", x64RSI, x64RDI)
		b.emitX64Form("Return")
	}
}

func (b *MachineCodeBuilder) emitX64MonotonicClockAndTimers() {
	if _, clockEmitted := b.labels[gcClockLabel]; b.target.OS != "darwin" && clockEmitted {
		b.labels["__joss_monotonic_ns"] = b.labels[gcClockLabel]
	} else {
		b.emitX64MonotonicClock("__joss_monotonic_ns")
	}
	if !b.hasRelocTarget("fn_sleep", "fn_usleep") {
		return
	}
	// __joss_timer_enqueue(rcx = ev, rdx = ns)
	b.defineLabel("__joss_timer_enqueue")
	b.emitX64Register("Push", x64RBX, x64R12)
	b.emitX64Form("SubtractSmall", x64RSP, 56)
	b.emitMovX64(3, 1)  // rbx = ev
	b.emitMovX64(12, 2) // r12 = ns
	b.emitCallLabel("__joss_monotonic_ns")
	b.emitX64Form("Add", x64RAX, x64R12)     // rax = now + ns
	b.emitX64Form("JumpNoOverflowShort", 10) // jno +10
	b.emitWideConstant(x64RAX, math.MaxInt64)
	b.emitX64Memory("Store", x64RAX, x64RBX, int32(evTimerDeadline)) // ev->deadline = rax

	// Start and publish under the same lock as shutdown and the wake snapshot.
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".timer_init")
	b.emitMovRAXData(dataOffSchedShutdown)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".timer_init_failed")
	b.emitMovRAXData(dataOffSchedTimerThread)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".timer_thread_running")
	if b.target.OS == "windows" {
		b.emitX64Pair32("Xor32", x64RCX, x64RCX)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitX64Pair32("Xor32", x64R8, x64R8)
		b.emitX64Pair32("Xor32", x64R9, x64R9) // auto-reset event
		b.emitPlatformImportCall("KERNEL32.dll", "CreateEventW")
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".timer_init_failed")
		b.emitMovDataRAX(dataOffSchedTimerWake)
		b.emitMovRAXData(dataOffCreateThread)
		b.emitX64Pair32("Xor32", x64RCX, x64RCX)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitLeaR8Label("__joss_timer_thread")
		b.emitX64Pair32("Xor32", x64R9, x64R9)
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 32)
		b.emitX64Form("Word32", 0)
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 40)
		b.emitX64Form("Word32", 0)
		b.emitX64Register("Call", x64RAX)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".timer_thread_failed")
		b.emitX64Form("Mov", x64RCX, x64RAX)
		b.emitMovRAXData(dataOffCloseHandle)
		b.emitX64Register("Call", x64RAX)
	} else {
		if b.target.OS == "darwin" {
			b.emitX64Register("Push", x64RDI, x64RSI)
			b.emitX64Pair32("Xor32", x64RDI, x64RDI)
			b.emitPlatformImportCall("c", "dispatch_semaphore_create")
			b.emitX64Register("Pop", x64RSI, x64RDI)
			b.emitX64Form("Test", x64RAX, x64RAX)
			b.emitJeLabel(".timer_init_failed")
			b.emitMovDataRAX(dataOffSchedTimerWake)
		}
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Memory("Address", x64RDI, x64RSP, 48)
		b.emitX64Pair32("Xor32", x64RSI, x64RSI)
		b.emitLeaRDXLabel("__joss_timer_thread")
		b.emitX64Pair32("Xor32", x64RCX, x64RCX)
		pthreadLib := "libc.so.6"
		if b.target.OS == "darwin" {
			pthreadLib = "/usr/lib/libSystem.B.dylib"
		}
		key := b.registerDynamicImport(pthreadLib, "pthread_create")
		if b.target.OS == "darwin" {
			b.ripReference("import", 0, machineReloc{kind: relocDynamicIAT, dynamicIATKey: key})
		} else {
			b.elfImport("pthread_create")
		}
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJneLabel(".timer_pthread_failed")
		b.emitX64Memory("Load", x64RDI, x64RSP, 48)
		b.emitPlatformImportCall("c", "pthread_detach")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	b.emitX64MoveInt(x64RAX, 1)
	b.emitMovDataRAX(dataOffSchedTimerThread)
	b.defineLabel(".timer_thread_running")
	b.emitMovX64(1, 3)
	b.emitLeaRDXData(dataOffSchedTimerHead)
	b.emitCallLabel("fn___joss_timer_insert")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".timer_enq_unlock")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	// Signal timer thread
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedTimerWake)
		b.emitPlatformImportCall("KERNEL32.dll", "SetEvent")
	case "darwin":
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitX64Form("Mov", x64RDI, x64RAX)
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	default:
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitLeaRDXData(dataOffSchedTimerWake)
		b.emitX64Form("AtomicIncrement64", x64RDX)
		b.emitX64Form("Mov", x64RDI, x64RDX)
		b.emitX64MoveInt(x64RSI, uint32(futexWakePrivate))
		b.emitX64MoveInt(x64RDX, 1)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	b.emitJmpLabel(".timer_enq_ok")
	b.defineLabel(".timer_enq_unlock")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.defineLabel(".timer_enq_ok")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.emitX64Form("Return")

	if b.target.OS != "windows" {
		b.defineLabel(".timer_pthread_failed")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	b.defineLabel(".timer_thread_failed")
	b.emitX64ReleaseTimerWake()
	b.defineLabel(".timer_init_failed")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.emitX64Form("Return")

	// __joss_timer_cancel(rcx = ev): unlink ev from timerHead if still present
	b.defineLabel("__joss_timer_cancel")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".timer_cancel")
	b.emitLeaRDXData(dataOffSchedTimerHead)
	b.emitCallLabel("fn___joss_timer_remove")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")

	// __joss_timer_thread()
	b.defineLabel("__joss_timer_thread")
	b.emitX64Register("Push", x64RBP)
	b.emitX64Form("Mov", x64RBP, x64RSP)
	b.emitX64Register("Push", x64RBX, x64R12, x64R13)
	b.emitX64Form("SubtractSmall", x64RSP, 56)
	b.defineLabel(".timer_thread_loop")
	b.emitCallLabel("__joss_monotonic_ns")
	b.emitMovX64(12, 0)
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".timer_scan")
	b.emitMovRAXData(dataOffSchedShutdown)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".timer_thread_exit")
	b.emitX64Pair32("Xor32", x64R13, x64R13) // r13 = earliest remaining deadline (0 = none)
	b.emitLeaRDXData(dataOffSchedTimerHead)
	b.emitX64Memory("Load", x64RAX, x64RDX, 0)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".timer_scan_done")
	b.emitX64Memory("Load", x64R13, x64RAX, int32(evTimerDeadline))
	b.emitX64Form("Compare", x64R13, x64R12)
	b.emitJgLabel(".timer_scan_done")
	b.emitX64Memory("Load", x64RBX, x64RAX, int32(evTimerNext))
	b.emitX64Memory("Store", x64RBX, x64RDX, 0) // *link = ev->next
	b.emitX64Form("Write64At", x64RAX, uint32(evTimerNext), 0)
	// Keep the event alive until signal returns. Lock order is timer -> scheduler.
	b.emitMovX64(1, 0)
	if b.target.OS != "windows" {
		b.emitMovX64(7, 0)
	}
	b.emitCallLabel("joss_channel_event_signal")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitJmpLabel(".timer_thread_loop")

	b.defineLabel(".timer_scan_done")
	if b.target.OS != "windows" && b.target.OS != "darwin" {
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitMovX64(3, 0) // rbx = seq
	}
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)

	// Wait until r13 (or indefinitely if r13 == 0)
	b.emitX64Form("Test", x64R13, x64R13)
	b.emitJeLabel(".timer_wait_forever")
	b.emitX64Form("Subtract", x64R13, x64R12) // r13 = delta_ns = earliest - now_ns
	b.emitJleLabel(".timer_thread_loop")
	switch b.target.OS {
	case "windows":
		// Convert delta_ns in r13 to ms = (delta_ns + 999999) / 1000000
		b.emitX64Form("Mov", x64RAX, x64R13)
		b.emitX64Form("AddAccumulator", nanosPerMilli-1)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitX64MoveInt(x64RCX, nanosPerMilli)
		b.emitX64Form("DivideUnsigned", x64RCX) // rax = ms
		b.emitX64MoveInt(x64RDX, windowsWaitLimit)
		b.emitX64Form("Compare", x64RAX, x64RDX)
		b.emitX64Form("MoveAbove64", x64RAX, x64RDX) // if rax > limit, rax = limit
		b.emitMovX64(2, 0)
		b.emitMovRCXData(dataOffSchedTimerWake)
		b.emitPlatformImportCall("KERNEL32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Pair32("Xor32", x64RDI, x64RDI)
		b.emitMovX64(6, 13)
		b.emitPlatformImportCall("c", "dispatch_time")
		b.emitMovX64(6, 0)
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitX64Form("Mov", x64RDI, x64RAX)
		b.emitPlatformImportCall("c", "dispatch_semaphore_wait")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	default:
		// Linux futex_wait_bitset with relative timeout? No, FUTEX_WAIT_PRIVATE takes relative timespec!
		b.emitX64Form("Mov", x64RAX, x64R13)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitX64MoveInt(x64RCX, nanosPerSecond)
		b.emitX64Form("DivideUnsigned", x64RCX)
		b.emitX64Memory("Store", x64RAX, x64RSP, 0)
		b.emitX64Memory("Store", x64RDX, x64RSP, 8)
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitLeaRDXData(dataOffSchedTimerWake)
		b.emitX64Form("Mov", x64RDI, x64RDX)
		b.emitX64MoveInt(x64RSI, uint32(futexWaitPrivate))
		b.emitX64Form("Mov", x64RDX, x64RBX)
		b.emitX64Memory("Address", x64R10, x64RSP, 16) // r10 = &timespec (rsp+16 after push rdi,rsi)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI)
		b.emitX64Register("Pop", x64RDI)
	}
	b.emitJmpLabel(".timer_thread_loop")

	b.defineLabel(".timer_wait_forever")
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedTimerWake)
		b.emitX64MoveInt(x64RDX, 0xffffffff)
		b.emitPlatformImportCall("KERNEL32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitX64Form("Mov", x64RDI, x64RAX)
		b.emitX64Form("Set64", x64RSI, 0xffffffff)
		b.emitPlatformImportCall("c", "dispatch_semaphore_wait")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	default:
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitLeaRDXData(dataOffSchedTimerWake)
		b.emitX64Form("Mov", x64RDI, x64RDX)
		b.emitX64MoveInt(x64RSI, uint32(futexWaitPrivate))
		b.emitX64Form("Mov", x64RDX, x64RBX)
		b.emitX64Pair32("Xor32", x64R10, x64R10)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI)
		b.emitX64Register("Pop", x64RDI)
	}
	b.emitJmpLabel(".timer_thread_loop")

	b.defineLabel(".timer_thread_exit")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitMovDataRAX(dataOffSchedTimerThread)
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Register("Pop", x64R13, x64R12, x64RBX, x64RBP)
	b.emitX64Form("Return")
}

func (b *MachineCodeBuilder) emitX64ReleaseTimerWake() {
	if b.target.OS == "windows" {
		b.emitMovRCXData(dataOffSchedTimerWake)
		b.emitPlatformImportCall("KERNEL32.dll", "CloseHandle")
	} else if b.target.OS == "darwin" {
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitMovX64(7, 0)
		b.emitPlatformImportCall("c", "dispatch_release")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitMovDataRAX(dataOffSchedTimerWake)
}

func (b *MachineCodeBuilder) emitX64SchedShutdown() {
	b.defineLabel("__joss_sched_shutdown")
	b.emitX64Register("Push", x64RBX)
	b.emitX64Form("SubtractSmall", x64RSP, 32)
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".timer_stop")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitMovDataRAX(dataOffSchedShutdown)
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_shutdown")
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitMovX64(3, 0) // rbx = workerCount
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitX64Form("Test", x64RBX, x64RBX)
	b.emitJeLabel(".sched_shutdown_timer")
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedWorkSem)
		b.emitMovX64(2, 3) // rdx = workerCount
		b.emitX64Pair32("Xor32", x64R8, x64R8)
		b.emitPlatformImportCall("KERNEL32.dll", "ReleaseSemaphore")
	case "darwin":
		b.defineLabel(".sched_shutdown_wake_darwin")
		b.emitX64Register("Push", x64RDI)
		b.emitX64Form("SubtractSmall", x64RSP, 8)
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitX64Form("Mov", x64RDI, x64RAX)
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitX64Form("AddSmall", x64RSP, 8)
		b.emitX64Register("Pop", x64RDI)
		b.emitX64Form("Decrement", x64RBX)
		b.emitJneLabel(".sched_shutdown_wake_darwin")
	default:
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitLeaRDXData(dataOffSchedWorkSem)
		b.emitX64Form("AtomicIncrement64", x64RDX)
		b.emitX64Form("Mov", x64RDI, x64RDX)
		b.emitX64MoveInt(x64RSI, uint32(futexWakePrivate))
		b.emitX64MoveInt(x64RDX, 0x7fffffff)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI)
		b.emitX64Register("Pop", x64RDI)
	}
	b.defineLabel(".sched_shutdown_timer")
	b.emitMovRAXData(dataOffSchedTimerThread)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".sched_shutdown_wait")
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedTimerWake)
		b.emitPlatformImportCall("KERNEL32.dll", "SetEvent")
	case "darwin":
		b.emitX64Register("Push", x64RDI)
		b.emitX64Form("SubtractSmall", x64RSP, 8)
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitX64Form("Mov", x64RDI, x64RAX)
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitX64Form("AddSmall", x64RSP, 8)
		b.emitX64Register("Pop", x64RDI)
	default:
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitLeaRDXData(dataOffSchedTimerWake)
		b.emitX64Form("AtomicIncrement64", x64RDX)
		b.emitX64Form("Mov", x64RDI, x64RDX)
		b.emitX64MoveInt(x64RSI, uint32(futexWakePrivate))
		b.emitX64MoveInt(x64RDX, 1)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI)
		b.emitX64Register("Pop", x64RDI)
	}
	b.defineLabel(".sched_shutdown_wait")
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".sched_shutdown_yield")
	b.emitMovRAXData(dataOffSchedTimerThread)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".sched_shutdown_settle")
	b.defineLabel(".sched_shutdown_yield")
	if b.target.OS == "windows" {
		b.emitX64MoveInt(x64RCX, 1)
		b.emitPlatformImportCall("KERNEL32.dll", "Sleep")
	} else {
		b.emitPlatformImportCall("c", "sched_yield")
	}
	b.emitJmpLabel(".sched_shutdown_wait")
	b.defineLabel(".sched_shutdown_settle")
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".sched_timer_released")
		b.emitX64ReleaseTimerWake()
		b.defineLabel(".sched_timer_released")
	}
	if b.target.OS == "windows" {
		b.emitX64MoveInt(x64RCX, 1)
		b.emitPlatformImportCall("KERNEL32.dll", "Sleep")
	} else {
		b.emitPlatformImportCall("c", "sched_yield")
	}
	b.emitX64Form("AddSmall", x64RSP, 32)
	b.emitX64Register("Pop", x64RBX)
	b.emitX64Form("Return")
}

// =============================================================================
// AArch64 M:N Task Scheduler
// =============================================================================

func (b *ARM64Builder) emitSchedulerPrimitives() {
	b.emitARM64ContextSwitch()
	b.emitARM64TaskEntry()
	b.emitARM64WorkerLoop()
	b.emitARM64SchedEnqueueAndSpawn()
	b.emitARM64SchedParkSwitch()
	b.emitARM64SchedStackPool()
	b.emitARM64MonotonicClockAndTimers()
	if b.isJITMode {
		b.emitARM64SchedShutdown()
	}
}

// __joss_ctx_switch(x0 = old TCB or 0, x1 = new TCB)
func (b *ARM64Builder) emitARM64ContextSwitch() {
	b.defineLabel("__joss_ctx_switch")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_ctx_switch_load")
	b.emitAddImm(regX2, regSP, 0)
	b.emitStr(regX2, regX0, tcbSP)
	for i := uint32(0); i < 12; i++ {
		b.emitStr(regX19+i, regX0, tcbRegs+i*8)
	}
	for i := uint32(0); i < 8; i++ {
		off := uint32(tcbFPRegs) + i*8
		b.registers.selectForm(&b.text, "arm64.StrD", int64(8+i), int64(regX0), int64(off))
	}
	if b.target.OS == "windows" {
		b.emitLdr(regX2, regX18, 8)
		b.emitStr(regX2, regX0, tcbWinStackBase)
		b.emitLdr(regX2, regX18, 16)
		b.emitStr(regX2, regX0, tcbWinStackLimit)
	}
	b.defineLabel(".arm_ctx_switch_load")
	b.emitLdr(regX2, regX1, tcbSP)
	b.emitAddImm(regSP, regX2, 0)
	for i := uint32(0); i < 12; i++ {
		b.emitLdr(regX19+i, regX1, tcbRegs+i*8)
	}
	for i := uint32(0); i < 8; i++ {
		off := uint32(tcbFPRegs) + i*8
		b.registers.selectForm(&b.text, "arm64.LdrD", int64(8+i), int64(regX1), int64(off))
	}
	if b.target.OS == "windows" {
		b.emitLdr(regX2, regX1, tcbWinStackBase)
		b.emitStr(regX2, regX18, 8)
		b.emitLdr(regX2, regX1, tcbWinStackLimit)
		b.emitStr(regX2, regX18, 16)
	}
	b.emitRet(regX30)
}

// __joss_task_entry: entered with x19 = tcb, sp = taskStackHigh
func (b *ARM64Builder) emitARM64TaskEntry() {
	publishCompletion := usesFutureCompletion(b.prog)
	b.defineLabel("__joss_task_entry")
	b.emitProlog(32)
	if b.isJITMode {
		b.emitStr(regX19, regSP, 16)
		b.emitJITAbortBoundary(".arm_jit_worker_abort")
	}
	b.emitLdr(regX0, regX19, tcbFuture)
	b.emitCall("__joss_future_invoke")
	b.defineLabel(".arm_task_cleanup")
	if usesLinuxIOCancellation(b.target, b.prog) && hasProgramFunction(b.prog, "__joss_linux_file_ring_cleanup") {
		b.emitCall("fn___joss_linux_file_ring_cleanup")
	}
	b.emitLdr(regX1, regX19, tcbContext)
	b.emitLoadImm64(regX0, nativeRequestShared)
	b.emitStr(regX0, regX1, dataOffRequestState)
	b.emitCall("joss_req_arena_release")
	b.emitLoadImm64(regX0, 0)
	b.emitCall("__joss_thread_context_install")
	if publishCompletion {
		b.emitLdr(regX0, regX19, tcbFuture)
		b.emitCall("__joss_future_complete")
	}
	b.emitGCWorkerCountChange(".arm_task_gc_release", false)
	b.emitLoadImm64(regX0, taskStatusDone)
	b.emitStr(regX0, regX19, tcbStatus)
	b.emitLdr(regX2, regX19, tcbContext)
	b.emitLdr(regX1, regX2, dataOffSchedWorkerCtx)
	b.emitMovReg(regX0, regXZR)
	b.emitBranch("__joss_ctx_switch")

	if b.isJITMode {
		b.defineLabel(".arm_jit_worker_abort")
		b.emitLdr(regX19, regSP, 16)
		b.emitLdr(regX1, regX19, tcbFuture)
		b.emitStr(regX0, regX1, futureFailureOffset)
		b.emitBranch(".arm_task_cleanup")
	}
}

func (b *ARM64Builder) emitARM64WorkerLoop() {
	b.defineLabel("__joss_worker_loop")
	b.emitProlog(64 + nativeTCBBytes)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	b.emitAddImm(regX20, regSP, 64) // x20 = &workerCtx

	b.defineLabel(".arm_worker_loop_next")
	b.emitSchedSpinLock(dataOffSchedLock, ".arm_worker_pop")
	b.defineLabel(".arm_worker_loop_locked")
	b.emitLoadDataAddr(regX0, dataOffSchedRunHead)
	b.emitLoadDataAddr(regX1, dataOffSchedRunTail)
	b.emitCall("fn___joss_sched_queue_pop")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_worker_queue_empty")
	b.emitMovReg(regX19, regX0)
	b.emitSchedSpinUnlock(dataOffSchedLock)

	b.defineLabel(".arm_worker_run_task")
	b.emitStr(regXZR, regX19, tcbNext)
	b.emitAddImm(regX0, regX19, tcbParkedRecord)
	b.emitLdr(regX1, regX0, parkedFuture)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_worker_not_parked")
	b.emitCall("__joss_gc_unpark_worker")
	b.emitStr(regXZR, regX19, tcbParkedRecord+parkedFuture)
	b.defineLabel(".arm_worker_not_parked")
	b.emitLoadImm64(regX0, taskStatusRunning)
	b.emitStr(regX0, regX19, tcbStatus)
	b.emitLdr(regX0, regX19, tcbContext)
	b.emitStr(regX20, regX0, dataOffSchedWorkerCtx)
	b.emitCall("__joss_thread_context_install")
	b.emitMovReg(regX0, regX20)
	b.emitMovReg(regX1, regX19)
	b.emitCall("__joss_ctx_switch")

	b.emitMovReg(regX0, regXZR)
	b.emitCall("__joss_thread_context_install")
	b.emitLdr(regX0, regX19, tcbStatus)
	b.emitCmpImm(regX0, taskStatusDone)
	b.emitBranchCond(condNE, ".arm_worker_task_suspended")
	b.emitMovReg(regX0, regX19)
	b.emitCall("__joss_sched_free_stack")
	b.emitBranch(".arm_worker_loop_next")

	b.defineLabel(".arm_worker_task_suspended")
	b.emitAddImm(regX1, regX19, tcbStatus)
	b.emitLoadImm64(regX2, taskStatusParked)
	b.defineLabel(".arm_worker_xchg_status")
	b.registers.write(&b.text, "arm64.Ldaxr", regX0, regX1)        // ldaxr x0, [x1]
	b.registers.write(&b.text, "arm64.Stlxr", regX3, regX2, regX1) // stlxr w3, x2, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_xchg_status")
	b.emitCmpImm(regX0, taskStatusWoken)
	b.emitBranchCond(condEQ, ".arm_worker_run_task")
	b.emitBranch(".arm_worker_loop_next")

	b.defineLabel(".arm_worker_queue_empty")
	b.emitLoadDataAddr(regX1, dataOffSchedShutdown)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_worker_exit")
	b.emitLoadDataAddr(regX1, dataOffSchedIdleWorkers)
	b.emitLdr(regX2, regX1, 0)
	b.emitAddImm(regX2, regX2, 1)
	b.emitStr(regX2, regX1, 0)
	if b.target.OS != "windows" && b.target.OS != "darwin" {
		b.emitLoadDataAddr(regX3, dataOffSchedWorkSem)
		b.emitLdr(regX21, regX3, 0)
	}
	b.emitSchedSpinUnlock(dataOffSchedLock)
	switch b.target.OS {
	case "windows":
		b.emitLoadDataAddr(regX1, dataOffSchedWorkSem)
		b.emitLdr(regX0, regX1, 0)
		b.emitLoadImm64(regX1, 0xFFFFFFFF)
		b.emitDynamicImportCall("KERNEL32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitLoadDataAddr(regX1, dataOffSchedWorkSem)
		b.emitLdr(regX0, regX1, 0)
		b.emitLoadImm64(regX1, ^uint64(0))
		b.emitDynamicImportCall("c", "dispatch_semaphore_wait")
	default:
		b.emitLoadDataAddr(regX0, dataOffSchedWorkSem)
		b.emitLoadImm64(regX1, futexWaitPrivate)
		b.emitMovReg(regX2, regX21)
		b.emitMovReg(regX3, regXZR)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
		b.emitSchedSpinLock(dataOffSchedLock, ".arm_worker_leave_idle")
		b.emitLoadDataAddr(regX1, dataOffSchedIdleWorkers)
		b.emitLdr(regX2, regX1, 0)
		b.emitSubImm(regX2, regX2, 1)
		b.emitStr(regX2, regX1, 0)
	}
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitBranch(".arm_worker_loop_next")
	} else {
		b.emitBranch(".arm_worker_loop_locked")
	}

	b.defineLabel(".arm_worker_exit")
	b.emitLoadDataAddr(regX1, dataOffSchedWorkerCount)
	b.emitLdr(regX2, regX1, 0)
	b.emitSubImm(regX2, regX2, 1)
	b.emitStr(regX2, regX1, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitMovReg(regX0, regXZR)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.emitEpilog(64 + nativeTCBBytes)
}

func (b *ARM64Builder) emitARM64SchedEnqueueAndSpawn() {
	// __joss_sched_enqueue(x0 = tcb)
	b.defineLabel("__joss_sched_enqueue")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0)
	b.emitStr(regXZR, regX19, tcbNext)
	b.emitLoadImm64(regX0, taskStatusRunnable)
	b.emitStr(regX0, regX19, tcbStatus)
	b.emitCall("joss_native_worker_capacity") // outside the queue lock
	b.emitMovReg(regX20, regX0)
	b.emitSchedSpinLock(dataOffSchedLock, ".arm_sched_enq")
	b.emitLoadDataAddr(regX0, dataOffSchedRunHead)
	b.emitLoadDataAddr(regX1, dataOffSchedRunTail)
	b.emitMovReg(regX2, regX19)
	b.emitCall("fn___joss_sched_queue_push")

	b.emitLoadDataAddr(regX0, dataOffSchedIdleWorkers)
	b.emitLdr(regX0, regX0, 0)
	b.emitLoadDataAddr(regX1, dataOffSchedWorkerCount)
	b.emitLdr(regX1, regX1, 0)
	b.emitMovReg(regX2, regX20)
	b.emitCall("fn___joss_sched_worker_action")
	b.emitCmpImm(regX0, schedulerWakeWorker)
	b.emitBranchCond(condEQ, ".arm_sched_enq_wake")
	b.emitCmpImm(regX0, schedulerStartWorker)
	b.emitBranchCond(condEQ, ".arm_sched_enq_spawn")
	b.emitBranch(".arm_sched_enq_full")
	b.defineLabel(".arm_sched_enq_wake")
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitLoadDataAddr(regX1, dataOffSchedIdleWorkers)
		b.emitLdr(regX2, regX1, 0)
		b.emitSubImm(regX2, regX2, 1)
		b.emitStr(regX2, regX1, 0)
	}
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitCall("__joss_sched_wake_one")
	b.emitBranch(".arm_sched_enq_ok")

	b.defineLabel(".arm_sched_enq_spawn")
	b.emitLoadDataAddr(regX1, dataOffSchedWorkerCount)
	b.emitLdr(regX2, regX1, 0)
	b.emitAddImm(regX2, regX2, 1)
	b.emitStr(regX2, regX1, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitCall("__joss_sched_start_worker")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_sched_enq_ok")
	b.emitSchedSpinLock(dataOffSchedLock, ".arm_sched_spawn_fail")
	b.emitLoadDataAddr(regX1, dataOffSchedWorkerCount)
	b.emitLdr(regX2, regX1, 0)
	b.emitSubImm(regX2, regX2, 1)
	b.emitStr(regX2, regX1, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_sched_enq_ok")
	b.emitMovReg(regX0, regXZR)
	b.emitBranch(".arm_sched_enq_return")

	b.defineLabel(".arm_sched_enq_full")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.defineLabel(".arm_sched_enq_ok")
	b.emitLoadImm64(regX0, 1)
	b.defineLabel(".arm_sched_enq_return")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)

	// __joss_sched_wake_one()
	b.defineLabel("__joss_sched_wake_one")
	b.emitProlog(16)
	switch b.target.OS {
	case "windows":
		b.emitLoadDataAddr(regX1, dataOffSchedWorkSem)
		b.emitLdr(regX0, regX1, 0)
		b.emitLoadImm64(regX1, 1)
		b.emitMovReg(regX2, regXZR)
		b.emitDynamicImportCall("KERNEL32.dll", "ReleaseSemaphore")
	case "darwin":
		b.emitLoadDataAddr(regX1, dataOffSchedWorkSem)
		b.emitLdr(regX0, regX1, 0)
		b.emitDynamicImportCall("c", "dispatch_semaphore_signal")
	default:
		b.emitAtomicCountChange(dataOffSchedWorkSem, ".arm_sched_wake_seq", true)
		b.emitLoadDataAddr(regX0, dataOffSchedWorkSem)
		b.emitLoadImm64(regX1, futexWakePrivate)
		b.emitLoadImm64(regX2, 1)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
	}
	b.emitEpilog(16)

	// __joss_sched_start_worker() -> x0 = 1 on success, 0 on failure
	b.defineLabel("__joss_sched_start_worker")
	b.emitProlog(32)
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitLoadDataAddr(regX1, dataOffSchedWorkSem)
		b.emitLdr(regX0, regX1, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_sched_sem_ready")
		b.emitSchedSpinLock(dataOffSchedLock, ".arm_sched_sem_init")
		b.emitLoadDataAddr(regX1, dataOffSchedWorkSem)
		b.emitLdr(regX0, regX1, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_sched_sem_unlock")
		if b.target.OS == "windows" {
			b.emitMovReg(regX0, regXZR)
			b.emitMovReg(regX1, regXZR)
			b.emitLoadImm64(regX2, 0x7FFFFFFF)
			b.emitMovReg(regX3, regXZR)
			b.emitDynamicImportCall("KERNEL32.dll", "CreateSemaphoreW")
		} else {
			b.emitMovReg(regX0, regXZR)
			b.emitDynamicImportCall("c", "dispatch_semaphore_create")
		}
		b.emitLoadDataAddr(regX1, dataOffSchedWorkSem)
		b.emitStr(regX0, regX1, 0)
		b.defineLabel(".arm_sched_sem_unlock")
		b.emitSchedSpinUnlock(dataOffSchedLock)
		b.defineLabel(".arm_sched_sem_ready")
	}
	if b.target.OS == "windows" {
		b.emitMovReg(regX0, regXZR)
		b.emitMovReg(regX1, regXZR)
		b.emitLoadCodeAddr(regX2, "__joss_worker_loop")
		b.emitMovReg(regX3, regXZR)
		b.emitMovReg(regX4, regXZR)
		b.emitMovReg(regX5, regXZR)
		b.emitDynamicImportCall("KERNEL32.dll", "CreateThread")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_sched_worker_fail")
		b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
	} else {
		b.emitAddImm(regX0, regSP, 16)
		b.emitMovReg(regX1, regXZR)
		b.emitLoadCodeAddr(regX2, "__joss_worker_loop")
		b.emitMovReg(regX3, regXZR)
		b.emitDynamicImportCall("c", "pthread_create")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_sched_worker_fail")
		b.emitLdr(regX0, regSP, 16)
		b.emitDynamicImportCall("c", "pthread_detach")
	}
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(32)
	b.defineLabel(".arm_sched_worker_fail")
	b.emitMovReg(regX0, regXZR)
	b.emitEpilog(32)

	// __joss_sched_spawn(x0 = taskBox) -> x0 = 1 on success, 0 on failure
	b.defineLabel("__joss_sched_spawn")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0)
	b.emitCall("__joss_sched_alloc_stack")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_sched_spawn_oom")
	b.emitMovReg(regX20, regX0)
	b.emitStr(regX19, regX20, tcbFuture)
	b.emitLdr(regX1, regX20, tcbContext)
	for _, offset := range nativeThreadZeroOffsets {
		b.emitStr(regXZR, regX1, offset)
	}
	b.emitStr(regX20, regX1, dataOffStackBottom)
	b.emitStr(regX19, regX1, dataOffGCWorkerFuture)
	b.emitStr(regX20, regX1, dataOffSchedCurrentTask)
	b.emitStr(regX20, regX20, tcbSP)
	b.emitStr(regX20, regX20, tcbRegs) // x19 = tcb
	b.emitLoadCodeAddr(regX2, "__joss_task_entry")
	b.emitStr(regX2, regX20, tcbRegs+11*8) // x30 (lr) = __joss_task_entry
	b.emitStr(regXZR, regX20, tcbParkedRecord+parkedFuture)
	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_sched_enqueue")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_sched_spawn_done")
	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_sched_free_stack")
	b.defineLabel(".arm_sched_spawn_oom")
	b.emitMovReg(regX0, regXZR)
	b.defineLabel(".arm_sched_spawn_done")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)
}

// __joss_sched_park_switch(x0 = tcb)
func (b *ARM64Builder) emitARM64SchedParkSwitch() {
	b.defineLabel("__joss_sched_park_switch")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0)
	b.emitLdr(regX1, regX19, tcbContext)
	b.emitLdr(regX2, regX1, dataOffActiveArena)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_sched_park_switch_go")
	b.emitLdr(regX2, regX1, dataOffRequestState)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_sched_park_switch_go")
	b.emitLdr(regX2, regX19, tcbFuture)
	b.emitStr(regX2, regX19, tcbParkedRecord+parkedFuture)
	b.emitAddImm(regX2, regSP, 0)
	b.emitStr(regX2, regX19, tcbParkedRecord+parkedStackLow)
	b.emitStr(regX19, regX19, tcbParkedRecord+parkedStackHigh)
	b.emitLdr(regX2, regX1, dataOffExceptionVal)
	b.emitStr(regX2, regX19, tcbParkedRecord+parkedException)
	b.emitAddImm(regX2, regX1, dataOffTaskRoots)
	b.emitStr(regX2, regX19, tcbParkedRecord+parkedRootsLow)
	b.emitAddImm(regX2, regX1, dataOffTaskRootsEnd)
	b.emitStr(regX2, regX19, tcbParkedRecord+parkedRootsHigh)
	b.emitGCParkedLock(".arm_sched_park_gc")
	b.emitAddImm(regX0, regX19, tcbParkedRecord)
	b.emitLoadDataAddr(regX1, dataOffGCParkedHead)
	b.emitLdr(regX2, regX1, 0)
	b.emitStr(regX2, regX0, parkedNext)
	b.emitStr(regX0, regX1, 0)
	b.emitAtomicCountChange(dataOffGCParkedCount, ".arm_sched_park_cnt", true)
	b.emitGCParkedUnlock()
	b.defineLabel(".arm_sched_park_switch_go")
	b.emitMovReg(regX0, regX19)
	b.emitLdr(regX2, regX19, tcbContext)
	b.emitLdr(regX1, regX2, dataOffSchedWorkerCtx)
	b.emitCall("__joss_ctx_switch")
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
}

func (b *ARM64Builder) emitARM64SchedStackPool() {
	b.defineLabel("__joss_sched_alloc_stack")
	b.emitProlog(16)
	b.emitSchedSpinLock(dataOffSchedLock, ".arm_sched_stack_pop")
	b.emitLoadDataAddr(regX1, dataOffSchedFreeStacks)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_sched_stack_miss")
	b.emitLdr(regX2, regX0, tcbNext)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadDataAddr(regX3, dataOffSchedFreeStackCount)
	b.emitLdr(regX4, regX3, 0)
	b.emitSubImm(regX4, regX4, 1)
	b.emitStr(regX4, regX3, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitStr(regXZR, regX0, tcbNext)
	b.emitEpilog(16)
	b.defineLabel(".arm_sched_stack_miss")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitLoadImm64(regX0, nativeTaskStackSize)
	b.emitCall("__joss_os_alloc_pages")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_sched_stack_fail")
	b.emitMovReg(regX1, regX0)
	b.emitLoadImm64(regX2, nativeTaskStackSize-nativeThreadContextBytes-nativeTCBBytes)
	b.emitAdd(regX0, regX1, regX2)
	b.emitLoadImm64(regX2, nativeTCBBytes)
	b.emitAdd(regX3, regX0, regX2)
	b.emitStr(regX3, regX0, tcbContext)
	b.emitStr(regX1, regX0, tcbStackBase)
	b.emitLoadImm64(regX2, nativeTaskStackSize)
	b.emitStr(regX2, regX0, tcbStackSize)
	if b.target.OS == "windows" {
		b.emitStr(regX1, regX0, tcbWinStackLimit)
		b.emitAdd(regX3, regX1, regX2)
		b.emitStr(regX3, regX0, tcbWinStackBase)
	}
	b.defineLabel(".arm_sched_stack_fail")
	b.emitEpilog(16)

	b.defineLabel("__joss_sched_free_stack")
	b.emitProlog(16)
	b.emitSchedSpinLock(dataOffSchedLock, ".arm_sched_stack_push")
	b.emitLoadDataAddr(regX1, dataOffSchedFreeStackCount)
	b.emitLdr(regX2, regX1, 0)
	b.emitCmpImm(regX2, maxPooledTaskStacks)
	b.emitBranchCond(condGE, ".arm_sched_stack_full")
	b.emitAddImm(regX2, regX2, 1)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadDataAddr(regX3, dataOffSchedFreeStacks)
	b.emitLdr(regX4, regX3, 0)
	b.emitStr(regX4, regX0, tcbNext)
	b.emitStr(regX0, regX3, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitEpilog(16)
	b.defineLabel(".arm_sched_stack_full")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitLdr(regX1, regX0, tcbStackSize)
	b.emitLdr(regX0, regX0, tcbStackBase)
	b.emitCall("__joss_os_free_pages")
	b.emitEpilog(16)
}

func (b *ARM64Builder) emitARM64MonotonicClock(label string) {
	b.defineLabel(label)
	b.emitProlog(32)
	switch b.target.OS {
	case "windows":
		b.emitLoadDataAddr(regX1, dataOffWinQPCFreq)
		b.emitLdr(regX0, regX1, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_win_qpc_ready")
		b.emitAddImm(regX0, regSP, 16)
		b.emitDynamicImportCall("KERNEL32.dll", "QueryPerformanceFrequency")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_monotonic_clock_unavailable")
		b.emitLdr(regX0, regSP, 16)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_monotonic_clock_unavailable")
		b.emitLoadDataAddr(regX1, dataOffWinQPCFreq)
		b.emitStr(regX0, regX1, 0)
		b.defineLabel(".arm_win_qpc_ready")
		b.emitAddImm(regX0, regSP, 24)
		b.emitDynamicImportCall("KERNEL32.dll", "QueryPerformanceCounter")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_monotonic_clock_unavailable")
		b.emitLdr(regX0, regSP, 24)
		b.emitLoadDataAddr(regX1, dataOffWinQPCFreq)
		b.emitLdr(regX1, regX1, 0)
		b.emitUDiv(regX2, regX0, regX1) // sec
		b.emitMul(regX3, regX2, regX1)
		b.emitSub(regX3, regX0, regX3) // rem
		b.emitLoadImm64(regX4, nanosPerSecond)
		b.emitMul(regX2, regX2, regX4)
		b.emitMul(regX3, regX3, regX4)
		b.emitUDiv(regX3, regX3, regX1)
		b.emitAdd(regX0, regX2, regX3)
	case "darwin":
		b.emitLoadImm64(regX0, 6)
		b.emitAddImm(regX1, regSP, 16)
		b.emitDynamicImportCall("c", "clock_gettime")
		b.emitLdr(regX0, regSP, 16)
		b.emitLoadImm64(regX1, nanosPerSecond)
		b.emitMul(regX0, regX0, regX1)
		b.emitLdr(regX1, regSP, 24)
		b.emitAdd(regX0, regX0, regX1)
	default:
		b.emitLoadImm64(regX0, clockMonotonic)
		b.emitAddImm(regX1, regSP, 16)
		b.emitLoadImm64(regX8, 113)
		b.emitSyscall()
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_monotonic_clock_unavailable")
		b.emitLdr(regX0, regSP, 16)
		b.emitLoadImm64(regX1, nanosPerSecond)
		b.emitMul(regX0, regX0, regX1)
		b.emitLdr(regX1, regSP, 24)
		b.emitAdd(regX0, regX0, regX1)
	}
	if b.target.OS != "darwin" {
		b.emitBranch(".arm_monotonic_clock_done")
		b.defineLabel(".arm_monotonic_clock_unavailable")
		b.emitMovReg(regX0, regXZR)
		b.defineLabel(".arm_monotonic_clock_done")
	}
	b.emitEpilog(32)
}

func (b *ARM64Builder) emitARM64MonotonicClockAndTimers() {
	if _, clockEmitted := b.labels[gcClockLabel]; b.target.OS != "darwin" && clockEmitted {
		b.labels["__joss_monotonic_ns"] = b.labels[gcClockLabel]
	} else {
		b.emitARM64MonotonicClock("__joss_monotonic_ns")
	}
	if !b.hasRelocTarget("fn_sleep", "fn_usleep") {
		return
	}
	// __joss_timer_enqueue(x0 = ev, x1 = ns)
	b.defineLabel("__joss_timer_enqueue")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0)
	b.emitMovReg(regX20, regX1)
	b.emitCall("__joss_monotonic_ns")
	b.registers.write(&b.text, "arm64.Adds", regX0, regX0, regX20) // adds x0, x0, x20
	b.emitBranchCond(condVC, ".arm_timer_enq_no_ovf")
	b.emitLoadImm64(regX0, math.MaxInt64)
	b.defineLabel(".arm_timer_enq_no_ovf")
	b.emitStr(regX0, regX19, evTimerDeadline)
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".arm_timer_init")
	b.emitLoadDataAddr(regX1, dataOffSchedShutdown)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_timer_init_failed")
	b.emitLoadDataAddr(regX1, dataOffSchedTimerThread)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_timer_thread_running")
	if b.target.OS == "windows" {
		b.emitMovReg(regX0, regXZR)
		b.emitMovReg(regX1, regXZR)
		b.emitMovReg(regX2, regXZR)
		b.emitMovReg(regX3, regXZR)
		b.emitDynamicImportCall("KERNEL32.dll", "CreateEventW")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_timer_init_failed")
		b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
		b.emitStr(regX0, regX1, 0)
		b.emitMovReg(regX0, regXZR)
		b.emitMovReg(regX1, regXZR)
		b.emitLoadCodeAddr(regX2, "__joss_timer_thread")
		b.emitMovReg(regX3, regXZR)
		b.emitMovReg(regX4, regXZR)
		b.emitMovReg(regX5, regXZR)
		b.emitDynamicImportCall("KERNEL32.dll", "CreateThread")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_timer_thread_failed")
		b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
	} else {
		if b.target.OS == "darwin" {
			b.emitMovReg(regX0, regXZR)
			b.emitDynamicImportCall("c", "dispatch_semaphore_create")
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condEQ, ".arm_timer_init_failed")
			b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
			b.emitStr(regX0, regX1, 0)
		}
		b.emitAddImm(regX0, regSP, 32)
		b.emitMovReg(regX1, regXZR)
		b.emitLoadCodeAddr(regX2, "__joss_timer_thread")
		b.emitMovReg(regX3, regXZR)
		b.emitDynamicImportCall("c", "pthread_create")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_timer_thread_failed")
		b.emitLdr(regX0, regSP, 32)
		b.emitDynamicImportCall("c", "pthread_detach")
	}
	b.emitLoadDataAddr(regX1, dataOffSchedTimerThread)
	b.emitLoadImm64(regX0, 1)
	b.emitStr(regX0, regX1, 0)
	b.defineLabel(".arm_timer_thread_running")
	b.emitMovReg(regX0, regX19)
	b.emitLoadDataAddr(regX1, dataOffSchedTimerHead)
	b.emitCall("fn___joss_timer_insert")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_timer_enq_unlock")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	switch b.target.OS {
	case "windows":
		b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX1, 0)
		b.emitDynamicImportCall("KERNEL32.dll", "SetEvent")
	case "darwin":
		b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX1, 0)
		b.emitDynamicImportCall("c", "dispatch_semaphore_signal")
	default:
		b.emitAtomicCountChange(dataOffSchedTimerWake, ".arm_timer_wake_seq", true)
		b.emitLoadDataAddr(regX0, dataOffSchedTimerWake)
		b.emitLoadImm64(regX1, futexWakePrivate)
		b.emitLoadImm64(regX2, 1)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
	}
	b.emitBranch(".arm_timer_enq_ok")
	b.defineLabel(".arm_timer_enq_unlock")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.defineLabel(".arm_timer_enq_ok")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(48)

	b.defineLabel(".arm_timer_thread_failed")
	b.emitARM64ReleaseTimerWake()
	b.defineLabel(".arm_timer_init_failed")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitMovReg(regX0, regXZR)
	b.emitEpilog(48)

	// __joss_timer_cancel(x0 = ev)
	b.defineLabel("__joss_timer_cancel")
	b.emitProlog(16)
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".arm_timer_cancel")
	b.emitLoadDataAddr(regX1, dataOffSchedTimerHead)
	b.emitCall("fn___joss_timer_remove")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitEpilog(16)

	// __joss_timer_thread()
	b.defineLabel("__joss_timer_thread")
	b.emitProlog(64)
	b.emitStr(regX19, regSP, 32)
	b.emitStr(regX20, regSP, 40)
	b.emitStr(regX21, regSP, 48)
	b.defineLabel(".arm_timer_thread_loop")
	b.emitCall("__joss_monotonic_ns")
	b.emitMovReg(regX19, regX0)
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".arm_timer_scan")
	b.emitLoadDataAddr(regX1, dataOffSchedShutdown)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_timer_thread_exit")
	b.emitMovReg(regX20, regXZR) // x20 = earliest
	b.emitLoadDataAddr(regX1, dataOffSchedTimerHead)
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_timer_scan_done")
	b.emitLdr(regX20, regX2, evTimerDeadline)
	b.emitCmp(regX20, regX19)
	b.emitBranchCond(condGT, ".arm_timer_scan_done")
	b.emitLdr(regX4, regX2, evTimerNext)
	b.emitStr(regX4, regX1, 0)
	b.emitStr(regXZR, regX2, evTimerNext)
	// Match AMD64's timer -> scheduler lock order through the signal.
	b.emitMovReg(regX0, regX2)
	b.emitCall("joss_channel_event_signal")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitBranch(".arm_timer_thread_loop")

	b.defineLabel(".arm_timer_scan_done")
	if b.target.OS != "windows" && b.target.OS != "darwin" {
		b.emitLoadDataAddr(regX3, dataOffSchedTimerWake)
		b.emitLdr(regX21, regX3, 0)
	}
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)

	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condEQ, ".arm_timer_wait_forever")
	b.emitSub(regX20, regX20, regX19)
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condLE, ".arm_timer_thread_loop")
	switch b.target.OS {
	case "windows":
		b.emitLoadImm64(regX2, nanosPerMilli-1)
		b.emitAdd(regX0, regX20, regX2)
		b.emitLoadImm64(regX2, nanosPerMilli)
		b.emitUDiv(regX1, regX0, regX2)
		b.emitLoadImm64(regX2, windowsWaitLimit)
		b.emitCmp(regX1, regX2)
		b.registers.write(&b.text, "arm64.Csel", regX1, regX1, regX2, condLS) // csel x1, x1, x2, ls
		b.emitLoadDataAddr(regX3, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX3, 0)
		b.emitDynamicImportCall("KERNEL32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitMovReg(regX0, regXZR)
		b.emitMovReg(regX1, regX20)
		b.emitDynamicImportCall("c", "dispatch_time")
		b.emitMovReg(regX1, regX0)
		b.emitLoadDataAddr(regX3, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX3, 0)
		b.emitDynamicImportCall("c", "dispatch_semaphore_wait")
	default:
		b.emitLoadImm64(regX4, nanosPerSecond)
		b.emitUDiv(regX5, regX20, regX4)
		b.emitMul(regX4, regX5, regX4)
		b.emitSub(regX4, regX20, regX4)
		b.emitStr(regX5, regSP, 16)
		b.emitStr(regX4, regSP, 24)
		b.emitLoadDataAddr(regX0, dataOffSchedTimerWake)
		b.emitLoadImm64(regX1, futexWaitPrivate)
		b.emitMovReg(regX2, regX21)
		b.emitAddImm(regX3, regSP, 16)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
	}
	b.emitBranch(".arm_timer_thread_loop")

	b.defineLabel(".arm_timer_wait_forever")
	switch b.target.OS {
	case "windows":
		b.emitLoadDataAddr(regX3, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX3, 0)
		b.emitLoadImm64(regX1, 0xFFFFFFFF)
		b.emitDynamicImportCall("KERNEL32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitLoadDataAddr(regX3, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX3, 0)
		b.emitLoadImm64(regX1, ^uint64(0))
		b.emitDynamicImportCall("c", "dispatch_semaphore_wait")
	default:
		b.emitLoadDataAddr(regX0, dataOffSchedTimerWake)
		b.emitLoadImm64(regX1, futexWaitPrivate)
		b.emitMovReg(regX2, regX21)
		b.emitMovReg(regX3, regXZR)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
	}
	b.emitBranch(".arm_timer_thread_loop")

	b.defineLabel(".arm_timer_thread_exit")
	b.emitLoadDataAddr(regX1, dataOffSchedTimerThread)
	b.emitStr(regXZR, regX1, 0)
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitMovReg(regX0, regXZR)
	b.emitLdr(regX19, regSP, 32)
	b.emitLdr(regX20, regSP, 40)
	b.emitLdr(regX21, regSP, 48)
	b.emitEpilog(64)
}

func (b *ARM64Builder) emitARM64ReleaseTimerWake() {
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX1, 0)
		b.emitStr(regXZR, regX1, 0)
		if b.target.OS == "windows" {
			b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
		} else {
			b.emitDynamicImportCall("c", "dispatch_release")
		}
	}
}

func (b *ARM64Builder) emitARM64SchedShutdown() {
	b.defineLabel("__joss_sched_shutdown")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".arm_timer_stop")
	b.emitLoadDataAddr(regX1, dataOffSchedShutdown)
	b.emitLoadImm64(regX0, 1)
	b.emitStr(regX0, regX1, 0)
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitSchedSpinLock(dataOffSchedLock, ".arm_sched_shutdown")
	b.emitLoadDataAddr(regX1, dataOffSchedWorkerCount)
	b.emitLdr(regX19, regX1, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitCmp(regX19, regXZR)
	b.emitBranchCond(condEQ, ".arm_sched_shutdown_timer")
	switch b.target.OS {
	case "windows":
		b.emitLoadDataAddr(regX3, dataOffSchedWorkSem)
		b.emitLdr(regX0, regX3, 0)
		b.emitMovReg(regX1, regX19)
		b.emitMovReg(regX2, regXZR)
		b.emitDynamicImportCall("KERNEL32.dll", "ReleaseSemaphore")
	case "darwin":
		b.defineLabel(".arm_sched_shutdown_wake_darwin")
		b.emitLoadDataAddr(regX3, dataOffSchedWorkSem)
		b.emitLdr(regX0, regX3, 0)
		b.emitDynamicImportCall("c", "dispatch_semaphore_signal")
		b.emitSubImm(regX19, regX19, 1)
		b.emitCmp(regX19, regXZR)
		b.emitBranchCond(condNE, ".arm_sched_shutdown_wake_darwin")
	default:
		b.emitAtomicCountChange(dataOffSchedWorkSem, ".arm_sched_shutdown_seq", true)
		b.emitLoadDataAddr(regX0, dataOffSchedWorkSem)
		b.emitLoadImm64(regX1, futexWakePrivate)
		b.emitLoadImm64(regX2, 0x7FFFFFFF)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
	}
	b.defineLabel(".arm_sched_shutdown_timer")
	b.emitLoadDataAddr(regX1, dataOffSchedTimerThread)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_sched_shutdown_wait")
	switch b.target.OS {
	case "windows":
		b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX1, 0)
		b.emitDynamicImportCall("KERNEL32.dll", "SetEvent")
	case "darwin":
		b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX1, 0)
		b.emitDynamicImportCall("c", "dispatch_semaphore_signal")
	default:
		b.emitAtomicCountChange(dataOffSchedTimerWake, ".arm_sched_shutdown_tseq", true)
		b.emitLoadDataAddr(regX0, dataOffSchedTimerWake)
		b.emitLoadImm64(regX1, futexWakePrivate)
		b.emitLoadImm64(regX2, 1)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
	}
	b.defineLabel(".arm_sched_shutdown_wait")
	b.emitLoadDataAddr(regX1, dataOffSchedWorkerCount)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_sched_shutdown_yield")
	b.emitLoadDataAddr(regX1, dataOffSchedTimerThread)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_sched_shutdown_settle")
	b.defineLabel(".arm_sched_shutdown_yield")
	if b.target.OS == "windows" {
		b.emitLoadImm64(regX0, 1)
		b.emitDynamicImportCall("KERNEL32.dll", "Sleep")
	} else {
		b.emitDynamicImportCall("c", "sched_yield")
	}
	b.emitBranch(".arm_sched_shutdown_wait")
	b.defineLabel(".arm_sched_shutdown_settle")
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
		b.emitLdr(regX0, regX1, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_sched_timer_released")
		b.emitARM64ReleaseTimerWake()
		b.defineLabel(".arm_sched_timer_released")
	}
	if b.target.OS == "windows" {
		b.emitLoadImm64(regX0, 1)
		b.emitDynamicImportCall("KERNEL32.dll", "Sleep")
	} else {
		b.emitDynamicImportCall("c", "sched_yield")
	}
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
}
