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
	dataOffSchedTimerEarliest  uint32 = 0x00D0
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
	b.emitBytes(0xB8, 1, 0, 0, 0, 0x87, 0x02, 0x85, 0xC0) // mov eax,1; xchg [rdx],eax; test eax,eax
	b.emitJeLabel(label + "_locked")
	b.emitBytes(0xF3, 0x90) // pause
	b.emitJmpLabel(label + "_lock")
	b.defineLabel(label + "_locked")
}

func (b *MachineCodeBuilder) emitSchedSpinUnlock(lockOff uint32) {
	b.emitLeaRDXData(lockOff)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0) // mov dword ptr [rdx], 0
}

func (b *ARM64Builder) emitSchedSpinLock(lockOff uint32, label string) {
	b.emitLoadDataAddr(regX8, lockOff)
	b.emitLoadImm64(regX9, 1)
	b.defineLabel(label + "_lock")
	b.emitInst(0x885FFD0A) // ldaxr w10, [x8]
	b.emitCmp(regX10, regXZR)
	b.emitBranchCond(condNE, label+"_contended")
	b.emitInst(0x880A7D09) // stxr w10, w9, [x8]
	b.emitCmp(regX10, regXZR)
	b.emitBranchCond(condEQ, label+"_locked")
	b.defineLabel(label + "_contended")
	b.emitInst(0xD503203F) // yield
	b.emitBranch(label + "_lock")
	b.defineLabel(label + "_locked")
}

func (b *ARM64Builder) emitSchedSpinUnlock(lockOff uint32) {
	b.emitLoadDataAddr(regX8, lockOff)
	b.emitInst(0x889FFD1F) // stlr wzr, [x8]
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
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".ctx_switch_load")
	b.emitBytes(0x48, 0x89, 0x61, tcbSP) // mov [rcx+tcbSP], rsp
	regs := []byte{3, 5, 7, 6, 12, 13, 14, 15}
	for i, reg := range regs {
		rex := byte(0x48)
		if reg >= 8 {
			rex = 0x4C
		}
		b.emitBytes(rex, 0x89, 0x41|((reg&7)<<3), byte(tcbRegs+i*8))
	}
	if b.target.OS == "windows" {
		for xmm := 0; xmm < 10; xmm++ {
			reg := 6 + xmm
			b.emitBytes(0xF3)
			if reg >= 8 {
				b.emitBytes(0x44)
			}
			b.emitBytes(0x0F, 0x7F, 0x81|byte((reg&7)<<3))
			b.emitU32(uint32(tcbFPRegs + xmm*16))
		}
		b.emitBytes(0x65, 0x48, 0x8B, 0x04, 0x25, 0x08, 0x00, 0x00, 0x00) // mov rax, gs:[0x08]
		b.emitBytes(0x48, 0x89, 0x81)
		b.emitU32(tcbWinStackBase)
		b.emitBytes(0x65, 0x48, 0x8B, 0x04, 0x25, 0x10, 0x00, 0x00, 0x00) // mov rax, gs:[0x10]
		b.emitBytes(0x48, 0x89, 0x81)
		b.emitU32(tcbWinStackLimit)
	}
	b.defineLabel(".ctx_switch_load")
	b.emitBytes(0x48, 0x8B, 0x62, tcbSP) // mov rsp, [rdx+tcbSP]
	for i, reg := range regs {
		rex := byte(0x48)
		if reg >= 8 {
			rex = 0x4C
		}
		b.emitBytes(rex, 0x8B, 0x42|((reg&7)<<3), byte(tcbRegs+i*8))
	}
	if b.target.OS == "windows" {
		for xmm := 0; xmm < 10; xmm++ {
			reg := 6 + xmm
			b.emitBytes(0xF3)
			if reg >= 8 {
				b.emitBytes(0x44)
			}
			b.emitBytes(0x0F, 0x6F, 0x82|byte((reg&7)<<3))
			b.emitU32(uint32(tcbFPRegs + xmm*16))
		}
		b.emitBytes(0x48, 0x8B, 0x82)
		b.emitU32(tcbWinStackBase)
		b.emitBytes(0x65, 0x48, 0x89, 0x04, 0x25, 0x08, 0x00, 0x00, 0x00) // mov gs:[0x08], rax
		b.emitBytes(0x48, 0x8B, 0x82)
		b.emitU32(tcbWinStackLimit)
		b.emitBytes(0x65, 0x48, 0x89, 0x04, 0x25, 0x10, 0x00, 0x00, 0x00) // mov gs:[0x10], rax
	}
	b.emitBytes(0xC3)
}

// __joss_task_entry: entered with rbx = tcb, rsp = taskStackHigh - 8
func (b *MachineCodeBuilder) emitX64TaskEntry() {
	publishCompletion := usesFutureCompletion(b.prog)
	b.defineLabel("__joss_task_entry")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
	b.emitBytes(0x48, 0x83, 0xEC, 48)   // sub rsp, 48 (shadow space + tcb save)
	if b.isJITMode {
		b.emitBytes(0x48, 0x89, 0x5C, 0x24, 32) // mov [rsp+32], rbx
		b.emitJITAbortBoundary(".jit_worker_abort")
	}
	b.emitBytes(0x48, 0x8B, 0x4B, tcbFuture) // mov rcx, [rbx+tcbFuture]
	b.emitCallLabel("__joss_future_invoke")
	b.defineLabel(".task_cleanup")
	if usesLinuxIOCancellation(b.target, b.prog) && hasProgramFunction(b.prog, "__joss_linux_file_ring_cleanup") {
		b.emitCallLabel("fn___joss_linux_file_ring_cleanup")
	}
	b.emitBytes(0x48, 0x8B, 0x43, tcbContext) // mov rax, [rbx+tcbContext]
	b.emitBytes(0x48, 0xC7, 0x80)             // mov qword ptr [rax+dataOffRequestState], nativeRequestShared
	b.emitU32(dataOffRequestState)
	b.emitU32(nativeRequestShared)
	b.emitCallLabel("joss_req_arena_release")
	b.emitBytes(0x31, 0xC9) // xor ecx, ecx
	b.emitCallLabel("__joss_thread_context_install")
	if publishCompletion {
		b.emitBytes(0x48, 0x8B, 0x4B, tcbFuture) // mov rcx, [rbx+tcbFuture]
		b.emitCallLabel("__joss_future_complete")
	}
	b.emitLeaRDXData(dataOffGCActiveThreads)
	b.emitBytes(0xF0, 0x48, 0xFF, 0x0A) // lock dec qword ptr [rdx]
	b.emitBytes(0x48, 0xC7, 0x43, tcbStatus)
	b.emitU32(taskStatusDone)
	b.emitBytes(0x48, 0x8B, 0x43, tcbContext) // mov rax, [rbx+tcbContext]
	b.emitBytes(0x48, 0x8B, 0x90)             // mov rdx, [rax+dataOffSchedWorkerCtx]
	b.emitU32(dataOffSchedWorkerCtx)
	b.emitBytes(0x31, 0xC9) // xor ecx, ecx
	b.emitJmpLabel("__joss_ctx_switch")

	if b.isJITMode {
		b.defineLabel(".jit_worker_abort")
		b.emitBytes(0x48, 0x8D, 0x65, 0xD0) // lea rsp, [rbp-48]
		b.emitBytes(0x48, 0x8B, 0x5C, 0x24, 32)
		b.emitBytes(0x48, 0x8B, 0x4B, tcbFuture)
		b.emitBytes(0x48, 0xC7, 0x41, futureFailureOffset, 1, 0, 0, 0)
		b.emitJmpLabel(".task_cleanup")
	}
}

