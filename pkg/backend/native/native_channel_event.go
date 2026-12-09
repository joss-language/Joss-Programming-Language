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
		b.emitBytes(0x48, 0x89, 0xF9) // rcx = publish
	}
	b.emitMovRAXData(dataOffActiveArena)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".channel_share_allowed")
	b.emitLeaRDXData(dataOffReqArena)
	b.emitBytes(0x48, 0x39, 0xD0)
	b.emitJneLabel(".channel_share_rejected")
	b.defineLabel(".channel_share_allowed")
	b.emitBytes(0x48, 0x85, 0xC9)
	b.emitJeLabel(".channel_share_done")
	b.emitMovRAXData(dataOffRequestState)
	b.emitBytes(0x48, 0x83, 0xF8, nativeRequestOpen)
	b.emitJneLabel(".channel_share_done")
	b.emitBytes(0xBA, nativeRequestShared, 0, 0, 0)
	b.emitMovDataRDX(dataOffRequestState)
	b.defineLabel(".channel_share_done")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0xC3)
	b.defineLabel(".channel_share_rejected")
	b.emitBytes(0x31, 0xC0, 0xC3)

	b.defineLabel("joss_channel_is_valid")
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xF9)
	}
	b.emitBytes(0x31, 0xC0, 0x48, 0x81, 0xF9, 0, 0, 0x40, 0)
	b.emitJbLabel(".channel_validate_return")
	b.emitBytes(0x48, 0x89, 0xCA, 0x48, 0xC1, 0xEA, 48)
	b.emitJneLabel(".channel_validate_return")
	b.emitBytes(0x48, 0x8B, 0x11)
	b.emitLeaRCXString(channelClass)
	b.emitBytes(0x48, 0x39, 0xCA, 0x0F, 0x94, 0xC0)
	b.defineLabel(".channel_validate_return")
	b.emitBytes(0xC3)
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
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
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
	if !channels && !b.usesAsync && !usesFutureCompletion(prog) && !usesCancellableTimers(prog) {
		return
	}
	if channels {
		b.emitChannelOwnership()
	}
	b.emitChannelCancelRegistration(programUsesAny(prog, "cancel"))
	if channels {
		b.defineLabel("joss_channel_lock_new")
		if hasProgramFunction(prog, "__joss_channel_select") || usesLinuxIOCancellation(b.target, prog) && programUsesAny(prog, "joss_file_ring_slot") {
			b.emitLeaRDXData(dataOffChannelSelect)
			b.emitBytes(0x48, 0x89, 0xD0, 0xC3) // mov rax, rdx; ret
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
		b.emitBytes(0x31, 0xC9, 0xBA, 1, 0, 0, 0, 0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9)
		b.emitChannelEventImport("CreateEventW", "")
	case "darwin":
		b.emitBytes(0x31, 0xFF) // initial semaphore count = 0
		b.emitChannelEventImport("", "dispatch_semaphore_create")
	default:
		b.emitBytes(0xB9, 8, 0, 0, 0)
		b.emitJmpLabel("__joss_gc_alloc")
	}
	b.defineLabel("joss_channel_event_wait")
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xF9) // internal safepoint takes its argument in RCX
	}
	b.emitNativeWaitSafepoint(".channel_event_wait", ".channel_event_wait_platform")
	switch b.target.OS {
	case "windows":
		b.emitBytes(0xBA, 0xFF, 0xFF, 0xFF, 0xFF) // INFINITE
		b.emitChannelEventImport("WaitForSingleObject", "")
	case "darwin":
		b.emitBytes(0x48, 0x89, 0xCF, 0x48, 0xC7, 0xC6, 0xFF, 0xFF, 0xFF, 0xFF) // DISPATCH_TIME_FOREVER
		b.emitChannelEventImport("", "dispatch_semaphore_wait")
	default:
		b.emitBytes(0x48, 0x89, 0xCF)
		b.defineLabel(".channel_event_recheck")
		b.emitBytes(0x83, 0x3F, 0)
		b.emitJneLabel(".channel_event_ready")
		b.emitBytes(0xBE, futexWaitPrivate, 0, 0, 0, 0x31, 0xD2, 0x45, 0x31, 0xD2)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05)
		b.emitJmpLabel(".channel_event_recheck")
		b.defineLabel(".channel_event_ready")
		b.emitBytes(0xC3)
	}
	b.defineLabel("joss_channel_event_signal")
	switch b.target.OS {
	case "windows":
		b.emitChannelEventImport("SetEvent", "")
	case "darwin":
		b.emitChannelEventImport("", "dispatch_semaphore_signal")
	default:
		b.emitBytes(0xC7, 0x07, 1, 0, 0, 0) // store-release on x86-64
		b.emitBytes(0xBE, futexWakePrivate, 0, 0, 0, 0xBA, 1, 0, 0, 0)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05, 0xC3)
	}
	b.defineLabel("joss_channel_event_destroy")
	switch b.target.OS {
	case "windows":
		b.emitChannelEventImport("CloseHandle", "")
	case "darwin":
		b.emitChannelEventImport("", "dispatch_release")
	default:
		b.emitBytes(0xC3) // the GC owns the futex word
	}
}

