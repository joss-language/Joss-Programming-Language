package native

const (
	dataOffThreadContextKey  uint32 = 0x0690
	nativeThreadContextBytes        = 0x0900
)

// These managed roots belong to an individual execution context. Keep them
// contiguous so both the entry thread and parked tasks can publish one range.
const (
	dataOffTaskRoots        uint32 = 0x0100
	dataOffRequestParams           = dataOffTaskRoots
	dataOffActiveSession           = dataOffTaskRoots + 8
	dataOffActiveRequest           = dataOffTaskRoots + 16
	dataOffHTTPFlash               = dataOffTaskRoots + 24
	dataOffHTTPSessionError        = dataOffTaskRoots + 32
	dataOffHTTPCSRF                = dataOffTaskRoots + 40
	dataOffTaskRootsEnd            = dataOffTaskRoots + 48
	dataOffArenaScopeDepth         = dataOffTaskRootsEnd
)

const (
	nativeThreadStartError   = "NativeTaskStartError: unable to start a native task"
	nativeThreadContextError = "NativeTaskStartError: unable to initialize the native task context"
)

var nativeThreadZeroOffsets = [...]uint32{
	dataOffArenaCur, dataOffArenaEnd, dataOffActiveArena, dataOffRequestState,
	dataOffReqArena, dataOffReqArena + 8, dataOffReqArena + 16, dataOffReqArena + 24,
	dataOffReqArenaActive,
	dataOffTryFrame, dataOffExceptionVal, dataOffCallStackDepth,
	dataOffRequestParams, dataOffActiveSession, dataOffActiveRequest,
	dataOffHTTPFlash, dataOffHTTPSessionError, dataOffHTTPCSRF, dataOffArenaScopeDepth,
	dataOffFileRing,
}

func (b *MachineCodeBuilder) emitHTTPContextClear() {
	if !b.programUsesAny("joss_http_clear_context") {
		return
	}
	b.defineLabel("joss_http_clear_context")
	b.emitLeaRDXData(dataOffTaskRoots)
	for offset := uint32(0); offset < dataOffTaskRootsEnd-dataOffTaskRoots; offset += 8 {
		b.emitBytes(0x48, 0xC7, 0x42, byte(offset), 0, 0, 0, 0)
	}
	b.emitBytes(0xC3)
}

func (b *ARM64Builder) emitHTTPContextClear() {
	if !programUsesAny(b.prog, "joss_http_clear_context") {
		return
	}
	b.defineLabel("joss_http_clear_context")
	b.emitProlog(16)
	b.emitLoadDataAddr(regX1, dataOffTaskRoots)
	for offset := uint32(0); offset < dataOffTaskRootsEnd-dataOffTaskRoots; offset += 8 {
		b.emitStr(regXZR, regX1, offset)
	}
	b.emitEpilog(16)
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
		dataOffRequestParams, dataOffActiveSession, dataOffActiveRequest,
		dataOffHTTPFlash, dataOffHTTPSessionError, dataOffHTTPCSRF, dataOffArenaScopeDepth, dataOffFileRing:
		return true
	default:
		return false
	}
}

