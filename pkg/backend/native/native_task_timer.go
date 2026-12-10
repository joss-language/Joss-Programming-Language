package native

import "math"

const (
	nanosPerSecond    = 1_000_000_000
	nanosPerMicro     = 1_000
	nanosPerMilli     = 1_000_000
	windowsWaitLimit  = 0xFFFFFFFE // INFINITE is reserved by WaitForSingleObject.
	windowsWaitExpiry = 258
	futexTimedPrivate = 137 // FUTEX_WAIT_BITSET | FUTEX_PRIVATE_FLAG.
	clockMonotonic    = 1
)

func (b *MachineCodeBuilder) emitTaskTimerEntry(name, platform string, scale uint32) {
	if b.usesAsync || usesCancellableTimers(b.prog) {
		b.defineLabel(name)
		b.emitMovRAXData(dataOffGCWorkerFuture)
		b.emitBytes(0x48, 0x85, 0xC0)
		fallback := "." + platform + "_entry"
		b.emitJeLabel(fallback)
		b.emitBytes(0xBA)
		b.emitU32(scale) // edx = unit in nanoseconds
		b.emitJmpLabel("__joss_task_delay")
		name = fallback
	}
	b.emitNativeWaitSafepoint(name, platform)
}

func (b *ARM64Builder) emitTaskTimerEntry(name, platform string, scale uint64) {
	if b.usesAsync || usesCancellableTimers(b.prog) {
		b.defineLabel(name)
		b.emitLoadDataAddr(regX1, dataOffGCWorkerFuture)
		b.emitLdr(regX1, regX1, 0)
		b.emitCmp(regX1, regXZR)
		fallback := "." + platform + "_entry"
		b.emitBranchCond(condEQ, fallback)
		b.emitLoadImm64(regX1, scale)
		b.emitBranch("__joss_task_delay")
		name = fallback
	}
	b.emitNativeWaitSafepoint(name, platform)
}