func (b *MachineCodeBuilder) emitChannelEventImport(windows, darwin string) {
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 0x28)
		b.emitPlatformImportCall("kernel32.dll", windows)
		b.emitBytes(0x48, 0x83, 0xC4, 0x28)
	} else {
		b.emitBytes(0x48, 0x83, 0xEC, 8)
		b.emitPlatformImportCall("c", darwin)
		b.emitBytes(0x48, 0x83, 0xC4, 8)
	}
	b.emitBytes(0xC3)
}

func (b *ARM64Builder) emitChannelEvents(prog *ir.Program) {
	channels := programUsesAny(prog, "joss_channel_share_request")
	if !channels && !b.usesAsync && !usesFutureCompletion(prog) && !usesCancellableTimers(prog) {
		return
	}
	if channels {
		b.emitChannelOwnership()
	}
	b.emitChannelCancelRegistration(programUsesAny(prog, "cancel"))
	if channels {
		b.defineLabel("joss_channel_lock_new")
		if hasProgramFunction(prog, "__joss_channel_select") || usesLinuxIOCancellation(b.target, prog) && programUsesAny(prog, "joss_file_ring_slot") {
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
		b.emitInst(0x88DFFCE6) // ldar w6, [x7]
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
		b.emitInst(0x889FFC02) // stlr w2, [x0]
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
		b.emitBytes(0xB8, 1, 0, 0, 0, 0xC3)
		return
	}
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xF9) // rcx = event (incoming SysV arg)
	}
	b.defineLabel("__joss_event_register")
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".channel_cancel_register_ready")
	b.emitBytes(0x49, 0x89, 0xC0) // r8 = current Future
	b.emitFutureCancelLock(".channel_cancel_register")
	b.emitBytes(0x49, 0x89, 0x48, futureWaitEvent)                                     // zero unregisters
	b.emitBytes(0x31, 0xC0, 0x41, 0x83, 0x78, futureCancelOffset, 0, 0x0F, 0x94, 0xC0) // eax = !cancelled
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0, 0xC3)
	b.defineLabel(".channel_cancel_register_ready")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0xC3)
}

func (b *ARM64Builder) emitChannelCancelRegistration(enabled bool) {
	b.defineLabel("joss_channel_event_register")
	if enabled {
		b.emitLoadDataAddr(regX4, dataOffGCWorkerFuture)
		b.emitLdr(regX4, regX4, 0)
		b.emitCmp(regX4, regXZR)
		b.emitBranchCond(condEQ, ".arm_channel_cancel_register_ready")
		b.emitFutureCancelLock(".arm_channel_cancel_register")
		b.emitStr(regX0, regX4, futureWaitEvent)
		b.emitLdr(regX0, regX4, futureCancelOffset)
		b.emitCmp(regX0, regXZR)
		b.emitInst(0x889FFC3F) // stlr wzr,[x1]
		b.emitBranchCond(condEQ, ".arm_channel_cancel_register_ready")
		b.emitMovReg(regX0, regXZR)
		b.emitRet(regX30)
		b.defineLabel(".arm_channel_cancel_register_ready")
	}
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
}