// __joss_worker_loop(rcx/rdi = unused) -> 0
func (b *MachineCodeBuilder) emitX64WorkerLoop() {
	b.defineLabel("__joss_worker_loop")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x41, 0x54)       // push rbx; push r12
	if b.isJITMode {
		b.emitBytes(0x56, 0x57, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57)
	}
	// Align stack and reserve space for WorkerContext (nativeTCBBytes) + 64B shadow/locals
	b.emitBytes(0x48, 0x83, 0xE4, 0xF0) // and rsp, -16
	b.emitBytes(0x48, 0x81, 0xEC)
	b.emitU32(64 + nativeTCBBytes)
	b.emitBytes(0x4C, 0x8D, 0x64, 0x24, 64) // r12 = &workerCtx

	b.defineLabel(".worker_loop_next")
	b.emitSchedSpinLock(dataOffSchedLock, ".worker_pop")
	b.defineLabel(".worker_loop_locked")
	if hasProgramFunction(b.prog, "__joss_sched_queue_pop") {
		b.emitLeaRDXData(dataOffSchedRunHead)
		b.emitMovX64(1, 2)
		b.emitLeaRDXData(dataOffSchedRunTail)
		b.emitCallLabel("fn___joss_sched_queue_pop")
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".worker_queue_empty")
		b.emitMovX64(3, 0)
	} else {
		b.emitMovRAXData(dataOffSchedRunHead)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".worker_queue_empty")
		b.emitBytes(0x48, 0x89, 0xC3)         // rbx = tcb
		b.emitBytes(0x48, 0x8B, 0x13)         // rdx = tcb->next
		b.emitMovDataRDX(dataOffSchedRunHead) // head = tcb->next
		b.emitBytes(0x48, 0x85, 0xD2)
		b.emitJneLabel(".worker_pop_unlock")
		b.emitMovDataRDX(dataOffSchedRunTail) // tail = 0
		b.defineLabel(".worker_pop_unlock")
	}
	b.emitSchedSpinUnlock(dataOffSchedLock)

	// Run task in rbx
	b.defineLabel(".worker_run_task")
	b.emitBytes(0x48, 0xC7, 0x03, 0, 0, 0, 0) // tcb->next = 0
	// Unpark from GC parked list if parkedFuture != 0
	b.emitBytes(0x48, 0x8D, 0x8B)
	b.emitU32(tcbParkedRecord)
	b.emitBytes(0x48, 0x83, 0x79, parkedFuture, 0)
	b.emitJeLabel(".worker_not_parked")
	b.emitCallLabel("__joss_gc_unpark_worker")
	b.emitBytes(0x48, 0xC7, 0x83)
	b.emitU32(tcbParkedRecord + parkedFuture)
	b.emitU32(0)
	b.defineLabel(".worker_not_parked")
	b.emitBytes(0x48, 0xC7, 0x43, tcbStatus)
	b.emitU32(taskStatusRunning)
	b.emitBytes(0x48, 0x8B, 0x4B, tcbContext) // rcx = tcb->context
	b.emitBytes(0x4C, 0x89, 0xA1)             // mov [rcx+dataOffSchedWorkerCtx], r12
	b.emitU32(dataOffSchedWorkerCtx)
	b.emitCallLabel("__joss_thread_context_install")
	b.emitMovX64(1, 12) // rcx = &workerCtx
	b.emitMovX64(2, 3)  // rdx = tcb
	b.emitCallLabel("__joss_ctx_switch")

	// Back on worker OS stack after task yielded or finished!
	b.emitBytes(0x31, 0xC9)
	b.emitCallLabel("__joss_thread_context_install")
	b.emitBytes(0x48, 0x83, 0x7B, tcbStatus, taskStatusDone)
	b.emitJneLabel(".worker_task_suspended")
	b.emitMovX64(1, 3) // rcx = tcb
	b.emitCallLabel("__joss_sched_free_stack")
	b.emitJmpLabel(".worker_loop_next")

	b.defineLabel(".worker_task_suspended")
	// Atomically transition tcbStatus -> TASK_PARKED; if it was already TASK_WOKEN, resume immediately!
	b.emitBytes(0xB8, taskStatusParked, 0, 0, 0)
	b.emitBytes(0x48, 0x87, 0x43, tcbStatus) // xchg [rbx+tcbStatus], rax
	b.emitBytes(0x48, 0x83, 0xF8, taskStatusWoken)
	b.emitJeLabel(".worker_run_task")
	b.emitJmpLabel(".worker_loop_next")

	b.defineLabel(".worker_queue_empty")
	b.emitMovRAXData(dataOffSchedShutdown)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".worker_exit")
	b.emitLeaRDXData(dataOffSchedIdleWorkers)
	b.emitBytes(0x48, 0xFF, 0x02) // idleWorkers++ (under schedLock)
	if b.target.OS != "windows" && b.target.OS != "darwin" {
		b.emitMovRAXData(dataOffSchedWorkSem) // rax = current futex seq
		b.emitBytes(0x48, 0x89, 0xC3)         // rbx = seq
	}
	b.emitSchedSpinUnlock(dataOffSchedLock)
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedWorkSem)
		b.emitBytes(0xBA, 0xFF, 0xFF, 0xFF, 0xFF) // INFINITE
		b.emitPlatformImportCall("KERNEL32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitBytes(0x57, 0x56)
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitBytes(0x48, 0x89, 0xC7, 0x48, 0xC7, 0xC6, 0xFF, 0xFF, 0xFF, 0xFF)
		b.emitPlatformImportCall("c", "dispatch_semaphore_wait")
		b.emitBytes(0x5E, 0x5F)
	default:
		b.emitBytes(0x57, 0x56)
		b.emitLeaRDXData(dataOffSchedWorkSem)
		b.emitBytes(0x48, 0x89, 0xD7, 0xBE, futexWaitPrivate, 0, 0, 0)
		b.emitBytes(0x48, 0x89, 0xDA, 0x45, 0x31, 0xD2, 0xB8, 202, 0, 0, 0, 0x0F, 0x05)
		b.emitBytes(0x5E, 0x5F)
	}
	// Linux futex waits can return before a wake consumes a waiter, including
	// when the sequence changed just before entering the kernel. The worker
	// owns its idle count on that path.
	if b.target.OS != "windows" && b.target.OS != "darwin" {
		b.emitSchedSpinLock(dataOffSchedLock, ".worker_leave_idle")
		b.emitLeaRDXData(dataOffSchedIdleWorkers)
		b.emitBytes(0x48, 0xFF, 0x0A)
		b.emitJmpLabel(".worker_loop_locked")
	} else {
		b.emitJmpLabel(".worker_loop_next")
	}

	b.defineLabel(".worker_exit")
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitBytes(0x48, 0xFF, 0xC8)
	b.emitMovDataRAX(dataOffSchedWorkerCount)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitBytes(0x31, 0xC0) // xor eax, eax
	if b.isJITMode {
		b.emitBytes(0x48, 0x8D, 0x65, 0xC8) // lea rsp, [rbp-56]
		b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x5F, 0x5E)
	} else {
		b.emitBytes(0x48, 0x8D, 0x65, 0xF0) // lea rsp, [rbp-16]
	}
	b.emitBytes(0x41, 0x5C, 0x5B, 0x5D, 0xC3)
}

