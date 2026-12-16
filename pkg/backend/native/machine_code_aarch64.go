package native

import (
	"encoding/binary"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// A map header stores this marker, followed by the first node and entry count.
const arm64MapMagic = 0x4A4F53534D415021
const arm64EntryFrameBytes = 32

func (b *ARM64Builder) arenaPageBytes() uint64 {
	if b.target.OS == "darwin" {
		return 16384
	}
	if b.target.OS == runtime.GOOS && runtime.GOARCH == "arm64" {
		return uint64(os.Getpagesize())
	}
	return 4096
}

// AArch64 Registers
const (
	regX0  uint32 = 0
	regX1  uint32 = 1
	regX2  uint32 = 2
	regX3  uint32 = 3
	regX4  uint32 = 4
	regX5  uint32 = 5
	regX6  uint32 = 6
	regX7  uint32 = 7
	regX8  uint32 = 8
	regX9  uint32 = 9
	regX10 uint32 = 10
	regX11 uint32 = 11
	regX12 uint32 = 12
	regX13 uint32 = 13
	regX14 uint32 = 14
	regX15 uint32 = 15
	regX16 uint32 = 16 // IP0
	regX17 uint32 = 17 // IP1
	regX18 uint32 = 18 // Platform
	regX19 uint32 = 19
	regX20 uint32 = 20
	regX21 uint32 = 21
	regX22 uint32 = 22
	regX23 uint32 = 23
	regX24 uint32 = 24
	regX25 uint32 = 25
	regX26 uint32 = 26
	regX27 uint32 = 27
	regX28 uint32 = 28
	regX29 uint32 = 29 // Frame Pointer (FP)
	regX30 uint32 = 30 // Link Register (LR)
	regSP  uint32 = 31 // Stack Pointer
	regXZR uint32 = 31 // Zero Register (en contextos de datos)
)

// AArch64 Condition Codes
const (
	condEQ uint32 = 0  // Equal
	condNE uint32 = 1  // Not Equal
	condCS uint32 = 2  // Carry Set / Higher or Same (Unsigned >=)
	condCC uint32 = 3  // Carry Clear / Lower (Unsigned <)
	condMI uint32 = 4  // Minus / Negative
	condPL uint32 = 5  // Plus / Positive or Zero
	condVS uint32 = 6  // Overflow
	condVC uint32 = 7  // No Overflow
	condHI uint32 = 8  // Higher (Unsigned >)
	condLS uint32 = 9  // Lower or Same (Unsigned <=)
	condGE uint32 = 10 // Greater or Equal (Signed >=)
	condLT uint32 = 11 // Less Than (Signed <)
	condGT uint32 = 12 // Greater Than (Signed >)
	condLE uint32 = 13 // Less or Equal (Signed <=)
	condAL uint32 = 14 // Always
)

// ARM64Builder produce código máquina nativo AArch64 (ARMv8-A) directamente desde Joss Native IR.
type ARM64Builder struct {
	nativeImage
	target             Target
	guiMode            bool
	isJITMode          bool
	needsHostBridge    bool
	usesExtendedStdlib bool
	usesAsync          bool
	sharesRequestArena bool
	seedTables         map[string][]map[string]string
}

// NewARM64Builder inicializa un generador de código AArch64 puro.
func NewARM64Builder(target Target, guiMode bool) *ARM64Builder {
	b := &ARM64Builder{
		target:      target,
		guiMode:     guiMode,
		nativeImage: newNativeImage(),
	}
	return b
}

func (b *ARM64Builder) NeedsHostBridge() bool {
	return b.needsHostBridge
}

type ARM64JITExecutable struct {
	Block             *jit.ExecutableBlock
	inheritProcessEnv bool
}

func (j *ARM64JITExecutable) Execute() (int, error) {
	if j == nil || j.Block == nil {
		return 0, fmt.Errorf("cannot execute null ARM64 JIT code")
	}
	code, err := j.Block.WithEntry(func(entry uintptr) (uintptr, error) { return callNativeEntry(entry, j.inheritProcessEnv) })
	return int(code), err
}

func (j *ARM64JITExecutable) Free() error {
	if j == nil || j.Block == nil {
		return nil
	}
	return j.Block.Free()
}

// CompileInMemory uses the same ARM64 emitter as AOT, then applies image-base
// relocations to the allocated memory image. Windows ARM64 currently permits
// only a pure core subset until its operating-system primitives are emitted.
func (b *ARM64Builder) CompileInMemory(prog *ir.Program) (InMemoryExecutable, error) {
	host := HostTarget()
	if runtime.GOARCH != "arm64" || b.target != host {
		return nil, fmt.Errorf("ARM64 in-memory JIT requires the current ARM64 target (host %s, requested %s)", host, b.target)
	}
	if runtime.GOOS == "windows" {
		return nil, fmt.Errorf("JOSS-NATIVE-001: Windows ARM64 JIT no está disponible hasta implementar resolución IAT en memoria; use AOT")
	}
	if usesLinkedProcessCancellation(b.target, prog) {
		return nil, fmt.Errorf("JOSS-NATIVE-001: cancellable Unix process waits require a linked native executable")
	}
	if err := b.emitProgram(prog, true); err != nil {
		return nil, err
	}

	textBytes := append([]byte(nil), b.text.Bytes()...)
	rodataBytes := b.rodata.Bytes()
	textRVA := uint32(0)
	rodataRVA, dataRVA, totalSize, err := jitImageLayout(len(textBytes), len(rodataBytes), 0, len(b.dynamicImports))
	if err != nil {
		return nil, err
	}
	dynIATBaseOff := dataFixedSize
	if len(b.dynamicImports) > 0 {
		b.dynamicIATRVAs = make(map[string]uint32, len(b.dynamicImports))
		for idx, spec := range b.dynamicImports {
			b.dynamicIATRVAs[PEImportKey(spec.DLL, spec.Symbol)] = dataRVA + dynIATBaseOff + uint32(idx*8)
		}
	}
	image := make([]byte, totalSize)
	block, err := jit.AllocateJITImage(len(image))
	if err != nil {
		return nil, fmt.Errorf("ARM64 JIT executable allocation failed: %w", err)
	}

	if err := b.applyRelocationsAt(textBytes, textRVA, rodataRVA, dataRVA, uint64(block.Addr)); err != nil {
		_ = block.Free()
		return nil, err
	}
	copy(image[textRVA:], textBytes)
	copy(image[rodataRVA:], rodataBytes)
	for idx, spec := range b.dynamicImports {
		addr, err := resolveDynamicImportAddress(spec.DLL, spec.Symbol)
		if err != nil {
			_ = block.Free()
			return nil, err
		}
		slotOff := dataRVA + dynIATBaseOff + uint32(idx*8)
		binary.LittleEndian.PutUint64(image[slotOff:slotOff+8], uint64(addr))
	}
	if err := block.Write(image); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("ARM64 JIT image initialization failed: %w", err)
	}
	if err := block.FinalizeImage(len(textBytes), int(dataRVA)); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("ARM64 JIT code protection failed: %w", err)
	}
	return &ARM64JITExecutable{Block: block, inheritProcessEnv: b.usesProcessEnvironment()}, nil
}

func (b *ARM64Builder) usesProcessEnvironment() bool {
	return b.target.OS != "windows" && b.programUsesAny("joss_process_envp", "joss_process_run")
}

func (b *ARM64Builder) SetSeedTables(tables map[string][]map[string]string) {
	b.seedTables = tables
	if len(tables) > 0 {
		b.usesExtendedStdlib = true
	}
}

func (b *ARM64Builder) UsesExtendedStdlib() bool {
	return b.usesExtendedStdlib
}

// -----------------------------------------------------------------------------
// Emisión de Instrucciones AArch64 (Little-Endian de 32 bits)
// -----------------------------------------------------------------------------