func (b *MachineCodeBuilder) emitX64AsyncChannelEvents() {
	b.defineLabel("joss_channel_event_new")
	b.emitBytes(0x48, 0x83, 0xEC, 40)
	b.emitSchedSpinLock(dataOffSchedLock, ".ev_new_pop")
	b.emitMovRAXData(dataOffSchedFreeEvents)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".ev_new_pop_ok")
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitBytes(0xB9, 0x00, 0x10, 0x00, 0x00) // 4096 bytes
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".ev_new_oom")
	// Carve 4096 bytes into 128 x 32-byte JossEvents; return first, push remaining 127 to freelist
	b.emitBytes(0x48, 0x8D, 0x50, 32) // rdx = page + 32
	b.emitBytes(0x49, 0x89, 0xC0)     // r8 = page (return value)
	b.emitBytes(0x48, 0x8D, 0x88)     // lea rcx, [rax + 4096]
	b.emitU32(4096)
	b.defineLabel(".ev_new_carve_loop")
	b.emitBytes(0x48, 0x8D, 0x42, nativeEventSize) // rax = rdx + 32
	b.emitBytes(0x48, 0x39, 0xC8)                  // cmp rax, rcx
	b.emitJaeLabel(".ev_new_carve_last")
	b.emitBytes(0x48, 0x89, 0x02) // [rdx] = rdx + 32
	b.emitBytes(0x48, 0x89, 0xC2) // rdx = rax
	b.emitJmpLabel(".ev_new_carve_loop")
	b.defineLabel(".ev_new_carve_last")
	b.emitSchedSpinLock(dataOffSchedLock, ".ev_new_push_slab")
	b.emitMovRAXData(dataOffSchedFreeEvents)
	b.emitBytes(0x48, 0x89, 0x02) // last->next = old head
	b.emitBytes(0x49, 0x8D, 0x48, nativeEventSize)
	b.emitMovDataRCX(dataOffSchedFreeEvents)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitMovX64(0, 8) // rax = first event (already zeroed by alloc_pages)
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0xC3)
	b.defineLabel(".ev_new_pop_ok")
	b.emitBytes(0x48, 0x8B, 0x10)
	b.emitMovDataRDX(dataOffSchedFreeEvents)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	for _, off := range []byte{evState, evOSEvent, evTimerNext, evTimerDeadline} {
		b.emitBytes(0x48, 0xC7, 0x40, off, 0, 0, 0, 0)
	}
	b.defineLabel(".ev_new_oom")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0xC3)

	b.defineLabel("joss_channel_event_wait")
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
	}
	b.defineLabel(".channel_event_wait")
	b.emitBytes(0x48, 0x83, 0x79, evState, 1)
	b.emitJeLabel(".ev_wait_fast_ret")
	b.emitBytes(0x53, 0x41, 0x54, 0x48, 0x83, 0xEC, 40)
	b.emitMovX64(3, 1) // rbx = ev
	b.emitCallLabel("__joss_thread_data")
	b.emitBytes(0x4C, 0x8B, 0x60, byte(dataOffGCWorkerFuture)) // r12 = workerFuture
	b.emitBytes(0x4D, 0x85, 0xE4)
	b.emitJeLabel(".ev_wait_entry_thread")
	// M:N task suspension
	b.emitBytes(0x4C, 0x8B, 0xA0)
	b.emitU32(dataOffSchedCurrentTask) // r12 = tcb
	b.emitBytes(0x49, 0xC7, 0x44, 0x24, tcbStatus)
	b.emitU32(taskStatusParking)
	b.emitBytes(0x31, 0xC0, 0xF0, 0x4C, 0x0F, 0xB1, 0x23) // xor eax,eax; lock cmpxchg [rbx], r12
	b.emitJeLabel(".ev_wait_task_park")
	b.emitBytes(0x49, 0xC7, 0x44, 0x24, tcbStatus)
	b.emitU32(taskStatusRunning)
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5C, 0x5B, 0xC3)
	b.defineLabel(".ev_wait_task_park")
	b.emitMovX64(1, 12) // rcx = tcb
	b.emitCallLabel("__joss_sched_park_switch")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5C, 0x5B, 0xC3)

	// Entry thread OS wait
	b.defineLabel(".ev_wait_entry_thread")
	switch b.target.OS {
	case "windows":
		b.emitBytes(0x48, 0x83, 0x7B, evOSEvent, 0)
		b.emitJneLabel(".ev_wait_entry_cas")
		b.emitBytes(0x31, 0xC9, 0xBA, 1, 0, 0, 0, 0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9)
		b.emitPlatformImportCall("kernel32.dll", "CreateEventW")
		b.emitBytes(0x48, 0x89, 0x43, evOSEvent)
	case "darwin":
		b.emitBytes(0x48, 0x83, 0x7B, evOSEvent, 0)
		b.emitJneLabel(".ev_wait_entry_cas")
		b.emitBytes(0x57, 0x31, 0xFF)
		b.emitPlatformImportCall("c", "dispatch_semaphore_create")
		b.emitBytes(0x5F, 0x48, 0x89, 0x43, evOSEvent)
	}
	b.defineLabel(".ev_wait_entry_cas")
	b.emitBytes(0x31, 0xC0, 0x48, 0xC7, 0xC2, 0xFF, 0xFF, 0xFF, 0xFF) // xor eax,eax; mov rdx,-1
	b.emitBytes(0xF0, 0x48, 0x0F, 0xB1, 0x13)                         // lock cmpxchg [rbx], rdx
	b.emitJneLabel(".ev_wait_entry_done")
	switch b.target.OS {
	case "windows":
		b.emitBytes(0x48, 0x8B, 0x4B, evOSEvent)
		b.emitBytes(0xBA, 0xFF, 0xFF, 0xFF, 0xFF)
		b.emitPlatformImportCall("kernel32.dll", "WaitForSingleObject")
	case "darwin":
		b.emitBytes(0x57, 0x56)
		b.emitBytes(0x48, 0x8B, 0x7B, evOSEvent, 0x48, 0xC7, 0xC6, 0xFF, 0xFF, 0xFF, 0xFF)
		b.emitPlatformImportCall("c", "dispatch_semaphore_wait")
		b.emitBytes(0x5E, 0x5F)
	default:
		b.emitBytes(0x57, 0x56)
		b.emitBytes(0x48, 0x8D, 0x7B, evOSEvent)
		b.defineLabel(".ev_wait_linux_recheck")
		b.emitBytes(0x83, 0x3F, 0)
		b.emitJneLabel(".ev_wait_linux_ready")
		b.emitBytes(0xBE, futexWaitPrivate, 0, 0, 0, 0x31, 0xD2, 0x45, 0x31, 0xD2)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05)
		b.emitJmpLabel(".ev_wait_linux_recheck")
		b.defineLabel(".ev_wait_linux_ready")
		b.emitBytes(0x5E, 0x5F)
	}
	b.defineLabel(".ev_wait_entry_done")
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5C, 0x5B)
	b.defineLabel(".ev_wait_fast_ret")
	b.emitBytes(0xC3)

	b.defineLabel("joss_channel_event_signal")
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
	}
	b.emitBytes(0x48, 0x85, 0xC9)
	b.emitJeLabel(".ev_signal_ret")
	b.emitBytes(0xB8, 1, 0, 0, 0)
	b.emitBytes(0x48, 0x87, 0x01) // xchg [rcx], rax
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".ev_signal_ret")
	b.emitBytes(0x48, 0x83, 0xF8, 1)
	b.emitJeLabel(".ev_signal_ret")
	b.emitBytes(0x48, 0x83, 0xF8, 0xFF) // cmp rax, -1
	b.emitJeLabel(".ev_signal_os")
	// rax = waiting TCB*
	b.emitBytes(0xBA, taskStatusWoken, 0, 0, 0)
	b.emitBytes(0x48, 0x87, 0x50, tcbStatus) // xchg [rax+tcbStatus], rdx
	b.emitBytes(0x48, 0x83, 0xFA, taskStatusParked)
	b.emitJneLabel(".ev_signal_ret")
	b.emitMovX64(1, 0) // rcx = tcb
	b.emitJmpLabel("__joss_sched_enqueue")
	b.defineLabel(".ev_signal_os")
	b.emitBytes(0x48, 0x83, 0xEC, 40)
	switch b.target.OS {
	case "windows":
		b.emitBytes(0x48, 0x8B, 0x49, evOSEvent)
		b.emitPlatformImportCall("kernel32.dll", "SetEvent")
	case "darwin":
		b.emitBytes(0x57, 0x48, 0x8B, 0x79, evOSEvent)
		b.emitPlatformImportCall("c", "dispatch_semaphore_signal")
		b.emitBytes(0x5F)
	default:
		b.emitBytes(0x57, 0x56)
		b.emitBytes(0x48, 0x8D, 0x79, evOSEvent)
		b.emitBytes(0xC7, 0x07, 1, 0, 0, 0)
		b.emitBytes(0xBE, futexWakePrivate, 0, 0, 0, 0xBA, 1, 0, 0, 0)
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05)
		b.emitBytes(0x5E, 0x5F)
	}
	b.emitBytes(0x48, 0x83, 0xC4, 40)
	b.defineLabel(".ev_signal_ret")
	b.emitBytes(0xC3)

	b.defineLabel("joss_channel_event_destroy")
	if b.target.OS != "windows" {
		b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
	}
	b.emitBytes(0x48, 0x85, 0xC9)
	b.emitJeLabel(".ev_destroy_ret")
	b.emitBytes(0x53, 0x48, 0x83, 0xEC, 32)
	b.emitMovX64(3, 1) // rbx = ev
	if b.target.OS == "windows" || b.target.OS == "darwin" {
		b.emitBytes(0x48, 0x8B, 0x4B, evOSEvent)
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".ev_destroy_pool")
		if b.target.OS == "windows" {
			b.emitPlatformImportCall("kernel32.dll", "CloseHandle")
		} else {
			b.emitBytes(0x57, 0x48, 0x89, 0xCF)
			b.emitPlatformImportCall("c", "dispatch_release")
			b.emitBytes(0x5F)
		}
		b.defineLabel(".ev_destroy_pool")
	}
	b.emitSchedSpinLock(dataOffSchedLock, ".ev_destroy_push")
	b.emitMovRAXData(dataOffSchedFreeEvents)
	b.emitBytes(0x48, 0x89, 0x03) // ev->next = head
	b.emitMovX64(1, 3)
	b.emitMovDataRCX(dataOffSchedFreeEvents)
	b.emitSchedSpinUnlock(dataOffSchedLock)
	b.emitBytes(0x48, 0x83, 0xC4, 32, 0x5B)
	b.defineLabel(".ev_destroy_ret")
	b.emitBytes(0xC3)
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
	b.emitInst(0xC8DFFC01) // ldar x1, [x0]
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
	b.emitInst(0xC85FFE61) // ldaxr x1, [x19]
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_wait_task_signaled")
	b.emitInst(0xC802FE74) // stlxr w2, x20, [x19]
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_wait_task_cas")
	b.emitMovReg(regX0, regX20)
	b.emitCall("__joss_sched_park_switch")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)
	b.defineLabel(".arm_ev_wait_task_signaled")
	b.emitInst(0xD5033F5F) // clrex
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
	b.emitInst(0xC85FFE61) // ldaxr x1, [x19]
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condNE, ".arm_ev_wait_entry_cas_fail")
	b.emitInst(0xC802FE63) // stlxr w2, x3, [x19]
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
		b.emitInst(0x88DFFCE6) // ldar w6, [x7]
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
	b.emitInst(0xD5033F5F) // clrex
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
	b.emitInst(0xC85FFC01) // ldaxr x1, [x0]
	b.emitInst(0xC803FC02) // stlxr w3, x2, [x0]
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
	b.emitInst(0xC85FFC44) // ldaxr x4, [x2]
	b.emitInst(0xC805FC43) // stlxr w5, x3, [x2]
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
		b.emitInst(0x889FFC02) // stlr w2, [x0]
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