// __joss_sched_enqueue(rcx = tcb)
func (b *MachineCodeBuilder) emitX64SchedEnqueueAndSpawn() {
	b.defineLabel("__joss_sched_enqueue")
	b.emitBytes(0x53, 0x41, 0x54, 0x48, 0x83, 0xEC, 40)
	b.emitMovX64(3, 1) // rbx = tcb
	b.emitBytes(0x48, 0xC7, 0x03, 0, 0, 0, 0)
	b.emitBytes(0x48, 0xC7, 0x43, tcbStatus)
	b.emitU32(taskStatusRunnable)
	b.emitCallLabel("joss_native_worker_capacity") // outside the queue lock
	b.emitMovX64(12, 0)
	b.emitMovX64(1, 3)
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_enq")
	if hasProgramFunction(b.prog, "__joss_sched_queue_push") {
		b.emitLeaRDXData(dataOffSchedRunHead)
		b.emitMovX64(1, 2)
		b.emitLeaRDXData(dataOffSchedRunTail)
		b.emitMovX64(8, 3)
		b.emitCallLabel("fn___joss_sched_queue_push")
	} else {
		b.emitMovRAXData(dataOffSchedRunTail)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".sched_enq_empty")
		b.emitBytes(0x48, 0x89, 0x18) // tail->next = tcb
		b.emitJmpLabel(".sched_enq_tail")
		b.defineLabel(".sched_enq_empty")
		b.emitMovDataRCX(dataOffSchedRunHead)
		b.defineLabel(".sched_enq_tail")
		b.emitMovDataRCX(dataOffSchedRunTail)
	}

	b.emitMovRCXData(dataOffSchedIdleWorkers)
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitMovX64(2, 0)
	b.emitMovX64(8, 12)
	if hasProgramFunction(b.prog, "__joss_sched_worker_action") {
		b.emitCallLabel("fn___joss_sched_worker_action")
		b.emitBytes(0x48, 0x83, 0xF8, schedulerWakeWorker)
		b.emitJeLabel(".sched_enq_wake")
		b.emitBytes(0x48, 0x83, 0xF8, schedulerStartWorker)
		b.emitJeLabel(".sched_enq_spawn")
		b.emitJmpLabel(".sched_enq_full")
	} else {
		// A bare IR unit can omit the standard library.
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJgLabel(".sched_enq_wake")
		b.emitBytes(0x4C, 0x39, 0xC2)
		b.emitJgeLabel(".sched_enq_full")
		b.emitJmpLabel(".sched_enq_spawn")
	}
	b.defineLabel(".sched_enq_wake")
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitMovRAXData(dataOffSchedIdleWorkers)
		b.emitBytes(0x48, 0xFF, 0xC8)
		b.emitMovDataRAX(dataOffSchedIdleWorkers)
	}
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitCallLabel("__joss_sched_wake_one")
	b.emitJmpLabel(".sched_enq_ok")

	b.defineLabel(".sched_enq_spawn")
	b.emitMovRCXData(dataOffSchedWorkerCount)
	b.emitBytes(0x48, 0xFF, 0xC1) // workerCount++
	b.emitMovDataRCX(dataOffSchedWorkerCount)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitCallLabel("__joss_sched_start_worker")
	b.emitBytes(0x85, 0xC0)
	b.emitJneLabel(".sched_enq_ok")
	// Worker spawn failed: decrement workerCount; succeed only if other workers already exist!
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_spawn_fail")
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitBytes(0x48, 0xFF, 0xC8)
	b.emitMovDataRAX(dataOffSchedWorkerCount)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitBytes(0x48, 0x85, 0xC0) // any other workers?
	b.emitJneLabel(".sched_enq_ok")
	b.emitBytes(0x31, 0xC0)
	b.emitJmpLabel(".sched_enq_return")

	b.defineLabel(".sched_enq_full")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.defineLabel(".sched_enq_ok")
	b.emitBytes(0xB8, 1, 0, 0, 0)
	b.defineLabel(".sched_enq_return")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5C, 0x5B, 0xC3)

	// __joss_sched_wake_one()
	b.defineLabel("__joss_sched_wake_one")
	switch b.target.OS {
	case "windows":
		b.emitBytes(0x48, 0x83, 0xEC, 40)
		b.emitMovRCXData(dataOffSchedWorkSem)
		b.emitBytes(0xBA, 1, 0, 0, 0, 0x45, 0x31, 0xC0)
		b.emitPlatformImportCall("KERNEL32.dll", "ReleaseSemaphore")
		b.emitBytes(0x48, 0x83, 0xC4, 40, 0xC3)
	case "darwin":
		b.emitBytes(0x57, 0x48, 0x83, 0xEC, 8)
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitBytes(0x48, 0x89, 0xC7)
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitBytes(0x48, 0x83, 0xC4, 8, 0x5F, 0xC3)
	default:
		b.emitBytes(0x57, 0x56)
		b.emitLeaRDXData(dataOffSchedWorkSem)
		b.emitBytes(0xF0, 0x48, 0xFF, 0x02) // lock inc [rdx]
		b.emitBytes(0x48, 0x89, 0xD7, 0xBE, futexWakePrivate, 0, 0, 0, 0xBA, 1, 0, 0, 0)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05, 0x5E, 0x5F, 0xC3)
	}

	// __joss_sched_start_worker() -> eax = 1 on success, 0 on failure
	b.defineLabel("__joss_sched_start_worker")
	b.emitBytes(0x48, 0x83, 0xEC, 56)
	// Lazily initialize schedWorkSem if Windows/Darwin
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJneLabel(".sched_sem_ready")
		b.emitSchedSpinLock(dataOffSchedLock, ".sched_sem_init")
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJneLabel(".sched_sem_unlock")
		if b.target.OS == "windows" {
			b.emitBytes(0x31, 0xC9, 0x31, 0xD2, 0x41, 0xB8, 0xFF, 0xFF, 0xFF, 0x7F, 0x45, 0x31, 0xC9)
			b.emitPlatformImportCall("KERNEL32.dll", "CreateSemaphoreW")
		} else {
			b.emitBytes(0x57, 0x31, 0xFF)
			b.emitPlatformImportCall("c", "dispatch_semaphore_create")
			b.emitBytes(0x5F)
		}
		b.emitMovDataRAX(dataOffSchedWorkSem)
		b.defineLabel(".sched_sem_unlock")
		b.emitSchedSpinUnlock(dataOffSchedLock)
		b.defineLabel(".sched_sem_ready")
	}
	if b.target.OS == "windows" {
		b.emitMovRAXData(dataOffCreateThread)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".sched_worker_fail")
		b.emitBytes(0x31, 0xC9, 0x31, 0xD2)
		b.emitLeaR8Label("__joss_worker_loop")
		b.emitBytes(0x45, 0x31, 0xC9) // arg = 0
		b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x20, 0, 0, 0, 0)
		b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x28, 0, 0, 0, 0)
		b.emitBytes(0xFF, 0xD0)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".sched_worker_fail")
		b.emitBytes(0x48, 0x89, 0xC1)
		b.emitMovRAXData(dataOffCloseHandle)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".sched_worker_ok")
		b.emitBytes(0xFF, 0xD0) // CloseHandle(hThread) - worker is pooled for process lifetime
	} else {
		b.emitBytes(0x57, 0x56)
		b.emitBytes(0x48, 0x8D, 0x7C, 0x24, 48, 0x31, 0xF6) // rdi = &tid, rsi = NULL
		b.emitLeaRDXLabel("__joss_worker_loop")
		b.emitBytes(0x31, 0xC9) // rcx = NULL
		pthreadLib := "libc.so.6"
		if b.target.OS == "darwin" {
			pthreadLib = "/usr/lib/libSystem.B.dylib"
		}
		key := b.registerDynamicImport(pthreadLib, "pthread_create")
		b.emitBytes(0xFF, 0x15)
		patchOff := b.text.Len()
		b.emitU32(0)
		if b.target.OS == "darwin" {
			b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
		} else {
			b.elfRelocs = append(b.elfRelocs, ELFRelocPatch{TextOffset: uint32(patchOff), Symbol: "pthread_create"})
		}
		b.emitBytes(0x85, 0xC0)
		b.emitJneLabel(".sched_worker_pthread_fail")
		b.emitBytes(0x48, 0x8B, 0x7C, 0x24, 48)
		b.emitPlatformImportCall("c", "pthread_detach")
		b.emitBytes(0x5E, 0x5F)
	}
	b.defineLabel(".sched_worker_ok")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0x48, 0x83, 0xC4, 56, 0xC3)
	if b.target.OS != "windows" {
		b.defineLabel(".sched_worker_pthread_fail")
		b.emitBytes(0x5E, 0x5F)
	}
	b.defineLabel(".sched_worker_fail")
	b.emitBytes(0x31, 0xC0, 0x48, 0x83, 0xC4, 56, 0xC3)

	// __joss_sched_spawn(rcx = taskBox) -> rax = 1 on success, 0 on failure
	b.defineLabel("__joss_sched_spawn")
	b.emitBytes(0x53, 0x41, 0x54, 0x48, 0x83, 0xEC, 40)
	b.emitMovX64(3, 1) // rbx = taskBox
	b.emitCallLabel("__joss_sched_alloc_stack")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sched_spawn_oom")
	b.emitMovX64(12, 0) // r12 = tcb
	// tcb->tcbFuture = taskBox
	b.emitBytes(0x49, 0x89, 0x5C, 0x24, tcbFuture)
	// Initialize tcb->tcbContext
	b.emitBytes(0x49, 0x8B, 0x4C, 0x24, tcbContext) // rcx = ctx
	for _, offset := range nativeThreadZeroOffsets {
		b.emitBytes(0x48, 0xC7, 0x81)
		b.emitU32(offset)
		b.emitU32(0)
	}
	b.emitBytes(0x4C, 0x89, 0xA1) // mov [rcx+dataOffStackBottom], r12
	b.emitU32(dataOffStackBottom)
	b.emitBytes(0x48, 0x89, 0x99) // mov [rcx+dataOffGCWorkerFuture], rbx
	b.emitU32(dataOffGCWorkerFuture)
	b.emitBytes(0x4C, 0x89, 0xA1) // mov [rcx+dataOffSchedCurrentTask], r12
	b.emitU32(dataOffSchedCurrentTask)
	// Initial stack frame: push __joss_task_entry at [tcb - 16], tcbSP = tcb - 16, rbx = tcb
	b.emitLeaRAXLabel("__joss_task_entry")
	b.emitBytes(0x49, 0x8D, 0x54, 0x24, 0xF0) // lea rdx, [r12-16]
	b.emitBytes(0x48, 0x89, 0x02)             // mov [rdx], rax
	b.emitBytes(0x49, 0x89, 0x54, 0x24, tcbSP)
	b.emitBytes(0x4D, 0x89, 0x64, 0x24, tcbRegs) // rbx = tcb
	b.emitBytes(0x49, 0xC7, 0x84, 0x24)
	b.emitU32(tcbParkedRecord + parkedFuture)
	b.emitU32(0)
	b.emitMovX64(1, 12) // rcx = tcb
	b.emitCallLabel("__joss_sched_enqueue")
	b.emitBytes(0x85, 0xC0)
	b.emitJneLabel(".sched_spawn_done")
	b.emitMovX64(1, 12)
	b.emitCallLabel("__joss_sched_free_stack")
	b.defineLabel(".sched_spawn_oom")
	b.emitBytes(0x31, 0xC0)
	b.defineLabel(".sched_spawn_done")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5C, 0x5B, 0xC3)
}

