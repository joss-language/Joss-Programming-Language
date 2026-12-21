package native

// Workers lend the Joss owner two aligned words for WaitForMultipleObjects.
// Non-worker callers wait on the process directly.
func (b *MachineCodeBuilder) emitWindowsProcessWait() {
	b.defineLabel("__joss_win_wait_process")
	cancellable := usesWindowsIOCancellation(b.target, b.prog)
	if cancellable {
		b.emitMovRAXData(dataOffGCWorkerFuture)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".win_wait_process_blocking")
		b.emitX64Form("SubtractSmall", x64RSP, 56)
		b.emitX64Memory("Address", x64RDX, x64RSP, 32)
		b.emitCallLabel("fn___joss_process_events")
		b.emitX64Form("AddSmall", x64RSP, 56)
		b.emitX64Form("Return")
	}
	b.emitNativeWaitSafepoint(".win_wait_process_blocking", ".win_wait_process_platform")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitX64MoveInt(x64RDX, 0xffffffff)
	b.emitKernel32Call("WaitForSingleObject")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
	if !cancellable {
		return
	}
	b.defineLabel("joss_process_eventfd")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitX64Pair32("Xor32", x64RCX, x64RCX)
	b.emitX64MoveInt(x64RDX, 1)
	b.emitX64Pair32("Xor32", x64R8, x64R8)
	b.emitX64Pair32("Xor32", x64R9, x64R9)
	b.emitKernel32Call("CreateEventW")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
	b.defineLabel("joss_process_register")
	b.emitFileProcessRegistration()
	b.defineLabel("joss_process_close")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitKernel32Call("CloseHandle")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
	b.defineLabel("joss_process_poll")
	b.emitJmpLabel("__joss_win_wait_multiple")
	b.emitWindowsWaitMultiple()
}

func (b *ARM64Builder) emitWindowsProcessWait() {
	b.defineLabel("__joss_win_wait_process")
	cancellable := usesWindowsIOCancellation(b.target, b.prog)
	if cancellable {
		b.emitLoadDataAddr(regX1, dataOffGCWorkerFuture)
		b.emitLdr(regX1, regX1, 0)
		b.emitCmp(regX1, regXZR)
		b.emitBranchCond(condEQ, ".arm_win_wait_process_blocking")
		b.emitProlog(32)
		b.emitAddImm(regX1, regSP, 16)
		b.emitCall("fn___joss_process_events")
		b.emitEpilog(32)
	}
	b.emitNativeWaitSafepoint(".arm_win_wait_process_blocking", ".arm_win_wait_process_platform")
	b.emitProlog(16)
	b.emitLoadImm64(regX1, 0xffffffff)
	b.emitDynamicImportCall("KERNEL32.dll", "WaitForSingleObject")
	b.emitEpilog(16)
	if !cancellable {
		return
	}
	b.defineLabel("joss_process_eventfd")
	b.emitProlog(16)
	b.emitMovReg(regX0, regXZR)
	b.emitLoadImm64(regX1, 1)
	b.emitMovReg(regX2, regXZR)
	b.emitMovReg(regX3, regXZR)
	b.emitDynamicImportCall("kernel32.dll", "CreateEventW")
	b.emitEpilog(16)
	b.defineLabel("joss_process_register")
	b.emitFileProcessRegistration()
	b.defineLabel("joss_process_close")
	b.emitProlog(16)
	b.emitDynamicImportCall("kernel32.dll", "CloseHandle")
	b.emitEpilog(16)
	b.defineLabel("joss_process_poll")
	b.emitBranch("__joss_win_wait_multiple")
	b.emitWindowsWaitMultiple()
}