func (b *ARM64Builder) emitEntrypointAndRuntime(hasUserMain bool) {
	b.defineLabel("_start")
	if b.usesProcessEnvironment() {
		if b.isJITMode {
			b.emitMovReg(regX2, regX0)
		} else if b.target.OS != "darwin" {
			b.emitLdr(regX0, regSP, 0) // argc
			b.emitLoadImm64(regX1, 3)
			b.emitLslv(regX0, regX0, regX1)
			b.emitAddImm(regX2, regSP, 16)
			b.emitAdd(regX2, regX2, regX0) // envp after argc, argv and its terminator
		}
		b.emitLoadDataAddr(regX1, dataOffProcessEnv)
		b.emitStr(regX2, regX1, 0)
	}
	if b.isJITMode {
		b.emitProlog(112)
		for idx, reg := range []uint32{regX19, regX20, regX21, regX22, regX23, regX24, regX25, regX26, regX27, regX28} {
			b.emitStr(reg, regSP, uint32(16+idx*8))
		}
	} else {
		b.emitProlog(arm64EntryFrameBytes)
	}

	b.emitCall("__joss_os_init")
	// Winsock initialization belongs to the image, never to a bind attempt.
	winsock := b.target.OS == "windows" && b.programUsesAny("Socket_listen", "fn_Socket_listen", "Socket_tcp", "fn_Socket_tcp", "Socket_tls", "fn_Socket_tls")
	if winsock {
		b.emitSubImm(regSP, regSP, 416)
		b.emitLoadImm64(regX0, 0x0202)
		b.emitAddImm(regX1, regSP, 0)
		b.emitDynamicImportCall("ws2_32.dll", "WSAStartup")
		b.emitAddImm(regSP, regSP, 416)
		b.registers.write(&b.text, "arm64.MovW", regX0, regX0)
		b.emitCmp(regX0, regXZR)
		if b.isJITMode {
			b.emitBranchCond(condNE, ".arm_entry_restore")
		} else {
			b.emitBranchCond(condNE, "__joss_os_exit")
		}
	}
	if b.isJITMode {
		b.emitJITAbortBoundary(".arm_jit_entry_return")
	}
	if b.prog != nil && b.prog.Functions["__joss_init_static_globals"] != nil {
		b.emitCall("fn___joss_init_static_globals")
	}

	if hasUserMain {
		b.emitCall("fn_main")
	} else {
		b.emitLoadImm64(regX0, 0)
	}

	b.emitCall("__joss_os_exit")
	if b.isJITMode {
		b.defineLabel(".arm_jit_entry_return")
		if b.usesAsync {
			b.emitStr(regX0, regSP, 96)
			b.emitCall("__joss_sched_shutdown")
			b.emitLdr(regX0, regSP, 96)
		}
		if winsock {
			b.emitStr(regX0, regSP, 96)
			b.emitDynamicImportCall("ws2_32.dll", "WSACleanup")
			b.emitLdr(regX0, regSP, 96)
			b.defineLabel(".arm_entry_restore")
		}
		for idx, reg := range []uint32{regX19, regX20, regX21, regX22, regX23, regX24, regX25, regX26, regX27, regX28} {
			b.emitLdr(reg, regSP, uint32(16+idx*8))
		}
		b.emitEpilog(112)
	} else {
		b.emitEpilog(arm64EntryFrameBytes)
	}

	// __joss_os_init
	b.defineLabel("__joss_os_init")
	b.emitNativePageSize()
	b.registers.write(&b.text, "arm64.AddImm", regX0, regSP, 0) // mov x0, sp
	b.emitLoadDataAddr(regX1, dataOffStackBottom)
	b.emitStr(regX0, regX1, 0)
	b.emitLoadImm64(regX0, 1048576)
	b.emitLoadDataAddr(regX1, dataOffGCThreshold)
	b.emitStr(regX0, regX1, 0)
	if b.usesAsync {
		b.emitThreadContextInit()
	} else {
		b.emitRet(regX30)
	}

	// __joss_os_exit(x0 = exit_code)
	b.defineLabel("__joss_os_exit")
	if b.isJITMode {
		b.emitRet(regX30)
	} else if b.target.OS == "windows" {
		b.emitDynamicImportCall("KERNEL32.dll", "ExitProcess")
	} else if b.target.OS == "darwin" {
		b.emitLoadImm64(regX16, 1)
		b.emitSyscall()
	} else {
		b.emitLoadImm64(regX8, 94) // Linux exit_group terminates the whole process.
		b.emitSyscall()
	}
	if !b.isJITMode {
		b.emitRet(regX30)
	}

	// __joss_os_write(x0 = fd, x1 = buf, x2 = count)
	b.defineLabel("__joss_os_write")
	if b.target.OS == "windows" {
		b.emitProlog(48)
		b.emitStr(regX1, regX29, 16) // buffer
		b.emitStr(regX2, regX29, 24) // byte count
		b.emitStr(regXZR, regX29, 32)
		b.emitCmpImm(regX0, 2)
		b.emitBranchCond(condEQ, ".os_write_stderr")
		b.emitLoadImm64(regX0, uint64(0xFFFFFFF5)) // STD_OUTPUT_HANDLE (-11)
		b.emitBranch(".os_write_handle")
		b.defineLabel(".os_write_stderr")
		b.emitLoadImm64(regX0, uint64(0xFFFFFFF4)) // STD_ERROR_HANDLE (-12)
		b.defineLabel(".os_write_handle")
		b.emitDynamicImportCall("KERNEL32.dll", "GetStdHandle")
		b.emitLdr(regX1, regX29, 16)
		b.emitLdr(regX2, regX29, 24)
		b.emitAddImm(regX3, regX29, 32) // lpNumberOfBytesWritten
		b.emitLoadImm64(regX4, 0)       // lpOverlapped
		b.emitDynamicImportCall("KERNEL32.dll", "WriteFile")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".os_write_done")
		b.emitLdr(regX0, regX29, 32)
		b.defineLabel(".os_write_done")
		b.emitEpilog(48)
	} else if b.target.OS == "darwin" {
		b.emitLoadImm64(regX16, 4)
		b.emitSyscall()
		b.emitBranchCond(condCC, ".os_write_done")
		b.emitLoadImm64(regX0, 0)
		b.defineLabel(".os_write_done")
		b.emitRet(regX30)
	} else {
		b.emitLoadImm64(regX8, 64)
		b.emitSyscall()
		b.emitRet(regX30)
	}

	// __joss_os_alloc(x0 = size) -> x0 = zeroed memory pointer
	// Fast 4 MiB bump-pointer arena for allocations <= 65536 bytes (parity with x86_64);
	// falls back to the platform page allocator for larger allocations.
	b.defineLabel("__joss_managed_alloc")
	b.defineLabel("joss_socket_storage")
	b.defineLabel("__joss_os_alloc")
	b.emitProlog(32)
	b.emitLoadImm64(regX1, 16)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condGE, ".os_alloc_align")
	b.emitMovReg(regX0, regX1)
	b.defineLabel(".os_alloc_align")
	// Align size up to 8 bytes: x0 = (x0 + 7) & ~7
	b.emitAddImm(regX0, regX0, 7)
	b.registers.write(&b.text, "arm64.AndMaskFFFFFFFFFFFFFFF8", regX0, regX0) // and x0, x0, #-8
	// Large allocations (> 65536) go directly to mmap
	b.emitLoadImm64(regX1, 65536)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condGT, ".os_alloc_direct")
	// Fast bump-pointer check: x2 = arenaCur, x3 = arenaEnd
	b.emitLoadDataAddr(regX4, dataOffArenaCur)
	b.emitLdr(regX2, regX4, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".os_alloc_refill")
	b.emitAdd(regX5, regX2, regX0) // nextCur = arenaCur + alignedSize
	if b.usesAsync {
		b.emitLdr(regX3, regX4, dataOffArenaEnd-dataOffArenaCur)
	} else {
		b.emitLoadDataAddr(regX6, dataOffArenaEnd)
		b.emitLdr(regX3, regX6, 0)
	}
	b.emitCmp(regX5, regX3)
	b.emitBranchCond(condHI, ".os_alloc_refill")
	b.emitStr(regX5, regX4, 0) // arenaCur = nextCur
	b.emitMovReg(regX0, regX2) // return old arenaCur
	b.emitEpilog(32)

	b.defineLabel(".os_alloc_refill")
	b.emitSubImm(regSP, regSP, 32)
	b.emitStr(regX19, regSP, 0)
	b.emitStr(regX20, regSP, 8)
	b.emitStr(regX21, regSP, 16)
	b.emitMovReg(regX19, regX0) // save aligned size
	b.emitLoadDataAddr(regX4, dataOffActiveArena)
	b.emitLdr(regX20, regX4, 0)
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condNE, ".arm_refill_have_arena")
	b.emitMovReg(regX0, regX19)
	b.emitCall("__joss_gc_alloc")
	b.emitLdr(regX19, regSP, 0)
	b.emitLdr(regX20, regSP, 8)
	b.emitLdr(regX21, regSP, 16)
	b.emitAddImm(regSP, regSP, 32)
	b.emitEpilog(32)
	b.defineLabel(".arm_refill_have_arena")
	b.emitLdr(regX2, regX20, 8) // curChunk
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_refill_no_prev")
	b.emitLoadDataAddr(regX4, dataOffArenaCur)
	b.emitLdr(regX3, regX4, 0)
	b.emitStr(regX3, regX2, 16)
	b.emitSub(regX3, regX3, regX2)
	b.emitSubImm(regX3, regX3, 32)
	b.emitLdr(regX4, regX20, 16) // usedOutsideCurrent
	b.emitAdd(regX4, regX4, regX3)
	b.emitStr(regX4, regX20, 16)
	b.defineLabel(".arm_refill_no_prev")
	b.emitLoadDataAddr(regX1, dataOffPageBytes)
	b.emitLdr(regX1, regX1, 0)
	b.emitAddImm(regX0, regX1, nativeArenaChunkHeaderBytes+nativeGCHeaderBytes-1)
	b.emitAdd(regX0, regX19, regX0)
	b.emitUDiv(regX0, regX0, regX1)
	b.emitMul(regX0, regX0, regX1)
	b.emitLdr(regX2, regX20, 8)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_refill_size_ready")
	b.emitLdr(regX2, regX2, 24)
	b.emitAdd(regX2, regX2, regX2) // grow with sustained demand within this request
	b.emitLoadImm64(regX3, 65536)  // largest allocation on the small path
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condLS, ".arm_refill_size_capped")
	b.emitMovReg(regX2, regX3)
	b.defineLabel(".arm_refill_size_capped")
	b.emitCmp(regX0, regX2)
	b.emitBranchCond(condCS, ".arm_refill_size_ready")
	b.emitMovReg(regX0, regX2)
	b.defineLabel(".arm_refill_size_ready")
	b.emitStr(regX0, regSP, 24) // allocation size
	b.emitCall("__joss_os_alloc_pages")
	b.emitAddImm(regX21, regX0, nativeGCHeaderBytes) // chunk
	b.emitLdr(regX1, regX20, 0)                      // headChunk
	b.emitStr(regX1, regX21, 0)                      // chunk.next = headChunk
	b.emitLdr(regX2, regSP, 24)
	b.emitAdd(regX3, regX0, regX2) // endPtr
	b.emitStr(regX3, regX21, 8)
	b.emitAddImm(regX4, regX21, 32)
	b.emitAdd(regX4, regX4, regX19) // curPtr
	b.emitStr(regX4, regX21, 16)
	b.emitStr(regX2, regX21, 24) // allocSize
	b.emitStr(regX21, regX20, 0) // headChunk = chunk
	b.emitStr(regX21, regX20, 8) // curChunk = chunk
	b.emitLdr(regX5, regX20, 24)
	b.emitAddImm(regX5, regX5, 1)
	b.emitStr(regX5, regX20, 24)
	b.emitLoadDataAddr(regX6, dataOffArenaCur)
	b.emitStr(regX4, regX6, 0)
	b.emitLoadDataAddr(regX6, dataOffArenaEnd)
	b.emitStr(regX3, regX6, 0)
	b.emitAddImm(regX0, regX21, 32)
	b.emitLdr(regX19, regSP, 0)
	b.emitLdr(regX20, regSP, 8)
	b.emitLdr(regX21, regSP, 16)
	b.emitAddImm(regSP, regSP, 32)
	b.emitEpilog(32)

	b.defineLabel(".os_alloc_direct")
	b.emitSubImm(regSP, regSP, 32)
	b.emitStr(regX19, regSP, 0)
	b.emitStr(regX20, regSP, 8)
	b.emitMovReg(regX19, regX0)
	b.emitLoadDataAddr(regX4, dataOffActiveArena)
	b.emitLdr(regX20, regX4, 0)
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condEQ, ".arm_direct_global")
	// Inside an arena: allocate page-aligned chunk with 32-byte header and link to arena
	b.emitLoadDataAddr(regX1, dataOffPageBytes)
	b.emitLdr(regX1, regX1, 0)
	b.emitAddImm(regX0, regX19, nativeArenaChunkHeaderBytes+nativeGCHeaderBytes-1)
	b.emitAdd(regX0, regX0, regX1)
	b.emitUDiv(regX0, regX0, regX1)
	b.emitMul(regX0, regX0, regX1)
	b.emitMovReg(regX19, regX0) // totalAlloc
	b.emitCall("__joss_os_alloc_pages")
	b.emitAddImm(regX0, regX0, nativeGCHeaderBytes)
	b.emitLdr(regX1, regX20, 0)
	b.emitStr(regX1, regX0, 0)
	b.emitAdd(regX2, regX0, regX19)
	b.emitSubImm(regX2, regX2, nativeGCHeaderBytes)
	b.emitStr(regX2, regX0, 8)
	b.emitStr(regX2, regX0, 16)
	b.emitStr(regX19, regX0, 24)
	b.emitStr(regX0, regX20, 0)
	b.emitSubImm(regX2, regX19, nativeArenaChunkHeaderBytes+nativeGCHeaderBytes) // dedicated payload capacity
	b.emitLdr(regX3, regX20, 16)
	b.emitAdd(regX3, regX3, regX2)
	b.emitStr(regX3, regX20, 16)
	b.emitLdr(regX3, regX20, 24)
	b.emitAddImm(regX3, regX3, 1)
	b.emitStr(regX3, regX20, 24)
	b.emitAddImm(regX0, regX0, 32)
	b.emitLdr(regX19, regSP, 0)
	b.emitLdr(regX20, regSP, 8)
	b.emitAddImm(regSP, regSP, 32)
	b.emitEpilog(32)
	b.defineLabel(".arm_direct_global")
	b.emitMovReg(regX0, regX19)
	b.emitCall("__joss_gc_alloc")
	b.emitLdr(regX19, regSP, 0)
	b.emitLdr(regX20, regSP, 8)
	b.emitAddImm(regSP, regSP, 32)
	b.emitEpilog(32)

	// __joss_os_alloc_pages(x0 = size) -> x0 = zeroed page-aligned pointer
	b.defineLabel("__joss_os_alloc_pages")
	b.emitProlog(16)
	if b.target.OS == "windows" {
		b.emitMovReg(regX1, regX0)
		b.emitLoadImm64(regX0, 0)
		b.emitLoadImm64(regX2, 0x3000)
		b.emitLoadImm64(regX3, 0x04)
		b.emitDynamicImportCall("KERNEL32.dll", "VirtualAlloc")
	} else if b.target.OS == "darwin" {
		b.emitMovReg(regX1, regX0)
		b.emitLoadImm64(regX0, 0)
		b.emitLoadImm64(regX2, 3)
		b.emitLoadImm64(regX3, 0x1002)
		b.emitLoadImm64(regX4, 0xFFFFFFFFFFFFFFFF)
		b.emitLoadImm64(regX5, 0)
		b.emitLoadImm64(regX16, 197)
		b.emitSyscall()
		b.emitBranchCond(condCC, ".arm_alloc_pages_done")
		b.emitMovReg(regX0, regXZR)
	} else {
		b.emitMovReg(regX1, regX0)
		b.emitLoadImm64(regX0, 0)
		b.emitLoadImm64(regX2, 3)
		b.emitLoadImm64(regX3, 0x22)
		b.emitLoadImm64(regX4, 0xFFFFFFFFFFFFFFFF)
		b.emitLoadImm64(regX5, 0)
		b.emitLoadImm64(regX8, 222)
		b.emitSyscall()
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condGE, ".arm_alloc_pages_done")
		b.emitMovReg(regX0, regXZR)
	}
	b.defineLabel(".arm_alloc_pages_done")
	b.emitEpilog(16)

	// __joss_os_free_pages(x0 = ptr, x1 = size) -> x0 = success
	b.defineLabel("__joss_os_free_pages")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_free_pages_ret")
	b.emitProlog(16)
	if b.target.OS == "windows" {
		b.emitLoadImm64(regX1, 0)
		b.emitLoadImm64(regX2, 0x8000) // MEM_RELEASE
		b.emitDynamicImportCall("KERNEL32.dll", "VirtualFree")
	} else if b.target.OS == "darwin" {
		b.emitCmp(regX1, regXZR)
		b.emitBranchCond(condEQ, ".arm_free_pages_invalid_size")
		b.emitLoadImm64(regX16, 73) // SYS_munmap
		b.emitSyscall()
		b.registers.write(&b.text, "arm64.CsetCC", regX0) // cset x0, cc
	} else {
		b.emitCmp(regX1, regXZR)
		b.emitBranchCond(condEQ, ".arm_free_pages_invalid_size")
		b.emitLoadImm64(regX8, 215) // SYS_munmap
		b.emitSyscall()
		b.emitCmp(regX0, regXZR)
		b.registers.write(&b.text, "arm64.CsetEQ", regX0) // cset x0, eq
	}
	b.emitEpilog(16)
	if b.target.OS != "windows" {
		b.defineLabel(".arm_free_pages_invalid_size")
		b.emitMovReg(regX0, regXZR)
		b.emitEpilog(16)
	}
	b.defineLabel(".arm_free_pages_ret")
	b.emitRet(regX30)

	b.emitNativeMemoryHelpers()

	if b.hasRelocTarget("fn_cancel", "fn_check_cancellation") {
		b.emitFutureCancellation()
	}
	if b.hasRelocTarget("fn_async", "fn_await") {
		publishCompletion := usesFutureCompletion(b.prog)
		taskBytes := uint64(futureCompleted)
		if publishCompletion {
			taskBytes = futureBytes
			b.emitFutureAwait(b.programUsesAny("fn_cancel"))
		}
		if usesFutureIOCancellation(b.target, b.prog) {
			taskBytes = futureIOBytes
		}
		b.emitFutureInvoke()
		b.emitSchedulerPrimitives()

		b.defineLabel("fn_async")
		b.emitLoadDataAddr(regX1, dataOffGCThreadsStarted)
		b.emitLoadImm64(regX2, 1)
		b.emitStr(regX2, regX1, 0)
		b.emitProlog(48)
		b.emitStr(regX19, regSP, 32)
		b.emitStr(regX20, regSP, 40)
		b.emitMovReg(regX19, regX0) // fnPtr
		b.emitLoadImm64(regX0, taskBytes)
		b.emitCall("__joss_gc_alloc") // futures may be awaited after their creating request
		b.emitMovReg(regX20, regX0)   // taskBox
		b.emitSubImm(regX1, regX20, 8)
		b.emitLdr(regX2, regX1, 0)
		b.emitLoadImm64(regX3, nativeGCFutureFlag)
		b.registers.write(&b.text, "arm64.Orr", regX2, regX2, regX3) // orr x2, x2, x3
		b.emitStr(regX2, regX1, 0)
		b.emitStr(regX19, regX20, 0)
		b.emitStr(regXZR, regX20, 16)
		b.emitStr(regXZR, regX20, futureFailureOffset)
		b.emitStr(regXZR, regX20, futureJoinLock)
		if taskBytes == futureIOBytes {
			b.emitStr(regXZR, regX20, futureIOEvent)
		}
		b.emitGCWorkerCountChange(".arm_async_gc_reserve", true)
		b.emitLoadDataAddr(regX1, dataOffThreadContextKey)
		b.emitLdr(regX2, regX1, 0)
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm_async_start_failed")
		b.emitMovReg(regX0, regX20)
		b.emitCall("__joss_sched_spawn")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_async_start_failed")
		b.emitLoadDataAddr(regX1, dataOffRequestState)
		b.emitLdr(regX2, regX1, 0)
		b.emitCmpImm(regX2, nativeRequestOpen)
		b.emitBranchCond(condNE, ".arm_async_request_marked")
		b.emitLoadImm64(regX2, nativeRequestShared)
		b.emitStr(regX2, regX1, 0)
		b.defineLabel(".arm_async_request_marked")
		b.emitMovReg(regX0, regX20)
		b.emitLdr(regX19, regSP, 32)
		b.emitLdr(regX20, regSP, 40)
		b.emitEpilog(48)
		b.defineLabel(".arm_async_start_failed")
		b.emitGCWorkerCountChange(".arm_async_gc_release", false)
		b.emitLoadStringAddr(regX0, nativeThreadStartError)
		b.emitCall("__joss_rt_throw")

		b.defineLabel("fn_await")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_await_null")
		b.emitProlog(32)
		b.emitStr(regX19, regSP, 16)
		b.emitCall("joss_unbox_value")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_await_zero")
		b.emitMovReg(regX19, regX0)
		if publishCompletion {
			b.emitCall("__joss_future_await_ready")
			b.emitMovReg(regX0, regX19)
		}
		b.emitCall("__joss_future_join")
		b.emitLdr(regX0, regX19, futureFailureOffset)
		b.emitCmpImm(regX0, futureThrown)
		b.emitBranchCond(condEQ, ".arm_await_throw")
		if b.isJITMode {
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condNE, "__joss_jit_abort")
		}
		b.emitLdr(regX0, regX19, 8)
		b.defineLabel(".arm_await_zero")
		b.emitLdr(regX19, regSP, 16)
		b.emitEpilog(32)
		b.defineLabel(".arm_await_throw")
		b.emitLdr(regX0, regX19, 8)
		b.emitCall("__joss_rt_throw")
		b.defineLabel(".arm_await_null")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)

		b.defineLabel("__joss_future_join")
		b.emitProlog(32)
		b.emitStr(regX19, regSP, 16)
		b.emitMovReg(regX19, regX0)
		b.emitAddImm(regX0, regX19, futureJoinLock)
		b.emitCall("__joss_future_join_lock")
		b.emitLdr(regX0, regX19, 16)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_future_join_done")
		b.emitCall("__joss_future_wait_handle")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_future_join_done")
		if b.target.OS == "windows" {
			b.emitLdr(regX0, regX19, 16)
			b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condEQ, ".arm_future_join_done")
		}
		b.emitStr(regXZR, regX19, 16)
		b.emitAtomicCountChange(dataOffGCThreadHandles, ".arm_handle_release", false)
		b.defineLabel(".arm_future_join_done")
		b.emitAddImm(regX0, regX19, futureJoinLock)
		b.emitCall("__joss_future_join_unlock")
		b.emitLdr(regX19, regSP, 16)
		b.emitEpilog(32)

		b.emitFutureJoinLock()
		b.emitNativeWaitSafepoint("__joss_future_wait_handle", "__joss_future_wait_platform")
		b.emitProlog(16)
		if b.target.OS == "windows" {
			b.emitLoadImm64(regX1, 0xFFFFFFFF)
			b.emitDynamicImportCall("KERNEL32.dll", "WaitForSingleObject")
		} else {
			b.emitLoadImm64(regX1, 0)
			b.emitDynamicImportCall("c", "pthread_join")
		}
		b.emitEpilog(16)
	}
	// joss_panic(x0 = message): report the uncaught value and logical Joss frames.
	b.defineLabel("joss_panic")
	b.emitProlog(48)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitMovReg(regX19, regX0)
	b.emitLoadImm64(regX0, 2)
	b.emitLoadStringAddr(regX1, "Panic: ")
	b.emitLoadImm64(regX2, 7)
	b.emitCall("__joss_os_write")
	b.emitMovReg(regX0, regX19)
	b.emitCall("__joss_rt_strlen")
	b.emitMovReg(regX2, regX0)
	b.emitMovReg(regX1, regX19)
	b.emitLoadImm64(regX0, 2)
	b.emitCall("__joss_os_write")
	b.emitLoadImm64(regX0, 2)
	b.emitLoadStringAddr(regX1, "\nStack trace:\n")
	b.emitLoadImm64(regX2, 14)
	b.emitCall("__joss_os_write")
	for idx := nativeCallStackMaxFrames - 1; idx >= 0; idx-- {
		skipLabel := fmt.Sprintf(".arm_panic_skip_frame_%d", idx)
		b.emitLoadDataAddr(regX20, dataOffCallStackDepth)
		b.emitLdr(regX9, regX20, 0)
		b.emitLoadImm64(regX10, uint64(idx+1))
		b.emitCmp(regX9, regX10)
		b.emitBranchCond(condLT, skipLabel)
		b.emitLoadDataAddr(regX10, dataOffCallStackFrames+uint32(idx*8))
		b.emitLdr(regX19, regX10, 0)
		b.emitMovReg(regX0, regX19)
		b.emitCall("__joss_rt_strlen")
		b.emitMovReg(regX2, regX0)
		b.emitMovReg(regX1, regX19)
		b.emitLoadImm64(regX0, 2)
		b.emitCall("__joss_os_write")
		b.defineLabel(skipLabel)
	}
	if b.isJITMode {
		b.defineLabel("__joss_jit_abort")
		b.emitLoadDataAddr(regX1, dataOffJITAbortFP)
		b.emitLdr(regX29, regX1, 0)
		b.emitLoadDataAddr(regX1, dataOffJITAbortPC)
		b.emitLdr(regX2, regX1, 0)
		b.emitAddImm(regSP, regX29, 0)
		b.emitLoadImm64(regX0, 1)
		b.emitBr(regX2)
	} else {
		b.emitLoadImm64(regX0, 1)
		b.emitCall("__joss_os_exit")
		b.emitLdr(regX19, regX29, 16)
		b.emitLdr(regX20, regX29, 24)
		b.emitEpilog(48)
	}

	b.defineLabel("__joss_rt_throw")
	b.emitLoadDataAddr(regX1, dataOffTryFrame)
	b.emitLdr(regX9, regX1, 0)
	b.emitCmp(regX9, regXZR)
	b.emitBranchCond(condEQ, "joss_panic")
	b.emitLdr(regX2, regX9, tryFramePrev)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffExceptionVal)
	b.emitStr(regX0, regX1, 0)
	b.emitLdr(regX2, regX9, tryFrameCallDepth)
	b.emitLoadDataAddr(regX1, dataOffCallStackDepth)
	b.emitStr(regX2, regX1, 0)
	for reg := regX19; reg <= regX28; reg++ {
		b.emitLdr(reg, regX9, tryFrameRegisters+(reg-regX19)*8)
	}
	b.emitLdr(regX5, regX9, tryFrameSP)
	b.emitLdr(regX29, regX9, tryFrameFP)
	b.emitLdr(regX6, regX9, tryFramePC)
	b.emitAddImm(regSP, regX5, 0)
	b.emitBr(regX6)

	b.emitNativeTime()
	if b.hasRelocTarget("fn___joss_local_utc_offset") {
		b.emitNativeLocalUTCOffset()
	}
	if b.hasRelocTarget("fn___joss_timezone_data") {
		b.emitNativeTimezoneData()
	}
}

