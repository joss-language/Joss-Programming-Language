package native

import "fmt"

const (
	dataOffThreadContextKey  uint32 = 0x0690
	nativeThreadContextBytes        = 0x0900
)

// These managed roots belong to an individual execution context. Keep them
// contiguous so both the entry thread and parked tasks can publish one range.
const (
	dataOffTaskRoots        uint32 = 0x00F8
	dataOffDatabaseScope           = dataOffTaskRoots
	dataOffHTTPRoots               = dataOffTaskRoots + 8
	dataOffRequestParams           = dataOffHTTPRoots
	dataOffActiveSession           = dataOffHTTPRoots + 8
	dataOffHTTPFlash               = dataOffHTTPRoots + 16
	dataOffHTTPSessionError        = dataOffHTTPRoots + 24
	dataOffHTTPCSRF                = dataOffHTTPRoots + 32
	dataOffRequestMetrics          = dataOffHTTPRoots + 40
	dataOffTaskRootsEnd            = dataOffHTTPRoots + 48
	dataOffArenaScopeDepth         = dataOffTaskRootsEnd
)

const nativeThreadStartError = "NativeTaskStartError: unable to start a native task"

var nativeThreadZeroOffsets = [...]uint32{
	dataOffArenaCur, dataOffArenaEnd, dataOffActiveArena, dataOffRequestState,
	dataOffReqArena, dataOffReqArena + 8, dataOffReqArena + 16, dataOffReqArena + 24,
	dataOffReqArenaActive,
	dataOffTryFrame, dataOffExceptionVal, dataOffCallStackDepth,
	dataOffDatabaseScope, dataOffRequestParams, dataOffActiveSession,
	dataOffHTTPFlash, dataOffHTTPSessionError, dataOffHTTPCSRF, dataOffRequestMetrics, dataOffArenaScopeDepth,
	dataOffFileRing,
}

// Worker contexts use the same offsets as the entry thread's runtime data.
// The OS slot is empty on the entry thread, which keeps its original state.
func nativeThreadData(offset uint32) bool {
	if offset >= dataOffCallStackFrames && offset < dataOffCallStackFrames+nativeCallStackMaxFrames*8 {
		return true
	}
	switch offset {
	case dataOffArenaCur, dataOffArenaEnd, dataOffActiveArena, dataOffReqArena,
		dataOffReqArenaActive, dataOffRequestState, dataOffTryFrame, dataOffExceptionVal,
		dataOffCallStackDepth, dataOffJITAbortFP, dataOffJITAbortPC,
		dataOffStackBottom, dataOffGCWorkerFuture,
		dataOffDatabaseScope, dataOffRequestParams, dataOffActiveSession,
		dataOffHTTPFlash, dataOffHTTPSessionError, dataOffHTTPCSRF, dataOffRequestMetrics, dataOffArenaScopeDepth, dataOffFileRing:
		return true
	default:
		return false
	}
}

func (b *MachineCodeBuilder) emitThreadContextInit() {
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	if b.target.OS == "windows" {
		b.emitPlatformImportCall("KERNEL32.dll", "TlsAlloc")
		b.emitX64Form("Compare32Imm8", x64RAX, 255) // TLS_OUT_OF_INDEXES
		b.emitJeLabel(".thread_context_init_done")
		b.emitX64Pair32("Mov32", x64RAX, x64RAX)
	} else {
		b.emitX64Register("Push", x64RDI, x64RSI) // native ABI keeps rdi and rsi
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 32)
		b.emitX64Form("Word32", 0)
		b.emitX64Memory("Address", x64RDI, x64RSP, 32)
		b.emitX64Pair32("Xor32", x64RSI, x64RSI) // lea rdi, [rsp+32]; xor esi, esi
		b.emitPlatformImportCall("c", "pthread_key_create")
		b.emitX64Memory("Load", x64RDX, x64RSP, 32)
		b.emitX64Register("Pop", x64RSI, x64RDI)
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJneLabel(".thread_context_init_done")
		b.emitX64Form("Mov", x64RAX, x64RDX)
	}
	b.emitX64Form("Increment", x64RAX) // encode key + 1, with zero reserved for unavailable TLS
	b.emitMovDataRAX(dataOffThreadContextKey)
	b.defineLabel(".thread_context_init_done")
	b.emitX64Form("AddSmall", x64RSP, 40)
}

func (b *ARM64Builder) emitThreadContextInit() {
	b.emitProlog(32)
	if b.target.OS == "windows" {
		b.emitDynamicImportCall("KERNEL32.dll", "TlsAlloc")
		b.emitLoadImm64(regX1, 0xFFFFFFFF)
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condEQ, ".arm_thread_context_init_done")
	} else {
		b.emitStr(regXZR, regSP, 16)
		b.emitAddImm(regX0, regSP, 16)
		b.emitLoadImm64(regX1, 0)
		b.emitDynamicImportCall("c", "pthread_key_create")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_thread_context_init_done")
		b.emitLdr(regX0, regSP, 16)
	}
	b.emitLoadDataAddr(regX1, dataOffThreadContextKey)
	b.emitAddImm(regX0, regX0, 1)
	b.emitStr(regX0, regX1, 0)
	b.defineLabel(".arm_thread_context_init_done")
	b.emitEpilog(32)
}