// __joss_sched_park_switch(rcx = tcb)
func (b *MachineCodeBuilder) emitX64SchedParkSwitch() {
	b.defineLabel("__joss_sched_park_switch")
	b.emitBytes(0x53, 0x48, 0x83, 0xEC, 32)
	b.emitMovX64(3, 1) // rbx = tcb
	b.emitBytes(0x48, 0x8B, 0x43, tcbContext)
	b.emitBytes(0x48, 0x83, 0xB8)
	b.emitU32(dataOffActiveArena)
	b.emitBytes(0)
	b.emitJneLabel(".sched_park_switch_go")
	b.emitBytes(0x48, 0x83, 0xB8)
	b.emitU32(dataOffRequestState)
	b.emitBytes(0)
	b.emitJneLabel(".sched_park_switch_go")
	// Populate tcbParkedRecord
	b.emitBytes(0x48, 0x8B, 0x53, tcbFuture)
	b.emitBytes(0x48, 0x89, 0x93)
	b.emitU32(tcbParkedRecord + parkedFuture)
	b.emitBytes(0x48, 0x89, 0xA3) // parkedStackLow = rsp (8-byte aligned)
	b.emitU32(tcbParkedRecord + parkedStackLow)
	b.emitBytes(0x48, 0x89, 0x9B) // parkedStackHigh = tcb
	b.emitU32(tcbParkedRecord + parkedStackHigh)
	b.emitBytes(0x48, 0x8B, 0x90) // rdx = ctx[dataOffExceptionVal]
	b.emitU32(dataOffExceptionVal)
	b.emitBytes(0x48, 0x89, 0x93)
	b.emitU32(tcbParkedRecord + parkedException)
	for _, root := range []struct{ offset, field uint32 }{
		{dataOffTaskRoots, parkedRootsLow},
		{dataOffTaskRootsEnd, parkedRootsHigh},
	} {
		b.emitBytes(0x48, 0x8D, 0x90) // lea rdx, [context+offset]
		b.emitU32(root.offset)
		b.emitBytes(0x48, 0x89, 0x93)
		b.emitU32(tcbParkedRecord + root.field)
	}
	b.emitGCParkedLock(".sched_park_gc")
	b.emitBytes(0x48, 0x8D, 0x8B) // rcx = &tcb->tcbParkedRecord
	b.emitU32(tcbParkedRecord)
	b.emitMovRAXData(dataOffGCParkedHead)
	b.emitBytes(0x48, 0x89, 0x01)
	b.emitMovDataRCX(dataOffGCParkedHead)
	b.emitLeaRDXData(dataOffGCParkedCount)
	b.emitBytes(0xF0, 0x48, 0xFF, 0x02)
	b.emitGCParkedUnlock()
	b.defineLabel(".sched_park_switch_go")
	b.emitMovX64(1, 3) // rcx = tcb
	b.emitBytes(0x48, 0x8B, 0x43, tcbContext)
	b.emitBytes(0x48, 0x8B, 0x90) // rdx = ctx[dataOffSchedWorkerCtx]
	b.emitU32(dataOffSchedWorkerCtx)
	b.emitCallLabel("__joss_ctx_switch")
	b.emitBytes(0x48, 0x83, 0xC4, 32, 0x5B, 0xC3)
}

func (b *MachineCodeBuilder) emitX64SchedStackPool() {
	// __joss_sched_alloc_stack() -> rax = tcb (or 0)
	b.defineLabel("__joss_sched_alloc_stack")
	b.emitBytes(0x48, 0x83, 0xEC, 40)
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_stack_pop")
	b.emitMovRAXData(dataOffSchedFreeStacks)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sched_stack_pop_miss")
	b.emitBytes(0x48, 0x8B, 0x10) // rdx = tcb->next
	b.emitMovDataRDX(dataOffSchedFreeStacks)
	b.emitLeaRDXData(dataOffSchedFreeStackCount)
	b.emitBytes(0x48, 0xFF, 0x0A)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitBytes(0x48, 0xC7, 0x00, 0, 0, 0, 0) // tcb->next = 0
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0xC3)
	b.defineLabel(".sched_stack_pop_miss")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitBytes(0xB9)
	b.emitU32(nativeTaskStackSize)
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sched_stack_alloc_fail")
	b.emitBytes(0x48, 0x89, 0xC1) // rcx = stackBase
	b.emitBytes(0x48, 0x05)
	b.emitU32(nativeTaskStackSize - nativeThreadContextBytes - nativeTCBBytes) // rax = tcb
	b.emitBytes(0x48, 0x8D, 0x90)
	b.emitU32(nativeTCBBytes)                 // rdx = ctx
	b.emitBytes(0x48, 0x89, 0x50, tcbContext) // tcb->context = ctx
	b.emitBytes(0x48, 0x89, 0x48, tcbStackBase)
	b.emitBytes(0x48, 0xC7, 0x40, tcbStackSize)
	b.emitU32(nativeTaskStackSize)
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x89, 0x88)
		b.emitU32(tcbWinStackLimit) // limit = stackBase
		b.emitBytes(0x48, 0x8D, 0x91)
		b.emitU32(nativeTaskStackSize) // rdx = stackBase + size
		b.emitBytes(0x48, 0x89, 0x90)
		b.emitU32(tcbWinStackBase)
	}
	b.defineLabel(".sched_stack_alloc_fail")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0xC3)

	// __joss_sched_free_stack(rcx = tcb)
	b.defineLabel("__joss_sched_free_stack")
	b.emitBytes(0x48, 0x83, 0xEC, 40)
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_stack_push")
	b.emitMovRAXData(dataOffSchedFreeStackCount)
	b.emitBytes(0x48, 0x3D)
	b.emitU32(maxPooledTaskStacks)
	b.emitJgeLabel(".sched_stack_push_full")
	b.emitBytes(0x48, 0xFF, 0xC0)
	b.emitMovDataRAX(dataOffSchedFreeStackCount)
	b.emitMovRAXData(dataOffSchedFreeStacks)
	b.emitBytes(0x48, 0x89, 0x01) // tcb->next = head
	b.emitMovDataRCX(dataOffSchedFreeStacks)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0xC3)
	b.defineLabel(".sched_stack_push_full")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitBytes(0x48, 0x8B, 0x51, tcbStackSize)
	b.emitBytes(0x48, 0x8B, 0x49, tcbStackBase)
	b.emitCallLabel("__joss_os_free_pages")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0xC3)
}