func (b *ARM64Builder) emitNativeLocalUTCOffset() {
	b.defineLabel("fn___joss_local_utc_offset")
	if b.target.OS != "windows" {
		b.emitLoadImm64(regX0, 0) // TZif supplies the local offset on POSIX targets.
		b.emitRet(regX30)
		return
	}
	b.asmListing.WriteString("; local UTC offset: Windows KUSER_SHARED_DATA TimeZoneBias\n")
	b.emitLoadImm64(regX1, 0x7FFE0020)
	b.emitLdr(regX0, regX1, 0)
	b.registers.write(&b.text, "arm64.Sub", regX0, regX0, regX0) // neg x0,x0
	b.emitLoadImm64(regX2, 10_000_000)
	b.emitSDiv(regX0, regX0, regX2)
	b.emitRet(regX30)
}

func (b *ARM64Builder) emitNativeTimezoneData() {
	b.defineLabel("fn___joss_timezone_data")
	if b.target.OS == "windows" {
		b.emitProlog(32)
		b.emitLoadImm64(regX0, 0)
		b.emitCall("joss_arr_new")
		b.emitEpilog(32)
		return
	}
	b.emitProlog(32)
	b.emitLoadStringAddr(regX0, "/etc/localtime")
	b.emitCall("fn___joss_file_get_bytes")
	b.emitEpilog(32)
}

// emitNativeTime emits the standalone OS clock primitive used by time().
func (b *ARM64Builder) emitNativeTime() {
	if b.hasRelocTarget("fn_sleep", "fn_usleep") {
		b.emitTaskTimerEntry()
		b.emitProlog(32)
		if b.target.OS == "windows" {
			b.emitMovReg(regX0, regX3)
			b.emitDynamicImportCall("KERNEL32.dll", "Sleep")
			b.emitMovReg(regX0, regXZR)
		} else {
			b.emitStr(regX1, regSP, 16) // tv_sec
			b.emitStr(regX2, regSP, 24) // tv_nsec
			b.emitAddImm(regX0, regSP, 16)
			b.emitLoadImm64(regX1, 0)
			if b.target.OS == "darwin" {
				b.emitDynamicImportCall("/usr/lib/libSystem.B.dylib", "nanosleep")
			} else {
				b.emitLoadImm64(regX8, 101) // __NR_nanosleep
				b.emitSyscall()
			}
		}
		b.emitEpilog(32)
	}

	if b.target.OS == "windows" {
		b.asmListing.WriteString("; time(): Windows KUSER_SHARED_DATA SystemTime\n")
		b.defineLabel("joss_windows_clock_ticks")
		b.emitLoadImm64(regX1, 0x7FFE0000)
		b.emitAddImm(regX1, regX1, 0x14)
		b.emitLdr(regX0, regX1, 0)
		b.emitRet(regX30)
		return
	}
	if !b.hasRelocTarget("fn_time", "fn_microtime") {
		return
	}
	b.defineLabel("joss_posix_clock")
	b.emitSubImm(regSP, regSP, 32)
	b.emitStr(regX0, regSP, 16)
	if b.target.OS == "darwin" {
		b.asmListing.WriteString("; time(): gettimeofday syscall\n")
		// timeval.tv_usec occupies four bytes on Darwin.
		b.emitStr(regXZR, regSP, 8)
		b.emitAddImm(regX0, regSP, 0)
		b.emitMovReg(regX1, regXZR)
		b.emitMovReg(regX2, regXZR)
		b.emitLoadImm64(regX16, 116)
		b.emitSyscall()
		b.emitBranchCond(condCS, ".arm_time_done")
	} else {
		b.asmListing.WriteString("; time(): CLOCK_REALTIME via clock_gettime syscall\n")
		b.emitMovReg(regX0, regXZR)
		b.emitAddImm(regX1, regSP, 0)
		b.emitLoadImm64(regX8, 113)
		b.emitSyscall()
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm_time_done")
	}
	b.emitLdr(regX1, regSP, 16)
	b.emitLdr(regX2, regSP, 8)
	b.emitStr(regX2, regX1, 0)
	b.emitLdr(regX0, regSP, 0)
	b.defineLabel(".arm_time_done")
	b.emitAddImm(regSP, regSP, 32)
	b.emitRet(regX30)
}

// -----------------------------------------------------------------------------
// Emisión de Funciones IR en AArch64
// -----------------------------------------------------------------------------

type arm64FrameLayout struct {
	stack        leaf.StackABI
	frameSize    int32
	tempOffsets  map[int]int32
	allocaTemps  map[int]bool
	tempUses     map[int]int
	paramOffsets map[string]int32
	regAlloc     *RegAllocResult

	inTryDepth    int
	tryFrameBase  uint32
	tryBlockDepth map[*ir.BasicBlock]int
}

func (b *ARM64Builder) computeFrameLayout(fn *ir.Function) *arm64FrameLayout {
	abi, err := leaf.Stack("arm64")
	if err != nil {
		b.registers.fail(err)
		return nil
	}
	layout := &arm64FrameLayout{
		stack:        abi,
		tempOffsets:  make(map[int]int32),
		allocaTemps:  make(map[int]bool),
		tempUses:     make(map[int]int, fn.NextTempID),
		paramOffsets: make(map[string]int32),
	}

	hasTryCatch := false
	excludedTemps := make(map[int]bool)
	slots := len(fn.Params)
	allocate := func() int32 {
		disp, err := abi.Local(slots)
		if err != nil {
			b.registers.fail(err)
			return 0
		}
		slots++
		return disp
	}
	var scanBlocks func(blocks []*ir.BasicBlock)
	scanBlocks = func(blocks []*ir.BasicBlock) {
		for _, blk := range blocks {
			if blk.Terminator != nil {
				countTempOperands(layout.tempUses, blk.Terminator.Operands())
			}
			for _, inst := range blk.Instructions {
				countTempOperands(layout.tempUses, inst.Operands())
				switch ii := inst.(type) {
				case *ir.TryCatchInst:
					hasTryCatch = true
				case *ir.AllocaInst:
					if ii.Dest != nil {
						excludedTemps[ii.Dest.ID] = true
						layout.allocaTemps[ii.Dest.ID] = true
					}
				case *ir.LoadInst:
					if pt, ok := ii.Ptr.(*ir.TempValue); ok {
						excludedTemps[pt.ID] = true
					}
				case *ir.StoreInst:
					if pt, ok := ii.Ptr.(*ir.TempValue); ok {
						excludedTemps[pt.ID] = true
					}
				}
				if res := inst.Result(); res != nil {
					if res.Type().Kind == ir.TypeKindF64 {
						excludedTemps[res.ID] = true
					}
					if _, exists := layout.tempOffsets[res.ID]; !exists {
						layout.tempOffsets[res.ID] = allocate()
					}
				}
				if tc, ok := inst.(*ir.TryCatchInst); ok {
					if tc.CatchVarPtr != nil {
						if temp, ok := tc.CatchVarPtr.(*ir.TempValue); ok {
							if _, exists := layout.tempOffsets[temp.ID]; !exists {
								layout.tempOffsets[temp.ID] = allocate()
							}
						}
					}
					scanBlocks(tc.TryBlocks)
					scanBlocks(tc.CatchBlocks)
				}
			}
		}
	}
	scanBlocks(fn.Blocks)

	if !hasTryCatch {
		layout.regAlloc = allocateFrameRegisters(fn, abi, excludedTemps, slots)
		slots += len(layout.regAlloc.UsedCalleeSaved)
	}

	offset, err := abi.LocalBytes(slots)
	if err != nil {
		b.registers.fail(err)
		return nil
	}
	if hasTryCatch {
		tryBlockDepth, maxTryDepth := nativeTryBlockDepth(fn.Blocks)
		if maxTryDepth > (1<<31-1-int(offset))/armTryFrameBytes {
			b.registers.fail(fmt.Errorf("ARM64 exception frame too large"))
			return nil
		}
		layout.tryBlockDepth = tryBlockDepth
		layout.tryFrameBase = uint32(offset)
		offset += int32(maxTryDepth * armTryFrameBytes)
	}
	layout.frameSize = offset // The Joss ABI aligns both entry and exit.
	return layout
}

func (b *ARM64Builder) emitStoreTempReg(layout *arm64FrameLayout, srcReg uint32, dest *ir.TempValue) {
	if dest == nil {
		return
	}
	op, err := layout.operands().destination(dest)
	if err != nil {
		b.registers.fail(err)
		return
	}
	if op.kind == operandRegister {
		b.emitMovReg(uint32(op.reg), srcReg)
		return
	}
	b.registers.frameAccess(&b.text, layout.stack, srcReg, regX29, op.slot, false)
}

func (b *ARM64Builder) emitIRFunction(fn *ir.Function) error {
	fnLabel := "fn_" + fn.Name
	b.defineLabel(fnLabel)
	if fnLabel != fn.Name {
		b.defineLabel(fn.Name)
	}
	if selected, err := emitSeedLeaf(b.target, fn, &b.text, &b.asmListing); selected || err != nil {
		return err
	}

	layout := b.computeFrameLayout(fn)
	if b.registers.err != nil {
		return b.registers.err
	}
	layout.frameSize = int32(b.registers.frame(&b.text, &b.asmListing, "arm64", b.target.OS, int64(layout.frameSize), false))
	if b.registers.err != nil {
		return b.registers.err
	}
	b.registers.saved(&b.text, layout.stack, layout.regAlloc, false)
	if err := b.registers.parameters(&b.text, layout.stack, uint32(layout.frameSize), fn, layout.paramOffsets); err != nil {
		return err
	}

	return b.emitBlocks(fn, layout, fn.Blocks)
}