// A worker owns the timer event until it unregisters it from its Future.
// The platform wait returns before any throw so the GC record can be removed
// and the event freed while the worker is still on its own stack.
func (b *MachineCodeBuilder) emitTaskTimer() {
	cancellable := b.hasRelocTarget("fn_cancel", "fn_check_cancellation")
	b.defineLabel("__joss_task_delay")
	b.emitBytes(0x53, 0x56, 0x57, 0x41, 0x54, 0x48, 0x83, 0xEC, 40) // save rbx,rsi,rdi,r12; align and reserve shadow space
	b.emitBytes(0x48, 0x85, 0xC9)
	b.emitJleLabel(".task_delay_checkpoint")
	b.emitBytes(0x48, 0x89, 0xC8, 0x48, 0xF7, 0xE2) // rdx:rax = duration * scale
	b.emitBytes(0x48, 0x85, 0xD2)
	b.emitJneLabel(".task_delay_saturate")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJgeLabel(".task_delay_duration")
	b.defineLabel(".task_delay_saturate")
	b.emitBytes(0x48, 0xB8)
	b.emitU64(math.MaxInt64)
	b.defineLabel(".task_delay_duration")
	b.emitMovX64(12, 0) // r12 = nanoseconds
	if cancellable {
		b.emitCallLabel("fn_check_cancellation")
	}
	b.emitCallLabel("joss_channel_event_new")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".task_delay_no_event")
	b.emitMovX64(3, 0) // rbx = event
	if cancellable {
		b.emitMovX64(1, 3)
		b.emitCallLabel("__joss_event_register")
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(".task_delay_unregister")
	}
	b.emitMovX64(1, 3)
	b.emitMovX64(2, 12)
	b.emitCallLabel("__joss_task_timer_wait")
	if cancellable {
		b.defineLabel(".task_delay_unregister")
		b.emitBytes(0x31, 0xC9)
		b.emitCallLabel("__joss_event_register")
	}
	b.emitMovX64(1, 3)
	if b.target.OS != "windows" {
		b.emitMovX64(7, 3)
	}
	b.emitCallLabel("joss_channel_event_destroy")
	b.defineLabel(".task_delay_checkpoint")
	if cancellable {
		b.emitCallLabel("fn_check_cancellation")
	}
	b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5C, 0x5F, 0x5E, 0x5B, 0xC3)
	b.defineLabel(".task_delay_no_event")
	b.emitLeaRCXString(futureWaitUnavailable)
	b.emitCallLabel("__joss_rt_throw")

	if b.usesAsync {
		b.defineLabel("__joss_task_timer_wait")
		b.emitBytes(0x53, 0x48, 0x83, 0xEC, 32)
		b.emitMovX64(3, 1) // rbx = ev
		b.emitCallLabel("__joss_timer_enqueue")
		b.emitMovX64(1, 3)
		b.emitCallLabel(".channel_event_wait")
		b.emitMovX64(1, 3)
		b.emitCallLabel("__joss_timer_cancel")
		b.emitBytes(0x48, 0x83, 0xC4, 32, 0x5B, 0xC3)
		return
	}

	b.emitNativeWaitSafepointArgs("__joss_task_timer_wait", "__joss_task_timer_platform", 2)
	switch b.target.OS {
	case "windows":
		b.emitBytes(0x53, 0x41, 0x54, 0x48, 0x83, 0xEC, 40)
		b.emitMovX64(3, 1) // rbx = event
		b.emitTaskTimerQuotient(nanosPerMilli)
		b.emitMovX64(12, 0) // r12 = remaining milliseconds
		b.defineLabel(".task_timer_windows_wait")
		b.emitMovX64(1, 3)
		b.emitBytes(0xBA)
		b.emitU32(windowsWaitLimit)
		b.emitBytes(0x49, 0x39, 0xD4, 0x49, 0x0F, 0x42, 0xD4) // rdx = min(remaining, limit)
		b.emitBytes(0x49, 0x29, 0xD4)
		b.emitPlatformImportCall("KERNEL32.dll", "WaitForSingleObject")
		b.emitBytes(0x3D)
		b.emitU32(windowsWaitExpiry)
		b.emitJneLabel(".task_timer_windows_done")
		b.emitBytes(0x4D, 0x85, 0xE4)
		b.emitJneLabel(".task_timer_windows_wait")
		b.defineLabel(".task_timer_windows_done")
		b.emitBytes(0x48, 0x83, 0xC4, 40, 0x41, 0x5C, 0x5B, 0xC3)
	case "darwin":
		b.emitBytes(0x53)
		b.emitMovX64(3, 1)
		b.emitBytes(0x31, 0xFF)
		b.emitMovX64(6, 2)
		b.emitPlatformImportCall("c", "dispatch_time")
		b.emitMovX64(6, 0)
		b.emitMovX64(7, 3)
		b.emitPlatformImportCall("c", "dispatch_semaphore_wait")
		b.emitBytes(0x5B, 0xC3)
	default:
		b.emitBytes(0x48, 0x83, 0xEC, 32) // relative timeout and monotonic time
		b.emitMovX64(8, 1)                // r8 = event across clock_gettime
		b.emitTaskTimerQuotient(nanosPerSecond)
		b.emitBytes(0x48, 0x89, 0x04, 0x24, 0x48, 0x89, 0x54, 0x24, 8)
		b.emitBytes(0xBF, clockMonotonic, 0, 0, 0, 0x48, 0x8D, 0x74, 0x24, 16, 0xB8, 228, 0, 0, 0, 0x0F, 0x05)
		b.emitBytes(0x4C, 0x89, 0xC7, 0xBE, futexWaitPrivate, 0, 0, 0, 0x85, 0xC0) // default to a relative wait if the clock fails
		b.emitJneLabel(".task_timer_linux_start")
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 16, 0x48, 0x01, 0x04, 0x24)    // tv_sec += now.tv_sec
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 24, 0x48, 0x03, 0x44, 0x24, 8) // ns = now.tv_nsec + duration.tv_nsec
		b.emitBytes(0x48, 0x3D)
		b.emitU32(nanosPerSecond)
		b.emitJbLabel(".task_timer_linux_normalized")
		b.emitBytes(0x48, 0x2D)
		b.emitU32(nanosPerSecond)
		b.emitBytes(0x48, 0xFF, 0x04, 0x24)
		b.defineLabel(".task_timer_linux_normalized")
		b.emitBytes(0x48, 0x89, 0x44, 0x24, 8, 0xBE, futexTimedPrivate, 0, 0, 0)
		b.defineLabel(".task_timer_linux_start")
		b.emitBytes(0x31, 0xD2, 0x49, 0x89, 0xE2, 0x45, 0x31, 0xC0, 0x41, 0xB9, 0xFF, 0xFF, 0xFF, 0xFF)
		b.defineLabel(".task_timer_linux_wait")
		b.emitBytes(0xB8, 202, 0, 0, 0, 0x0F, 0x05, 0x48, 0x83, 0xF8, 0xFC) // futex; compare -EINTR
		b.emitJneLabel(".task_timer_linux_done")
		b.emitBytes(0x81, 0xFE, futexTimedPrivate, 0, 0, 0)
		b.emitJeLabel(".task_timer_linux_wait")
		b.defineLabel(".task_timer_linux_done")
		b.emitBytes(0x48, 0x83, 0xC4, 32, 0xC3)
	}
}