func (b *MachineCodeBuilder) emitThreadContextHelpers() {
	b.defineLabel("__joss_thread_data")
	b.emitX64Form("PushFlags") // pushfq
	b.emitMovRAXData(dataOffGCActiveThreads)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".thread_data_main")
	b.emitX64Register("Push", x64RBP)
	b.emitX64Form("Mov", x64RBP, x64RSP) // push rbp; mov rbp,rsp
	b.emitX64Register("Push", x64RCX, x64RDX, x64RSI, x64RDI, x64R8, x64R9, x64R10, x64R11)
	b.emitX64Form("And64Imm8", x64RSP, 240) // align independently of the caller
	const windowsErrorSlot = 32 + 16*16
	b.emitX64Form("Subtract64Imm32", x64RSP, windowsErrorSlot+16)
	for reg := 0; reg < 16; reg++ {
		b.emitThreadContextXMM(reg, false)
	}
	if b.target.OS == "windows" {
		b.emitPlatformImportCall("KERNEL32.dll", "GetLastError")
		b.emitX64Form("WriteRegister32StackOffset32", x64RAX, x64RSP, uint32(windowsErrorSlot))
	}
	b.emitMovRCXData(dataOffThreadContextKey)
	b.emitX64Form("Decrement", x64RCX)
	if b.target.OS == "windows" {
		b.emitPlatformImportCall("KERNEL32.dll", "TlsGetValue")
		b.emitX64Form("StoreStackOffset32", x64RAX, x64RSP, windowsErrorSlot+8)
		b.emitX64Form("ReadRegister32StackOffset32", x64RCX, x64RSP, uint32(windowsErrorSlot))
		b.emitPlatformImportCall("KERNEL32.dll", "SetLastError")
		b.emitX64Form("LoadStackOffset32", x64RAX, x64RSP, windowsErrorSlot+8)
	} else {
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitPlatformImportCall("c", "pthread_getspecific")
	}
	for reg := 0; reg < 16; reg++ {
		b.emitThreadContextXMM(reg, true)
	}
	b.emitX64Memory("Address", x64RSP, x64RBP, -64) // lea rsp,[rbp-64] (saved registers)
	b.emitX64Register("Pop", x64R11, x64R10, x64R9, x64R8, x64RDI, x64RSI, x64RDX, x64RCX, x64RBP)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJneLabel(".thread_data_done")
	b.defineLabel(".thread_data_main")
	b.ripReference("address", x64RAX, machineReloc{kind: relocData})
	b.defineLabel(".thread_data_done")
	b.emitX64Form("PopFlags")
	b.emitX64Form("Return")

	b.defineLabel("__joss_thread_context_install")
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitX64Form("Mov", x64RDX, x64RCX) // sub rsp,40; mov rdx,rcx
	b.emitMovRCXData(dataOffThreadContextKey)
	b.emitX64Form("Decrement", x64RCX)
	if b.target.OS == "windows" {
		b.emitPlatformImportCall("KERNEL32.dll", "TlsSetValue")
	} else {
		b.emitX64Register("Push", x64RDI, x64RSI)
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Form("Mov", x64RSI, x64RDX)
		b.emitPlatformImportCall("c", "pthread_setspecific")
		b.emitX64Register("Pop", x64RSI)
		b.emitX64Register("Pop", x64RDI)
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitX64Form("SetEqual32", x64RAX)
		b.emitX64Form("ZeroExtendByte32Pair", x64RAX, x64RAX)
	}
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Form("Return")
}

func (b *MachineCodeBuilder) emitThreadContextXMM(reg int, load bool) {
	if !b.validContextRegister(reg) {
		return
	}
	op := "Store"
	if load {
		op = "Load"
	}
	b.emitContextVector(op, uint32(reg), x64RSP, uint32(32+16*reg))
}

func (b *MachineCodeBuilder) validContextRegister(reg int) bool {
	if reg >= 0 && reg <= 15 {
		return true
	}
	if b.registers.err == nil {
		b.registers.err = fmt.Errorf("invalid AMD64 context register %d", reg)
	}
	return false
}

// MOVDQU uses the stack SIB only for RSP. The context switch uses RCX
// and RDX instead. Keep the full displacement for both register banks.
func (b *MachineCodeBuilder) emitContextVector(op string, reg, base, offset uint32) {
	name := op + "Vector"
	switch base {
	case x64RSP:
		name += "Stack"
	case x64RCX, x64RDX:
	default:
		if b.registers.err == nil {
			b.registers.err = fmt.Errorf("invalid AMD64 context base %d", base)
		}
		return
	}
	name += "Offset32"
	if reg >= x64XMM8 {
		name += "Ext"
	}
	if base == x64RSP {
		b.emitX64Form(name, reg)
	} else {
		b.emitX64Form(name, reg, base)
	}
	b.emitX64Form("Word32", offset)
}

