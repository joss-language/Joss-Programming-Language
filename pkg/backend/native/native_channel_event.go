package native

import "github.com/jossecurity/joss/pkg/ir"

const (
	channelClass                = "JossNativeChannel"
	dataOffChannelSelect uint32 = 0x0058
)

// Channel operations can publish request allocations to other tasks. An
// explicit owned scope cannot be published because its owner can destroy it.
func (b *MachineCodeBuilder) emitChannelOwnership() {
	b.defineLabel("joss_channel_share_request")
	if b.target.OS != "windows" {
		b.emitX64Form("Mov", x64RCX, x64RDI) // rcx = publish
	}
	b.emitMovRAXData(dataOffActiveArena)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".channel_share_allowed")
	b.emitLeaRDXData(dataOffReqArena)
	b.emitX64Form("Compare", x64RAX, x64RDX)
	b.emitJneLabel(".channel_share_rejected")
	b.defineLabel(".channel_share_allowed")
	b.emitX64Form("Test", x64RCX, x64RCX)
	b.emitJeLabel(".channel_share_done")
	b.emitMovRAXData(dataOffRequestState)
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(nativeRequestOpen))
	b.emitJneLabel(".channel_share_done")
	b.emitX64MoveInt(x64RDX, uint32(nativeRequestShared))
	b.emitMovDataRDX(dataOffRequestState)
	b.defineLabel(".channel_share_done")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Return")
	b.defineLabel(".channel_share_rejected")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Return")

	b.defineLabel("joss_channel_is_valid")
	if b.target.OS != "windows" {
		b.emitX64Form("Mov", x64RCX, x64RDI)
	}
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Compare64Imm32", x64RCX, 0x400000)
	b.emitJbLabel(".channel_validate_return")
	b.emitX64Form("Mov", x64RDX, x64RCX)
	b.emitX64Form("ShiftRight", x64RDX, 48)
	b.emitJneLabel(".channel_validate_return")
	b.emitX64Memory("Load", x64RDX, x64RCX, 0)
	b.emitLeaRCXString(channelClass)
	b.emitX64Form("Compare", x64RDX, x64RCX)
	b.emitX64Form("SetEqual32", x64RAX)
	b.defineLabel(".channel_validate_return")
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitChannelOwnership() {
	b.defineLabel("joss_channel_share_request")
	b.emitMovReg(regX2, regX0) // publish
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_channel_share_allowed")
	b.emitLoadDataAddr(regX1, dataOffReqArena)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condNE, ".arm_channel_share_rejected")
	b.defineLabel(".arm_channel_share_allowed")
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_channel_share_done")
	b.emitLoadDataAddr(regX1, dataOffRequestState)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmpImm(regX0, nativeRequestOpen)
	b.emitBranchCond(condNE, ".arm_channel_share_done")
	b.emitLoadImm64(regX0, nativeRequestShared)
	b.emitStr(regX0, regX1, 0)
	b.defineLabel(".arm_channel_share_done")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
	b.defineLabel(".arm_channel_share_rejected")
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)

	b.defineLabel("joss_channel_is_valid")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condCC, ".arm_channel_invalid")
	b.registers.write(&b.text, "arm64.LsrImm", regX16, regX0, 48) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm_channel_invalid")
	b.emitLdr(regX1, regX0, 0)
	b.emitLoadStringAddr(regX2, channelClass)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condNE, ".arm_channel_invalid")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
	b.defineLabel(".arm_channel_invalid")
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)
}

