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
		for _, symbol := range darwinAIOExports {
			b.defineLabel(symbol)
			b.emitBytes(0x31, 0xC0, 0xC3)
		}
		return
	}
	b.defineLabel("joss_darwin_file_aio_supported")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0xC3)
	b.defineLabel("joss_darwin_file_aio_active")
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitBytes(0x48, 0x85, 0xC0, 0xB8, 0, 0, 0, 0, 0x0F, 0x95, 0xC0, 0xC3)
	b.defineLabel("joss_darwin_file_aio_append")
	b.emitBytes(0x48, 0xFF, 0xCF, 0xBE, 3, 0, 0, 0, 0x31, 0xD2) // fcntl(F_GETFL)
	b.emitStreamSyscall(0, 92)
	b.emitJbLabel(".darwin_file_aio_append_false")
	b.emitBytes(0xA8, 8, 0xB8, 0, 0, 0, 0, 0x0F, 0x95, 0xC0, 0xC3) // O_APPEND
	b.defineLabel(".darwin_file_aio_append_false")
	b.emitBytes(0x31, 0xC0, 0xC3)

	// The user control block stays live until aio_return has consumed the result.
	b.defineLabel("joss_darwin_file_aio_transfer")
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57, 0x48, 0x81, 0xEC)
	b.emitU32(128)
	b.emitBytes(0x4C, 0x8D, 0x64, 0x24, 48) // Darwin's 80-byte struct aiocb
	b.emitBytes(0x49, 0x89, 0x3C, 0x24, 0x49, 0x89, 0x74, 0x24, 8)
	b.emitBytes(0x49, 0x89, 0x54, 0x24, 16, 0x49, 0x89, 0x4C, 0x24, 24)
	for offset := byte(32); offset < 80; offset += 8 {
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, offset, 0, 0, 0, 0) // includes SIGEV_NONE
	}
	b.emitMovX64(13, 8)                     // write
	b.emitBytes(0x4C, 0x89, 0x64, 0x24, 32) // aio_suspend list
	b.emitMovRAXData(dataOffGCWorkerFuture)
	b.emitMovX64(3, 0)
	b.emitFutureCancelLock(".darwin_file_aio_before")
	b.emitBytes(0x83, 0x7B, futureCancelOffset, 0)
	b.emitJneLabel(".darwin_file_aio_already_cancelled")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.emitMovX64(7, 12)
	b.emitBytes(0x4D, 0x85, 0xED)
	b.emitJeLabel(".darwin_file_aio_read")
	b.emitStreamSyscall(0, 319) // aio_write
	b.emitJmpLabel(".darwin_file_aio_submitted")
	b.defineLabel(".darwin_file_aio_read")
	b.emitStreamSyscall(0, 318) // aio_read
	b.defineLabel(".darwin_file_aio_submitted")
	b.emitJbLabel(".darwin_file_aio_unavailable")
	b.emitFutureCancelLock(".darwin_file_aio_register")
	b.emitBytes(0x48, 0xB8)
	b.emitU64(darwinFileAIOFlag)
	b.emitBytes(0x4C, 0x09, 0xE0, 0x48, 0x89, 0x43, futureIOEvent)
	b.emitBytes(0x83, 0x7B, futureCancelOffset, 0)
	b.emitJeLabel(".darwin_file_aio_wait_unlock")
	b.emitBytes(0x41, 0x8B, 0x3C, 0x24) // fd
	b.emitMovX64(6, 12)
	b.emitStreamSyscall(0, 316) // aio_cancel; a concurrent early cancel might have preceded submission
	b.defineLabel(".darwin_file_aio_wait_unlock")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.defineLabel(".darwin_file_aio_wait")
	b.emitBytes(0x48, 0x8D, 0x4C, 0x24, 32)
	b.emitCallLabel("__joss_darwin_file_aio_suspend")
	b.emitMovX64(7, 12)
	b.emitStreamSyscall(0, 317) // aio_error
	b.emitMovX64(14, 0)
	b.emitBytes(0x83, 0xF8, darwinAIOInProgress)
	b.emitJeLabel(".darwin_file_aio_wait")
	b.emitMovX64(7, 12)
	b.emitStreamSyscall(0, 314) // aio_return
	b.emitMovX64(15, 0)
	b.emitJaeLabel(".darwin_file_aio_result")
	b.emitBytes(0x49, 0xC7, 0xC7, 0xFF, 0xFF, 0xFF, 0xFF)
	b.defineLabel(".darwin_file_aio_result")
	b.emitFutureCancelLock(".darwin_file_aio_unlink")
	b.emitBytes(0x48, 0xC7, 0x43, futureIOEvent, 0, 0, 0, 0, 0xC7, 0x02, 0, 0, 0, 0)
	b.emitBytes(0x41, 0x83, 0xFE, darwinAIOCancelled)
	b.emitJeLabel(".darwin_file_aio_cancelled")
	b.emitMovX64(0, 15)
	b.emitJmpLabel(".darwin_file_aio_return")
	b.defineLabel(".darwin_file_aio_already_cancelled")
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0)
	b.defineLabel(".darwin_file_aio_cancelled")
	b.emitBytes(0x48, 0xC7, 0xC0)
	b.emitU32(^uint32(winIOAborted - 1))
	b.emitJmpLabel(".darwin_file_aio_return")
	b.defineLabel(".darwin_file_aio_unavailable")
	b.emitBytes(0x48, 0xB8)
	unavailable := int64(nativeFileTransferUnavailable)
	b.emitU64(uint64(unavailable))
	b.defineLabel(".darwin_file_aio_return")
	b.emitBytes(0x48, 0x81, 0xC4)
	b.emitU32(128)
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0xC3)

	b.emitNativeWaitSafepoint("__joss_darwin_file_aio_suspend", ".darwin_file_aio_suspend_platform")
	b.emitMovX64(7, 1)
	b.emitBytes(0xBE, 1, 0, 0, 0, 0x31, 0xD2)
	b.emitStreamSyscall(0, 315) // aio_suspend
	b.emitBytes(0xC3)

	b.defineLabel("__joss_darwin_cancel_file_io")       // allocation lock held
	b.emitBytes(0x57, 0x56, 0x48, 0x0F, 0xBA, 0xF0, 62) // clear tag from control block
	b.emitBytes(0x8B, 0x38)
	b.emitMovX64(6, 0)
	b.emitStreamSyscall(0, 316)
	b.emitBytes(0x5E, 0x5F)
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitJmpLabel(".future_cancel_release")
}