// Convert the duration in RDX to a quotient in RAX and remainder in RDX.
func (b *MachineCodeBuilder) emitTaskTimerQuotient(divisor uint32) {
	b.emitBytes(0x48, 0x89, 0xD0, 0x31, 0xD2, 0xB9)
	b.emitU32(divisor)
	b.emitBytes(0x48, 0xF7, 0xF1)
}

func (b *ARM64Builder) emitTaskTimer() {
	cancellable := programUsesAny(b.prog, "cancel")
	b.defineLabel("__joss_task_delay")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condLE, ".arm_task_delay_checkpoint")
	b.emitInst(0x9BC17C02) // umulh x2,x0,x1
	b.emitMul(regX20, regX0, regX1)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_task_delay_saturate")
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condGE, ".arm_task_delay_duration")
	b.defineLabel(".arm_task_delay_saturate")
	b.emitLoadImm64(regX20, math.MaxInt64)
	b.defineLabel(".arm_task_delay_duration")
	if cancellable {
		b.emitCall("fn_check_cancellation")
	}
	b.emitCall("joss_channel_event_new")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_task_delay_no_event")
	b.emitMovReg(regX19, regX0)
	if cancellable {
		b.emitCall("joss_channel_event_register")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_task_delay_unregister")
	}
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX20)
	b.emitCall("__joss_task_timer_wait")
	if cancellable {
		b.defineLabel(".arm_task_delay_unregister")
		b.emitMovReg(regX0, regXZR)
		b.emitCall("joss_channel_event_register")
	}
	b.emitMovReg(regX0, regX19)
	b.emitCall("joss_channel_event_destroy")
	b.defineLabel(".arm_task_delay_checkpoint")
	if cancellable {
		b.emitCall("fn_check_cancellation")
	}
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)
	b.defineLabel(".arm_task_delay_no_event")
	b.emitLoadStringAddr(regX0, futureWaitUnavailable)
	b.emitCall("__joss_rt_throw")

	if b.usesAsync {
		b.defineLabel("__joss_task_timer_wait")
		b.emitProlog(32)
		b.emitStr(regX19, regSP, 16)
		b.emitMovReg(regX19, regX0)
		b.emitCall("__joss_timer_enqueue")
		b.emitMovReg(regX0, regX19)
		b.emitCall("joss_channel_event_wait")
		b.emitMovReg(regX0, regX19)
		b.emitCall("__joss_timer_cancel")
		b.emitLdr(regX19, regSP, 16)
		b.emitEpilog(32)
		return
	}

	b.emitNativeWaitSafepointArgs("__joss_task_timer_wait", "__joss_task_timer_platform", 2)
	switch b.target.OS {
	case "windows":
		b.emitProlog(32)
		b.emitStr(regX19, regSP, 16)
		b.emitStr(regX20, regSP, 24)
		b.emitMovReg(regX19, regX0)
		b.emitLoadImm64(regX2, nanosPerMilli)
		b.emitUDiv(regX20, regX1, regX2)
		b.defineLabel(".arm_task_timer_windows_wait")
		b.emitMovReg(regX0, regX19)
		b.emitLoadImm64(regX1, windowsWaitLimit)
		b.emitCmp(regX20, regX1)
		b.emitInst(0x9A813281) // csel x1,x20,x1,cc
		b.emitSub(regX20, regX20, regX1)
		b.emitDynamicImportCall("KERNEL32.dll", "WaitForSingleObject")
		b.emitCmpImm(regX0, windowsWaitExpiry)
		b.emitBranchCond(condNE, ".arm_task_timer_windows_done")
		b.emitCmp(regX20, regXZR)
		b.emitBranchCond(condNE, ".arm_task_timer_windows_wait")
		b.defineLabel(".arm_task_timer_windows_done")
		b.emitLdr(regX19, regSP, 16)
		b.emitLdr(regX20, regSP, 24)
		b.emitEpilog(32)
	case "darwin":
		b.emitProlog(32)
		b.emitStr(regX19, regSP, 16)
		b.emitMovReg(regX19, regX0)
		b.emitMovReg(regX0, regXZR)
		b.emitDynamicImportCall("c", "dispatch_time")
		b.emitMovReg(regX1, regX0)
		b.emitMovReg(regX0, regX19)
		b.emitDynamicImportCall("c", "dispatch_semaphore_wait")
		b.emitLdr(regX19, regSP, 16)
		b.emitEpilog(32)
	default:
		b.emitProlog(48)
		b.emitMovReg(regX6, regX0) // event across syscalls
		b.emitLoadImm64(regX4, nanosPerSecond)
		b.emitUDiv(regX5, regX1, regX4)
		b.emitMul(regX4, regX5, regX4)
		b.emitSub(regX4, regX1, regX4)
		b.emitStr(regX5, regSP, 16)
		b.emitStr(regX4, regSP, 24)
		b.emitLoadImm64(regX0, clockMonotonic)
		b.emitAddImm(regX1, regSP, 32)
		b.emitLoadImm64(regX8, 113) // clock_gettime
		b.emitSyscall()
		b.emitLoadImm64(regX1, futexWaitPrivate)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_task_timer_linux_start")
		b.emitLdr(regX4, regSP, 16)
		b.emitLdr(regX5, regSP, 32)
		b.emitAdd(regX4, regX4, regX5)
		b.emitLdr(regX2, regSP, 24)
		b.emitLdr(regX5, regSP, 40)
		b.emitAdd(regX2, regX2, regX5)
		b.emitLoadImm64(regX5, nanosPerSecond)
		b.emitCmp(regX2, regX5)
		b.emitBranchCond(condCC, ".arm_task_timer_linux_normalized")
		b.emitAddImm(regX4, regX4, 1)
		b.emitSub(regX2, regX2, regX5)
		b.defineLabel(".arm_task_timer_linux_normalized")
		b.emitStr(regX4, regSP, 16)
		b.emitStr(regX2, regSP, 24)
		b.emitLoadImm64(regX1, futexTimedPrivate)
		b.defineLabel(".arm_task_timer_linux_start")
		b.emitMovReg(regX2, regXZR)
		b.emitAddImm(regX3, regSP, 16)
		b.emitMovReg(regX4, regXZR)
		b.emitLoadImm64(regX5, 0xFFFFFFFF)
		b.defineLabel(".arm_task_timer_linux_wait")
		b.emitMovReg(regX0, regX6)
		b.emitLoadImm64(regX8, 98)
		b.emitSyscall()
		b.emitLoadImm64(regX7, ^uint64(3)) // -EINTR
		b.emitCmp(regX0, regX7)
		b.emitBranchCond(condNE, ".arm_task_timer_linux_done")
		b.emitCmpImm(regX1, futexTimedPrivate)
		b.emitBranchCond(condEQ, ".arm_task_timer_linux_wait")
		b.defineLabel(".arm_task_timer_linux_done")
		b.emitEpilog(48)
	}
}