func (b *ARM64Builder) emitBlocks(fn *ir.Function, layout *arm64FrameLayout, blocks []*ir.BasicBlock) error {
	for _, blk := range blocks {
		b.defineLabel(fmt.Sprintf(".L_%s_%s", fn.Name, blk.Label))
		cmp, branch := fusedComparison(blk, layout.inTryDepth, layout.tempUses)
		insts := blk.Instructions
		if cmp != nil {
			insts = insts[:len(insts)-1]
		}
		for _, inst := range insts {
			if tc, ok := inst.(*ir.TryCatchInst); ok {
				if err := b.emitTryCatch(fn, layout, tc); err != nil {
					return err
				}
				continue
			}
			if err := b.emitInstruction(fn, layout, inst); err != nil {
				return err
			}
		}
		if cmp != nil {
			b.emitLoadValToReg(layout, regX0, cmp.Left)
			b.emitLoadValToReg(layout, regX1, cmp.Right)
			if compareStrings(cmp) {
				b.emitCall("__joss_rt_strcmp")
				b.emitCmp(regX0, regXZR)
			} else {
				b.emitCmp(regX0, regX1)
			}
			b.emitPlannedBranch("arm64."+string(cmp.Op), 0, fmt.Sprintf(".L_%s_%s", fn.Name, branch.TrueBlock.Label))
			b.emitBranch(fmt.Sprintf(".L_%s_%s", fn.Name, branch.FalseBlock.Label))
		} else if blk.Terminator != nil {
			if err := b.emitTerminator(fn, layout, blk.Terminator); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *ARM64Builder) emitTryCatch(fn *ir.Function, layout *arm64FrameLayout, tc *ir.TryCatchInst) error {
	catchEntryLbl := fmt.Sprintf(".L_%s_catch_%d", fn.Name, b.text.Len())
	tryEndLbl := fmt.Sprintf(".L_%s_try_end_%d", fn.Name, b.text.Len())

	// Publish the stack-resident handler only after saving its unwind state.
	b.emitLoadImm64(regX9, uint64(layout.tryFrameBase)+uint64(layout.inTryDepth*armTryFrameBytes))
	b.emitAdd(regX9, regX29, regX9)
	b.emitPushTryFrame(catchEntryLbl)

	layout.inTryDepth++
	if err := b.emitBlocks(fn, layout, tc.TryBlocks); err != nil {
		return err
	}
	layout.inTryDepth--

	// The normal exit drops this handler. The throw path already dropped it.
	b.emitPopTryFrames(1, 0)
	b.emitBranch(tryEndLbl)

	// Catch block entry
	b.defineLabel(catchEntryLbl)
	if tc.CatchVarPtr != nil {
		if temp, ok := tc.CatchVarPtr.(*ir.TempValue); ok {
			if disp, exists := layout.tempOffsets[temp.ID]; exists {
				b.emitLoadDataAddr(regX1, dataOffExceptionVal)
				b.emitLdr(regX0, regX1, 0)
				b.registers.frameAccess(&b.text, layout.stack, regX0, regX29, disp, false)
			}
		}
	}
	if err := b.emitBlocks(fn, layout, tc.CatchBlocks); err != nil {
		return err
	}

	b.defineLabel(tryEndLbl)
	return nil
}

func (b *ARM64Builder) emitLoadValToReg(layout *arm64FrameLayout, reg uint32, val ir.Value) {
	op, err := layout.operands().resolve(val)
	if err != nil {
		b.registers.fail(err)
		return
	}
	switch op.kind {
	case operandImmediate:
		b.registers.constant(&b.text, "arm64", reg, op.bits, op.mode)
	case operandString:
		b.emitLoadStringAddr(reg, op.name)
	case operandCode:
		b.emitLoadCodeAddr(reg, op.name)
	case operandRegister:
		b.emitMovReg(reg, uint32(op.reg))
	case operandLoad:
		b.registers.frameAccess(&b.text, layout.stack, reg, regX29, op.slot, true)
	case operandAddress:
		b.registers.localAddress(&b.text, reg, op.slot)
	default:
		b.registers.fail(fmt.Errorf("unknown ARM64 operand %d", op.kind))
	}
}

func (b *ARM64Builder) emitInstruction(fn *ir.Function, layout *arm64FrameLayout, inst ir.Instruction) error {
	inst, err := selectWordInstruction(selectObjectAllocation(b.prog, ir.CheckedDivisionInstruction(fn, inst)))
	if err != nil {
		return err
	}
	switch i := inst.(type) {
	case *ir.AllocaInst:
		if i.AllocType.Kind == ir.TypeKindString {
			b.emitLoadStringAddr(regX0, "")
		} else {
			b.emitLoadImm64(regX0, 0)
		}
		disp, err := layout.operands().addressSlot(i.Dest)
		if err != nil {
			return err
		}

		b.registers.frameAccess(&b.text, layout.stack, regX0, regX29, disp, false)

	case *ir.StoreInst:
		if temp, ok := i.Ptr.(*ir.TempValue); ok && layout.allocaTemps[temp.ID] {
			dstOff := layout.tempOffsets[temp.ID]
			b.emitLoadValToReg(layout, regX0, i.Val)
			b.registers.frameAccess(&b.text, layout.stack, regX0, regX29, dstOff, false)
		} else {
			b.emitLoadValToReg(layout, regX1, i.Ptr)
			b.emitLoadValToReg(layout, regX0, i.Val)
			b.emitStr(regX0, regX1, 0)
		}

	case *ir.LoadInst:
		if temp, ok := i.Ptr.(*ir.TempValue); ok && layout.allocaTemps[temp.ID] {
			srcOff := layout.tempOffsets[temp.ID]
			b.registers.frameAccess(&b.text, layout.stack, regX0, regX29, srcOff, true)
			b.emitStoreTempReg(layout, regX0, i.Dest)
		} else {
			b.emitLoadValToReg(layout, regX1, i.Ptr)
			b.emitLdr(regX0, regX1, 0)
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.GlobalLoadInst:
		offset, ok := nativeGlobalOffset(b.prog, i.GlobalName)
		if !ok {
			return fmt.Errorf("native backend: global no registrada %q", i.GlobalName)
		}
		b.emitLoadDataAddr(regX1, offset)
		b.emitLdr(regX0, regX1, 0)
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.GlobalStoreInst:
		offset, ok := nativeGlobalOffset(b.prog, i.GlobalName)
		if !ok {
			return fmt.Errorf("native backend: global no registrada %q", i.GlobalName)
		}
		b.emitLoadValToReg(layout, regX0, i.Val)
		b.emitLoadDataAddr(regX1, offset)
		b.emitStr(regX0, regX1, 0)

	case *ir.MoveInst:
		b.emitLoadValToReg(layout, regX0, i.Src)
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.BinaryInst:
		isFloat := (i.Dest != nil && i.Dest.Type().Kind == ir.TypeKindF64) ||
			i.Left.Type().Kind == ir.TypeKindF64 || i.Right.Type().Kind == ir.TypeKindF64

		b.emitLoadValToReg(layout, regX0, i.Left)
		b.emitLoadValToReg(layout, regX1, i.Right)

		if isFloat {
			b.registers.arithmetic(&b.text, "arm64.float."+string(i.Op), 0)
			b.emitStoreTempReg(layout, regX2, i.Dest)
			return nil
		}

		leftAny := i.Left.Type().Kind == ir.TypeKindMixed || i.Left.Type().Kind == ir.TypeKindUnknown
		rightAny := i.Right.Type().Kind == ir.TypeKindMixed || i.Right.Type().Kind == ir.TypeKindUnknown
		if leftAny || rightAny {
			if leftAny {
				b.emitCall("fn_intval")
			}
			if rightAny {
				b.emitSubImm(regSP, regSP, 16)
				b.emitStr(regX0, regSP, 0)
				b.emitLoadValToReg(layout, regX0, i.Right)
				b.emitCall("fn_intval")
				b.emitMovReg(regX1, regX0)
				b.emitLdr(regX0, regSP, 0)
				b.emitAddImm(regSP, regSP, 16)
			} else {
				b.emitLoadValToReg(layout, regX1, i.Right)
			}
		}

		b.registers.arithmetic(&b.text, "arm64.integer."+string(i.Op), 0)
		b.emitStoreTempReg(layout, regX2, i.Dest)

	case *ir.UnaryInst:
		b.emitLoadValToReg(layout, regX0, i.Val)
		switch i.Op {
		case ir.OpNeg:
			domain := "arm64.integer.neg"
			if i.Val.Type().Kind == ir.TypeKindF64 || i.Dest.Type().Kind == ir.TypeKindF64 {
				domain = "arm64.float.neg"
			}
			b.registers.arithmetic(&b.text, domain, 0)
		case ir.OpNot:
			b.registers.arithmetic(&b.text, "arm64.integer.not", 0)
		}
		b.emitStoreTempReg(layout, regX1, i.Dest)

	case *ir.CompareInst:
		_, leftIsNull := i.Left.(*ir.ConstNull)
		_, rightIsNull := i.Right.(*ir.ConstNull)
		if compareStrings(i) {
			b.emitLoadValToReg(layout, regX0, i.Left)
			b.emitLoadValToReg(layout, regX1, i.Right)
			b.emitCall("__joss_rt_strcmp")
			b.emitCmp(regX0, regXZR)
			b.registers.block(&b.text, "arm64.integer."+string(i.Op))
			b.emitStoreTempReg(layout, regX2, i.Dest)
			return nil
		}

		isFloatCmp := i.Left.Type().Kind == ir.TypeKindF64 || i.Right.Type().Kind == ir.TypeKindF64

		b.emitLoadValToReg(layout, regX0, i.Left)
		b.emitLoadValToReg(layout, regX1, i.Right)
		if isFloatCmp {
			b.emitFmovFromGen(0, regX0)
			b.emitFmovFromGen(1, regX1)
			b.emitFcmp(0, 1)
		} else {
			isOrderingCmp := i.Op == ir.OpCmpLt || i.Op == ir.OpCmpLe || i.Op == ir.OpCmpGt || i.Op == ir.OpCmpGe || i.Op == ir.OpSpaceship
			cmpLeftAny := !leftIsNull && (i.Left.Type().Kind == ir.TypeKindMixed || i.Left.Type().Kind == ir.TypeKindUnknown)
			cmpRightAny := !rightIsNull && (i.Right.Type().Kind == ir.TypeKindMixed || i.Right.Type().Kind == ir.TypeKindUnknown)
			if isOrderingCmp && (cmpLeftAny || cmpRightAny) {
				if cmpLeftAny {
					b.emitCall("fn_intval")
				}
				if cmpRightAny {
					b.emitSubImm(regSP, regSP, 16)
					b.emitStr(regX0, regSP, 0)
					b.emitLoadValToReg(layout, regX0, i.Right)
					b.emitCall("fn_intval")
					b.emitMovReg(regX1, regX0)
					b.emitLdr(regX0, regSP, 0)
					b.emitAddImm(regSP, regSP, 16)
				} else {
					b.emitLoadValToReg(layout, regX1, i.Right)
				}
			}
			b.emitCmp(regX0, regX1)
		}
		domain := "arm64.integer."
		if isFloatCmp {
			domain = "arm64.float."
		}
		b.registers.block(&b.text, domain+string(i.Op))
		b.emitStoreTempReg(layout, regX2, i.Dest)

	case *ir.CallBuiltinInst:
		if i.BuiltinID == "__joss_syscall" && len(i.Args) >= 1 {
			maxSysArgs := len(i.Args) - 1
			if maxSysArgs > 6 {
				maxSysArgs = 6
			}
			for idx := maxSysArgs - 1; idx >= 0; idx-- {
				b.emitLoadValToReg(layout, uint32(idx), i.Args[idx+1])
			}
			sysNumReg := uint32(8) // X8 on Linux/Android
			if b.target.OS == "darwin" {
				sysNumReg = 16 // X16 on Darwin
			}
			b.emitLoadValToReg(layout, sysNumReg, i.Args[0])
			b.emitSyscall()
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		if i.BuiltinID == "__joss_get_embedded_asset" && b.prog.Functions[i.BuiltinID] == nil {
			b.emitLoadStringAddr(regX0, "")
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		// Value-kind depends on the full array/map representation helpers emitted
		// with the extended stdlib on ARM64, even though it is a native builtin.
		if i.BuiltinID == "__joss_value_kind" || isExtendedStdlibCallee(i.BuiltinID) || !isNativeBuiltin(i.BuiltinID) {
			b.usesExtendedStdlib = true
		}
		fnLabel, err := b.callTarget("builtin", i.BuiltinID, i.Args)
		if err != nil {
			return err
		}
		if fnLabel.Inline != "" {
			b.emitInlineScalar(layout, fnLabel.Inline, i.Args[0], i.Dest)
			return nil
		}
		callBytes := b.prepareInternalCall(layout, i.Args, false)
		b.emitCall(fnLabel.Label)
		b.registers.callArea(&b.text, &layout.stack, callBytes, true)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.CallPrimitiveMethodInst:
		if builtin := i.CollectionBuiltin(); builtin != nil {
			return b.emitInstruction(fn, layout, builtin)
		}
		return fmt.Errorf("%s", analyzer.FormatCapabilityError("primitive method "+i.TypeKind+"::"+i.MethodName))

	case *ir.CallHostServiceInst:
		args := hostServiceArguments(i)
		if isSupportedHostService(b.target, i.ClassName, i.MethodName) || hasJossHostServiceImplementation(b.prog, i.ClassName, i.MethodName) {
			b.usesExtendedStdlib = true
			callBytes := b.prepareInternalCall(layout, args, false)
			fnLabel := "fn_" + jossHostServiceFunctionName(b.prog, i.ClassName, i.MethodName)
			if i.ClassName == "View" && i.MethodName == "render" {
				fnLabel = "fn_view"
			}
			b.emitCall(fnLabel)
			b.registers.callArea(&b.text, &layout.stack, callBytes, true)
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		return fmt.Errorf("%s", analyzer.FormatCapabilityError("host service "+i.ClassName+"::"+i.MethodName))

	case *ir.CallInst:
		if i.Callee == "joss_register_embedded_asset_resolver" {
			return nil
		}
		targetLabel, err := b.callTarget("direct", i.Callee, i.Args)
		if err != nil {
			return err
		}
		if targetLabel.Inline != "" {
			b.emitInlineScalar(layout, targetLabel.Inline, i.Args[0], i.Dest)
			return nil
		}
		if !strings.HasPrefix(targetLabel.Label, "joss_print_") && (isExtendedStdlibCallee(i.Callee) || (b.prog != nil && b.prog.Functions[i.Callee] == nil)) {
			b.usesExtendedStdlib = true
		}

		callBytes := b.prepareInternalCall(layout, i.Args, false)
		trackedCall := b.prog != nil && b.prog.Functions[i.Callee] != nil && fn.Attributes["autodp_wrapper"] == ""
		if trackedCall {
			b.emitPushNativeStackFrame(fn, fn.SourceLine)
		}
		b.emitCall(targetLabel.Label)
		b.registers.callArea(&b.text, &layout.stack, callBytes, true)
		if trackedCall {
			b.emitPopNativeStackFrame()
		}

		if i.Dest != nil {
			// A direct console call has a void result.
			if strings.HasPrefix(targetLabel.Label, "joss_print_") {
				b.emitLoadImm64(regX0, 0)
			}
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.CallIndirectInst:
		b.emitLoadValToReg(layout, regX0, i.CalleeVal)
		b.registers.prepareClosure(&b.text, &layout.stack, b.emitCall)
		callBytes := b.prepareInternalCall(layout, i.Args, true)
		b.registers.callArea(&b.text, &layout.stack, callBytes, true)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.CallRuntimeInst:
		if i.Func == "joss_closure_env_get" {
			b.emitStoreTempReg(layout, regX10, i.Dest)
			return nil
		}
		if isExtendedStdlibCallee(i.Func) {
			b.usesExtendedStdlib = true
		}
		if i.Func == "joss_register_plugin_dispatcher" {
			return nil
		}
		targetLabel, err := b.callTarget("runtime", i.Func, i.Args)
		if err != nil {
			return err
		}
		callBytes := b.prepareInternalCall(layout, i.Args, false)
		b.emitCall(targetLabel.Label)
		b.registers.callArea(&b.text, &layout.stack, callBytes, true)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.LoadFieldInst:
		off, call := selectField(b.prog, i.Obj, i.FieldName, i.Dest, nil)
		if call != nil {
			return b.emitInstruction(fn, layout, call)
		}

		b.emitLoadValToReg(layout, regX0, i.Obj)

		b.emitLdr(regX0, regX0, b.structDisplacement(off))
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.StoreFieldInst:
		off, call := selectField(b.prog, i.Obj, i.FieldName, nil, i.Val)
		if call != nil {
			return b.emitInstruction(fn, layout, call)
		}

		b.emitLoadValToReg(layout, regX0, i.Obj)

		b.emitLoadValToReg(layout, regX2, i.Val)
		b.emitStr(regX2, regX0, b.structDisplacement(off))

	case *ir.NewArrayInst, *ir.NewMapInst, *ir.ArrayGetInst, *ir.ArraySetInst, *ir.MapGetInst, *ir.MapSetInst, *ir.MapDeleteInst:
		return emitCollectionCalls(inst, func(call ir.Instruction) error { return b.emitInstruction(fn, layout, call) })

	case *ir.ExternCallInst:
		b.emitExternCall(layout, i)

	case *ir.ThrowInst:
		b.emitPushNativeStackFrame(fn, i.SourceLine)
		b.emitLoadValToReg(layout, regX0, i.Val)
		b.emitCall("__joss_rt_throw")
	}

	return nil
}

func (b *ARM64Builder) emitPushNativeStackFrame(fn *ir.Function, line int) {
	frame := nativeStackFrameText(fn, line)
	if frame == "" {
		return
	}
	countLabel := fmt.Sprintf(".arm_stack_push_count_%d", b.text.Len())
	b.emitLoadDataAddr(regX9, dataOffCallStackDepth)
	b.emitLdr(regX10, regX9, 0)
	b.emitLoadImm64(regX11, nativeCallStackMaxFrames)
	b.emitCmp(regX10, regX11)
	b.emitBranchCond(condGE, countLabel)
	b.emitLoadDataAddr(regX11, dataOffCallStackFrames)
	b.emitLoadImm64(regX12, 8)
	b.emitMul(regX12, regX10, regX12)
	b.emitAdd(regX11, regX11, regX12)
	b.emitLoadStringAddr(regX12, frame)
	b.emitStr(regX12, regX11, 0)
	b.defineLabel(countLabel)
	// Count even omitted frames so the matching pops preserve the outer trace.
	b.emitAddImm(regX10, regX10, 1)
	b.emitStr(regX10, regX9, 0)
}

func (b *ARM64Builder) emitPopNativeStackFrame() {
	doneLabel := fmt.Sprintf(".arm_stack_pop_done_%d", b.text.Len())
	b.emitLoadDataAddr(regX9, dataOffCallStackDepth)
	b.emitLdr(regX10, regX9, 0)
	b.emitCmp(regX10, regXZR)
	b.emitBranchCond(condLE, doneLabel)
	b.emitSubImm(regX10, regX10, 1)
	b.emitStr(regX10, regX9, 0)
	b.defineLabel(doneLabel)
}

func (b *ARM64Builder) emitDynamicImportCall(dll, symbol string) {
	if b.target.OS == "windows" {
		dll = normalizeWindowsDLL(dll)
	} else if b.target.OS == "darwin" {
		dll = normalizeMachODylib(dll)
	} else if dll == "" || dll == "c" || dll == "libc" {
		if b.target.OS == "android" {
			dll = "libc.so"
		} else {
			dll = "libc.so.6"
		}
	}
	key := b.registerDynamicImport(dll, symbol)
	patchOffset := b.text.Len()
	// MOVZ/MOVK sequence is patched with the absolute IAT slot address.
	b.registers.address(&b.text, regX16)
	if !b.isJITMode && (b.target.OS == "linux" || b.target.OS == "android") {
		b.elfRelocs = append(b.elfRelocs, ELFRelocPatch{TextOffset: uint32(patchOffset), Symbol: symbol, IsARM64: true})
	} else {
		b.relocs = append(b.relocs, machineReloc{
			kind: relocDynamicIAT, patchOffset: patchOffset, dynamicIATKey: key,
		})
	}
	b.registers.write(&b.text, "arm64.Ldr", regX16, regX16, 0) // ldr x16, [x16]
	b.registers.write(&b.text, "arm64.Blr", regX16)            // blr x16
}

// Reserve a worker before publishing its entry point. The release on exit
// makes the worker's result visible before the collector resumes.
func (b *ARM64Builder) emitGCWorkerCountChange(retryLabel string, reserve bool) {
	b.emitAtomicCountChange(dataOffGCActiveThreads, retryLabel, reserve)
}

func (b *ARM64Builder) emitAtomicCountChange(offset uint32, retryLabel string, increment bool) {
	b.emitLoadDataAddr(regX1, offset)
	b.defineLabel(retryLabel)
	b.registers.write(&b.text, "arm64.Ldaxr", regX2, regX1) // ldaxr x2, [x1]
	if increment {
		b.emitAddImm(regX2, regX2, 1)
	} else {
		b.emitSubImm(regX2, regX2, 1)
	}
	b.registers.write(&b.text, "arm64.Stlxr", regX3, regX2, regX1) // stlxr w3, x2, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, retryLabel)
}

func (b *ARM64Builder) emitNativeMemoryHelpers() {
	if b.programUsesAny("joss_storage_size", "joss_storage_base") {
		b.defineLabel("joss_storage_size")
		b.emitBranch("__joss_rt_strlen")
	}
	b.defineLabel("joss_storage_base")
	b.emitRet(regX30)
	b.emitDesktopHost()
	b.emitNativeFileStreams()
	if b.target.OS == "linux" || b.target.OS == "android" {
		b.emitLinuxSocketAddressPrimitives()
	}
	b.emitNativeProcess()
	b.emitTaskCancelCallback()
	if b.programUsesAny("joss_raw_map", "joss_raw_unmap", "joss_raw_zero", "joss_raw_copy") {
		b.emitRawMemoryPrimitives()
	}
	if b.programUsesAny("joss_file_remove") {
		b.emitFileRemove()
	}
	// __joss_arena_sync_out() -> clobbers x0..x3
	b.defineLabel("__joss_arena_sync_out")
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_sync_out_ret")
	b.emitLdr(regX1, regX0, 8)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_sync_out_ret")
	b.emitLoadDataAddr(regX2, dataOffArenaCur)
	b.emitLdr(regX3, regX2, 0)
	b.emitStr(regX3, regX1, 16)
	b.defineLabel(".arm_sync_out_ret")
	b.emitRet(regX30)

	// __joss_arena_switch_to(x0 = targetArena or 0 for global)
	b.defineLabel("__joss_arena_switch_to")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0)
	b.emitCall("__joss_arena_sync_out")
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitStr(regX19, regX1, 0)
	b.emitCmp(regX19, regXZR)
	b.emitBranchCond(condEQ, ".arm_switch_empty")
	b.emitLdr(regX1, regX19, 8)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_switch_empty")
	b.emitLdr(regX2, regX1, 16)
	b.emitLoadDataAddr(regX3, dataOffArenaCur)
	b.emitStr(regX2, regX3, 0)
	b.emitLdr(regX2, regX1, 8)
	b.emitLoadDataAddr(regX3, dataOffArenaEnd)
	b.emitStr(regX2, regX3, 0)
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
	b.defineLabel(".arm_switch_empty")
	b.emitLoadDataAddr(regX3, dataOffArenaCur)
	b.emitStr(regXZR, regX3, 0)
	b.emitLoadDataAddr(regX3, dataOffArenaEnd)
	b.emitStr(regXZR, regX3, 0)
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)

	b.defineLabel("joss_memory_arena_used_raw")
	b.emitProlog(16)
	b.emitCall("__joss_arena_sync_out")
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_arena_used_have")
	b.emitLoadDataAddr(regX2, dataOffReqArena)
	b.defineLabel(".arm_arena_used_have")
	b.emitLdr(regX0, regX2, 16) // usedOutsideCurrent
	b.emitLdr(regX3, regX2, 8)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, ".arm_arena_used_ret")
	b.emitLdr(regX4, regX3, 16)
	b.emitSub(regX4, regX4, regX3)
	b.emitSubImm(regX4, regX4, 32)
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condLE, ".arm_arena_used_ret")
	b.emitAdd(regX0, regX0, regX4)
	b.defineLabel(".arm_arena_used_ret")
	b.emitEpilog(16)

	b.defineLabel("joss_req_arena_begin")
	b.emitProlog(16)
	b.emitLoadDataAddr(regX0, dataOffReqArena)
	b.emitCall("__joss_arena_switch_to")
	b.emitLoadDataAddr(regX1, dataOffReqArenaActive)
	b.emitLoadImm64(regX0, 1)
	b.emitStr(regX0, regX1, 0)
	if b.sharesRequestArena {
		b.emitLoadDataAddr(regX1, dataOffRequestState)
		b.emitLdr(regX2, regX1, 0)
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condNE, ".arm_req_begin_state_done")
		b.emitStr(regX0, regX1, 0)
		b.defineLabel(".arm_req_begin_state_done")
	}
	b.emitEpilog(16)

	b.defineLabel("joss_req_arena_reset")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	b.emitStr(regX22, regSP, 40)
	b.emitCall("__joss_arena_sync_out")
	if b.sharesRequestArena {
		b.emitCall("__joss_req_promote_if_shared")
	}
	b.emitLoadDataAddr(regX19, dataOffReqArena)
	b.emitLoadImm64(regX20, 0) // kept = 0
	b.emitLdr(regX21, regX19, 0)
	b.defineLabel(".arm_req_reset_loop")
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condEQ, ".arm_req_reset_done")
	b.emitLdr(regX22, regX21, 0) // nxt
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condNE, ".arm_req_reset_free")
	b.emitLdr(regX1, regX21, 24)
	b.emitLoadDataAddr(regX2, dataOffPageBytes)
	b.emitLdr(regX2, regX2, 0)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condNE, ".arm_req_reset_free")
	b.emitMovReg(regX20, regX21)
	b.emitBranch(".arm_req_reset_next")
	b.defineLabel(".arm_req_reset_free")
	b.emitSubImm(regX0, regX21, nativeGCHeaderBytes)
	b.emitLdr(regX1, regX21, 24)
	b.emitCall("__joss_os_free_pages")
	b.defineLabel(".arm_req_reset_next")
	b.emitMovReg(regX21, regX22)
	b.emitBranch(".arm_req_reset_loop")
	b.defineLabel(".arm_req_reset_done")
	b.emitStr(regXZR, regX19, 16) // usedOutsideCurrent
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condEQ, ".arm_req_reset_empty")
	b.emitAddImm(regX1, regX20, 32)
	b.emitLdr(regX2, regX20, 16)
	b.defineLabel(".arm_req_reset_zero_loop")
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condCS, ".arm_req_reset_zero_done")
	b.emitStr(regXZR, regX1, 0)
	b.emitAddImm(regX1, regX1, 8)
	b.emitBranch(".arm_req_reset_zero_loop")
	b.defineLabel(".arm_req_reset_zero_done")
	b.emitStr(regXZR, regX20, 0)
	b.emitAddImm(regX1, regX20, 32)
	b.emitStr(regX1, regX20, 16)
	b.emitStr(regX20, regX19, 0)
	b.emitStr(regX20, regX19, 8)
	b.emitLoadImm64(regX2, 1)
	b.emitStr(regX2, regX19, 24)
	b.emitLoadDataAddr(regX3, dataOffActiveArena)
	b.emitLdr(regX4, regX3, 0)
	b.emitCmp(regX4, regX19)
	b.emitBranchCond(condNE, ".arm_req_reset_ret")
	b.emitLoadDataAddr(regX3, dataOffArenaCur)
	b.emitStr(regX1, regX3, 0)
	b.emitLdr(regX2, regX20, 8)
	b.emitLoadDataAddr(regX3, dataOffArenaEnd)
	b.emitStr(regX2, regX3, 0)
	b.emitBranch(".arm_req_reset_ret")
	b.defineLabel(".arm_req_reset_empty")
	b.emitStr(regXZR, regX19, 0)
	b.emitStr(regXZR, regX19, 8)
	b.emitStr(regXZR, regX19, 24)
	b.emitLoadDataAddr(regX3, dataOffActiveArena)
	b.emitLdr(regX4, regX3, 0)
	b.emitCmp(regX4, regX19)
	b.emitBranchCond(condNE, ".arm_req_reset_ret")
	b.emitLoadDataAddr(regX3, dataOffArenaCur)
	b.emitStr(regXZR, regX3, 0)
	b.emitLoadDataAddr(regX3, dataOffArenaEnd)
	b.emitStr(regXZR, regX3, 0)
	b.defineLabel(".arm_req_reset_ret")
	b.emitLoadImm64(regX0, 0)
	b.emitCall("__joss_arena_switch_to")
	b.emitLoadDataAddr(regX1, dataOffReqArenaActive)
	b.emitStr(regXZR, regX1, 0)
	b.emitLoadImm64(regX0, 0)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.emitLdr(regX22, regSP, 40)
	b.emitEpilog(48)

	b.defineLabel("joss_req_arena_release")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	if b.sharesRequestArena {
		b.emitCall("__joss_req_promote_if_shared")
	}
	b.emitLoadDataAddr(regX19, dataOffReqArena)
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regX19)
	b.emitBranchCond(condNE, ".arm_req_rel_loop_init")
	b.emitLoadImm64(regX0, 0)
	b.emitCall("__joss_arena_switch_to")
	b.defineLabel(".arm_req_rel_loop_init")
	b.emitLdr(regX20, regX19, 0)
	b.defineLabel(".arm_req_rel_loop")
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condEQ, ".arm_req_rel_done")
	b.emitLdr(regX21, regX20, 0)
	b.emitSubImm(regX0, regX20, nativeGCHeaderBytes)
	b.emitLdr(regX1, regX20, 24)
	b.emitCall("__joss_os_free_pages")
	b.emitMovReg(regX20, regX21)
	b.emitBranch(".arm_req_rel_loop")
	b.defineLabel(".arm_req_rel_done")
	b.emitStr(regXZR, regX19, 0)
	b.emitStr(regXZR, regX19, 8)
	b.emitStr(regXZR, regX19, 16) // usedOutsideCurrent
	b.emitStr(regXZR, regX19, 24)
	b.emitLoadDataAddr(regX1, dataOffReqArenaActive)
	b.emitStr(regXZR, regX1, 0)
	b.emitLoadImm64(regX0, 0)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.emitEpilog(48)

	b.defineLabel("joss_req_arena_pause")
	b.emitLoadDataAddr(regX1, dataOffReqArenaActive)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_req_pause_ret")
	b.emitProlog(32)
	b.emitStr(regX0, regSP, 16)
	b.emitLoadImm64(regX0, 0)
	b.emitCall("__joss_arena_switch_to")
	b.emitLoadDataAddr(regX1, dataOffReqArenaActive)
	b.emitStr(regXZR, regX1, 0)
	b.emitLdr(regX0, regSP, 16)
	b.emitEpilog(32)
	b.defineLabel(".arm_req_pause_ret")
	b.emitRet(regX30)

	b.defineLabel("joss_req_arena_resume")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_req_resume_ret")
	b.emitProlog(16)
	b.emitLoadDataAddr(regX0, dataOffReqArena)
	b.emitCall("__joss_arena_switch_to")
	b.emitLoadDataAddr(regX1, dataOffReqArenaActive)
	b.emitLoadImm64(regX2, 1)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(16)
	b.defineLabel(".arm_req_resume_ret")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	b.defineLabel("joss_owned_scope_begin")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitLoadDataAddr(regX0, dataOffPageBytes)
	b.emitLdr(regX0, regX0, 0)
	b.emitCall("__joss_os_alloc_pages")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_scope_begin_done")
	b.emitMovReg(regX19, regX0)
	b.emitLoadDataAddr(regX1, dataOffPageBytes)
	b.emitLdr(regX1, regX1, 0)
	b.emitAdd(regX2, regX19, regX1)
	b.emitStr(regX2, regX19, 56) // endPtr
	b.emitAddImm(regX2, regX19, 80)
	b.emitStr(regX2, regX19, 64) // curPtr
	b.emitAddImm(regX2, regX19, 48)
	b.emitStr(regX2, regX19, 8) // curChunk
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitLdr(regX2, regX1, 0)
	b.emitStr(regX2, regX19, 32)
	b.emitLoadDataAddr(regX1, dataOffReqArenaActive)
	b.emitLdr(regX2, regX1, 0)
	b.emitStr(regX2, regX19, 40)
	b.emitMovReg(regX0, regX19)
	b.emitCall("__joss_arena_switch_to")
	b.emitLoadDataAddr(regX1, dataOffReqArenaActive)
	b.emitStr(regXZR, regX1, 0)
	b.emitMovReg(regX0, regX19)
	b.defineLabel(".arm_scope_begin_done")
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)

	b.defineLabel("joss_owned_scope_end")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_scope_end_ret")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0)
	b.emitLdr(regX0, regX19, 32)
	b.emitCall("__joss_arena_switch_to")
	b.emitLdr(regX1, regX19, 40)
	b.emitLoadDataAddr(regX2, dataOffReqArenaActive)
	b.emitStr(regX1, regX2, 0)
	b.emitLoadImm64(regX0, 0)
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
	b.defineLabel(".arm_scope_end_ret")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	b.defineLabel("joss_owned_scope_destroy")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_scope_destroy_ret")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	b.emitMovReg(regX19, regX0)
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regX19)
	b.emitBranchCond(condNE, ".arm_scope_destroy_chunks")
	b.emitLdr(regX0, regX19, 32)
	b.emitCall("__joss_arena_switch_to")
	b.emitLdr(regX1, regX19, 40)
	b.emitLoadDataAddr(regX2, dataOffReqArenaActive)
	b.emitStr(regX1, regX2, 0)
	b.defineLabel(".arm_scope_destroy_chunks")
	b.emitLdr(regX20, regX19, 0)
	b.defineLabel(".arm_scope_destroy_loop")
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condEQ, ".arm_scope_destroy_self")
	b.emitLdr(regX21, regX20, 0)
	b.emitSubImm(regX0, regX20, nativeGCHeaderBytes)
	b.emitLdr(regX1, regX20, 24)
	b.emitCall("__joss_os_free_pages")
	b.emitMovReg(regX20, regX21)
	b.emitBranch(".arm_scope_destroy_loop")
	b.defineLabel(".arm_scope_destroy_self")
	b.emitMovReg(regX0, regX19)
	b.emitLoadDataAddr(regX1, dataOffPageBytes)
	b.emitLdr(regX1, regX1, 0)
	b.emitCall("__joss_os_free_pages")
	b.emitLoadImm64(regX0, 0)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.emitEpilog(48)
	b.defineLabel(".arm_scope_destroy_ret")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	// __joss_gc_alloc(x0 = alignedSize) -> x0 = zeroed payload ptr (with 24-byte GC header)
	b.defineLabel("__joss_gc_alloc")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	b.emitMovReg(regX19, regX0)
	b.emitLoadDataAddr(regX1, dataOffGCThreadsStarted)
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_alloc_locked")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.emitLoadImm64(regX2, 1)
	b.defineLabel(".arm_gc_alloc_lock_try")
	b.registers.write(&b.text, "arm64.LdaxrW", regX3, regX1) // ldaxr w3, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_alloc_lock_wait")
	b.registers.write(&b.text, "arm64.StxrW", regX4, regX2, regX1) // stxr w4, w2, [x1]
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_alloc_locked")
	b.emitBranch(".arm_gc_alloc_lock_try")
	b.defineLabel(".arm_gc_alloc_lock_wait")
	b.registers.write(&b.text, "arm64.Yield") // yield
	b.emitBranch(".arm_gc_alloc_lock_try")
	b.defineLabel(".arm_gc_alloc_locked")
	b.emitLoadImm64(regX1, 4096)
	b.emitCmp(regX19, regX1)
	b.emitBranchCond(condGT, ".arm_gc_alloc_large")
	// Scan freelist (up to 16 nodes)
	b.emitLoadImm64(regX20, 0) // prev
	b.emitLoadDataAddr(regX1, dataOffGCFreeList)
	b.emitLdr(regX0, regX1, 0)
	b.emitLoadImm64(regX2, 16)
	b.defineLabel(".arm_gc_free_scan")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_alloc_slab")
	b.emitLdr(regX3, regX0, 8)
	b.emitCmp(regX3, regX19)
	b.emitBranchCond(condCS, ".arm_gc_free_reuse")
	b.emitMovReg(regX20, regX0)
	b.emitLdr(regX0, regX0, 0)
	b.emitSubImm(regX2, regX2, 1)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_free_scan")
	b.emitBranch(".arm_gc_alloc_slab")
	b.defineLabel(".arm_gc_free_reuse")
	b.emitLdr(regX4, regX0, 0) // nxt
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_free_unlink_prev")
	b.emitLoadDataAddr(regX1, dataOffGCFreeList)
	b.emitStr(regX4, regX1, 0)
	b.emitBranch(".arm_gc_free_zero")
	b.defineLabel(".arm_gc_free_unlink_prev")
	b.emitStr(regX4, regX20, 0)
	b.defineLabel(".arm_gc_free_zero")
	b.emitStr(regXZR, regX0, 16) // clear the previous object's flags
	b.emitAddImm(regX1, regX0, 24)
	b.emitLdr(regX2, regX0, 8)
	b.emitLoadDataAddr(regX3, dataOffGCBytesReusable)
	b.emitLdr(regX4, regX3, 0)
	b.emitSub(regX4, regX4, regX2)
	b.emitStr(regX4, regX3, 0)
	b.emitAdd(regX2, regX1, regX2)
	b.defineLabel(".arm_gc_free_zero_loop")
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condCS, ".arm_gc_alloc_link")
	b.emitStr(regXZR, regX1, 0)
	b.emitAddImm(regX1, regX1, 8)
	b.emitBranch(".arm_gc_free_zero_loop")

	b.defineLabel(".arm_gc_alloc_slab")
	b.emitAddImm(regX21, regX19, 24) // total
	b.emitLoadDataAddr(regX1, dataOffGCSlabCur)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_slab_refill")
	b.emitAdd(regX2, regX0, regX21)
	b.emitLoadDataAddr(regX3, dataOffGCSlabEnd)
	b.emitLdr(regX4, regX3, 0)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condHI, ".arm_gc_slab_refill")
	b.emitStr(regX2, regX1, 0)
	b.emitStr(regX19, regX0, 8)
	b.emitStr(regXZR, regX0, 16)
	b.emitBranch(".arm_gc_alloc_link")

	b.defineLabel(".arm_gc_slab_refill")
	b.emitLoadImm64(regX0, 0x40000)
	b.emitCall("__joss_os_alloc_pages")
	b.emitAdd(regX2, regX0, regX21)
	b.emitLoadDataAddr(regX1, dataOffGCSlabCur)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadImm64(regX3, 0x40000)
	b.emitLoadDataAddr(regX4, dataOffGCBytesReserved)
	b.emitLdr(regX5, regX4, 0)
	b.emitAdd(regX5, regX5, regX3)
	b.emitStr(regX5, regX4, 0)
	b.emitAdd(regX4, regX0, regX3)
	b.emitLoadDataAddr(regX5, dataOffGCSlabEnd)
	b.emitStr(regX4, regX5, 0)
	b.emitStr(regX19, regX0, 8)
	b.emitStr(regXZR, regX0, 16)
	b.emitBranch(".arm_gc_alloc_link")

	b.defineLabel(".arm_gc_alloc_large")
	b.emitAddImm(regX0, regX19, 23)
	b.emitLoadDataAddr(regX1, dataOffPageBytes)
	b.emitLdr(regX1, regX1, 0)
	b.emitAdd(regX0, regX0, regX1)
	b.emitUDiv(regX0, regX0, regX1)
	b.emitMul(regX0, regX0, regX1)
	b.emitMovReg(regX19, regX0)
	b.emitCall("__joss_os_alloc_pages")
	b.emitLoadDataAddr(regX1, dataOffGCBytesReserved)
	b.emitLdr(regX2, regX1, 0)
	b.emitAdd(regX2, regX2, regX19)
	b.emitStr(regX2, regX1, 0)
	b.emitSubImm(regX19, regX19, 24)
	b.emitStr(regX19, regX0, 8)
	b.emitLoadImm64(regX2, 2)
	b.emitStr(regX2, regX0, 16)

	b.defineLabel(".arm_gc_alloc_link")
	b.emitMovReg(regX20, regX0) // hdr
	b.emitLoadDataAddr(regX1, dataOffGCHead)
	b.emitLdr(regX2, regX1, 0)
	b.emitStr(regX2, regX20, 0)
	b.emitStr(regX20, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCObjectsLive)
	b.emitLdr(regX2, regX1, 0)
	b.emitAddImm(regX2, regX2, 1)
	b.emitStr(regX2, regX1, 0)
	b.emitLdr(regX3, regX20, 8)
	b.emitLoadDataAddr(regX1, dataOffGCBytesLive)
	b.emitLdr(regX2, regX1, 0)
	b.emitAdd(regX2, regX2, regX3)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCBytesAllocated)
	b.emitLdr(regX2, regX1, 0)
	b.emitAdd(regX2, regX2, regX3)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCTotalAllocs)
	b.emitLdr(regX2, regX1, 0)
	b.emitAddImm(regX2, regX2, 1)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCThreadsStarted)
	b.emitLdr(regX2, regX1, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_alloc_return")
	b.emitLoadDataAddr(regX1, dataOffGCAllocLock)
	b.registers.write(&b.text, "arm64.StlrW", regXZR, regX1) // stlr wzr, [x1]
	b.defineLabel(".arm_gc_alloc_return")
	b.emitAddImm(regX0, regX20, 24)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.emitEpilog(48)

	indexedGC := hasProgramFunction(b.prog, "__joss_gc_mark_native")
	if !indexedGC {
		// __joss_gc_mark_ptr(x0 = candidate, x1 = depth)
		b.defineLabel("__joss_gc_mark_ptr")
		b.emitLoadImm64(regX2, 0x10000)
		b.emitCmp(regX0, regX2)
		b.emitBranchCond(condLT, ".arm_gc_mark_ret")
		b.registers.write(&b.text, "arm64.LsrImm", regX16, regX0, 48) // lsr x16, x0, #48
		b.emitCmp(regX16, regXZR)
		b.emitBranchCond(condNE, ".arm_gc_mark_ret")
		b.emitLoadDataAddr(regX3, dataOffGCHead)
		b.emitLdr(regX2, regX3, 0)
		b.defineLabel(".arm_gc_mark_find_loop")
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm_gc_mark_ret")
		b.emitAddImm(regX4, regX2, 24)
		b.emitCmp(regX0, regX4)
		b.emitBranchCond(condCC, ".arm_gc_mark_find_next")
		b.emitLdr(regX5, regX2, 8)
		b.emitAdd(regX5, regX4, regX5)
		b.emitCmp(regX0, regX5)
		b.emitBranchCond(condCS, ".arm_gc_mark_find_next")
		b.emitLdr(regX6, regX2, 16)
		b.emitLoadImm64(regX7, 1)
		b.emitAndW(regX8, regX6, regX7)
		b.emitCmp(regX8, regXZR)
		b.emitBranchCond(condNE, ".arm_gc_mark_ret")
		b.registers.write(&b.text, "arm64.Orr", regX6, regX6, regX7) // orr x6, x6, x7
		b.emitStr(regX6, regX2, 16)
		b.emitLoadImm64(regX7, nativeGCBytesFlag)
		b.emitAndW(regX8, regX6, regX7)
		b.emitCmp(regX8, regXZR)
		b.emitBranchCond(condNE, ".arm_gc_mark_ret")
		b.emitCmpImm(regX1, 24)
		b.emitBranchCond(condCS, ".arm_gc_mark_ret")
		b.emitProlog(48)
		b.emitStr(regX19, regSP, 16)
		b.emitStr(regX20, regSP, 24)
		b.emitStr(regX21, regSP, 32)
		b.emitMovReg(regX19, regX4) // cur
		b.emitMovReg(regX20, regX5) // end
		b.emitAddImm(regX21, regX1, 1)
		b.defineLabel(".arm_gc_mark_scan")
		b.emitAddImm(regX3, regX19, 8)
		b.emitCmp(regX3, regX20)
		b.emitBranchCond(condHI, ".arm_gc_mark_scan_done")
		b.emitLdr(regX0, regX19, 0)
		b.emitMovReg(regX1, regX21)
		b.emitCall("__joss_gc_mark_ptr")
		b.emitAddImm(regX19, regX19, 8)
		b.emitBranch(".arm_gc_mark_scan")
		b.defineLabel(".arm_gc_mark_scan_done")
		b.emitLdr(regX19, regSP, 16)
		b.emitLdr(regX20, regSP, 24)
		b.emitLdr(regX21, regSP, 32)
		b.emitEpilog(48)
		b.defineLabel(".arm_gc_mark_ret")
		b.emitRet(regX30)
		b.defineLabel(".arm_gc_mark_find_next")
		b.emitLdr(regX2, regX2, 0)
		b.emitBranch(".arm_gc_mark_find_loop")
	}

	// joss_memory_gc_collect_raw() -> x0 = freed count
	parkedGC := b.usesAsync && indexedGC
	pacingGC := hasProgramFunction(b.prog, "__joss_gc_pace_native")
	b.defineLabel("joss_memory_gc_collect_raw")
	if parkedGC {
		b.emitLoadDataAddr(regX1, dataOffGCWorkerFuture)
		b.emitLdr(regX0, regX1, 0) // only the entry thread coordinates
	} else {
		b.emitLoadDataAddr(regX1, dataOffGCActiveThreads)
		b.registers.write(&b.text, "arm64.Ldar", regX0, regX1) // ldar x0, [x1], acquiring published task results
	}
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_collect_unavailable")
	b.emitLoadDataAddr(regX1, dataOffActiveArena)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_collect_unavailable")
	b.emitLoadDataAddr(regX1, dataOffRequestState)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_collect_unavailable")
	b.emitLoadDataAddr(regX1, dataOffGCCollecting)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_collect_go")
	b.defineLabel(".arm_gc_collect_unavailable")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)
	b.defineLabel(".arm_gc_collect_go")
	if parkedGC {
		b.emitGCParkedLock(".arm_gc_collect_lock")
		b.emitLoadDataAddr(regX1, dataOffGCActiveThreads)
		b.registers.write(&b.text, "arm64.Ldar", regX0, regX1) // ldar x0, [x1]
		b.emitLoadDataAddr(regX1, dataOffGCParkedCount)
		b.emitLdr(regX2, regX1, 0)
		b.emitCmp(regX0, regX2)
		b.emitBranchCond(condEQ, ".arm_gc_collect_all_parked")
		b.emitGCParkedUnlock()
		b.emitBranch(".arm_gc_collect_unavailable")
		b.defineLabel(".arm_gc_collect_all_parked")
		b.emitLoadDataAddr(regX1, dataOffGCCollecting)
	}
	b.emitLoadImm64(regX2, 1)
	b.emitStr(regX2, regX1, 0)
	b.emitProlog(160)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	b.emitStr(regX22, regSP, 40)
	b.emitStr(regX23, regSP, 48)
	b.emitStr(regX24, regSP, 56)
	b.emitStr(regX25, regSP, 64)
	b.emitStr(regX26, regSP, 72)
	b.emitStr(regX27, regSP, 80)
	b.emitStr(regX28, regSP, 88)
	if pacingGC {
		b.emitCall(gcClockLabel)
		b.emitLoadDataAddr(regX1, dataOffGCStartedNS)
		b.emitStr(regX0, regX1, 0)
	}
	if indexedGC {
		b.registers.write(&b.text, "arm64.AddImm", regX19, regSP, 0) // mov x19, sp
		b.emitStr(regX19, regSP, 96)
		b.emitLoadDataAddr(regX1, dataOffStackBottom)
		b.emitLdr(regX1, regX1, 0)
		b.emitStr(regX1, regSP, 104)
		b.emitLoadDataAddr(regX1, nativeGlobalDataStart)
		b.emitStr(regX1, regSP, 112)
		b.emitLoadDataAddr(regX1, dataFixedSize)
		b.emitStr(regX1, regSP, 120)
		b.emitLoadDataAddr(regX1, dataOffGranDBTables)
		b.emitStr(regX1, regSP, 128)
		b.emitLoadDataAddr(regX1, dataOffGCThreadsStarted)
		b.emitStr(regX1, regSP, 136)
		b.emitLoadDataAddr(regX1, dataOffTaskRoots)
		b.emitStr(regX1, regSP, 144)
		b.emitLoadDataAddr(regX1, dataOffTaskRootsEnd)
		b.emitStr(regX1, regSP, 152)
		b.emitLoadDataAddr(regX0, dataOffGCHead)
		b.emitLdr(regX0, regX0, 0)
		b.emitLoadDataAddr(regX1, dataOffGCObjectsLive)
		b.emitLdr(regX1, regX1, 0)
		b.emitAddImm(regX2, regSP, 96)
		b.emitLoadImm64(regX3, 4) // Stack, compiled globals, runtime roots, task roots.
		b.emitLoadDataAddr(regX4, dataOffGCParkedHead)
		b.emitLdr(regX4, regX4, 0)
		b.emitLoadDataAddr(regX5, dataOffGCParkedCount)
		b.emitLdr(regX5, regX5, 0)
		b.emitCall("fn___joss_gc_mark_native")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_gc_collect_abort")
	} else {
		// Scan stack [sp .. dataOffStackBottom]
		b.registers.write(&b.text, "arm64.AddImm", regX19, regSP, 0) // mov x19, sp
		b.emitLoadDataAddr(regX1, dataOffStackBottom)
		b.emitLdr(regX20, regX1, 0)
		b.defineLabel(".arm_gc_scan_stack")
		b.emitCmp(regX19, regX20)
		b.emitBranchCond(condCS, ".arm_gc_scan_globals")
		b.emitLdr(regX0, regX19, 0)
		b.emitLoadImm64(regX1, 0)
		b.emitCall("__joss_gc_mark_ptr")
		b.emitAddImm(regX19, regX19, 8)
		b.emitBranch(".arm_gc_scan_stack")
		b.defineLabel(".arm_gc_scan_globals")
		b.emitLoadDataAddr(regX19, nativeGlobalDataStart)
		b.emitLoadDataAddr(regX20, dataFixedSize)
		b.defineLabel(".arm_gc_scan_global_loop")
		b.emitCmp(regX19, regX20)
		b.emitBranchCond(condCS, ".arm_gc_scan_rt")
		b.emitLdr(regX0, regX19, 0)
		b.emitLoadImm64(regX1, 0)
		b.emitCall("__joss_gc_mark_ptr")
		b.emitAddImm(regX19, regX19, 8)
		b.emitBranch(".arm_gc_scan_global_loop")
		b.defineLabel(".arm_gc_scan_rt")
		for offset := dataOffTaskRoots; offset < dataOffTaskRootsEnd; offset += 8 {
			b.emitLoadDataAddr(regX0, offset)
			b.emitLdr(regX0, regX0, 0)
			b.emitMovReg(regX1, regXZR)
			b.emitCall("__joss_gc_mark_ptr")
		}
		b.emitLoadDataAddr(regX19, dataOffGranDBTables)
		b.emitLoadDataAddr(regX20, dataOffGCThreadsStarted)
		b.defineLabel(".arm_gc_scan_rt_loop")
		b.emitCmp(regX19, regX20)
		b.emitBranchCond(condCS, ".arm_gc_sweep")
		b.emitLdr(regX0, regX19, 0)
		b.emitLoadImm64(regX1, 0)
		b.emitCall("__joss_gc_mark_ptr")
		b.emitAddImm(regX19, regX19, 8)
		b.emitBranch(".arm_gc_scan_rt_loop")
	}

	// Sweep: x19 = prev, x20 = cur, x21 = freedCount, x22 = nxt
	b.defineLabel(".arm_gc_sweep")
	b.emitLoadDataAddr(regX1, dataOffGCBytesLive)
	b.emitLdr(regX28, regX1, 0) // bytes before sweep
	b.emitLoadImm64(regX19, 0)
	b.emitLoadImm64(regX21, 0)
	b.emitLoadDataAddr(regX1, dataOffGCHead)
	b.emitLdr(regX20, regX1, 0)
	b.defineLabel(".arm_gc_sweep_loop")
	b.emitCmp(regX20, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_sweep_done")
	b.emitLdr(regX22, regX20, 0)
	b.emitLdr(regX2, regX20, 16)
	b.emitLoadImm64(regX3, 1)
	b.emitAndW(regX4, regX2, regX3)
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_sweep_unmarked")
	b.emitLoadImm64(regX3, 0xFFFFFFFFFFFFFFFE)
	b.registers.write(&b.text, "arm64.AndMask3FFFFFFFFFFFFFFE", regX2, regX2) // and x2, x2, #0x3FFFFFFFFFFFFFFE
	b.emitStr(regX2, regX20, 16)
	b.emitMovReg(regX19, regX20)
	b.emitBranch(".arm_gc_sweep_next")
	b.defineLabel(".arm_gc_sweep_unmarked")
	b.emitCmp(regX19, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_sweep_unlink_prev")
	b.emitLoadDataAddr(regX1, dataOffGCHead)
	b.emitStr(regX22, regX1, 0)
	b.emitBranch(".arm_gc_sweep_stats")
	b.defineLabel(".arm_gc_sweep_unlink_prev")
	b.emitStr(regX22, regX19, 0)
	b.defineLabel(".arm_gc_sweep_stats")
	if b.hasRelocTarget("fn_async", "fn_await") {
		b.emitLdr(regX2, regX20, 16)
		b.emitLoadImm64(regX3, nativeGCFutureFlag)
		b.emitAndW(regX4, regX2, regX3)
		b.emitCmp(regX4, regXZR)
		b.emitBranchCond(condEQ, ".arm_gc_sweep_counters")
		b.emitAddImm(regX0, regX20, 24)
		b.emitCall("__joss_future_join")
		b.defineLabel(".arm_gc_sweep_counters")
	}
	b.emitAddImm(regX21, regX21, 1)
	b.emitLoadDataAddr(regX1, dataOffGCObjectsLive)
	b.emitLdr(regX3, regX1, 0)
	b.emitSubImm(regX3, regX3, 1)
	b.emitStr(regX3, regX1, 0)
	b.emitLdr(regX4, regX20, 8)
	b.emitLoadDataAddr(regX1, dataOffGCBytesLive)
	b.emitLdr(regX3, regX1, 0)
	b.emitSub(regX3, regX3, regX4)
	b.emitStr(regX3, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCTotalFreed)
	b.emitLdr(regX3, regX1, 0)
	b.emitAdd(regX3, regX3, regX4)
	b.emitStr(regX3, regX1, 0)
	b.emitLdr(regX2, regX20, 16)
	b.emitLoadImm64(regX3, 2)
	b.emitAndW(regX5, regX2, regX3)
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_sweep_freelist")
	b.emitMovReg(regX0, regX20)
	b.emitAddImm(regX23, regX4, 24)
	b.emitMovReg(regX1, regX23)
	b.emitCall("__joss_os_free_pages")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_sweep_next")
	b.emitLoadDataAddr(regX1, dataOffGCBytesReserved)
	b.emitLdr(regX2, regX1, 0)
	b.emitSub(regX2, regX2, regX23)
	b.emitStr(regX2, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCBytesReleased)
	b.emitLdr(regX2, regX1, 0)
	b.emitAdd(regX2, regX2, regX23)
	b.emitStr(regX2, regX1, 0)
	b.emitBranch(".arm_gc_sweep_next")
	b.defineLabel(".arm_gc_sweep_freelist")
	b.emitLoadDataAddr(regX1, dataOffGCBytesReusable)
	b.emitLdr(regX3, regX1, 0)
	b.emitAdd(regX3, regX3, regX4)
	b.emitStr(regX3, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffGCFreeList)
	b.emitLdr(regX3, regX1, 0)
	b.emitStr(regX3, regX20, 0)
	b.emitStr(regX20, regX1, 0)
	b.defineLabel(".arm_gc_sweep_next")
	b.emitMovReg(regX20, regX22)
	b.emitBranch(".arm_gc_sweep_loop")

	b.defineLabel(".arm_gc_sweep_done")
	b.emitLoadDataAddr(regX1, dataOffGCCollections)
	b.emitLdr(regX2, regX1, 0)
	b.emitAddImm(regX2, regX2, 1)
	b.emitStr(regX2, regX1, 0)
	if pacingGC {
		b.emitCall(gcHeadroomLabel)
		b.emitLoadDataAddr(regX1, dataOffGCSystemHeadroom)
		b.emitStr(regX0, regX1, 0)
		b.emitLoadDataAddr(regX1, dataOffGCBytesAllocated)
		b.emitLdr(regX0, regX1, 0)
		b.emitLoadDataAddr(regX1, dataOffGCSampledAlloc)
		b.emitStr(regX0, regX1, 0)
		b.emitGCPauseCounters()
	}
	b.emitLoadDataAddr(regX1, dataOffGCBytesLive)
	b.emitLdr(regX0, regX1, 0)
	if pacingGC {
		b.emitMovReg(regX1, regX28)
		b.emitLoadDataAddr(regX2, dataOffGCThreshold)
		b.emitLdr(regX2, regX2, 0)
		b.emitLoadDataAddr(regX3, dataOffPageBytes)
		b.emitLdr(regX3, regX3, 0)
		b.emitLoadDataAddr(regX4, dataOffGCStartedNS)
		b.emitCall("fn___joss_gc_pace_native")
	}
	b.emitLoadDataAddr(regX1, dataOffGCThreshold)
	b.emitStr(regX0, regX1, 0)
	b.emitBranch(".arm_gc_collect_exit")
	b.defineLabel(".arm_gc_collect_abort")
	b.emitLoadImm64(regX21, 0)
	b.defineLabel(".arm_gc_collect_exit")
	b.emitLoadDataAddr(regX1, dataOffGCCollecting)
	b.emitStr(regXZR, regX1, 0)
	if parkedGC {
		b.emitGCParkedUnlock()
	}
	b.emitMovReg(regX0, regX21)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.emitLdr(regX22, regSP, 40)
	b.emitLdr(regX23, regSP, 48)
	b.emitLdr(regX24, regSP, 56)
	b.emitLdr(regX25, regSP, 64)
	b.emitLdr(regX26, regSP, 72)
	b.emitLdr(regX27, regSP, 80)
	b.emitLdr(regX28, regSP, 88)
	b.emitEpilog(160)

	b.defineLabel("joss_memory_gc_stat_raw")
	for idx := range nativeGCStatOffsets {
		b.emitCmpImm(regX0, uint32(idx))
		b.emitBranchCond(condEQ, fmt.Sprintf(".arm_gc_stat_%d", idx))
	}
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)
	for idx, offset := range nativeGCStatOffsets {
		b.defineLabel(fmt.Sprintf(".arm_gc_stat_%d", idx))
		b.emitLoadDataAddr(regX1, offset)
		b.emitLdr(regX0, regX1, 0)
		b.emitRet(regX30)
	}
	if pacingGC {
		if b.target.OS == "darwin" {
			b.emitDarwinGCClock()
		} else {
			b.emitARM64MonotonicClock(gcClockLabel)
		}
		b.emitGCSystemHeadroom()
	}

	b.defineLabel("joss_memory_rss_raw")
	if b.target.OS == "windows" {
		b.emitProlog(96)
		b.emitLoadImm64(regX0, 72)
		b.emitStr(regX0, regSP, 16)
		b.emitLoadImm64(regX0, 0xFFFFFFFFFFFFFFFF)
		b.emitAddImm(regX1, regSP, 16)
		b.emitLoadImm64(regX2, 72)
		b.emitDynamicImportCall("KERNEL32.dll", "K32GetProcessMemoryInfo")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_rss_win_fallback")
		b.emitLdr(regX0, regSP, 32) // WorkingSetSize at +16
		b.emitEpilog(96)
		b.defineLabel(".arm_rss_win_fallback")
		b.emitLoadImm64(regX0, 0) // RSS unavailable
		b.emitEpilog(96)
	} else if b.target.OS == "darwin" && b.programUsesAny("joss_memory_rss_raw") {
		b.emitDarwinResidentMemory()
	} else if b.target.OS == "linux" || b.target.OS == "android" {
		b.emitProlog(160)
		b.emitStr(regX19, regSP, 16)
		b.emitLoadImm64(regX0, 0xFFFFFFFFFFFFFF9C) // -100 AT_FDCWD
		b.emitLoadStringAddr(regX1, "/proc/self/statm")
		b.emitLoadImm64(regX2, 0)
		b.emitLoadImm64(regX3, 0)
		b.emitLoadImm64(regX8, 56) // SYS_openat
		b.emitSyscall()
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, ".arm_rss_linux_fallback")
		b.emitMovReg(regX19, regX0) // fd
		b.emitAddImm(regX1, regSP, 24)
		b.emitLoadImm64(regX2, 127)
		b.emitLoadImm64(regX8, 63) // SYS_read
		b.emitSyscall()
		b.emitStr(regX0, regSP, 152) // save bytesRead
		b.emitMovReg(regX0, regX19)
		b.emitLoadImm64(regX8, 57) // SYS_close
		b.emitSyscall()
		b.emitLdr(regX1, regSP, 152)
		b.emitCmp(regX1, regXZR)
		b.emitBranchCond(condLE, ".arm_rss_linux_fallback")
		b.emitAddImm(regX2, regSP, 24)
		b.emitAdd(regX3, regX2, regX1)
		b.emitStrb(regXZR, regX3, 0)
		b.defineLabel(".arm_rss_skip_f1")
		b.emitLdrb(regX4, regX2, 0)
		b.emitCmpImm(regX4, 32)
		b.emitBranchCond(condLS, ".arm_rss_skip_ws")
		b.emitAddImm(regX2, regX2, 1)
		b.emitBranch(".arm_rss_skip_f1")
		b.defineLabel(".arm_rss_skip_ws")
		b.emitLdrb(regX4, regX2, 0)
		b.emitCmpImm(regX4, 0)
		b.emitBranchCond(condEQ, ".arm_rss_linux_fallback")
		b.emitCmpImm(regX4, 32)
		b.emitBranchCond(condHI, ".arm_rss_parse_f2")
		b.emitAddImm(regX2, regX2, 1)
		b.emitBranch(".arm_rss_skip_ws")
		b.defineLabel(".arm_rss_parse_f2")
		b.emitLoadImm64(regX0, 0)
		b.defineLabel(".arm_rss_f2_loop")
		b.emitLdrb(regX4, regX2, 0)
		b.emitCmpImm(regX4, 48)
		b.emitBranchCond(condLT, ".arm_rss_f2_done")
		b.emitCmpImm(regX4, 57)
		b.emitBranchCond(condGT, ".arm_rss_f2_done")
		b.emitLoadImm64(regX5, 10)
		b.emitMul(regX0, regX0, regX5)
		b.emitSubImm(regX4, regX4, 48)
		b.emitAdd(regX0, regX0, regX4)
		b.emitAddImm(regX2, regX2, 1)
		b.emitBranch(".arm_rss_f2_loop")
		b.defineLabel(".arm_rss_f2_done")
		b.emitLoadDataAddr(regX1, dataOffPageBytes)
		b.emitLdr(regX1, regX1, 0)
		b.emitMul(regX0, regX0, regX1)
		b.emitLdr(regX19, regSP, 16)
		b.emitEpilog(160)
		b.defineLabel(".arm_rss_linux_fallback")
		b.emitLoadImm64(regX0, 0) // RSS unavailable
		b.emitLdr(regX19, regSP, 16)
		b.emitEpilog(160)
	} else {
		b.emitLoadImm64(regX0, 0) // RSS unavailable
		b.emitRet(regX30)
	}

	// joss_csprng_bytes(x0 = output, x1 = length) -> x0 = 0 on success
	b.defineLabel("joss_csprng_bytes")
	if b.target.OS == "windows" {
		b.emitProlog(16)
		b.emitMovReg(regX2, regX1) // cbBuffer
		b.emitMovReg(regX1, regX0) // pbBuffer
		b.emitLoadImm64(regX0, 0)  // hAlgorithm = NULL
		b.emitLoadImm64(regX3, 2)  // BCRYPT_USE_SYSTEM_PREFERRED_RNG
		key := b.registerDynamicImport("bcrypt.dll", "BCryptGenRandom")
		patchOffset := b.text.Len()
		b.registers.address(&b.text, regX16)
		b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOffset, dynamicIATKey: key})
		b.registers.write(&b.text, "arm64.Ldr", regX16, regX16, 0)
		b.registers.write(&b.text, "arm64.Blr", regX16)
		b.emitEpilog(16)
	} else if b.target.OS == "linux" || b.target.OS == "android" {
		b.emitLoadImm64(regX2, 0)
		b.emitLoadImm64(regX8, 278) // __NR_getrandom
		b.emitSyscall()
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condNE, ".arm_csprng_failed")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	} else if b.target.OS == "darwin" {
		if b.isJITMode {
			// In-memory macOS JIT: invoke Darwin SYS_getentropy (#500) directly in <=256B chunks
			// so no dynamic dyld stub is required during JIT execution.
			b.emitProlog(16)
			b.emitMovReg(regX9, regX0)  // dst ptr
			b.emitMovReg(regX10, regX1) // remaining bytes
			const loopLbl = ".arm_csprng_jit_loop"
			const doneLbl = ".arm_csprng_jit_done"
			b.defineLabel(loopLbl)
			b.emitCmp(regX10, regXZR)
			b.emitBranchCond(condLE, doneLbl)
			b.emitMovReg(regX11, regX10)
			b.emitLoadImm64(regX2, 256)
			b.emitCmp(regX11, regX2)
			b.emitBranchCond(condLE, loopLbl+"_chunk_ok")
			b.emitMovReg(regX11, regX2)
			b.defineLabel(loopLbl + "_chunk_ok")
			b.emitMovReg(regX0, regX9)
			b.emitMovReg(regX1, regX11)
			b.emitLoadImm64(regX16, 500) // SYS_getentropy
			b.emitSyscall()
			b.emitBranchCond(condCS, doneLbl+"_failed")
			b.emitAdd(regX9, regX9, regX11)
			b.emitSub(regX10, regX10, regX11)
			b.emitBranch(loopLbl)
			b.defineLabel(doneLbl)
			b.emitLoadImm64(regX0, 0)
			b.emitEpilog(16)
			b.defineLabel(doneLbl + "_failed")
			b.emitLoadImm64(regX0, 1)
			b.emitEpilog(16)
		} else {
			b.emitProlog(16)
			b.emitDynamicImportCall("/usr/lib/libSystem.B.dylib", "arc4random_buf")
			b.emitLoadImm64(regX0, 0)
			b.emitEpilog(16)
		}
	} else {
		b.emitLoadImm64(regX0, 1)
		b.emitRet(regX30)
	}
	b.defineLabel(".arm_csprng_failed")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)

	b.defineLabel("joss_bcrypt_verify_raw")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	// fn_Mutex_new() -> x0 = 16-byte zeroed persistent mutex handle
	b.defineLabel("fn_Mutex_new")
	b.emitProlog(16)
	b.emitLoadImm64(regX0, 16)
	b.emitCall("__joss_gc_alloc")
	b.emitEpilog(16)

	b.defineLabel("fn_Mutex_lock")
	b.registers.block(&b.text, "arm64.lock")
	b.defineLabel("fn_Mutex_unlock")
	b.registers.block(&b.text, "arm64.unlock")

	// joss_bytes_new(x0 = dataPtr, x1 = len) -> x0 = 24-byte buffer header
	if b.hasRelocTarget("joss_bytes_new") {
		b.defineLabel("joss_bytes_new")
		b.emitProlog(32)
		b.emitStr(regX19, regX29, 16)
		b.emitStr(regX20, regX29, 24)
		b.emitMovReg(regX19, regX0)
		b.emitMovReg(regX20, regX1)
		b.emitLoadImm64(regX0, 24)
		b.emitCall("__joss_os_alloc")
		b.emitStr(regX19, regX0, 0)
		b.emitStr(regX20, regX0, 8)
		b.emitStr(regX20, regX0, 16)
		b.emitLdr(regX19, regX29, 16)
		b.emitLdr(regX20, regX29, 24)
		b.emitEpilog(32)
	}

}