// A channel waiter owns a one-shot event. Its peer can signal before or after
// the waiter enters the kernel. Only the waiter releases the event.
func (b *MachineCodeBuilder) emitChannelEvents(prog *ir.Program) {
	channels := programUsesAny(prog, "joss_channel_share_request")
	if !channels && !b.usesAsync && !usesFutureCompletion(prog) {
		return
	}
	if channels {
		b.emitChannelOwnership()
	}
	b.emitChannelCancelRegistration(programUsesAny(prog, "fn_cancel"))
	if channels {
		b.defineLabel("joss_channel_lock_new")
		if hasProgramFunction(prog, "__joss_channel_select") || usesFileCursorPermits(b.target, prog) {
			b.emitLeaRDXData(dataOffChannelSelect)
			b.emitX64Form("Mov", x64RAX, x64RDX)
			b.emitX64Form("Return") // mov rax, rdx; ret
		} else {
			b.emitJmpLabel("fn_Mutex_new")
		}
	}
	if b.usesAsync {
		b.emitX64AsyncChannelEvents()
		return
	}
	b.defineLabel("joss_channel_event_new")
	switch b.target.OS {
	case "windows":
		b.emitX64Pair32("Xor32", x64RCX, x64RCX)
		b.emitX64MoveInt(x64RDX, 1)
		b.emitX64Pair32("Xor32", x64R8, x64R8)
		b.emitX64Pair32("Xor32", x64R9, x64R9)
		b.emitChannelEventImport("CreateEventW", "")
	case "darwin":
		b.emitX64Pair32("Xor32", x64RDI, x64RDI) // initial semaphore count = 0
		b.emitChannelEventImport("", "dispatch_semaphore_create")
	default:
		b.emitX64MoveInt(x64RCX, 8)
		b.emitJmpLabel("__joss_gc_alloc")
	}
	b.defineLabel("joss_channel_event_wait")
	if b.target.OS != "windows" {
		b.emitX64Form("Mov", x64RCX, x64RDI) // internal safepoint takes its argument in RCX
	}
	b.emitNativeWaitSafepoint(".channel_event_wait", ".channel_event_wait_platform")
	switch b.target.OS {
	case "windows":
		b.emitX64MoveInt(x64RDX, 0xffffffff) // INFINITE
		b.emitChannelEventImport("WaitForSingleObject", "")
	case "darwin":
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Form("Set64", x64RSI, 0xffffffff) // DISPATCH_TIME_FOREVER
		b.emitChannelEventImport("", "dispatch_semaphore_wait")
	default:
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.defineLabel(".channel_event_recheck")
		b.emitX64Form("CompareMemory", x64RDI, 0)
		b.emitJneLabel(".channel_event_ready")
		b.emitX64MoveInt(x64RSI, uint32(futexWaitPrivate))
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitX64Pair32("Xor32", x64R10, x64R10)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitJmpLabel(".channel_event_recheck")
		b.defineLabel(".channel_event_ready")
		b.emitX64Form("Return")
	}
	b.defineLabel("joss_channel_event_signal")
	switch b.target.OS {
	case "windows":
		b.emitChannelEventImport("SetEvent", "")
	case "darwin":
		b.emitChannelEventImport("", "dispatch_semaphore_signal")
	default:
		b.emitX64Form("Write32", x64RDI, 1) // store-release on x86-64
		b.emitX64MoveInt(x64RSI, uint32(futexWakePrivate))
		b.emitX64MoveInt(x64RDX, 1)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitX64Form("Return")
	}
	b.defineLabel("joss_channel_event_destroy")
	switch b.target.OS {
	case "windows":
		b.emitChannelEventImport("CloseHandle", "")
	case "darwin":
		b.emitChannelEventImport("", "dispatch_release")
	default:
		b.emitX64Form("Return") // the GC owns the futex word
	}
}