func (b *MachineCodeBuilder) emitThreadContextInit() {
	b.emitBytes(0x48, 0x83, 0xEC, 0x28)
	if b.target.OS == "windows" {
		b.emitPlatformImportCall("KERNEL32.dll", "TlsAlloc")
		b.emitBytes(0x83, 0xF8, 0xFF) // TLS_OUT_OF_INDEXES
		b.emitJeLabel(".thread_context_init_done")
		b.emitBytes(0x89, 0xC0)
	} else {
		b.emitBytes(0x57, 0x56) // native ABI keeps rdi and rsi
		b.emitBytes(0x48, 0xC7, 0x44, 0x24, 32, 0, 0, 0, 0)
		b.emitBytes(0x48, 0x8D, 0x7C, 0x24, 32, 0x31, 0xF6) // lea rdi, [rsp+32]; xor esi, esi
		b.emitPlatformImportCall("c", "pthread_key_create")
		b.emitBytes(0x48, 0x8B, 0x54, 0x24, 32)
		b.emitBytes(0x5E, 0x5F, 0x85, 0xC0)
		b.emitJneLabel(".thread_context_init_done")
		b.emitBytes(0x48, 0x89, 0xD0)
	}
	b.emitBytes(0x48, 0xFF, 0xC0) // encode key + 1, with zero reserved for unavailable TLS
	b.emitMovDataRAX(dataOffThreadContextKey)
	b.defineLabel(".thread_context_init_done")
	b.emitBytes(0x48, 0x83, 0xC4, 0x28)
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
	b.emitBytes(0x9C) // pushfq
	b.emitMovRAXData(dataOffGCActiveThreads)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".thread_data_main")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp,rsp
	b.emitBytes(0x51, 0x52, 0x56, 0x57, 0x41, 0x50, 0x41, 0x51, 0x41, 0x52, 0x41, 0x53)
	b.emitBytes(0x48, 0x83, 0xE4, 0xF0) // align independently of the caller
	b.emitBytes(0x48, 0x81, 0xEC)
	const windowsErrorSlot = 32 + 16*16
	b.emitU32(windowsErrorSlot + 16)
	for reg := 0; reg < 16; reg++ {
		b.emitThreadContextXMM(reg, false)
	}
	if b.target.OS == "windows" {
		b.emitPlatformImportCall("KERNEL32.dll", "GetLastError")
		b.emitBytes(0x89, 0x84, 0x24)
		b.emitU32(windowsErrorSlot)
	}
	b.emitMovRCXData(dataOffThreadContextKey)
	b.emitBytes(0x48, 0xFF, 0xC9)
	if b.target.OS == "windows" {
		b.emitPlatformImportCall("KERNEL32.dll", "TlsGetValue")
		b.emitBytes(0x48, 0x89, 0x84, 0x24)
		b.emitU32(windowsErrorSlot + 8)
		b.emitBytes(0x8B, 0x8C, 0x24)
		b.emitU32(windowsErrorSlot)
		b.emitPlatformImportCall("KERNEL32.dll", "SetLastError")
		b.emitBytes(0x48, 0x8B, 0x84, 0x24)
		b.emitU32(windowsErrorSlot + 8)
	} else {
		b.emitBytes(0x48, 0x89, 0xCF)
		b.emitPlatformImportCall("c", "pthread_getspecific")
	}
	for reg := 0; reg < 16; reg++ {
		b.emitThreadContextXMM(reg, true)
	}
	b.emitBytes(0x48, 0x8D, 0x65, 0xC0) // lea rsp,[rbp-64] (saved registers)
	b.emitBytes(0x41, 0x5B, 0x41, 0x5A, 0x41, 0x59, 0x41, 0x58, 0x5F, 0x5E, 0x5A, 0x59, 0x5D)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".thread_data_done")
	b.defineLabel(".thread_data_main")
	b.emitBytes(0x48, 0x8D, 0x05)
	patchOffset := b.text.Len()
	b.emitU32(0)
	b.relocs = append(b.relocs, machineReloc{kind: relocData, patchOffset: patchOffset})
	b.defineLabel(".thread_data_done")
	b.emitBytes(0x9D, 0xC3) // popfq; ret

	b.defineLabel("__joss_thread_context_install")
	b.emitBytes(0x48, 0x83, 0xEC, 0x28, 0x48, 0x89, 0xCA) // sub rsp,40; mov rdx,rcx
	b.emitMovRCXData(dataOffThreadContextKey)
	b.emitBytes(0x48, 0xFF, 0xC9)
	if b.target.OS == "windows" {
		b.emitPlatformImportCall("KERNEL32.dll", "TlsSetValue")
	} else {
		b.emitBytes(0x57, 0x56, 0x48, 0x89, 0xCF, 0x48, 0x89, 0xD6)
		b.emitPlatformImportCall("c", "pthread_setspecific")
		b.emitBytes(0x5E, 0x5F, 0x85, 0xC0, 0x0F, 0x94, 0xC0, 0x0F, 0xB6, 0xC0)
	}
	b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3)
}

func (b *MachineCodeBuilder) emitThreadContextXMM(reg int, load bool) {
	b.emitBytes(0xF3)
	if reg >= 8 {
		b.emitBytes(0x44)
	}
	op := byte(0x7F) // movdqu [rsp+disp32], xmm
	if load {
		op = 0x6F
	}
	b.emitBytes(0x0F, op, 0x84|byte(reg&7)<<3, 0x24)
	b.emitU32(uint32(32 + reg*16))
}

func (b *MachineCodeBuilder) emitThreadDataAddress(dst int, offset uint32) {
	if dst != 0 {
		b.emitBytes(0x50) // preserve rax
	}
	b.emitCallLabel("__joss_thread_data")
	prefix := byte(0x48)
	if dst >= 8 {
		prefix = 0x4C
	}
	b.emitBytes(prefix, 0x8D, 0x80|byte(dst&7)<<3) // lea dst,[rax+disp32]
	b.emitU32(offset)
	if dst != 0 {
		b.emitBytes(0x58)
	}
}

func (b *MachineCodeBuilder) emitThreadDataStore(src int, offset uint32) {
	b.emitBytes(0x41, 0x53) // preserve r11 across the store
	b.emitThreadDataAddress(11, offset)
	b.emitBytes(0x49, 0x89, byte(src)<<3|0x03) // mov [r11],src
	b.emitBytes(0x41, 0x5B)
}

func (b *ARM64Builder) emitThreadContextHelpers() {
	b.defineLabel("__joss_thread_data")
	b.emitLoadDataAddr(regX16, dataOffGCActiveThreads)
	b.emitInst(0xC8DFFE10) // ldar x16, [x16]
	b.relocs = append(b.relocs, arm64Reloc{kind: arm64RelocCondBranch, patchOffset: b.text.Len(), targetLabel: ".arm_thread_data_main_fast"})
	b.emitInst(0xB4000000 | regX16) // cbz x16, fast path (preserves NZCV)
	b.emitProlog(688)
	b.emitInst(0xD53B4200 | regX16) // mrs x16, nzcv
	b.emitStr(regX16, regSP, 16)
	for reg := uint32(0); reg < 16; reg++ {
		b.emitStr(reg, regSP, 32+reg*8)
	}
	b.emitStr(regX17, regSP, 24)
	for reg := uint32(0); reg < 32; reg++ {
		b.emitInst(0x3D8003E0 | ((176/16 + reg) << 10) | reg) // str qN,[sp,#offset]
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
		b.emitInst(0x3DC003E0 | ((176/16 + reg) << 10) | reg) // ldr qN,[sp,#offset]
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
	b.emitInst(0xD51B4200 | regX17) // msr nzcv, x17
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
		b.emitInst(0x9A9F17E0) // cset x0, eq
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
