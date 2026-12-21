package native

// The stack record has the WinSock cancellation prefix. The Joss owner
// initializes it before submission, then drains the operation and releases
// its event. Keep separate GC safepoints for submission and completion.
func (b *MachineCodeBuilder) emitWindowsOverlappedStreamOperation(name, api string) {
	const buffer, size, record, locals = 32, 40, 48, 120
	var write uint32
	if api == "WriteFile" {
		write = 1
	}
	b.defineLabel(name + "_overlapped")
	b.emitX64Form("SubtractSmall", x64RSP, locals)
	b.emitX64Memory("Store", x64RDX, x64RSP, buffer)
	b.emitX64Memory("Store", x64R8, x64RSP, size)
	b.emitX64Memory("Store", x64RCX, x64RSP, record)
	b.emitX64Memory("Store", x64R9, x64RSP, record+winReadBuffer)
	b.emitX64Memory("Address", x64RCX, x64RSP, record)
	b.emitX64MoveInt(x64RDX, write)
	b.emitCallLabel("fn___joss_file_overlapped_begin")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(name + "_overlapped_return")
	b.emitX64Memory("Load", x64RCX, x64RSP, record)
	b.emitX64Memory("Load", x64RDX, x64RSP, buffer)
	b.emitX64Memory("Load", x64R8, x64RSP, size)
	b.emitX64Memory("Address", x64R9, x64RSP, record+winReadOverlapped)
	b.emitCallLabel(name + "_kernel_submit")
	b.emitMovX64(2, 0)
	b.emitX64Memory("Address", x64RCX, x64RSP, record)
	b.emitX64MoveInt(x64R8, write)
	b.emitCallLabel("fn___joss_file_overlapped_complete")
	b.defineLabel(name + "_overlapped_return")
	b.emitX64Form("AddSmall", x64RSP, locals)
	b.emitX64Form("Return")

	b.emitNativeWaitSafepointArgs(name+"_kernel_submit", name+"_kernel_submit_platform", 4)
	b.emitX64Form("Subtract64Imm8", x64RSP, 40)
	b.emitX64Memory("Store", x64R9, x64RSP, 32)
	b.emitX64Pair32("Xor32", x64R9, x64R9)
	b.emitKernel32Call(api)
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitX64MoveInt(x64RAX, 0)
	b.emitJneLabel(name + "_kernel_submit_done")
	b.emitKernel32Call("GetLastError")
	b.defineLabel(name + "_kernel_submit_done")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")

	if _, emitted := b.labels["__joss_stream_overlapped_wait"]; emitted {
		return
	}
	b.defineLabel("joss_stream_register")
	b.emitFileProcessRegistration()
	b.emitNativeWaitSafepoint("__joss_stream_overlapped_wait", ".stream_overlapped_wait_platform")
	b.emitX64Register("Push", x64RBX)
	b.emitX64Form("SubtractSmall", x64RSP, 32)
	b.emitMovX64(3, 1)
	b.emitX64Memory("Load", x64RCX, x64RBX, 0)
	b.emitX64Memory("Address", x64RDX, x64RBX, int32(winReadOverlapped))
	b.emitX64Memory("Address", x64R8, x64RBX, int32(winReadCount))
	b.emitX64MoveInt(x64R9, 1)
	b.emitKernel32Call("GetOverlappedResult")
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".stream_overlapped_wait_error")
	b.emitX64Form("ReadRegister32Offset8", x64RAX, x64RBX, uint32(winReadCount))
	b.emitJmpLabel(".stream_overlapped_wait_return")
	b.defineLabel(".stream_overlapped_wait_error")
	b.emitKernel32Call("GetLastError")
	b.emitX64Form("CompareAccumulator32", winIOAborted)
	b.emitX64Form("Set64", x64RAX, 0xffffffff)
	b.emitJneLabel(".stream_overlapped_wait_return")
	b.emitX64Form("Set64", x64RAX, ^uint32(winIOAborted-1))
	b.defineLabel(".stream_overlapped_wait_return")
	b.emitX64Form("AddSmall", x64RSP, 32)
	b.emitX64Register("Pop", x64RBX)
	b.emitX64Form("Return")
}

func (b *ARM64Builder) emitWindowsOverlappedStreamOperation(name, api string) {
	const buffer, size, record, locals = 16, 24, 32, 96
	var write uint64
	if api == "WriteFile" {
		write = 1
	}
	b.defineLabel(name + "_overlapped")
	b.emitProlog(locals)
	b.emitStr(regX1, regSP, buffer)
	b.emitStr(regX2, regSP, size)
	b.emitStr(regX0, regSP, record)
	b.emitStr(regX3, regSP, record+winReadBuffer)
	b.emitAddImm(regX0, regSP, record)
	b.emitLoadImm64(regX1, write)
	b.emitCall("fn___joss_file_overlapped_begin")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, name+"_overlapped_return")
	b.emitLdr(regX0, regSP, record)
	b.emitLdr(regX1, regSP, buffer)
	b.emitLdr(regX2, regSP, size)
	b.emitAddImm(regX3, regSP, record+winReadOverlapped)
	b.emitCall(name + "_kernel_submit")
	b.emitMovReg(regX1, regX0)
	b.emitAddImm(regX0, regSP, record)
	b.emitLoadImm64(regX2, write)
	b.emitCall("fn___joss_file_overlapped_complete")
	b.defineLabel(name + "_overlapped_return")
	b.emitEpilog(locals)

	b.emitNativeWaitSafepointArgs(name+"_kernel_submit", name+"_kernel_submit_platform", 4)
	b.emitProlog(16)
	b.emitMovReg(regX4, regX3)
	b.emitMovReg(regX3, regXZR)
	b.emitDynamicImportCall("KERNEL32.dll", api)
	b.emitCmp(regX0, regXZR)
	b.emitMovReg(regX0, regXZR)
	b.emitBranchCond(condNE, name+"_kernel_submit_done")
	b.emitDynamicImportCall("KERNEL32.dll", "GetLastError")
	b.defineLabel(name + "_kernel_submit_done")
	b.emitEpilog(16)

	if _, emitted := b.labels["__joss_stream_overlapped_wait"]; emitted {
		return
	}
	b.defineLabel("joss_stream_register")
	b.emitFileProcessRegistration()
	b.emitNativeWaitSafepoint("__joss_stream_overlapped_wait", ".stream_overlapped_wait_platform")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0)
	b.emitLdr(regX0, regX19, winReadSocket)
	b.emitAddImm(regX1, regX19, winReadOverlapped)
	b.emitAddImm(regX2, regX19, winReadCount)
	b.emitLoadImm64(regX3, 1)
	b.emitDynamicImportCall("KERNEL32.dll", "GetOverlappedResult")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".stream_overlapped_wait_error")
	b.registers.write(&b.text, "arm64.LdrW", regX0, regX19, 15) // ldr w0,[x19,#60] (transferred)
	b.emitBranch(".stream_overlapped_wait_return")
	b.defineLabel(".stream_overlapped_wait_error")
	b.emitDynamicImportCall("KERNEL32.dll", "GetLastError")
	b.emitCmpImm(regX0, winIOAborted)
	b.emitLoadImm64(regX0, ^uint64(0))
	b.emitBranchCond(condNE, ".stream_overlapped_wait_return")
	b.emitLoadImm64(regX0, ^uint64(winIOAborted-1))
	b.defineLabel(".stream_overlapped_wait_return")
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
}
