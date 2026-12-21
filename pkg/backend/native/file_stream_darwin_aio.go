package native

import "github.com/jossecurity/joss/pkg/ir"

var darwinAIOExports = [...]string{
	"joss_darwin_file_aio_supported", "joss_darwin_file_aio_active",
	"joss_darwin_file_aio_append", "joss_darwin_file_aio_transfer",
}

func usesDarwinFileAIO(target Target, prog *ir.Program) bool {
	return usesDarwinIOCancellation(target, prog) && programUsesAny(prog, "joss_darwin_file_aio_transfer")
}

func (b *MachineCodeBuilder) emitDarwinFileAIO() {
	if !b.programUsesAny(darwinAIOExports[:]...) {
		return
	}
	if !usesDarwinFileAIO(b.target, b.prog) {
		b.emitInactiveFileIO(darwinAIOExports[:])
		return
	}
	b.defineLabel("joss_darwin_file_aio_supported")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Return")
	b.defineLabel("joss_darwin_file_aio_active")
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitX64MoveInt(x64RAX, 0)
	b.emitX64Form("SetNotEqual32", x64RAX)
	b.emitX64Form("Return")
	b.defineLabel("joss_darwin_file_aio_append")
	b.emitX64Form("Decrement", x64RDI)
	b.emitX64MoveInt(x64RSI, 3)
	b.emitX64Pair32("Xor32", x64RDX, x64RDX) // fcntl(F_GETFL)
	b.emitStreamSyscall(0, 92)
	b.emitJbLabel(".darwin_file_aio_append_false")
	b.emitX64Form("TestAL", 8)
	b.emitX64MoveInt(x64RAX, 0)
	b.emitX64Form("SetNotEqual32", x64RAX)
	b.emitX64Form("Return") // O_APPEND
	b.defineLabel(".darwin_file_aio_append_false")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Return")

	// The five arguments arrive in the System V ABI. Lend the Joss
	// owner an aiocb and an adjacent pointer slot for aio_suspend.
	b.defineLabel("joss_darwin_file_aio_transfer")
	b.emitX64Form("SubtractSmall", x64RSP, 120)
	b.emitX64Memory("Store", x64RDI, x64RSP, 32)
	b.emitX64Memory("Store", x64RSI, x64RSP, 40)
	b.emitX64Memory("Store", x64RDX, x64RSP, 48)
	b.emitX64Memory("Store", x64RCX, x64RSP, 56)
	b.emitX64Memory("Address", x64RCX, x64RSP, 32)
	b.emitMovX64(2, 8)
	b.emitX64MoveInt(x64R8, 0x2000000)
	b.emitCallLabel("fn___joss_file_aio_wait")
	b.emitX64Form("AddSmall", x64RSP, 120)
	b.emitX64Form("Return")

	b.defineLabel("joss_stream_register")
	b.emitFileProcessRegistration()
	b.defineLabel("joss_file_aio_suspend")
	b.emitMovX64(1, 7)
	b.emitNativeWaitSafepoint(".darwin_file_aio_suspend_wait", ".darwin_file_aio_suspend_platform")
	b.emitMovX64(7, 1)
	b.emitX64MoveInt(x64RSI, 1)
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitStreamSyscall(0, 315)
	b.emitX64Form("Return")

	// aio_return may return any nonnegative byte count. Only the XNU
	// carry flag distinguishes an error from a successful short transfer.
	b.defineLabel("joss_file_aio_result")
	b.emitStreamSyscall(0, 314)
	b.emitJaeLabel(".darwin_file_aio_result")
	b.emitX64Form("Set64", x64RAX, 0xffffffff)
	b.defineLabel(".darwin_file_aio_result")
	b.emitX64Form("Return")

	b.defineLabel("__joss_darwin_cancel_file_io") // allocation lock held
	b.emitX64Register("Push", x64RDI)
	b.emitX64Register("Push", x64RSI)
	b.emitX64Form("BitClear", x64RAX, 62) // clear tag from control block
	b.emitX64Form("ReadRegister32", x64RDI, x64RAX)
	b.emitMovX64(6, 0)
	b.emitStreamSyscall(0, 316)
	b.emitX64Register("Pop", x64RSI, x64RDI)
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitJmpLabel(".future_cancel_release")
}

func (b *ARM64Builder) emitDarwinFileAIO() {
	if !b.programUsesAny(darwinAIOExports[:]...) {
		return
	}
	if !usesDarwinFileAIO(b.target, b.prog) {
		b.emitInactiveFileIO(darwinAIOExports[:])
		return
	}
	b.defineLabel("joss_darwin_file_aio_supported")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
	b.defineLabel("joss_darwin_file_aio_active")
	b.emitLoadDataAddr(regX1, dataOffGCWorkerFuture)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.registers.write(&b.text, "arm64.CsetWNE", regX0) // cset w0, ne
	b.emitRet(regX30)
	b.defineLabel("joss_darwin_file_aio_append")
	b.emitSubImm(regX0, regX0, 1)
	b.emitLoadImm64(regX1, 3)
	b.emitMovReg(regX2, regXZR)
	b.emitStreamSyscall(0, 92)
	b.emitBranchCond(condCS, ".arm_darwin_file_aio_append_false")
	b.emitLoadImm64(regX1, 8)
	b.emitAndW(regX0, regX0, regX1)
	b.emitCmp(regX0, regXZR)
	b.registers.write(&b.text, "arm64.CsetWNE", regX0)
	b.emitRet(regX30)
	b.defineLabel(".arm_darwin_file_aio_append_false")
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)

	b.defineLabel("joss_darwin_file_aio_transfer")
	b.emitProlog(112)
	for field := uint32(0); field < 4; field++ {
		b.emitStr(field, regSP, 16+field*8)
	}
	b.emitAddImm(regX0, regSP, 16)
	b.emitMovReg(regX1, regX4)
	b.emitMovReg(regX2, regXZR)
	b.emitCall("fn___joss_file_aio_wait")
	b.emitEpilog(112)

	b.defineLabel("joss_stream_register")
	b.emitFileProcessRegistration()
	b.emitNativeWaitSafepoint("joss_file_aio_suspend", ".arm_darwin_file_aio_suspend_platform")
	b.emitLoadImm64(regX1, 1)
	b.emitMovReg(regX2, regXZR)
	b.emitStreamSyscall(0, 315)
	b.emitRet(regX30)

	b.defineLabel("joss_file_aio_result")
	b.emitStreamSyscall(0, 314)
	b.emitBranchCond(condCC, ".arm_darwin_file_aio_result")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.defineLabel(".arm_darwin_file_aio_result")
	b.emitRet(regX30)

	b.defineLabel("__joss_darwin_cancel_file_io")                             // allocation lock held
	b.registers.write(&b.text, "arm64.AndMask3FFFFFFFFFFFFFFF", regX1, regX3) // and x1, x3, #0x3fffffffffffffff
	b.emitLdr(regX0, regX1, 0)
	b.emitStreamSyscall(0, 316)
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)
}
