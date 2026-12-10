package native

// Windows owns the child process until it exits. Cancelling this wait releases
// our handle and leaves the child running. Registration and unlinking use the
// Future lock so that cancellation cannot signal a recycled event handle.
func (b *MachineCodeBuilder) emitWindowsCancellableProcessWait() {
	const process = 32
	const event = 40
	b.defineLabel("__joss_win_wait_process")
	b.emitBytes(0x53, 0x41, 0x54, 0x48, 0x83, 0xEC, 56)
	b.emitBytes(0x48, 0x89, 0x4C, 0x24, process)
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".win_process_entry_wait")
	b.emitMovX64(3, 0)
	b.emitBytes(0x31, 0xC9, 0xBA, 1, 0, 0, 0, 0x45, 0x31, 0xC0, 0x45, 0x31, 0xC9)
	b.emitKernel32Call("CreateEventW")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".win_process_event_failure")
	b.emitBytes(0x48, 0x89, 0x44, 0x24, event)

	b.emitFutureCancelLock(".win_process_wait_register")
	b.emitBytes(0x83, 0x7B, futureCancelOffset, 0)
	b.emitJneLabel(".win_process_already_cancelled")
	b.emitBytes(0x48, 0x8B, 0x44, 0x24, event, 0x48, 0x83, 0xC8, 1)
	b.emitBytes(0x48, 0x89, 0x43, futureIOEvent)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.emitBytes(0x48, 0x8D, 0x4C, 0x24, process)
	b.emitCallLabel("__joss_win_wait_multiple")
	b.emitMovX64(12, 0)
	b.emitFutureCancelLock(".win_process_wait_unregister")
	b.emitBytes(0x48, 0xC7, 0x43, futureIOEvent, 0, 0, 0, 0)
	b.emitJmpLabel(".win_process_close_event")
	b.defineLabel(".win_process_already_cancelled")
	b.emitBytes(0x41, 0xBC, 1, 0, 0, 0) // cancellation is wait index 1
	b.defineLabel(".win_process_close_event")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.emitBytes(0x48, 0x8B, 0x4C, 0x24, event)
	b.emitKernel32Call("CloseHandle")
	b.emitMovX64(0, 12)
	b.emitJmpLabel(".win_process_wait_return")

	b.defineLabel(".win_process_entry_wait")
	b.emitBytes(0x48, 0x8B, 0x4C, 0x24, process, 0xBA, 0xFF, 0xFF, 0xFF, 0xFF)
	b.emitKernel32Call("WaitForSingleObject")
	b.emitJmpLabel(".win_process_wait_return")
	b.defineLabel(".win_process_event_failure")
	b.emitBytes(0xB8, 0xFF, 0xFF, 0xFF, 0xFF)
	b.defineLabel(".win_process_wait_return")
	b.emitBytes(0x48, 0x83, 0xC4, 56, 0x41, 0x5C, 0x5B, 0xC3)

	b.emitWindowsWaitMultiple()
}

func (b *ARM64Builder) emitWindowsCancellableProcessWait() {
	const process = 32
	const event = 40
	b.defineLabel("__joss_win_wait_process")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX0, regSP, process)
	b.emitLoadDataAddr(regX0, dataOffGCWorkerFuture)
	b.emitLdr(regX19, regX0, 0)
	b.emitCmp(regX19, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_process_entry_wait")
	b.emitMovReg(regX0, regXZR)
	b.emitLoadImm64(regX1, 1)
	b.emitMovReg(regX2, regXZR)
	b.emitMovReg(regX3, regXZR)
	b.emitDynamicImportCall("kernel32.dll", "CreateEventW")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_win_process_event_failure")
	b.emitStr(regX0, regSP, event)

	b.emitFutureCancelLock(".arm_win_process_wait_register")
	b.emitLdr(regX3, regX19, futureCancelOffset)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_win_process_already_cancelled")
	b.emitLdr(regX3, regSP, event)
	b.emitAddImm(regX3, regX3, 1) // tag the event for SetEvent
	b.emitStr(regX3, regX19, futureIOEvent)
	b.emitInst(0x889FFC3F) // unlock
	b.emitAddImm(regX0, regSP, process)
	b.emitCall("__joss_win_wait_multiple")
	b.emitMovReg(regX20, regX0)
	b.emitFutureCancelLock(".arm_win_process_wait_unregister")
	b.emitStr(regXZR, regX19, futureIOEvent)
	b.emitBranch(".arm_win_process_close_event")
	b.defineLabel(".arm_win_process_already_cancelled")
	b.emitLoadImm64(regX20, 1)
	b.defineLabel(".arm_win_process_close_event")
	b.emitInst(0x889FFC3F) // unlock
	b.emitLdr(regX0, regSP, event)
	b.emitDynamicImportCall("kernel32.dll", "CloseHandle")
	b.emitMovReg(regX0, regX20)
	b.emitBranch(".arm_win_process_wait_return")

	b.defineLabel(".arm_win_process_entry_wait")
	b.emitLdr(regX0, regSP, process)
	b.emitLoadImm64(regX1, 0xFFFFFFFF)
	b.emitDynamicImportCall("kernel32.dll", "WaitForSingleObject")
	b.emitBranch(".arm_win_process_wait_return")
	b.defineLabel(".arm_win_process_event_failure")
	b.emitLoadImm64(regX0, 0xFFFFFFFF)
	b.defineLabel(".arm_win_process_wait_return")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(48)

	b.emitWindowsWaitMultiple()
}
