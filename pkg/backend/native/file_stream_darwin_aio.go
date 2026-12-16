package native

import "github.com/jossecurity/joss/pkg/ir"

const (
	darwinFileAIOFlag             uint64 = 1 << 62
	darwinAIOInProgress                  = 36
	darwinAIOCancelled                   = 89
	nativeFileTransferUnavailable        = -2147483650
)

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

	// The user control block stays live until aio_return has consumed the result.
	b.defineLabel("joss_darwin_file_aio_transfer")
	b.emitX64Register("Push", x64RBX)
	b.emitX64Register("Push", x64R12)
	b.emitX64Register("Push", x64R13)
	b.emitX64Register("Push", x64R14)
	b.emitX64Register("Push", x64R15)
	b.emitX64Form("Subtract64Imm32", x64RSP, uint32(128))
	b.emitX64Memory("Address", x64R12, x64RSP, 48) // Darwin's 80-byte struct aiocb
	b.emitX64Memory("Store", x64RDI, x64R12, 0)
	b.emitX64Memory("Store", x64RSI, x64R12, 8)
	b.emitX64Memory("Store", x64RDX, x64R12, 16)
	b.emitX64Memory("Store", x64RCX, x64R12, 24)
	for offset := byte(32); offset < 80; offset += 8 {
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, uint32(offset))
		b.emitX64Form("Word32", 0) // includes SIGEV_NONE
	}
	b.emitMovX64(13, 8)                          // write
	b.emitX64Memory("Store", x64R12, x64RSP, 32) // aio_suspend list
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitMovX64(3, 0)
	b.emitFutureCancelLock(".darwin_file_aio_before")
	b.emitX64Form("CompareAt", x64RBX, uint32(futureCancelOffset), 0)
	b.emitJneLabel(".darwin_file_aio_already_cancelled")
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitMovX64(7, 12)
	b.emitX64Form("Test", x64R13, x64R13)
	b.emitJeLabel(".darwin_file_aio_read")
	b.emitStreamSyscall(0, 319) // aio_write
	b.emitJmpLabel(".darwin_file_aio_submitted")
	b.defineLabel(".darwin_file_aio_read")
	b.emitStreamSyscall(0, 318) // aio_read
	b.defineLabel(".darwin_file_aio_submitted")
	b.emitJbLabel(".darwin_file_aio_unavailable")
	b.emitFutureCancelLock(".darwin_file_aio_register")
	b.emitWideConstant(x64RAX, darwinFileAIOFlag)
	b.emitX64Form("Or", x64RAX, x64R12)
	b.emitIOWaitUpdate("")
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".darwin_file_aio_wait_unlock")
	b.emitX64Form("ReadRegister32ExtStack", x64RDI, x64R12) // fd
	b.emitMovX64(6, 12)
	b.emitStreamSyscall(0, 316) // aio_cancel; a concurrent early cancel might have preceded submission
	b.defineLabel(".darwin_file_aio_wait_unlock")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0)
	b.defineLabel(".darwin_file_aio_wait")
	b.emitX64Memory("Address", x64RCX, x64RSP, 32)
	b.emitCallLabel("__joss_darwin_file_aio_suspend")
	b.emitMovX64(7, 12)
	b.emitStreamSyscall(0, 317) // aio_error
	b.emitMovX64(14, 0)
	b.emitX64Form("Compare32Imm8", x64RAX, uint32(darwinAIOInProgress))
	b.emitJeLabel(".darwin_file_aio_wait")
	b.emitMovX64(7, 12)
	b.emitStreamSyscall(0, 314) // aio_return
	b.emitMovX64(15, 0)
	b.emitJaeLabel(".darwin_file_aio_result")
	b.emitX64Form("Set64", x64R15, 0xffffffff)
	b.defineLabel(".darwin_file_aio_result")
	b.emitFutureCancelLock(".darwin_file_aio_unlink")
	b.emitIOWaitClear()
	b.emitX64Form("Write32", x64RDX, 0)
	b.emitX64Form("Compare32ExtImm8", x64R14, uint32(darwinAIOCancelled))
	b.emitJeLabel(".darwin_file_aio_cancelled")
	b.emitMovX64(0, 15)
	b.emitJmpLabel(".darwin_file_aio_return")
	b.defineLabel(".darwin_file_aio_already_cancelled")
	b.emitX64Form("Write32", x64RDX, 0)
	b.defineLabel(".darwin_file_aio_cancelled")
	b.emitX64Form("Set64", x64RAX, ^uint32(winIOAborted-1))
	b.emitJmpLabel(".darwin_file_aio_return")
	b.defineLabel(".darwin_file_aio_unavailable")
	unavailable := int64(nativeFileTransferUnavailable)
	b.emitWideConstant(x64RAX, uint64(unavailable))
	b.defineLabel(".darwin_file_aio_return")
	b.emitX64Form("Add64Imm32", x64RSP, 128)
	b.emitX64Register("Pop", x64R15, x64R14, x64R13, x64R12, x64RBX)
	b.emitX64Form("Return")

	b.emitNativeWaitSafepoint("__joss_darwin_file_aio_suspend", ".darwin_file_aio_suspend_platform")
	b.emitMovX64(7, 1)
	b.emitX64MoveInt(x64RSI, 1)
	b.emitX64Pair32("Xor32", x64RDX, x64RDX)
	b.emitStreamSyscall(0, 315) // aio_suspend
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

	registers := [...]uint32{regX19, regX20, regX21, regX22, regX23}
	b.defineLabel("joss_darwin_file_aio_transfer")
	b.emitProlog(144)
	for i, reg := range registers {
		b.emitStr(reg, regSP, uint32(16+i*8))
	}
	b.emitAddImm(regX20, regSP, 64) // Darwin's 80-byte struct aiocb
	for field := uint32(0); field < 4; field++ {
		b.emitStr(field, regX20, field*8)
	}
	for offset := uint32(32); offset < 80; offset += 8 {
		b.emitStr(regXZR, regX20, offset) // includes SIGEV_NONE
	}
	b.emitMovReg(regX21, regX4)  // write
	b.emitStr(regX20, regSP, 56) // aio_suspend list
	b.emitLoadDataAddr(regX19, dataOffGCWorkerFuture)
	b.emitLdr(regX19, regX19, 0)
	b.emitFutureCancelLock(".arm_darwin_file_aio_before")
	b.emitLdr(regX0, regX19, futureCancelOffset)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_darwin_file_aio_already_cancelled")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitMovReg(regX0, regX20)
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condEQ, ".arm_darwin_file_aio_read")
	b.emitStreamSyscall(0, 319)
	b.emitBranch(".arm_darwin_file_aio_submitted")
	b.defineLabel(".arm_darwin_file_aio_read")
	b.emitStreamSyscall(0, 318)
	b.defineLabel(".arm_darwin_file_aio_submitted")
	b.emitBranchCond(condCS, ".arm_darwin_file_aio_unavailable")
	b.emitFutureCancelLock(".arm_darwin_file_aio_register")
	b.emitLoadImm64(regX2, darwinFileAIOFlag)
	b.registers.write(&b.text, "arm64.Orr", regX0, regX20, regX2) // orr x0, x20, x2
	b.emitMovReg(regX3, regX0)
	b.emitIOWaitUpdate(regX19, "")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_darwin_file_aio_wait_unlock")
	b.emitLdr(regX0, regX20, 0)
	b.emitMovReg(regX1, regX20)
	b.emitStreamSyscall(0, 316)
	b.defineLabel(".arm_darwin_file_aio_wait_unlock")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.defineLabel(".arm_darwin_file_aio_wait")
	b.emitAddImm(regX0, regSP, 56)
	b.emitCall("__joss_darwin_file_aio_suspend")
	b.emitMovReg(regX0, regX20)
	b.emitStreamSyscall(0, 317)
	b.emitMovReg(regX22, regX0)
	b.emitCmpImm(regX0, darwinAIOInProgress)
	b.emitBranchCond(condEQ, ".arm_darwin_file_aio_wait")
	b.emitMovReg(regX0, regX20)
	b.emitStreamSyscall(0, 314)
	b.emitMovReg(regX23, regX0)
	b.emitBranchCond(condCC, ".arm_darwin_file_aio_result")
	b.emitLoadImm64(regX23, ^uint64(0))
	b.defineLabel(".arm_darwin_file_aio_result")
	b.emitFutureCancelLock(".arm_darwin_file_aio_unlink")
	b.emitIOWaitClear(regX19)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.emitCmpImm(regX22, darwinAIOCancelled)
	b.emitBranchCond(condEQ, ".arm_darwin_file_aio_cancelled")
	b.emitMovReg(regX0, regX23)
	b.emitBranch(".arm_darwin_file_aio_return")
	b.defineLabel(".arm_darwin_file_aio_already_cancelled")
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1)
	b.defineLabel(".arm_darwin_file_aio_cancelled")
	b.emitLoadImm64(regX0, ^uint64(winIOAborted-1))
	b.emitBranch(".arm_darwin_file_aio_return")
	b.defineLabel(".arm_darwin_file_aio_unavailable")
	unavailable := int64(nativeFileTransferUnavailable)
	b.emitLoadImm64(regX0, uint64(unavailable))
	b.defineLabel(".arm_darwin_file_aio_return")
	for i, reg := range registers {
		b.emitLdr(reg, regSP, uint32(16+i*8))
	}
	b.emitEpilog(144)

	b.emitNativeWaitSafepoint("__joss_darwin_file_aio_suspend", ".arm_darwin_file_aio_suspend_platform")
	b.emitLoadImm64(regX1, 1)
	b.emitMovReg(regX2, regXZR)
	b.emitStreamSyscall(0, 315)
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