func (b *MachineCodeBuilder) emitX64MonotonicClock(label string) {
	b.defineLabel(label)
	switch b.target.OS {
	case "windows":
		b.emitBytes(0x48, 0x83, 0xEC, 56)
		b.emitMovRAXData(dataOffWinQPCFreq)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJneLabel(".win_qpc_freq_ready")
		b.emitBytes(0x48, 0x8D, 0x4C, 0x24, 32)
		b.emitPlatformImportCall("KERNEL32.dll", "QueryPerformanceFrequency")
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(".win_qpc_unavailable")
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 32)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".win_qpc_unavailable")
		b.emitMovDataRAX(dataOffWinQPCFreq)
		b.defineLabel(".win_qpc_freq_ready")
		b.emitBytes(0x48, 0x8D, 0x4C, 0x24, 40)
		b.emitPlatformImportCall("KERNEL32.dll", "QueryPerformanceCounter")
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(".win_qpc_unavailable")
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 40) // rax = counter
		b.emitMovRCXData(dataOffWinQPCFreq)
		b.emitBytes(0x31, 0xD2, 0x48, 0xF7, 0xF1) // rax = sec, rdx = rem
		b.emitBytes(0x49, 0xB8)
		b.emitU64(nanosPerSecond)
		b.emitBytes(0x49, 0x0F, 0xAF, 0xC0) // imul rax, r8
		b.emitBytes(0x48, 0x89, 0xC1)       // rcx = sec * 1e9
		b.emitBytes(0x4C, 0x89, 0xC0)       // rax = 1e9
		b.emitBytes(0x48, 0xF7, 0xE2)       // rdx:rax = rem * 1e9
		b.emitBytes(0x4C, 0x8B, 0x05)
		patch := b.text.Len()
		b.emitU32(0)
		b.relocs = append(b.relocs, machineReloc{kind: relocData, patchOffset: patch, targetOff: dataOffWinQPCFreq})
		b.emitBytes(0x49, 0xF7, 0xF0) // div r8
		b.emitBytes(0x48, 0x01, 0xC8) // add rax, rcx
		b.emitJmpLabel(".win_qpc_done")
		b.defineLabel(".win_qpc_unavailable")
		b.emitBytes(0x31, 0xC0)
		b.defineLabel(".win_qpc_done")
		b.emitBytes(0x48, 0x83, 0xC4, 56, 0xC3)
	case "darwin":
		b.emitBytes(0x57, 0x56, 0x48, 0x83, 0xEC, 24)
		b.emitBytes(0xBF, 6, 0, 0, 0) // CLOCK_MONOTONIC = 6 on Darwin
		b.emitBytes(0x48, 0x89, 0xE6)
		b.emitPlatformImportCall("c", "clock_gettime")
		b.emitBytes(0x48, 0x8B, 0x04, 0x24)
		b.emitBytes(0x48, 0xBA)
		b.emitU64(nanosPerSecond)
		b.emitBytes(0x48, 0x0F, 0xAF, 0xC2)
		b.emitBytes(0x48, 0x03, 0x44, 0x24, 8)
		b.emitBytes(0x48, 0x83, 0xC4, 24, 0x5E, 0x5F, 0xC3)
	default:
		b.emitBytes(0x57, 0x56, 0x48, 0x83, 0xEC, 24)
		b.emitBytes(0xBF, clockMonotonic, 0, 0, 0, 0x48, 0x89, 0xE6)
		b.emitBytes(0xB8, 228, 0, 0, 0, 0x0F, 0x05) // clock_gettime
		b.emitBytes(0x85, 0xC0)
		b.emitJneLabel(".linux_clock_unavailable")
		b.emitBytes(0x48, 0x8B, 0x04, 0x24)
		b.emitBytes(0x48, 0xBA)
		b.emitU64(nanosPerSecond)
		b.emitBytes(0x48, 0x0F, 0xAF, 0xC2)
		b.emitBytes(0x48, 0x03, 0x44, 0x24, 8)
		b.emitJmpLabel(".linux_clock_done")
		b.defineLabel(".linux_clock_unavailable")
		b.emitBytes(0x31, 0xC0)
		b.defineLabel(".linux_clock_done")
		b.emitBytes(0x48, 0x83, 0xC4, 24, 0x5E, 0x5F, 0xC3)
	}
}