func (b *MachineCodeBuilder) emitChannelEventImport(windows, darwin string) {
	if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40)
		b.emitPlatformImportCall("kernel32.dll", windows)
		b.emitX64Form("AddSmall", x64RSP, 40)
	} else {
		b.emitX64Form("SubtractSmall", x64RSP, 8)
		b.emitPlatformImportCall("c", darwin)
		b.emitX64Form("AddSmall", x64RSP, 8)
	}
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitChannelEvents(prog *ir.Program) {
	channels := programUsesAny(prog, "joss_channel_share_request")
	if !channels && !b.usesAsync && !usesFutureCompletion(prog) {
		return
	}
	if channels {
		b.emitChannelOwnership()
	}
	b.emitChannelCancelRegistration(programUsesAny(prog, "fn_cancel"))
	if channels {
		b.defineLabel("joss_channel_lock_new")
		if hasProgramFunction(prog, "__joss_channel_select") || usesFileCursorPermits(b.target, prog) {
			b.emitLoadDataAddr(regX0, dataOffChannelSelect)
			b.emitRet(regX30)
		} else {
			b.emitBranch("fn_Mutex_new")
		}
	}
	if b.usesAsync {
		b.emitARM64AsyncChannelEvents()
		return
	}
	b.defineLabel("joss_channel_event_new")
	switch b.target.OS {
	case "windows":
		b.emitMovReg(regX0, regXZR)
		b.emitLoadImm64(regX1, 1)
		b.emitMovReg(regX2, regXZR)
		b.emitMovReg(regX3, regXZR)
		b.emitChannelEventImport("CreateEventW", "")
	case "darwin":
		b.emitMovReg(regX0, regXZR)
		b.emitChannelEventImport("", "dispatch_semaphore_create")
	default:
		b.emitLoadImm64(regX0, 8)
		b.emitBranch("__joss_gc_alloc")
	}
	b.emitNativeWaitSafepoint("joss_channel_event_wait", ".arm_channel_event_wait_platform")
	switch b.target.OS {
	case "windows":
		b.emitLoadImm64(regX1, 0xffffffff)
		b.emitChannelEventImport("WaitForSingleObject", "")
	case "darwin":
		b.emitLoadImm64(regX1, ^uint64(0))
		b.emitChannelEventImport("", "dispatch_semaphore_wait")
	default:
		b.emitMovReg(regX7, regX0)
		b.defineLabel(".arm_channel_event_recheck")
		b.registers.write(&b.text, "arm64.LdarW", regX6, regX7) // ldar w6, [x7]
		b.emitCmp(regX6, regXZR)
		b.emitBranchCond(condNE, ".arm_channel_event_ready")
		b.emitMovReg(regX0, regX7)
		b.emitLoadImm64(regX1, futexWaitPrivate)
		b.emitMovReg(regX2, regXZR)
		b.emitMovReg(regX3, regXZR)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
		b.emitBranch(".arm_channel_event_recheck")
		b.defineLabel(".arm_channel_event_ready")
		b.emitRet(regX30)
	}
	b.defineLabel("joss_channel_event_signal")
	switch b.target.OS {
	case "windows":
		b.emitChannelEventImport("SetEvent", "")
	case "darwin":
		b.emitChannelEventImport("", "dispatch_semaphore_signal")
	default:
		b.emitLoadImm64(regX2, 1)
		b.registers.write(&b.text, "arm64.StlrW", regX2, regX0) // stlr w2, [x0]
		b.emitLoadImm64(regX1, futexWakePrivate)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
		b.emitRet(regX30)
	}
	b.defineLabel("joss_channel_event_destroy")
	switch b.target.OS {
	case "windows":
		b.emitChannelEventImport("CloseHandle", "")
	case "darwin":
		b.emitChannelEventImport("", "dispatch_release")
	default:
		b.emitRet(regX30)
	}
}

func (b *ARM64Builder) emitChannelEventImport(windows, darwin string) {
	b.emitProlog(16)
	if b.target.OS == "windows" {
		b.emitDynamicImportCall("kernel32.dll", windows)
	} else {
		b.emitDynamicImportCall("c", darwin)
	}
	b.emitEpilog(16)
}

// Registration and cancellation share one lock. The waiter removes its event
// under that lock before cleanup, so a canceller cannot signal a freed event.
// An already cancelled worker skips blocking. The Joss queue code determines
// whether the channel operation committed before cleanup acquired its lock.
func (b *MachineCodeBuilder) emitChannelCancelRegistration(enabled bool) {
	b.defineLabel("joss_channel_event_register")
	if !enabled {
		b.defineLabel("__joss_event_register")
		b.emitX64MoveInt(x64RAX, 1)
		b.emitX64Form("Return")
		return
	}
	if b.target.OS != "windows" {
		b.emitX64Form("Mov", x64RCX, x64RDI) // rcx = event (incoming SysV arg)
	}
	b.defineLabel("__joss_event_register")
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".channel_cancel_register_ready")
	b.emitX64Form("Mov", x64R8, x64RAX) // r8 = current Future
	b.emitFutureCancelLock(".channel_cancel_register")
	b.emitMovX64(2, 1)
	b.emitMovX64(1, 8)
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitCallLabel("fn___joss_future_wait_update")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Form("Return")
	b.defineLabel(".channel_cancel_register_ready")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitChannelCancelRegistration(enabled bool) {
	b.defineLabel("joss_channel_event_register")
	if enabled {
		b.emitLoadDataAddr(regX4, dataOffGCWorkerFuture)
		b.emitLdr(regX4, regX4, 0)
		b.emitCmp(regX4, regXZR)
		b.emitBranchCond(condEQ, ".arm_channel_cancel_register_ready")
		b.emitFutureCancelLock(".arm_channel_cancel_register")
		b.emitProlog(16)
		b.emitMovReg(regX1, regX0)
		b.emitMovReg(regX0, regX4)
		b.emitCall("fn___joss_future_wait_update")
		b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
		b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
		b.emitEpilog(16)
		b.defineLabel(".arm_channel_cancel_register_ready")
	}
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
}