func (b *MachineCodeBuilder) emitThreadDataAddress(dst int, offset uint32) {
	if !b.validContextRegister(dst) {
		return
	}
	if dst != 0 {
		b.emitX64Register("Push", x64RAX) // preserve rax
	}
	b.emitCallLabel("__joss_thread_data")
	b.emitX64Form("AddressOffset32", uint32(dst), x64RAX, offset)
	if dst != 0 {
		b.emitX64Register("Pop", x64RAX)
	}
}

func (b *MachineCodeBuilder) emitThreadDataStore(src int, offset uint32) {
	// The address helper uses R11 as scratch. Never use that register as the value.
	if !b.validContextRegister(src) {
		return
	}
	if src == int(x64R11) || src == int(x64RSP) {
		if b.registers.err == nil {
			b.registers.err = fmt.Errorf("reserved AMD64 thread store register %d", src)
		}
		return
	}
	b.emitX64Register("Push", x64R11) // preserve r11 across the store
	b.emitThreadDataAddress(11, offset)
	b.emitX64Form("Store", uint32(src), x64R11)
	b.emitX64Register("Pop", x64R11)
}

func (b *ARM64Builder) emitThreadContextHelpers() {
	b.defineLabel("__joss_thread_data")
	b.emitLoadDataAddr(regX16, dataOffGCActiveThreads)
	b.registers.write(&b.text, "arm64.Ldar", regX16, regX16) // ldar x16, [x16]
	b.emitBranchZero(regX16, ".arm_thread_data_main_fast")   // cbz x16, fast path (preserves NZCV)
	b.emitProlog(688)
	b.registers.write(&b.text, "arm64.ReadNZCV", regX16) // mrs x16, nzcv
	b.emitStr(regX16, regSP, 16)
	for reg := uint32(0); reg < 16; reg++ {
		b.emitStr(reg, regSP, 32+reg*8)
	}
	b.emitStr(regX17, regSP, 24)
	for reg := uint32(0); reg < 32; reg++ {
		b.registers.write(&b.text, "arm64.StrQ", reg, regSP, 176/16+reg) // str qN,[sp,#offset]
	}
	if b.target.OS == "windows" {
		b.emitDynamicImportCall("KERNEL32.dll", "GetLastError")
		b.emitStr(regX0, regSP, 160)
	}
	b.emitLoadDataAddr(regX0, dataOffThreadContextKey)
	b.emitLdr(regX0, regX0, 0)
	b.emitSubImm(regX0, regX0, 1)
	if b.target.OS == "windows" {
		b.emitDynamicImportCall("KERNEL32.dll", "TlsGetValue")
		b.emitStr(regX0, regSP, 168)
		b.emitLdr(regX0, regSP, 160)
		b.emitDynamicImportCall("KERNEL32.dll", "SetLastError")
		b.emitLdr(regX0, regSP, 168)
	} else {
		b.emitDynamicImportCall("c", "pthread_getspecific")
	}
	b.emitMovReg(regX16, regX0)
	for reg := uint32(0); reg < 32; reg++ {
		b.registers.write(&b.text, "arm64.LdrQ", reg, regSP, 176/16+reg) // ldr qN,[sp,#offset]
	}
	for reg := uint32(0); reg < 16; reg++ {
		b.emitLdr(reg, regSP, 32+reg*8)
	}
	b.emitLdr(regX17, regSP, 24)
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm_thread_data_done")
	b.defineLabel(".arm_thread_data_main")
	b.emitLoadDataAddr(regX16, 0)
	b.defineLabel(".arm_thread_data_done")
	b.emitStr(regX17, regSP, 24)
	b.emitLdr(regX17, regSP, 16)
	b.registers.write(&b.text, "arm64.WriteNZCV", regX17) // msr nzcv, x17
	b.emitLdr(regX17, regSP, 24)
	b.emitEpilog(688)
	b.defineLabel(".arm_thread_data_main_fast")
	b.emitLoadDataAddr(regX16, 0)
	b.emitRet(regX30)

	b.defineLabel("__joss_thread_context_install")
	b.emitProlog(16)
	b.emitMovReg(regX1, regX0)
	b.emitLoadDataAddr(regX0, dataOffThreadContextKey)
	b.emitLdr(regX0, regX0, 0)
	b.emitSubImm(regX0, regX0, 1)
	if b.target.OS == "windows" {
		b.emitDynamicImportCall("KERNEL32.dll", "TlsSetValue")
	} else {
		b.emitDynamicImportCall("c", "pthread_setspecific")
		b.emitCmp(regX0, regXZR)
		b.registers.write(&b.text, "arm64.CsetEQ", regX0) // cset x0, eq
	}
	b.emitEpilog(16)
}

func (b *ARM64Builder) emitThreadDataAddress(dst, offset uint32) {
	b.emitSubImm(regSP, regSP, 16)
	b.emitStr(regX16, regSP, 0)
	b.emitStr(regX30, regSP, 8)
	b.emitCall("__joss_thread_data")
	b.emitAddImm(dst, regX16, offset)
	if dst != regX16 {
		b.emitLdr(regX16, regSP, 0)
	}
	b.emitLdr(regX30, regSP, 8)
	b.emitAddImm(regSP, regSP, 16)
}