func (b *ARM64Builder) emitExternCall(layout *arm64FrameLayout, i *ir.ExternCallInst) {
	if i.LibraryPath == "" && i.Symbol == "__joss_active_arena" {
		if len(i.Args) != 0 || i.Dest == nil || !i.Dest.Type().Equal(ir.TypeI64) {
			b.registers.fail(fmt.Errorf("invalid active arena ABI"))
			return
		}
		b.emitLoadDataAddr(regX0, dataOffActiveArena)
		b.emitLdr(regX0, regX0, 0)
		b.emitStoreTempReg(layout, regX0, i.Dest)
		return
	}
	if i.LibraryPath == "" && i.Symbol == "joss_raw_byte" {
		if len(i.Args) != 1 {
			b.registers.fail(fmt.Errorf("invalid raw byte argument count"))
			return
		}
		b.emitInlineScalar(layout, "integer.rawByte", i.Args[0], i.Dest)
		return
	}

	if _, isLocal := b.labels[i.Symbol]; (isLocal || internalRuntimeSymbol(i.Symbol)) && i.LibraryPath == "" {
		maxRegArgs := len(i.Args)
		if maxRegArgs > 8 {
			maxRegArgs = 8
		}
		for idx := maxRegArgs - 1; idx >= 0; idx-- {
			b.emitLoadValToReg(layout, uint32(idx), i.Args[idx])
		}
		b.emitCall(i.Symbol)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}
		return
	}
	if (b.target.OS != "windows" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(i.LibraryPath)), ".dll")) || (b.target.OS != "linux" && i.LibraryPath == linuxLibCrypto.library) {
		b.emitLoadImm64(regX0, 0)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}
		return
	}

	// AAPCS64 assigns integer/pointer arguments to X0-X7 and floating-point
	// arguments to D0-D7 independently. Values overflowing either bank are
	// placed on the stack in source order, with SP kept 16-byte aligned.
	type aapcsArgLocation struct {
		value      ir.Value
		register   int
		stackIndex int
		isFloat    bool
	}
	locations := make([]aapcsArgLocation, 0, len(i.Args))
	integerRegister, floatRegister, stackCount := 0, 0, 0
	for _, arg := range i.Args {
		isFloat := arg.Type().Kind == ir.TypeKindF64
		location := aapcsArgLocation{value: arg, register: -1, stackIndex: -1, isFloat: isFloat}
		if isFloat && floatRegister < 8 {
			location.register = floatRegister
			floatRegister++
		} else if !isFloat && integerRegister < 8 {
			location.register = integerRegister
			integerRegister++
		} else {
			location.stackIndex = stackCount
			stackCount++
		}
		locations = append(locations, location)
	}
	lazyResolver := linuxLibraryResolver(b.target, i.LibraryPath)
	if lazyResolver != "" {
		b.emitLoadStringAddr(regX0, i.Symbol)
		b.emitCall(lazyResolver)
		b.emitMovReg(regX17, regX0) // resolved target; argument loading uses x16
	}
	stackBytes := uint32(stackCount * 8)
	if stackBytes%16 != 0 {
		stackBytes += 8
	}
	if stackBytes > 0 {
		b.emitSubImm(regSP, regSP, stackBytes)
		for _, location := range locations {
			if location.stackIndex < 0 {
				continue
			}
			b.emitLoadValToReg(layout, regX16, location.value)
			b.emitStr(regX16, regSP, uint32(location.stackIndex*8))
		}
	}
	for _, location := range locations {
		if location.register < 0 {
			continue
		}
		b.emitLoadValToReg(layout, regX16, location.value)
		if location.isFloat {
			b.emitFmovFromGen(uint32(location.register), regX16)
		} else {
			b.emitMovReg(uint32(location.register), regX16)
		}
	}

	if lazyResolver != "" {
		b.registers.write(&b.text, "arm64.Blr", regX17) // blr x17
	} else if b.target.OS == "windows" {
		dll := normalizeWindowsDLL(i.LibraryPath)
		key := b.registerDynamicImport(dll, i.Symbol)
		patchOffset := b.text.Len()
		// MOVZ X16, #0; MOVK X16, #0, LSL #16; MOVK X16, #0, LSL #32
		b.registers.address(&b.text, regX16)
		b.relocs = append(b.relocs, machineReloc{
			kind:          relocDynamicIAT,
			patchOffset:   patchOffset,
			dynamicIATKey: key,
		})
		b.registers.write(&b.text, "arm64.Ldr", regX16, regX16, 0) // ldr x16, [x16]
		b.registers.write(&b.text, "arm64.Blr", regX16)            // blr x16
	} else if _, ok := b.labels[i.Symbol]; ok {
		b.emitCall(i.Symbol)
	} else if i.Symbol != "" {
		b.emitDynamicImportCall(i.LibraryPath, i.Symbol)
	}

	if stackBytes > 0 {
		b.emitAddImm(regSP, regSP, stackBytes)
	}

	if i.Dest != nil {
		if i.RetType.Kind == ir.TypeKindF64 {
			b.emitFmovToGen(regX0, 0)
		}
		b.emitStoreTempReg(layout, regX0, i.Dest)
	}
}

