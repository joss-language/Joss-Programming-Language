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
	b.emitMovRAXData(dataOffActiveArena)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".channel_share_allowed")
	b.emitLeaRDXData(dataOffReqArena)
	b.emitBytes(0x48, 0x39, 0xD0)
	b.emitJneLabel(".channel_share_rejected")
	b.defineLabel(".channel_share_allowed")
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
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_channel_share_allowed")
	b.emitLoadDataAddr(regX1, dataOffReqArena)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condNE, ".arm_channel_share_rejected")
	b.defineLabel(".arm_channel_share_allowed")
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
	if !channels && !usesFutureCompletion(prog) && !usesCancellableTimers(prog) {
		return
	}
	if channels {
		b.emitChannelOwnership()
	}
	b.emitChannelCancelRegistration(programUsesAny(prog, "cancel"))
	if channels {
		b.defineLabel("joss_channel_lock_new")
		if hasProgramFunction(prog, "__joss_channel_select") {
			b.emitLeaRDXData(dataOffChannelSelect)
			b.emitBytes(0x48, 0x89, 0xD0, 0xC3) // mov rax, rdx; ret
		} else {
			b.emitJmpLabel("fn_Mutex_new")
		}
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
	if !channels && !usesFutureCompletion(prog) && !usesCancellableTimers(prog) {
		return
	}
	if channels {
		b.emitChannelOwnership()
	}
	b.emitChannelCancelRegistration(programUsesAny(prog, "cancel"))
	if channels {
		b.defineLabel("joss_channel_lock_new")
		if hasProgramFunction(prog, "__joss_channel_select") {
			b.emitLoadDataAddr(regX0, dataOffChannelSelect)
			b.emitRet(regX30)
		} else {
			b.emitBranch("fn_Mutex_new")
		}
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