func (b *ARM64Builder) emitDarwinFileAIO() {
	if !programUsesAny(b.prog, darwinAIOExports[:]...) {
		return
	}
	if !usesDarwinFileAIO(b.target, b.prog) {
		for _, symbol := range darwinAIOExports {
			b.defineLabel(symbol)
			b.emitMovReg(regX0, regXZR)
			b.emitRet(regX30)
		}
		return
	}
	b.defineLabel("joss_darwin_file_aio_supported")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
	b.defineLabel("joss_darwin_file_aio_active")
	b.emitLoadDataAddr(regX1, dataOffGCWorkerFuture)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitInst(0x1A9F07E0) // cset w0, ne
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
	b.emitInst(0x1A9F07E0)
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
	b.emitInst(0x889FFC3F)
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
	b.emitInst(0xAA020280) // orr x0, x20, x2
	b.emitStr(regX0, regX19, futureIOEvent)
	b.emitLdr(regX0, regX19, futureCancelOffset)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_darwin_file_aio_wait_unlock")
	b.emitLdr(regX0, regX20, 0)
	b.emitMovReg(regX1, regX20)
	b.emitStreamSyscall(0, 316)
	b.defineLabel(".arm_darwin_file_aio_wait_unlock")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitInst(0x889FFC3F)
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
	b.emitStr(regXZR, regX19, futureIOEvent)
	b.emitInst(0x889FFC3F)
	b.emitCmpImm(regX22, darwinAIOCancelled)
	b.emitBranchCond(condEQ, ".arm_darwin_file_aio_cancelled")
	b.emitMovReg(regX0, regX23)
	b.emitBranch(".arm_darwin_file_aio_return")
	b.defineLabel(".arm_darwin_file_aio_already_cancelled")
	b.emitInst(0x889FFC3F)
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

	b.defineLabel("__joss_darwin_cancel_file_io") // allocation lock held
	b.emitInst(0x9240F461)                        // and x1, x3, #0x3fffffffffffffff
	b.emitLdr(regX0, regX1, 0)
	b.emitStreamSyscall(0, 316)
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitInst(0x889FFC3F)
	b.emitMovReg(regX0, regXZR)
	b.emitRet(regX30)
}