func (b *MachineCodeBuilder) emitX64AsyncChannelEvents() {
	b.defineLabel("joss_channel_event_new")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitSchedSpinLock(dataOffSchedLock, ".ev_new_pop")
	b.emitMovRAXData(dataOffSchedFreeEvents)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".ev_new_pop_ok")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitX64MoveInt(x64RCX, 0x1000) // 4096 bytes
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".ev_new_oom")
	// Carve 4096 bytes into 128 x 32-byte JossEvents; return first, push remaining 127 to freelist
	b.emitX64Memory("Address", x64RDX, x64RAX, 32)   // rdx = page + 32
	b.emitX64Form("Mov", x64R8, x64RAX)              // r8 = page (return value)
	b.emitX64Memory("Address", x64RCX, x64RAX, 4096) // lea rcx, [rax + 4096]
	b.defineLabel(".ev_new_carve_loop")
	b.emitX64Memory("Address", x64RAX, x64RDX, int32(nativeEventSize)) // rax = rdx + 32
	b.emitX64Form("Compare", x64RAX, x64RCX)                           // cmp rax, rcx
	b.emitJaeLabel(".ev_new_carve_last")
	b.emitX64Memory("Store", x64RAX, x64RDX, 0) // [rdx] = rdx + 32
	b.emitX64Form("Mov", x64RDX, x64RAX)        // rdx = rax
	b.emitJmpLabel(".ev_new_carve_loop")
	b.defineLabel(".ev_new_carve_last")
	b.emitSchedSpinLock(dataOffSchedLock, ".ev_new_push_slab")
	b.emitMovRAXData(dataOffSchedFreeEvents)
	b.emitX64Memory("Store", x64RAX, x64RDX, 0) // last->next = old head
	b.emitX64Memory("Address", x64RCX, x64R8, int32(nativeEventSize))
	b.emitMovDataRCX(dataOffSchedFreeEvents)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitMovX64(0, 8) // rax = first event (already zeroed by alloc_pages)
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
	b.defineLabel(".ev_new_pop_ok")
	b.emitX64Memory("Load", x64RDX, x64RAX, 0)
	b.emitMovDataRDX(dataOffSchedFreeEvents)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	for _, off := range []byte{evState, evOSEvent, evTimerNext, evTimerDeadline} {
		b.emitX64Form("Write64At", x64RAX, uint32(off), 0)
	}
	b.defineLabel(".ev_new_oom")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")

	b.defineLabel("joss_channel_event_wait")
	if b.target.OS != "windows" {
		b.emitX64Form("Mov", x64RCX, x64RDI) // mov rcx, rdi
	}
	b.defineLabel(".channel_event_wait")
	b.emitX64Form("Compare64MemoryOffset8", x64RCX, uint32(evState), 1)
	b.emitJeLabel(".ev_wait_fast_ret")
	b.emitX64Register("Push", x64RBX, x64R12)
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitMovX64(3, 1) // rbx = ev
	b.emitCallLabel("__joss_thread_data")
	b.emitX64Form("LoadOffset8", x64R12, x64RAX, uint32(byte(dataOffGCWorkerFuture))) // r12 = workerFuture
	b.emitX64Form("Test", x64R12, x64R12)
	b.emitJeLabel(".ev_wait_entry_thread")
	// M:N task suspension
	b.emitX64Form("LoadOffset32", x64R12, x64RAX, dataOffSchedCurrentTask) // r12 = tcb
	b.emitX64Form("Write64MemoryStackOffset8", x64R12, uint32(tcbStatus))
	b.emitX64Form("Word32", taskStatusParking)
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("AtomicCompareExchange64", x64R12, x64RBX) // xor eax,eax; lock cmpxchg [rbx], r12
	b.emitJeLabel(".ev_wait_task_park")
	b.emitX64Form("Write64MemoryStackOffset8", x64R12, uint32(tcbStatus))
	b.emitX64Form("Word32", taskStatusRunning)
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.emitX64Form("Return")
	b.defineLabel(".ev_wait_task_park")
	b.emitMovX64(1, 12) // rcx = tcb
	b.emitCallLabel("__joss_sched_park_switch")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.emitX64Form("Return")

	// Entry thread OS wait
	b.defineLabel(".ev_wait_entry_thread")
	switch b.target.OS {
	case "windows":
		b.emitX64Form("Compare64MemoryOffset8", x64RBX, uint32(evOSEvent), 0)
		b.emitJneLabel(".ev_wait_entry_cas")
		b.emitX64Pair32("Xor32", x64RCX, x64RCX)
		b.emitX64MoveInt(x64RDX, 1)
		b.emitX64Pair32("Xor32", x64R8, x64R8)
		b.emitX64Pair32("Xor32", x64R9, x64R9)
		b.emitPlatformImportCall("kernel32.dll", "CreateEventW")
		b.emitX64Memory("Store", x64RAX, x64RBX, int32(evOSEvent))
	case "darwin":
		b.emitX64Form("Compare64MemoryOffset8", x64RBX, uint32(evOSEvent), 0)
		b.emitJneLabel(".ev_wait_entry_cas")
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Pair32("Xor32", x64RDI, x64RDI)
		b.emitPlatformImportCall("c", "dispatch_semaphore_create")
		b.emitX64Register("Pop", x64RSI, x64RDI)
		b.emitX64Memory("Store", x64RAX, x64RBX, int32(evOSEvent))
	}
	b.defineLabel(".ev_wait_entry_cas")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Set64", x64RDX, 0xffffffff)               // xor eax,eax; mov rdx,-1
	b.emitX64Form("AtomicCompareExchange64", x64RDX, x64RBX) // lock cmpxchg [rbx], rdx
	b.emitJneLabel(".ev_wait_entry_done")
	switch b.target.OS {
	case "windows":
		b.emitX64Memory("Load", x64RCX, x64RBX, int32(evOSEvent))
		b.emitX64MoveInt(x64RDX, 0xffffffff)
		b.emitPlatformImportCall("kernel32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Memory("Load", x64RDI, x64RBX, int32(evOSEvent))
		b.emitX64Form("Set64", x64RSI, 0xffffffff)
		b.emitPlatformImportCall("c", "dispatch_semaphore_wait")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	default:
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Memory("Address", x64RDI, x64RBX, int32(evOSEvent))
		b.defineLabel(".ev_wait_linux_recheck")
		b.emitX64Form("CompareMemory", x64RDI, 0)
		b.emitJneLabel(".ev_wait_linux_ready")
		b.emitX64MoveInt(x64RSI, uint32(futexWaitPrivate))
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitX64Pair32("Xor32", x64R10, x64R10)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitJmpLabel(".ev_wait_linux_recheck")
		b.defineLabel(".ev_wait_linux_ready")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	b.defineLabel(".ev_wait_entry_done")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.defineLabel(".ev_wait_fast_ret")
	b.emitX64Form("Return")

	b.defineLabel("joss_channel_event_signal")
	if b.target.OS != "windows" {
		b.emitX64Form("Mov", x64RCX, x64RDI) // mov rcx, rdi
	}
	b.emitX64Form("Test", x64RCX, x64RCX)
	b.emitJeLabel(".ev_signal_ret")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Exchange64", x64RAX, x64RCX) // xchg [rcx], rax
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".ev_signal_ret")
	b.emitX64Form("Compare64Imm8", x64RAX, 1)
	b.emitJeLabel(".ev_signal_ret")
	b.emitX64Form("Compare64Imm8", x64RAX, 255) // cmp rax, -1
	b.emitJeLabel(".ev_signal_os")
	// rax = waiting TCB*
	b.emitX64MoveInt(x64RDX, uint32(taskStatusWoken))
	b.emitX64Form("Exchange64Offset8", x64RDX, x64RAX, uint32(tcbStatus)) // xchg [rax+tcbStatus], rdx
	b.emitX64Form("Compare64Imm8", x64RDX, uint32(taskStatusParked))
	b.emitJneLabel(".ev_signal_ret")
	b.emitMovX64(1, 0) // rcx = tcb
	b.emitJmpLabel("__joss_sched_enqueue")
	b.defineLabel(".ev_signal_os")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	switch b.target.OS {
	case "windows":
		b.emitX64Memory("Load", x64RCX, x64RCX, int32(evOSEvent))
		b.emitPlatformImportCall("kernel32.dll", "SetEvent")
	case "darwin":
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Memory("Load", x64RDI, x64RCX, int32(evOSEvent))
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	default:
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Memory("Address", x64RDI, x64RCX, int32(evOSEvent))
		b.emitX64Form("Write32", x64RDI, 1)
		b.emitX64MoveInt(x64RSI, uint32(futexWakePrivate))
		b.emitX64MoveInt(x64RDX, 1)
		b.emitX64MoveInt(x64RAX, 202)
		b.emitX64Form("Syscall")
		b.emitX64Register("Pop", x64RSI, x64RDI)
	}
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.defineLabel(".ev_signal_ret")
	b.emitX64Form("Return")

	b.defineLabel("joss_channel_event_destroy")
	if b.target.OS != "windows" {
		b.emitX64Form("Mov", x64RCX, x64RDI) // mov rcx, rdi
	}
	b.emitX64Form("Test", x64RCX, x64RCX)
	b.emitJeLabel(".ev_destroy_ret")
	b.emitX64Register("Push", x64RBX)
	b.emitX64Form("SubtractSmall", x64RSP, 32)
	b.emitMovX64(3, 1) // rbx = ev
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitX64Memory("Load", x64RCX, x64RBX, int32(evOSEvent))
		b.emitX64Form("Test", x64RCX, x64RCX)
		b.emitJeLabel(".ev_destroy_pool")
		if b.target.OS == "windows" {
			b.emitPlatformImportCall("kernel32.dll", "CloseHandle")
		} else {
			b.emitX64Register("Push", x64RDI, x64RSI)
			b.emitX64Form("Mov", x64RDI, x64RCX)
			b.emitPlatformImportCall("c", "dispatch_release")
			b.emitX64Register("Pop", x64RSI, x64RDI)
		}
		b.defineLabel(".ev_destroy_pool")
	}
	b.emitSchedSpinLock(dataOffSchedLock, ".ev_destroy_push")
	b.emitMovRAXData(dataOffSchedFreeEvents)
	b.emitX64Memory("Store", x64RAX, x64RBX, 0) // ev->next = head
	b.emitMovX64(1, 3)
	b.emitMovDataRCX(dataOffSchedFreeEvents)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitX64Form("AddSmall", x64RSP, 32)
	b.emitX64Register("Pop", x64RBX)
	b.defineLabel(".ev_destroy_ret")
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitARM64AsyncChannelEvents() {
	b.defineLabel("joss_channel_event_new")
	b.emitProlog(16)
	b.emitSchedSpinLock(dataOffSchedLock, ".arm_ev_new_pop")
	b.emitLoadDataAddr(regX1, dataOffSchedFreeEvents)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_new_pop_ok")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitLoadImm64(regX0, 4096)
	b.emitCall("__joss_os_alloc_pages")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_ev_new_oom")
	b.emitAddImm(regX1, regX0, nativeEventSize) // x1 = page + 32
	b.emitLoadImm64(regX2, 4096)
	b.emitAdd(regX3, regX0, regX2) // x3 = page + 4096
	b.emitMovReg(regX2, regX1)     // x2 = cursor
	b.defineLabel(".arm_ev_new_carve_loop")
	b.emitAddImm(regX4, regX2, nativeEventSize)
	b.emitCmp(regX4, regX3)
	b.emitBranchCond(condCS, ".arm_ev_new_carve_last")
	b.emitStr(regX4, regX2, 0)
	b.emitMovReg(regX2, regX4)
	b.emitBranch(".arm_ev_new_carve_loop")
	b.defineLabel(".arm_ev_new_carve_last")
	b.emitSchedSpinLock(dataOffSchedLock, ".arm_ev_new_push_slab")
	b.emitLoadDataAddr(regX4, dataOffSchedFreeEvents)
	b.emitLdr(regX5, regX4, 0)
	b.emitStr(regX5, regX2, 0)
	b.emitStr(regX1, regX4, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitEpilog(16)
	b.defineLabel(".arm_ev_new_pop_ok")
	b.emitLdr(regX2, regX0, 0)
	b.emitStr(regX2, regX1, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitStr(regXZR, regX0, evState)
	b.emitStr(regXZR, regX0, evOSEvent)
	b.emitStr(regXZR, regX0, evTimerNext)
	b.emitStr(regXZR, regX0, evTimerDeadline)
	b.defineLabel(".arm_ev_new_oom")
	b.emitEpilog(16)

	b.defineLabel("joss_channel_event_wait")
	b.registers.write(&b.text, "arm64.Ldar", regX1, regX0) // ldar x1, [x0]
	b.emitCmpImm(regX1, 1)
	b.emitBranchCond(condEQ, ".arm_ev_wait_fast_ret")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0)
	b.emitCall("__joss_thread_data")
	b.emitLdr(regX1, regX16, dataOffGCWorkerFuture)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_ev_wait_entry")
	// M:N task suspension
	b.emitLdr(regX20, regX16, dataOffSchedCurrentTask)
	b.emitLoadImm64(regX1, taskStatusParking)
	b.emitStr(regX1, regX20, tcbStatus)
	b.defineLabel(".arm_ev_wait_task_cas")
	b.registers.write(&b.text, "arm64.Ldaxr", regX1, regX19) // ldaxr x1, [x19]
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_wait_task_signaled")
	b.registers.write(&b.text, "arm64.Stlxr", regX2, regX20, regX19) // stlxr w2, x20, [x19]
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_wait_task_cas")
	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_sched_park_switch")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)
	b.defineLabel(".arm_ev_wait_task_signaled")
	b.registers.write(&b.text, "arm64.Clrex") // clrex
	b.emitLoadImm64(regX1, taskStatusRunning)
	b.emitStr(regX1, regX20, tcbStatus)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)

	b.defineLabel(".arm_ev_wait_entry")
	switch b.target.OS {
	case "windows":
		b.emitLdr(regX0, regX19, evOSEvent)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_ev_wait_entry_cas")
		b.emitMovReg(regX0, regXZR)
		b.emitLoadImm64(regX1, 1)
		b.emitMovReg(regX2, regXZR)
		b.emitMovReg(regX3, regXZR)
		b.emitDynamicImportCall("kernel32.dll", "CreateEventW")
		b.emitStr(regX0, regX19, evOSEvent)
	case "darwin":
		b.emitLdr(regX0, regX19, evOSEvent)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_ev_wait_entry_cas")
		b.emitMovReg(regX0, regXZR)
		b.emitDynamicImportCall("c", "dispatch_semaphore_create")
		b.emitStr(regX0, regX19, evOSEvent)
	}
	b.defineLabel(".arm_ev_wait_entry_cas")
	b.emitLoadImm64(regX3, ^uint64(0))
	b.defineLabel(".arm_ev_wait_entry_cas_loop")
	b.registers.write(&b.text, "arm64.Ldaxr", regX1, regX19) // ldaxr x1, [x19]
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_wait_entry_cas_fail")
	b.registers.write(&b.text, "arm64.Stlxr", regX2, regX3, regX19) // stlxr w2, x3, [x19]
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_wait_entry_cas_loop")
	switch b.target.OS {
	case "windows":
		b.emitLdr(regX0, regX19, evOSEvent)
		b.emitLoadImm64(regX1, 0xFFFFFFFF)
		b.emitDynamicImportCall("kernel32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitLdr(regX0, regX19, evOSEvent)
		b.emitLoadImm64(regX1, ^uint64(0))
		b.emitDynamicImportCall("c", "dispatch_semaphore_wait")
	default:
		b.emitAddImm(regX7, regX19, evOSEvent)
		b.defineLabel(".arm_ev_wait_linux_recheck")
		b.registers.write(&b.text, "arm64.LdarW", regX6, regX7) // ldar w6, [x7]
		b.emitCmp(regX6, regXZR)
		b.emitBranchCond(condNE, ".arm_ev_wait_entry_done")
		b.emitMovReg(regX0, regX7)
		b.emitLoadImm64(regX1, futexWaitPrivate)
		b.emitMovReg(regX2, regXZR)
		b.emitMovReg(regX3, regXZR)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
		b.emitBranch(".arm_ev_wait_linux_recheck")
	}
	b.emitBranch(".arm_ev_wait_entry_done")
	b.defineLabel(".arm_ev_wait_entry_cas_fail")
	b.registers.write(&b.text, "arm64.Clrex") // clrex
	b.defineLabel(".arm_ev_wait_entry_done")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)
	b.defineLabel(".arm_ev_wait_fast_ret")
	b.emitRet(regX30)

	b.defineLabel("joss_channel_event_signal")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_ev_signal_ret")
	b.emitLoadImm64(regX2, 1)
	b.defineLabel(".arm_ev_signal_xchg")
	b.registers.write(&b.text, "arm64.Ldaxr", regX1, regX0)        // ldaxr x1, [x0]
	b.registers.write(&b.text, "arm64.Stlxr", regX3, regX2, regX0) // stlxr w3, x2, [x0]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_signal_xchg")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_ev_signal_ret")
	b.emitCmpImm(regX1, 1)
	b.emitBranchCond(condEQ, ".arm_ev_signal_ret")
	b.emitLoadImm64(regX2, ^uint64(0))
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condEQ, ".arm_ev_signal_os")
	// x1 = waiting TCB*
	b.emitAddImm(regX2, regX1, tcbStatus)
	b.emitLoadImm64(regX3, taskStatusWoken)
	b.defineLabel(".arm_ev_signal_tcb_xchg")
	b.registers.write(&b.text, "arm64.Ldaxr", regX4, regX2)        // ldaxr x4, [x2]
	b.registers.write(&b.text, "arm64.Stlxr", regX5, regX3, regX2) // stlxr w5, x3, [x2]
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_signal_tcb_xchg")
	b.emitCmpImm(regX4, taskStatusParked)
	b.emitBranchCond(condNE, ".arm_ev_signal_ret")
	b.emitMovReg(regX0, regX1)
	b.emitBranch("__joss_sched_enqueue")
	b.defineLabel(".arm_ev_signal_os")
	b.emitProlog(16)
	switch b.target.OS {
	case "windows":
		b.emitLdr(regX0, regX0, evOSEvent)
		b.emitDynamicImportCall("kernel32.dll", "SetEvent")
	case "darwin":
		b.emitLdr(regX0, regX0, evOSEvent)
		b.emitDynamicImportCall("c", "dispatch_semaphore_signal")
	default:
		b.emitAddImm(regX0, regX0, evOSEvent)
		b.emitLoadImm64(regX2, 1)
		b.registers.write(&b.text, "arm64.StlrW", regX2, regX0) // stlr w2, [x0]
		b.emitLoadImm64(regX1, futexWakePrivate)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
	}
	b.emitEpilog(16)
	b.defineLabel(".arm_ev_signal_ret")
	b.emitRet(regX30)

	b.defineLabel("joss_channel_event_destroy")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_ev_destroy_ret")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0)
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitLdr(regX0, regX19, evOSEvent)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_ev_destroy_pool")
		if b.target.OS == "windows" {
			b.emitDynamicImportCall("kernel32.dll", "CloseHandle")
		} else {
			b.emitDynamicImportCall("c", "dispatch_release")
		}
		b.defineLabel(".arm_ev_destroy_pool")
	}
	b.emitSchedSpinLock(dataOffSchedLock, ".arm_ev_destroy_push")
	b.emitLoadDataAddr(regX1, dataOffSchedFreeEvents)
	b.emitLdr(regX2, regX1, 0)
	b.emitStr(regX2, regX19, 0)
	b.emitStr(regX19, regX1, 0)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
	b.defineLabel(".arm_ev_destroy_ret")
	b.emitRet(regX30)
}