func (b *MachineCodeBuilder) emitX64MonotonicClockAndTimers() {
	if _, clockEmitted := b.labels[gcClockLabel]; b.target.OS != "darwin" && clockEmitted {
		b.labels["__joss_monotonic_ns"] = b.labels[gcClockLabel]
	} else {
		b.emitX64MonotonicClock("__joss_monotonic_ns")
	}
	// __joss_timer_enqueue(rcx = ev, rdx = ns)
	b.defineLabel("__joss_timer_enqueue")
	b.emitBytes(0x53, 0x41, 0x54, 0x48, 0x83, 0xEC, 40)
	b.emitMovX64(3, 1)  // rbx = ev
	b.emitMovX64(12, 2) // r12 = ns
	b.emitCallLabel("__joss_monotonic_ns")
	b.emitBytes(0x4C, 0x01, 0xE0) // rax = now + ns
	b.emitBytes(0x71, 10)         // jno +10
	b.emitBytes(0x48, 0xB8)
	b.emitU64(math.MaxInt64)
	b.emitBytes(0x48, 0x89, 0x43, evTimerDeadline) // ev->deadline = rax
	b.emitMovX64(12, 0)                            // r12 = deadline

	// Lazily start the single timer thread
	b.emitMovRAXData(dataOffSchedTimerThread)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".timer_thread_running")
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".timer_init")
	b.emitMovRAXData(dataOffSchedTimerThread)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".timer_init_unlock")
	if b.target.OS == "windows" {
		b.emitBytes(0x31, 0xC9, 0x31, 0xD2, 0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9) // auto-reset event
		b.emitPlatformImportCall("KERNEL32.dll", "CreateEventW")
		b.emitMovDataRAX(dataOffSchedTimerWake)
		b.emitMovRAXData(dataOffCreateThread)
		b.emitBytes(0x31, 0xC9, 0x31, 0xD2)
		b.emitLeaR8Label("__joss_timer_thread")
		b.emitBytes(0x45, 0x31, 0xC9, 0x48, 0xC7, 0x44, 0x24, 0x20, 0, 0, 0, 0, 0x48, 0xC7, 0x44, 0x24, 0x28, 0, 0, 0, 0)
		b.emitBytes(0xFF, 0xD0)
		b.emitBytes(0x48, 0x89, 0xC1)
		b.emitMovRAXData(dataOffCloseHandle)
		b.emitBytes(0xFF, 0xD0)
	} else {
		if b.target.OS == "darwin" {
			b.emitBytes(0x57, 0x31, 0xFF)
			b.emitPlatformImportCall("c", "dispatch_semaphore_create")
			b.emitBytes(0x5F)
			b.emitMovDataRAX(dataOffSchedTimerWake)
		}
		b.emitBytes(0x57, 0x56)
		b.emitBytes(0x48, 0x8D, 0x7C, 0x24, 48, 0x31, 0xF6)
		b.emitLeaRDXLabel("__joss_timer_thread")
		b.emitBytes(0x31, 0xC9)
		pthreadLib := "libc.so.6"
		if b.target.OS == "darwin" {
			pthreadLib = "/usr/lib/libSystem.B.dylib"
		}
		key := b.registerDynamicImport(pthreadLib, "pthread_create")
		b.emitBytes(0xFF, 0x15)
		patchOff := b.text.Len()
		b.emitU32(0)
		if b.target.OS == "darwin" {
			b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
		} else {
			b.elfRelocs = append(b.elfRelocs, ELFRelocPatch{TextOffset: uint32(patchOff), Symbol: "pthread_create"})
		}
		b.emitBytes(0x48, 0x8B, 0x7C, 0x24, 48)
		b.emitPlatformImportCall("c", "pthread_detach")
		b.emitBytes(0x5E, 0x5F)
	}
	b.emitBytes(0xB8, 1, 0, 0, 0)
	b.emitMovDataRAX(dataOffSchedTimerThread)
	b.defineLabel(".timer_init_unlock")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.defineLabel(".timer_thread_running")

	// Insert ev into timer list under timerLock
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".timer_enq")
	b.emitMovRAXData(dataOffSchedTimerHead)
	b.emitBytes(0x48, 0x89, 0x43, evTimerNext)
	b.emitMovX64(1, 3)
	b.emitMovDataRCX(dataOffSchedTimerHead)
	b.emitMovRAXData(dataOffSchedTimerEarliest)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".timer_enq_wake")
	b.emitBytes(0x4C, 0x39, 0xE0) // cmp earliest, deadline
	b.emitJleLabel(".timer_enq_unlock")
	b.defineLabel(".timer_enq_wake")
	b.emitMovX64(0, 12)
	b.emitMovDataRAX(dataOffSchedTimerEarliest)
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	// Signal timer thread
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedTimerWake)
		b.emitPlatformImportCall("KERNEL32.dll", "SetEvent")
	case "darwin":
		b.emitBytes(0x57)
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitBytes(0x48, 0x89, 0xC7)
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitBytes(0x5F)
	default:
		b.emitBytes(0x57, 0x56)
		b.emitLeaRDXData(dataOffSchedTimerWake)
		b.emitBytes(0xF0, 0x48, 0xFF, 0x02)
		b.emitBytes(0x48, 0x89, 0xD7, 0xBE, futexWakePrivate, 0, 0, 0, 0xBA, 1, 0, 0, 0)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05, 0x5E, 0x5F)
	}
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5C, 0x5B, 0xC3)
	b.defineLabel(".timer_enq_unlock")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5C, 0x5B, 0xC3)

	// __joss_timer_cancel(rcx = ev): unlink ev from timerHead if still present
	b.defineLabel("__joss_timer_cancel")
	b.emitBytes(0x48, 0x83, 0xEC, 32)
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".timer_cancel")
	b.emitLeaRDXData(dataOffSchedTimerHead)
	b.defineLabel(".timer_cancel_loop")
	b.emitBytes(0x48, 0x8B, 0x02) // rax = *link
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".timer_cancel_done")
	b.emitBytes(0x48, 0x39, 0xC8)
	b.emitJeLabel(".timer_cancel_unlink")
	b.emitBytes(0x48, 0x8D, 0x50, evTimerNext)
	b.emitJmpLabel(".timer_cancel_loop")
	b.defineLabel(".timer_cancel_unlink")
	b.emitBytes(0x48, 0x8B, 0x48, evTimerNext)
	b.emitBytes(0x48, 0x89, 0x0A)
	b.emitBytes(0x48, 0xC7, 0x40, evTimerNext, 0, 0, 0, 0)
	b.defineLabel(".timer_cancel_done")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitBytes(0x48, 0x83, 0xC4, 32, 0xC3)

	// __joss_timer_thread()
	b.defineLabel("__joss_timer_thread")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x53, 0x41, 0x54, 0x41, 0x55, 0x48, 0x83, 0xEC, 56)
	b.defineLabel(".timer_thread_loop")
	b.emitMovRAXData(dataOffSchedShutdown)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".timer_thread_exit")
	b.emitCallLabel("__joss_monotonic_ns")
	b.emitMovX64(12, 0) // r12 = now_ns
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".timer_scan")
	b.emitBytes(0x45, 0x31, 0xED) // r13 = earliest remaining deadline (0 = none)
	b.emitLeaRDXData(dataOffSchedTimerHead)
	b.defineLabel(".timer_scan_loop")
	b.emitBytes(0x48, 0x8B, 0x02) // rax = *link
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".timer_scan_done")
	b.emitBytes(0x48, 0x8B, 0x48, evTimerDeadline) // rcx = ev->deadline
	b.emitBytes(0x4C, 0x39, 0xE1)                  // cmp rcx, r12 (deadline <= now_ns?)
	b.emitJgLabel(".timer_scan_pending")
	// Expired! Unlink and signal outside or inside? Unlink under lock, signal after!
	// Actually, store in a local or signal directly after popping ONE, or push to expired list?
	// Even simpler: unlink ONE expired entry, unlock, signal it, and loop!
	b.emitBytes(0x48, 0x8B, 0x58, evTimerNext)
	b.emitBytes(0x48, 0x89, 0x1A) // *link = ev->next
	b.emitBytes(0x48, 0xC7, 0x40, evTimerNext, 0, 0, 0, 0)
	b.emitMovX64(3, 0) // rbx = expired ev
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitMovX64(1, 3)
	if b.target.OS != "windows" {
		b.emitMovX64(7, 3)
	}
	b.emitCallLabel("joss_channel_event_signal")
	b.emitJmpLabel(".timer_thread_loop")

	b.defineLabel(".timer_scan_pending")
	b.emitBytes(0x4D, 0x85, 0xED) // earliest == 0?
	b.emitJeLabel(".timer_scan_set_earliest")
	b.emitBytes(0x4C, 0x39, 0xE9) // cmp rcx, r13
	b.emitJgeLabel(".timer_scan_advance")
	b.defineLabel(".timer_scan_set_earliest")
	b.emitMovX64(13, 1) // r13 = rcx
	b.defineLabel(".timer_scan_advance")
	b.emitBytes(0x48, 0x8D, 0x50, evTimerNext)
	b.emitJmpLabel(".timer_scan_loop")

	b.defineLabel(".timer_scan_done")
	b.emitMovX64(0, 13)
	b.emitMovDataRAX(dataOffSchedTimerEarliest)
	if b.target.OS != "windows" && b.target.OS != "darwin" {
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitMovX64(3, 0) // rbx = seq
	}
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)

	// Wait until r13 (or indefinitely if r13 == 0)
	b.emitBytes(0x4D, 0x85, 0xED)
	b.emitJeLabel(".timer_wait_forever")
	b.emitBytes(0x4D, 0x29, 0xE5) // r13 = delta_ns = earliest - now_ns
	b.emitJleLabel(".timer_thread_loop")
	switch b.target.OS {
	case "windows":
		// Convert delta_ns in r13 to ms = (delta_ns + 999999) / 1000000
		b.emitBytes(0x4C, 0x89, 0xE8, 0x48, 0x05)
		b.emitU32(nanosPerMilli - 1)
		b.emitBytes(0x31, 0xD2, 0xB9)
		b.emitU32(nanosPerMilli)
		b.emitBytes(0x48, 0xF7, 0xF1) // rax = ms
		b.emitBytes(0xBA)
		b.emitU32(windowsWaitLimit)
		b.emitBytes(0x48, 0x39, 0xD0, 0x48, 0x0F, 0x47, 0xC2) // if rax > limit, rax = limit
		b.emitMovX64(2, 0)
		b.emitMovRCXData(dataOffSchedTimerWake)
		b.emitPlatformImportCall("KERNEL32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitBytes(0x57, 0x56)
		b.emitBytes(0x31, 0xFF)
		b.emitMovX64(6, 13)
		b.emitPlatformImportCall("c", "dispatch_time")
		b.emitMovX64(6, 0)
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitBytes(0x48, 0x89, 0xC7)
		b.emitPlatformImportCall("c", "dispatch_semaphore_wait")
		b.emitBytes(0x5E, 0x5F)
	default:
		// Linux futex_wait_bitset with relative timeout? No, FUTEX_WAIT_PRIVATE takes relative timespec!
		b.emitBytes(0x4C, 0x89, 0xE8, 0x31, 0xD2, 0xB9)
		b.emitU32(nanosPerSecond)
		b.emitBytes(0x48, 0xF7, 0xF1)
		b.emitBytes(0x48, 0x89, 0x04, 0x24, 0x48, 0x89, 0x54, 0x24, 8)
		b.emitBytes(0x57, 0x56)
		b.emitLeaRDXData(dataOffSchedTimerWake)
		b.emitBytes(0x48, 0x89, 0xD7, 0xBE, futexWaitPrivate, 0, 0, 0)
		b.emitBytes(0x48, 0x89, 0xDA, 0x4C, 0x8D, 0x54, 0x24, 16) // r10 = &timespec (rsp+16 after push rdi,rsi)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05, 0x5E, 0x5F)
	}
	b.emitJmpLabel(".timer_thread_loop")

	b.defineLabel(".timer_wait_forever")
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedTimerWake)
		b.emitBytes(0xBA, 0xFF, 0xFF, 0xFF, 0xFF)
		b.emitPlatformImportCall("KERNEL32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitBytes(0x57, 0x56)
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitBytes(0x48, 0x89, 0xC7, 0x48, 0xC7, 0xC6, 0xFF, 0xFF, 0xFF, 0xFF)
		b.emitPlatformImportCall("c", "dispatch_semaphore_wait")
		b.emitBytes(0x5E, 0x5F)
	default:
		b.emitBytes(0x57, 0x56)
		b.emitLeaRDXData(dataOffSchedTimerWake)
		b.emitBytes(0x48, 0x89, 0xD7, 0xBE, futexWaitPrivate, 0, 0, 0)
		b.emitBytes(0x48, 0x89, 0xDA, 0x45, 0x31, 0xD2)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05, 0x5E, 0x5F)
	}
	b.emitJmpLabel(".timer_thread_loop")

	b.defineLabel(".timer_thread_exit")
	b.emitBytes(0x31, 0xC0)
	b.emitMovDataRAX(dataOffSchedTimerThread)
	b.emitBytes(0x48, 0x83, 0xC4, 56, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)
}