func (b *ARM64Builder) emitTerminator(fn *ir.Function, layout *arm64FrameLayout, term ir.Terminator) error {
	switch t := term.(type) {
	case *ir.ReturnTerminator:
		if t.Val != nil {
			b.emitLoadValToReg(layout, regX0, t.Val)
		} else {
			b.emitLoadImm64(regX0, 0)
		}
		b.emitPopTryFrames(layout.inTryDepth, 0)
		b.registers.saved(&b.text, layout.stack, layout.regAlloc, true)
		b.emitEpilog(layout.frameSize)

	case *ir.JumpTerminator:
		b.emitPopTryFrames(layout.inTryDepth, layout.tryBlockDepth[t.Target])
		targetLabel := fmt.Sprintf(".L_%s_%s", fn.Name, t.Target.Label)
		b.emitBranch(targetLabel)

	case *ir.BranchTerminator:
		b.emitLoadValToReg(layout, regX0, t.Cond)
		b.emitCmp(regX0, regXZR)
		trueLabel := fmt.Sprintf(".L_%s_%s", fn.Name, t.TrueBlock.Label)
		falseLabel := fmt.Sprintf(".L_%s_%s", fn.Name, t.FalseBlock.Label)
		if trueDepth := layout.tryBlockDepth[t.TrueBlock]; trueDepth < layout.inTryDepth {
			fallthroughLabel := fmt.Sprintf(".arm_try_branch_false_%d", b.text.Len())
			b.emitBranchCond(condEQ, fallthroughLabel)
			b.emitPopTryFrames(layout.inTryDepth, trueDepth)
			b.emitBranch(trueLabel)
			b.defineLabel(fallthroughLabel)
		} else {
			b.emitBranchCond(condNE, trueLabel)
		}
		b.emitPopTryFrames(layout.inTryDepth, layout.tryBlockDepth[t.FalseBlock])
		b.emitBranch(falseLabel)
	}

	return nil
}

