package native

// Windows owns the child process until it exits. Cancelling this wait releases
// our handle and leaves the child running. Registration and unlinking use the
// Future lock so that cancellation cannot signal a recycled event handle.
func (b *MachineCodeBuilder) emitWindowsCancellableProcessWait() {
	const process = 32
	const event = 40
	b.defineLabel("__joss_win_wait_process")
	b.emitX64Register("Push", x64RBX, x64R12)
	b.emitX64Form("SubtractSmall", x64RSP, 56)
	b.emitX64Memory("Store", x64RCX, x64RSP, int32(process))
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".win_process_entry_wait")
	b.emitMovX64(3, 0)
	b.emitX64Pair32("Xor32", x64RCX, x64RCX)
	b.emitX64MoveInt(x64RDX, 1)
	b.emitX64Pair32("Xor32", x64R8, x64R8)
	b.emitX64Pair32("Xor32", x64R9, x64R9)
	b.emitKernel32Call("CreateEventW")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".win_process_event_failure")
	b.emitX64Memory("Store", x64RAX, x64RSP, int32(event))

	b.emitFutureCancelLock(".win_process_wait_register")
	b.emitX64Memory("Load", x64RAX, x64RSP, int32(event))
	b.emitX64Form("Or64Imm8", x64RAX, 1)
	b.emitIOWaitUpdate(".win_process_already_cancelled")
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Memory("Address", x64RCX, x64RSP, int32(process))
	b.emitCallLabel("__joss_win_wait_multiple")
	b.emitMovX64(12, 0)
	b.emitFutureCancelLock(".win_process_wait_unregister")
	b.emitIOWaitClear()
	b.emitJmpLabel(".win_process_close_event")
	b.defineLabel(".win_process_already_cancelled")
	b.emitX64MoveInt(x64R12, 1) // cancellation is wait index 1
	b.defineLabel(".win_process_close_event")
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Memory("Load", x64RCX, x64RSP, int32(event))
	b.emitKernel32Call("CloseHandle")
	b.emitMovX64(0, 12)
	b.emitJmpLabel(".win_process_wait_return")

	b.defineLabel(".win_process_entry_wait")
	b.emitX64Memory("Load", x64RCX, x64RSP, int32(process))
	b.emitX64MoveInt(x64RDX, 0xffffffff)
	b.emitKernel32Call("WaitForSingleObject")
	b.emitJmpLabel(".win_process_wait_return")
	b.defineLabel(".win_process_event_failure")
	b.emitX64MoveInt(x64RAX, 0xffffffff)
	b.defineLabel(".win_process_wait_return")
	b.emitX64Form("AddSmall", x64RSP, 56)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.emitX64Form("Return")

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
	b.emitLdr(regX3, regSP, event)
	b.emitAddImm(regX3, regX3, 1) // tag the event for SetEvent
	b.emitIOWaitUpdate(regX19, ".arm_win_process_already_cancelled")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // unlock
	b.emitAddImm(regX0, regSP, process)
	b.emitCall("__joss_win_wait_multiple")
	b.emitMovReg(regX20, regX0)
	b.emitFutureCancelLock(".arm_win_process_wait_unregister")
	b.emitIOWaitClear(regX19)
	b.emitBranch(".arm_win_process_close_event")
	b.defineLabel(".arm_win_process_already_cancelled")
	b.emitLoadImm64(regX20, 1)
	b.defineLabel(".arm_win_process_close_event")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // unlock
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