func (b *MachineCodeBuilder) emitX64SchedShutdown() {
	b.defineLabel("__joss_sched_shutdown")
	b.emitBytes(0x53, 0x48, 0x83, 0xEC, 32)
	b.emitBytes(0xB8, 1, 0, 0, 0)
	b.emitMovDataRAX(dataOffSchedShutdown)
	b.emitSchedSpinLock(dataOffSchedLock, ".sched_shutdown")
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitMovX64(3, 0) // rbx = workerCount
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitBytes(0x48, 0x85, 0xDB)
	b.emitJeLabel(".sched_shutdown_timer")
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedWorkSem)
		b.emitMovX64(2, 3) // rdx = workerCount
		b.emitBytes(0x45, 0x31, 0xC0)
		b.emitPlatformImportCall("KERNEL32.dll", "ReleaseSemaphore")
	case "darwin":
		b.defineLabel(".sched_shutdown_wake_darwin")
		b.emitBytes(0x57, 0x48, 0x83, 0xEC, 8)
		b.emitMovRAXData(dataOffSchedWorkSem)
		b.emitBytes(0x48, 0x89, 0xC7)
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitBytes(0x48, 0x83, 0xC4, 8, 0x5F)
		b.emitBytes(0x48, 0xFF, 0xCB)
		b.emitJneLabel(".sched_shutdown_wake_darwin")
	default:
		b.emitBytes(0x57, 0x56)
		b.emitLeaRDXData(dataOffSchedWorkSem)
		b.emitBytes(0xF0, 0x48, 0xFF, 0x02)
		b.emitBytes(0x48, 0x89, 0xD7, 0xBE, futexWakePrivate, 0, 0, 0, 0xBA, 0xFF, 0xFF, 0xFF, 0x7F)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05, 0x5E, 0x5F)
	}
	b.defineLabel(".sched_shutdown_timer")
	b.emitMovRAXData(dataOffSchedTimerThread)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sched_shutdown_wait")
	switch b.target.OS {
	case "windows":
		b.emitMovRCXData(dataOffSchedTimerWake)
		b.emitPlatformImportCall("KERNEL32.dll", "SetEvent")
	case "darwin":
		b.emitBytes(0x57, 0x48, 0x83, 0xEC, 8)
		b.emitMovRAXData(dataOffSchedTimerWake)
		b.emitBytes(0x48, 0x89, 0xC7)
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitBytes(0x48, 0x83, 0xC4, 8, 0x5F)
	default:
		b.emitBytes(0x57, 0x56)
		b.emitLeaRDXData(dataOffSchedTimerWake)
		b.emitBytes(0xF0, 0x48, 0xFF, 0x02)
		b.emitBytes(0x48, 0x89, 0xD7, 0xBE, futexWakePrivate, 0, 0, 0, 0xBA, 1, 0, 0, 0)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05, 0x5E, 0x5F)
	}
	b.defineLabel(".sched_shutdown_wait")
	b.emitMovRAXData(dataOffSchedWorkerCount)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".sched_shutdown_yield")
	b.emitMovRAXData(dataOffSchedTimerThread)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".sched_shutdown_settle")
	b.defineLabel(".sched_shutdown_yield")
	if b.target.OS == "windows" {
		b.emitBytes(0xB9, 1, 0, 0, 0)
		b.emitPlatformImportCall("KERNEL32.dll", "Sleep")
	} else {
		b.emitPlatformImportCall("c", "sched_yield")
	}
	b.emitJmpLabel(".sched_shutdown_wait")
	b.defineLabel(".sched_shutdown_settle")
	if b.target.OS == "windows" {
		b.emitBytes(0xB9, 1, 0, 0, 0)
		b.emitPlatformImportCall("KERNEL32.dll", "Sleep")
	} else {
		b.emitPlatformImportCall("c", "sched_yield")
	}
	b.emitBytes(0x48, 0x83, 0xC4, 32, 0x5B, 0xC3)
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
		b.emitInst(0xFD000000 | ((off / 8) << 10) | (regX0 << 5) | (8 + i))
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
		b.emitInst(0xFD400000 | ((off / 8) << 10) | (regX1 << 5) | (8 + i))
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
	if hasProgramFunction(b.prog, "__joss_sched_queue_pop") {
		b.emitLoadDataAddr(regX0, dataOffSchedRunHead)
		b.emitLoadDataAddr(regX1, dataOffSchedRunTail)
		b.emitCall("fn___joss_sched_queue_pop")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_worker_queue_empty")
		b.emitMovReg(regX19, regX0)
	} else {
		b.emitLoadDataAddr(regX1, dataOffSchedRunHead)
		b.emitLdr(regX19, regX1, 0)
		b.emitCmp(regX19, regXZR)
		b.emitBranchCond(condEQ, ".arm_worker_queue_empty")
		b.emitLdr(regX2, regX19, tcbNext)
		b.emitStr(regX2, regX1, 0)
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condNE, ".arm_worker_pop_unlock")
		b.emitLoadDataAddr(regX3, dataOffSchedRunTail)
		b.emitStr(regXZR, regX3, 0)
		b.defineLabel(".arm_worker_pop_unlock")
	}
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
	b.emitInst(0xC85FFC20) // ldaxr x0, [x1]
	b.emitInst(0xC803FC22) // stlxr w3, x2, [x1]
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
	if hasProgramFunction(b.prog, "__joss_sched_queue_push") {
		b.emitLoadDataAddr(regX0, dataOffSchedRunHead)
		b.emitLoadDataAddr(regX1, dataOffSchedRunTail)
		b.emitMovReg(regX2, regX19)
		b.emitCall("fn___joss_sched_queue_push")
	} else {
		b.emitLoadDataAddr(regX1, dataOffSchedRunTail)
		b.emitLdr(regX2, regX1, 0)
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm_sched_enq_empty")
		b.emitStr(regX19, regX2, tcbNext)
		b.emitBranch(".arm_sched_enq_tail")
		b.defineLabel(".arm_sched_enq_empty")
		b.emitLoadDataAddr(regX3, dataOffSchedRunHead)
		b.emitStr(regX19, regX3, 0)
		b.defineLabel(".arm_sched_enq_tail")
		b.emitStr(regX19, regX1, 0)
	}

	b.emitLoadDataAddr(regX0, dataOffSchedIdleWorkers)
	b.emitLdr(regX0, regX0, 0)
	b.emitLoadDataAddr(regX1, dataOffSchedWorkerCount)
	b.emitLdr(regX1, regX1, 0)
	b.emitMovReg(regX2, regX20)
	if hasProgramFunction(b.prog, "__joss_sched_worker_action") {
		b.emitCall("fn___joss_sched_worker_action")
		b.emitCmpImm(regX0, schedulerWakeWorker)
		b.emitBranchCond(condEQ, ".arm_sched_enq_wake")
		b.emitCmpImm(regX0, schedulerStartWorker)
		b.emitBranchCond(condEQ, ".arm_sched_enq_spawn")
		b.emitBranch(".arm_sched_enq_full")
	} else {
		// A bare IR unit can omit the standard library.
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condGT, ".arm_sched_enq_wake")
		b.emitCmp(regX1, regX2)
		b.emitBranchCond(condGE, ".arm_sched_enq_full")
		b.emitBranch(".arm_sched_enq_spawn")
	}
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
	// __joss_timer_enqueue(x0 = ev, x1 = ns)
	b.defineLabel("__joss_timer_enqueue")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0)
	b.emitMovReg(regX20, regX1)
	b.emitCall("__joss_monotonic_ns")
	b.emitInst(0xAB140000) // adds x0, x0, x20
	b.emitBranchCond(condVC, ".arm_timer_enq_no_ovf")
	b.emitLoadImm64(regX0, math.MaxInt64)
	b.defineLabel(".arm_timer_enq_no_ovf")
	b.emitStr(regX0, regX19, evTimerDeadline)
	b.emitMovReg(regX20, regX0)

	b.emitLoadDataAddr(regX1, dataOffSchedTimerThread)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_timer_thread_running")
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".arm_timer_init")
	b.emitLoadDataAddr(regX1, dataOffSchedTimerThread)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_timer_init_unlock")
	if b.target.OS == "windows" {
		b.emitMovReg(regX0, regXZR)
		b.emitMovReg(regX1, regXZR)
		b.emitMovReg(regX2, regXZR)
		b.emitMovReg(regX3, regXZR)
		b.emitDynamicImportCall("KERNEL32.dll", "CreateEventW")
		b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
		b.emitStr(regX0, regX1, 0)
		b.emitMovReg(regX0, regXZR)
		b.emitMovReg(regX1, regXZR)
		b.emitLoadCodeAddr(regX2, "__joss_timer_thread")
		b.emitMovReg(regX3, regXZR)
		b.emitMovReg(regX4, regXZR)
		b.emitMovReg(regX5, regXZR)
		b.emitDynamicImportCall("KERNEL32.dll", "CreateThread")
		b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
	} else {
		if b.target.OS == "darwin" {
			b.emitMovReg(regX0, regXZR)
			b.emitDynamicImportCall("c", "dispatch_semaphore_create")
			b.emitLoadDataAddr(regX1, dataOffSchedTimerWake)
			b.emitStr(regX0, regX1, 0)
		}
		b.emitAddImm(regX0, regSP, 32)
		b.emitMovReg(regX1, regXZR)
		b.emitLoadCodeAddr(regX2, "__joss_timer_thread")
		b.emitMovReg(regX3, regXZR)
		b.emitDynamicImportCall("c", "pthread_create")
		b.emitLdr(regX0, regSP, 32)
		b.emitDynamicImportCall("c", "pthread_detach")
	}
	b.emitLoadDataAddr(regX1, dataOffSchedTimerThread)
	b.emitLoadImm64(regX0, 1)
	b.emitStr(regX0, regX1, 0)
	b.defineLabel(".arm_timer_init_unlock")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.defineLabel(".arm_timer_thread_running")

	b.emitSchedSpinLock(dataOffSchedTimerLock, ".arm_timer_enq")
	b.emitLoadDataAddr(regX1, dataOffSchedTimerHead)
	b.emitLdr(regX0, regX1, 0)
	b.emitStr(regX0, regX19, evTimerNext)
	b.emitStr(regX19, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffSchedTimerEarliest)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_timer_enq_wake")
	b.emitCmp(regX0, regX20)
	b.emitBranchCond(condLE, ".arm_timer_enq_unlock")
	b.defineLabel(".arm_timer_enq_wake")
	b.emitStr(regX20, regX1, 0)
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
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(48)
	b.defineLabel(".arm_timer_enq_unlock")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(48)

	// __joss_timer_cancel(x0 = ev)
	b.defineLabel("__joss_timer_cancel")
	b.emitProlog(16)
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".arm_timer_cancel")
	b.emitLoadDataAddr(regX1, dataOffSchedTimerHead)
	b.defineLabel(".arm_timer_cancel_loop")
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_timer_cancel_done")
	b.emitCmp(regX2, regX0)
	b.emitBranchCond(condEQ, ".arm_timer_cancel_unlink")
	b.emitAddImm(regX1, regX2, evTimerNext)
	b.emitBranch(".arm_timer_cancel_loop")
	b.defineLabel(".arm_timer_cancel_unlink")
	b.emitLdr(regX3, regX2, evTimerNext)
	b.emitStr(regX3, regX1, 0)
	b.emitStr(regXZR, regX2, evTimerNext)
	b.defineLabel(".arm_timer_cancel_done")
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitEpilog(16)

	// __joss_timer_thread()
	b.defineLabel("__joss_timer_thread")
	b.emitProlog(48)
	b.defineLabel(".arm_timer_thread_loop")
	b.emitLoadDataAddr(regX1, dataOffSchedShutdown)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_timer_thread_exit")
	b.emitCall("__joss_monotonic_ns")
	b.emitMovReg(regX19, regX0) // x19 = now_ns
	b.emitSchedSpinLock(dataOffSchedTimerLock, ".arm_timer_scan")
	b.emitMovReg(regX20, regXZR) // x20 = earliest
	b.emitLoadDataAddr(regX1, dataOffSchedTimerHead)
	b.defineLabel(".arm_timer_scan_loop")
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_timer_scan_done")
	b.emitLdr(regX3, regX2, evTimerDeadline)
	b.emitCmp(regX3, regX19)
	b.emitBranchCond(condGT, ".arm_timer_scan_pending")
	b.emitLdr(regX4, regX2, evTimerNext)
	b.emitStr(regX4, regX1, 0)
	b.emitStr(regXZR, regX2, evTimerNext)
	b.emitMovReg(regX21, regX2)
	b.emitSchedSpinUnlock(dataOffSchedTimerLock)
	b.emitMovReg(regX0, regX21)
	b.emitCall("joss_channel_event_signal")
	b.emitBranch(".arm_timer_thread_loop")

	b.defineLabel(".arm_timer_scan_pending")
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condEQ, ".arm_timer_scan_set_earliest")
	b.emitCmp(regX3, regX20)
	b.emitBranchCond(condGE, ".arm_timer_scan_advance")
	b.defineLabel(".arm_timer_scan_set_earliest")
	b.emitMovReg(regX20, regX3)
	b.defineLabel(".arm_timer_scan_advance")
	b.emitAddImm(regX1, regX2, evTimerNext)
	b.emitBranch(".arm_timer_scan_loop")

	b.defineLabel(".arm_timer_scan_done")
	b.emitLoadDataAddr(regX1, dataOffSchedTimerEarliest)
	b.emitStr(regX20, regX1, 0)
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
		b.emitInst(0x9A829021) // csel x1, x1, x2, ls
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
	b.emitMovReg(regX0, regXZR)
	b.emitEpilog(48)
}

func (b *ARM64Builder) emitARM64SchedShutdown() {
	b.defineLabel("__joss_sched_shutdown")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitLoadDataAddr(regX1, dataOffSchedShutdown)
	b.emitLoadImm64(regX0, 1)
	b.emitStr(regX0, regX1, 0)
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
	if b.target.OS == "windows" {
		b.emitLoadImm64(regX0, 1)
		b.emitDynamicImportCall("KERNEL32.dll", "Sleep")
	} else {
		b.emitDynamicImportCall("c", "sched_yield")
	}
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
}