// -----------------------------------------------------------------------------
// Relocación y Emisión Final del Ejecutable (ELF64 / Mach-O ARM64)
// -----------------------------------------------------------------------------

func (b *ARM64Builder) emitGranDBAndStdlibARM64() {
	// Unimplemented intrinsics on ARM64 are rejected by validateSharedBackendCapabilities.
	// Never emit silent true/false/empty placeholders.
	for _, unimpl := range []string{
		"fn_Auth_check", "fn_Auth_id", "fn_Auth_user", "fn_Auth_logout",
		"fn_Turnstile_siteKey",
	} {
		clean := strings.TrimPrefix(unimpl, "fn_")
		if !hasProgramFunction(b.prog, clean) && b.hasRelocTarget(unimpl) {
			b.defineLabel(unimpl)
			b.emitLoadStringAddr(regX0, "unimplemented native intrinsic on ARM64: "+clean)
			b.emitBranch("joss_panic")
		}
	}

	if b.hasRelocTarget("__joss_grandb_get_tables", "fn___joss_db_get_table", "fn___joss_db_set_table") {
		// GranDB QueryBuilder in AArch64 machine code
		b.defineLabel("__joss_grandb_get_tables")
		b.emitProlog(16)
		b.emitLoadDataAddr(regX1, dataOffGranDBTables)
		b.emitLdr(regX0, regX1, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm64_gdb_tbl_ok")
		b.emitLoadImm64(regX0, 16)
		b.emitCall("joss_map_new")
		b.emitLoadDataAddr(regX1, dataOffGranDBTables)
		b.emitStr(regX0, regX1, 0)

		if len(b.seedTables) > 0 {
			b.emitCall("__joss_grandb_seed_tables")
		}

		b.defineLabel(".arm64_gdb_tbl_ok")
		b.emitLoadDataAddr(regX1, dataOffGranDBTables)
		b.emitLdr(regX0, regX1, 0)
		b.emitEpilog(16)

		b.defineLabel("fn___joss_db_get_table")
		b.emitProlog(48)
		b.emitStr(regX0, regSP, 16) // tableName
		b.emitCall("__joss_grandb_get_tables")
		b.emitStr(regX0, regSP, 24) // tablesMap
		b.emitLdr(regX1, regSP, 16) // tableName
		b.emitCall("joss_map_get_i64")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm64_db_get_done")
		b.emitLoadImm64(regX0, 16)
		b.emitCall("joss_arr_new")
		b.emitStr(regX0, regSP, 32) // newArr
		b.emitLdr(regX0, regSP, 24) // tablesMap
		b.emitLdr(regX1, regSP, 16) // tableName
		b.emitLdr(regX2, regSP, 32) // newArr
		b.emitCall("joss_map_set_i64")
		b.emitLdr(regX0, regSP, 32)
		b.defineLabel(".arm64_db_get_done")
		b.emitEpilog(48)

		b.defineLabel("fn___joss_db_set_table")
		b.emitProlog(32)
		b.emitStr(regX0, regSP, 16) // tableName
		b.emitStr(regX1, regSP, 24) // rowsArr
		b.emitCall("__joss_grandb_get_tables")
		b.emitLdr(regX1, regSP, 16) // tableName
		b.emitLdr(regX2, regSP, 24) // rowsArr
		b.emitCall("joss_map_set_i64")
		b.emitLoadImm64(regX0, 1)
		b.emitEpilog(32)

		if len(b.seedTables) > 0 {
			b.defineLabel("__joss_grandb_seed_tables")
			b.emitProlog(64)

			b.emitLoadDataAddr(regX1, dataOffGranDBTables)
			b.emitLdr(regX19, regX1, 0) // x19 = tablesMap
			b.emitStr(regX19, regSP, 16)

			for tblName, rows := range b.seedTables {
				capVal := len(rows)
				if capVal < 16 {
					capVal = 16
				}
				b.emitLoadImm64(regX0, uint64(capVal))
				b.emitCall("joss_arr_new")
				b.emitStr(regX0, regSP, 24) // [sp, 24] = rowsArr

				b.emitLdr(regX0, regSP, 16) // x0 = tablesMap
				b.emitLoadStringAddr(regX1, tblName)
				b.emitLdr(regX2, regSP, 24) // x2 = rowsArr
				b.emitCall("joss_map_set_i64")

				for _, row := range rows {
					b.emitLoadImm64(regX0, 16)
					b.emitCall("joss_map_new")
					b.emitStr(regX0, regSP, 32) // [sp, 32] = rowMap

					for colName, colVal := range row {
						b.emitLdr(regX0, regSP, 32) // x0 = rowMap
						b.emitLoadStringAddr(regX1, colName)
						b.emitLoadStringAddr(regX2, colVal)
						b.emitCall("joss_map_set_i64")
					}

					b.emitLdr(regX0, regSP, 24) // x0 = rowsArr
					b.emitLdr(regX1, regSP, 32) // x1 = rowMap
					b.emitCall("joss_arr_push_i64")
				}
			}

			b.emitEpilog(64)
		}
	}

	b.defineLabel("fn_math_unused_end")
	if b.needsSocketRuntime() {
		b.emitNativeServer()
	}
}

// Address placeholders always reserve three words, even for PIE.
// Validate the original sequence before replacing it with the final encoding.
func patchARM64Address(text []byte, off int, base uint64, pc, target uint32, pie bool) error {
	return leaf.PatchAddress(text, off, base, pc, target, pie)
}

func (b *ARM64Builder) applyRelocations(textBytes []byte, textRVA, rodataRVA, dataRVA uint32) error {
	baseAddr := elfBaseAddr
	if b.target.OS == "darwin" {
		baseAddr = machoBaseAddr
	} else if b.target.OS == "windows" {
		baseAddr = peImageBase
	}
	return b.applyRelocationsAt(textBytes, textRVA, rodataRVA, dataRVA, baseAddr)
}

func (b *ARM64Builder) applyRelocationsAt(textBytes []byte, textRVA, rodataRVA, dataRVA uint32, baseAddr uint64) error {
	if b.registers.err != nil {
		return b.registers.err
	}
	return (imageRelocations{text: textRVA, rodata: rodataRVA, data: dataRVA, labels: b.labels, imports: b.dynamicIATRVAs, arm64: true, base: baseAddr, pie: b.target.OS == "darwin"}).apply(textBytes, b.relocs)
}

// emitProgram is the shared ARM64 instruction pipeline for both executable-file
// and executable-memory sinks. The sink mode only changes process termination.
func (b *ARM64Builder) emitProgram(prog *ir.Program, jitMode bool) error {
	if !SupportsNativeTarget(b.target) {
		return fmt.Errorf("ERROR: native target not available (%s/%s)", b.target.OS, b.target.Arch)
	}
	if err := ir.NewVerifier().Verify(prog); err != nil {
		return fmt.Errorf("backend nativo: IR no verificado: %w", err)
	}
	var err error
	prog, err = linkImageLibraries(prog, b.target)
	if err != nil {
		return err
	}
	if err := validateSharedBackendCapabilities(prog, b.target, jitMode); err != nil {
		return err
	}
	b.prog = prog
	b.usesAsync = b.hasRelocTarget("fn_async", "fn_await")
	b.sharesRequestArena = b.usesAsync || programUsesAny(prog, "joss_channel_share_request")
	b.isJITMode = jitMode
	if err := assignNativeGlobalOffsets(prog); err != nil {
		return err
	}

	b.asmListing.WriteString(fmt.Sprintf("; Joss Self-Contained Native Compiler — AArch64 Machine Code Listing\n; Target: %s/%s\n\n", b.target.OS, b.target.Arch))

	b.emitEntrypointAndRuntime(prog.Functions["main"] != nil)
	if b.usesAsync {
		b.emitThreadContextHelpers()
		b.emitGCParkedWorkers()
	}
	if b.sharesRequestArena {
		b.emitPromoteSharedRequestArena()
	}
	b.emitChannelEvents(prog)
	if b.usesAsync || programUsesAny(prog, "joss_native_worker_capacity") {
		b.emitNativeWorkerCapacity()
	}

	fnNames := make([]string, 0, len(prog.Functions))
	for name := range prog.Functions {
		fnNames = append(fnNames, name)
	}
	sort.Strings(fnNames)

	for _, name := range fnNames {
		if err := b.emitIRFunction(prog.Functions[name]); err != nil {
			return err
		}
	}

	if err := ir.EmitTimers(prog, b.hasRelocTarget("fn_sleep"), b.hasRelocTarget("fn_usleep"), b.defineLabel, b.emitIRFunction); err != nil {
		return err
	}
	if err := ir.EmitClock(prog, b.target.OS, b.hasRelocTarget("fn_time"), b.hasRelocTarget("fn_microtime"), b.defineLabel, b.emitIRFunction); err != nil {
		return err
	}
	if err := ir.EmitWordFormat(prog, b.hasRelocTarget, b.defineLabel, b.emitIRFunction); err != nil {
		return err
	}
	if err := b.emitFloatFormat(b.emitIRFunction); err != nil {
		return err
	}
	for _, lib := range []linuxLazyLibrary{linuxSQLite, linuxLibCrypto} {
		if b.hasRelocTarget(lib.resolver) {
			b.emitLinuxLibraryResolver(lib)
		}
	}

	if b.usesExtendedStdlib {
		b.emitGranDBAndStdlibARM64()
	} else if b.needsSocketRuntime() {
		b.emitNativeServer()
	}
	if b.needsSocketRuntime() {
		if err := ir.EmitSocketLifecycle(prog, b.hasRelocTarget, b.defineLabel, b.emitIRFunction); err != nil {
			return err
		}
	}
	return b.emitManagedOwners(b.target, b.defineLabel, b.emitIRFunction, func() error { return b.registers.err })
}

// Compile translates verified ARM64 IR into a standalone ELF64, Mach-O, or PE32+ executable.
func (b *ARM64Builder) Compile(prog *ir.Program) ([]byte, string, error) {
	if err := b.emitProgram(prog, false); err != nil {
		return nil, "", err
	}

	textBytes := append([]byte(nil), b.text.Bytes()...)
	rodataBytes := b.rodata.Bytes()

	if b.target.OS == "windows" {
		peLayout := PreparePERDataWithImports(len(textBytes), rodataBytes, false, b.dynamicImports)
		b.dynamicIATRVAs = peLayout.DynamicIATRVAs
		if err := b.applyRelocations(textBytes, peLayout.TextRVA, peLayout.RODataRVA, peLayout.DataRVA); err != nil {
			return nil, "", err
		}
		peBytes := EmitPE32PlusExecutableForArch(peLayout, textBytes, dataFixedSize, b.guiMode, false, "arm64")
		return peBytes, b.asmListing.String(), nil
	}

	if b.target.OS == "darwin" {
		machoLayout := PrepareMachOLayoutWithImportsForArch(len(textBytes), len(rodataBytes), dataFixedSize, b.dynamicImports, "arm64")
		b.dynamicIATRVAs = machoLayout.DynamicIATRVAs
		if err := b.applyRelocations(textBytes, machoLayout.TextRVA, machoLayout.RODataRVA, machoLayout.DataRVA); err != nil {
			return nil, "", err
		}
		machoBytes := EmitMachO64DynamicExecutable(machoLayout, textBytes, rodataBytes, dataFixedSize, b.dynamicImports, "arm64")
		return machoBytes, b.asmListing.String(), nil
	}

	var elfLayout *ELFImageLayout
	if len(b.elfRelocs) > 0 {
		elfLayout = PrepareDynamicELFLayout(len(textBytes), len(rodataBytes), len(b.dynamicImports))
	} else {
		elfLayout = PrepareELFLayout(len(textBytes), len(rodataBytes))
	}
	if err := b.applyRelocations(textBytes, elfLayout.TextRVA, elfLayout.RODataRVA, elfLayout.DataRVA); err != nil {
		return nil, "", err
	}
	if len(b.elfRelocs) > 0 {
		var elfImports []ELFImportSpec
		for _, imp := range b.dynamicImports {
			elfImports = append(elfImports, ELFImportSpec{Library: imp.DLL, Symbol: imp.Symbol})
		}
		elfBytes, err := emitELF64DynamicExecutable(elfLayout, textBytes, rodataBytes, dataFixedSize, elfImports, b.elfRelocs, "arm64")
		if err != nil {
			return nil, "", err
		}
		return elfBytes, b.asmListing.String(), nil
	}
	elfBytes := EmitELF64Executable(elfLayout, textBytes, rodataBytes, dataFixedSize, "arm64")
	return elfBytes, b.asmListing.String(), nil
}
