package native

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"runtime"
	"sort"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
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

type arm64RelocKind int

const (
	arm64RelocBranch      arm64RelocKind = iota // B o BL (imm26)
	arm64RelocCondBranch                        // B.cond (imm19)
	arm64RelocDataOffset                        // Puntero a ROData (MOVZ + MOVK + MOVK)
	arm64RelocDataSection                       // Puntero a .data (MOVZ + MOVK + MOVK)
	arm64RelocCodeAddr                          // Puntero a etiqueta de .text (MOVZ + MOVK + MOVK)
	arm64RelocDynamicIAT                        // Puntero a IAT dinámico Windows ARM64 (MOVZ + MOVK + MOVK)
)

type arm64Reloc struct {
	kind          arm64RelocKind
	patchOffset   int
	targetLabel   string
	targetOff     uint32
	dynamicIATKey string
}

// ARM64Builder produce código máquina nativo AArch64 (ARMv8-A) directamente desde Joss Native IR.
type ARM64Builder struct {
	target                  Target
	guiMode                 bool
	isJITMode               bool
	prog                    *ir.Program
	text                    bytes.Buffer
	rodata                  bytes.Buffer
	labels                  map[string]int
	relocs                  []arm64Reloc
	dynamicImports          []PEImportSpec
	dynamicImportSeen       map[string]bool
	dynamicIATRVAs          map[string]uint32
	elfRelocs               []ELFRelocPatch
	stringPool              map[string]uint32
	asmListing              strings.Builder
	needsHostBridge         bool
	usesExtendedStdlib      bool
	usesAsync               bool
	sharesRequestArena      bool
	seedTables              map[string][]map[string]string
	nativeFileReaderEmitted bool
}

// NewARM64Builder inicializa un generador de código AArch64 puro.
func NewARM64Builder(target Target, guiMode bool) *ARM64Builder {
	b := &ARM64Builder{
		target:     target,
		guiMode:    guiMode,
		stringPool: make(map[string]uint32),
		labels:     make(map[string]int),
	}
	b.internString("")
	b.internString("\n")
	b.internString("null")
	b.internString("true")
	b.internString("false")
	b.internString("Panic: ")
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
	code, err := callNativeEntry(j.Block.Addr, j.inheritProcessEnv)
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
	if err := b.emitProgram(prog, true); err != nil {
		return nil, err
	}

	textBytes := append([]byte(nil), b.text.Bytes()...)
	rodataBytes := b.rodata.Bytes()
	textLen := uint32(len(textBytes))
	rodataLen := uint32(len(rodataBytes))
	textRVA := uint32(0)
	pageSize := uint32(os.Getpagesize())
	rodataRVA := alignUpU32(textLen, pageSize)
	dataRVA := alignUpU32(rodataRVA+rodataLen, pageSize)
	dynIATBaseOff := dataFixedSize
	if len(b.dynamicImports) > 0 {
		b.dynamicIATRVAs = make(map[string]uint32, len(b.dynamicImports))
		for idx, spec := range b.dynamicImports {
			b.dynamicIATRVAs[PEImportKey(spec.DLL, spec.Symbol)] = dataRVA + dynIATBaseOff + uint32(idx*8)
		}
	}
	image := make([]byte, dataRVA+dataFixedSize+uint32(len(b.dynamicImports))*8)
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
	if err := block.FinalizeCode(len(textBytes)); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("ARM64 JIT code protection failed: %w", err)
	}
	return &ARM64JITExecutable{Block: block, inheritProcessEnv: b.target.OS != "windows" && programUsesAny(b.prog, "joss_process_run")}, nil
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
	if b.target.OS != "windows" && programUsesAny(b.prog, "joss_process_run") {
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
	b.emitInst(0x910003E0) // mov x0, sp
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
		b.emitLdr(regX0, regX29, 32)
		b.emitEpilog(48)
	} else if b.target.OS == "darwin" {
		b.emitLoadImm64(regX16, 4)
		b.emitSyscall()
		b.emitRet(regX30)
	} else {
		b.emitLoadImm64(regX8, 64)
		b.emitSyscall()
		b.emitRet(regX30)
	}

	// __joss_rt_strlen(x0 = strPtr) -> x0 = len
	b.defineLabel("__joss_rt_strlen")
	b.emitLoadImm64(regX1, 0)
	b.emitLoadImm64(regX2, 0x400000)
	b.emitCmp(regX0, regX2)
	b.emitBranchCond(condLT, ".strlen_done")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".strlen_done")
	b.emitLdr(regX2, regX0, 0)
	b.emitLoadImm64(regX3, 0x8192A3B400000008)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condNE, ".strlen_loop")
	b.emitLdr(regX0, regX0, 16)
	b.emitRet(regX30)
	b.defineLabel(".strlen_loop")
	b.emitAdd(regX2, regX0, regX1)
	b.emitLdrb(regX3, regX2, 0)
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, ".strlen_done")
	b.emitLoadImm64(regX4, 1)
	b.emitAdd(regX1, regX1, regX4)
	b.emitBranch(".strlen_loop")
	b.defineLabel(".strlen_done")
	b.emitMovReg(regX0, regX1)
	b.emitRet(regX30)

	// joss_print_string(x0 = strPtr)
	b.defineLabel("joss_print_string")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".print_str_null")
	b.emitProlog(32)
	b.emitStr(regX0, regSP, 16)

	b.emitCall("__joss_rt_strlen")
	b.emitMovReg(regX2, regX0)
	b.emitLdr(regX1, regSP, 16)
	b.emitLoadImm64(regX0, 1)
	b.emitCall("__joss_os_write")

	b.emitLoadStringAddr(regX1, "\n")
	b.emitLoadImm64(regX0, 1)
	b.emitLoadImm64(regX2, 1)
	b.emitCall("__joss_os_write")

	b.emitEpilog(32)
	b.defineLabel(".print_str_null")
	b.emitRet(regX30)

	// fn_Console_error(x0 = strPtr) -> writes line to stderr (fd 2)
	b.defineLabel("fn_Console_error")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".stderr_str_null")
	b.emitProlog(32)
	b.emitStr(regX0, regSP, 16)

	b.emitCall("__joss_rt_strlen")
	b.emitMovReg(regX2, regX0)
	b.emitLdr(regX1, regSP, 16)
	b.emitLoadImm64(regX0, 2)
	b.emitCall("__joss_os_write")

	b.emitLoadStringAddr(regX1, "\n")
	b.emitLoadImm64(regX0, 2)
	b.emitLoadImm64(regX2, 1)
	b.emitCall("__joss_os_write")

	b.emitEpilog(32)
	b.defineLabel(".stderr_str_null")
	b.emitRet(regX30)

	// joss_print_bool(x0 = boolVal)
	b.defineLabel("joss_print_bool")
	b.emitProlog(16)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".print_bool_true")
	b.emitLoadStringAddr(regX0, "false")
	b.emitBranch(".print_bool_emit")
	b.defineLabel(".print_bool_true")
	b.emitLoadStringAddr(regX0, "true")
	b.defineLabel(".print_bool_emit")
	b.emitCall("joss_print_string")
	b.emitEpilog(16)

	// joss_print_i64(x0 = intVal)
	b.defineLabel("joss_print_i64")
	b.emitProlog(64)
	b.emitLoadImm64(regX1, 10)
	b.emitStrb(regX1, regSP, 63)
	b.emitLoadImm64(regX2, 62)

	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".i64_nonzero")
	b.emitLoadImm64(regX1, 48)
	b.emitStrb(regX1, regSP, 62)
	b.emitLoadImm64(regX2, 61)
	b.emitBranch(".i64_print")

	b.defineLabel(".i64_nonzero")
	b.emitLoadImm64(regX9, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condGE, ".i64_loop")
	b.emitLoadImm64(regX9, 1)
	b.emitSub(regX0, regXZR, regX0)

	b.defineLabel(".i64_loop")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".i64_sign")
	b.emitLoadImm64(regX3, 10)
	b.emitSDiv(regX4, regX0, regX3)
	b.emitMul(regX5, regX4, regX3)
	b.emitSub(regX6, regX0, regX5)
	b.emitLoadImm64(regX7, 48)
	b.emitAdd(regX6, regX6, regX7)
	b.emitAdd(regX8, regX29, regX2)
	b.emitStrb(regX6, regX8, 0)
	b.emitLoadImm64(regX7, 1)
	b.emitSub(regX2, regX2, regX7)
	b.emitMovReg(regX0, regX4)
	b.emitBranch(".i64_loop")

	b.defineLabel(".i64_sign")
	b.emitCmp(regX9, regXZR)
	b.emitBranchCond(condEQ, ".i64_print")
	b.emitLoadImm64(regX1, 45)
	b.emitAdd(regX8, regX29, regX2)
	b.emitStrb(regX1, regX8, 0)
	b.emitLoadImm64(regX7, 1)
	b.emitSub(regX2, regX2, regX7)

	b.defineLabel(".i64_print")
	b.emitLoadImm64(regX7, 1)
	b.emitAdd(regX2, regX2, regX7)
	b.emitAdd(regX1, regX29, regX2)
	b.emitLoadImm64(regX3, 64)
	b.emitSub(regX2, regX3, regX2)
	b.emitLoadImm64(regX0, 1)
	b.emitCall("__joss_os_write")

	b.emitEpilog(64)

	// joss_box_value(x0 = tag, x1 = payload) -> x0 = JossBoxedValue*
	b.defineLabel("joss_box_value")
	b.emitProlog(32)
	b.emitStr(regX0, regX29, 16)
	b.emitStr(regX1, regX29, 24)
	b.emitLoadImm64(regX0, 16)
	b.emitCall("__joss_os_alloc")
	b.emitLdr(regX1, regX29, 16)
	b.emitLdr(regX2, regX29, 24)
	b.emitLoadImm64(regX3, 0x8192A3B400000000)
	b.emitInst(0xAA030021) // orr x1, x1, x3
	b.emitStr(regX1, regX0, 0)
	b.emitStr(regX2, regX0, 8)
	b.emitEpilog(32)

	// joss_unbox_value(x0 = val) -> x0 = payload if boxed, else val
	b.defineLabel("joss_unbox_value")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_unbox_done")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".arm64_unbox_done")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm64_unbox_done")
	b.emitLdr(regX2, regX0, 0)
	b.emitLoadImm64(regX3, 0x8192A3B400000008)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condEQ, ".arm64_unbox_done") // preserve length-bearing bytes wrapper
	b.emitInst(0xD360FC43)                        // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".arm64_unbox_done")
	b.emitLdr(regX0, regX0, 8)
	b.defineLabel(".arm64_unbox_done")
	b.emitRet(regX30)

	// joss_print_f64 / joss_print_mixed
	b.defineLabel("joss_print_f64")
	b.defineLabel("joss_print_mixed")
	b.emitProlog(16)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".print_mixed_int")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".print_mixed_int")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".print_mixed_int")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".print_mixed_str")
	b.emitInst(0x92407C42) // and x2, x2, #0xFFFFFFFF (tag)
	b.emitLdr(regX0, regX0, 8)
	b.emitLoadImm64(regX4, 1)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".print_mixed_int")
	b.emitLoadImm64(regX4, 3)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".print_mixed_bool")
	b.emitLoadImm64(regX4, 4)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".print_mixed_str")
	if b.prog != nil && b.prog.Functions["__joss_decimal_format"] != nil {
		b.emitCmpImm(regX2, nativeDecimalTag)
		b.emitBranchCond(condEQ, ".print_mixed_decimal")
	}
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".print_mixed_done")
	b.defineLabel(".print_mixed_int")
	b.emitCall("joss_print_i64")
	b.emitEpilog(16)
	b.defineLabel(".print_mixed_bool")
	b.emitCall("joss_print_bool")
	b.emitEpilog(16)
	b.defineLabel(".print_mixed_str")
	b.emitCall("joss_print_string")
	b.defineLabel(".print_mixed_done")
	b.emitEpilog(16)
	if b.prog != nil && b.prog.Functions["__joss_decimal_format"] != nil {
		b.defineLabel(".print_mixed_decimal")
		b.emitCall("fn___joss_decimal_format")
		b.emitBranch(".print_mixed_str")
	}

	// __joss_rt_strcmp(x0 = s1, x1 = s2) -> x0 = 0 if equal, non-zero otherwise
	b.defineLabel("__joss_rt_strcmp")
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condEQ, ".strcmp_eq")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".strcmp_ne")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".strcmp_ne")
	b.defineLabel(".strcmp_loop")
	b.emitLdrb(regX2, regX0, 0)
	b.emitLdrb(regX3, regX1, 0)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condNE, ".strcmp_diff")
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".strcmp_eq")
	b.emitLoadImm64(regX4, 1)
	b.emitAdd(regX0, regX0, regX4)
	b.emitAdd(regX1, regX1, regX4)
	b.emitBranch(".strcmp_loop")
	b.defineLabel(".strcmp_diff")
	b.emitSub(regX0, regX2, regX3)
	b.emitRet(regX30)
	b.defineLabel(".strcmp_ne")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
	b.defineLabel(".strcmp_eq")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	// joss_is_truthy / fn_is_truthy(x0 = val) -> x0 = 1 or 0
	b.defineLabel("joss_is_truthy")
	b.defineLabel("fn_is_truthy")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".truthy_false")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".truthy_true")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".truthy_true")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".truthy_check_raw")
	b.emitInst(0x92407C42) // and x2, x2, #0xFFFFFFFF (extract 32-bit tag)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".truthy_false") // tag == 0 -> JOSS_TAG_NULL
	b.emitLdr(regX0, regX0, 8)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".truthy_false")
	if b.prog != nil && b.prog.Functions["__joss_decimal_truthy"] != nil {
		b.emitCmpImm(regX2, nativeDecimalTag)
		b.emitBranchCond(condNE, ".truthy_non_decimal")
		b.emitBranch("fn___joss_decimal_truthy")
		b.defineLabel(".truthy_non_decimal")
	}
	b.emitLoadImm64(regX4, 4) // JOSS_TAG_STRING
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".truthy_check_string")
	b.emitCmpImm(regX2, 6) // JOSS_TAG_MAP
	b.emitBranchCond(condEQ, ".truthy_map")
	b.emitBranch(".truthy_true")
	b.defineLabel(".truthy_check_raw")
	b.emitLoadImm64(regX4, arm64MapMagic)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condNE, ".truthy_check_cstr")
	b.defineLabel(".truthy_map")
	b.emitLdr(regX2, regX0, 16) // map count
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".truthy_false")
	b.emitBranch(".truthy_true")
	b.defineLabel(".truthy_check_string")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".truthy_true")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".truthy_true")
	b.defineLabel(".truthy_check_cstr")
	b.emitLdrb(regX2, regX0, 0)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".truthy_false")
	b.defineLabel(".truthy_true")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
	b.defineLabel(".truthy_false")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	// joss_is_empty / fn_is_empty / fn_empty(x0 = val) -> x0 = 1 or 0
	b.defineLabel("joss_is_empty")
	b.defineLabel("fn_is_empty")
	b.defineLabel("fn_empty")
	b.emitProlog(16)
	b.emitCall("joss_is_truthy")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".empty_true")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(16)
	b.defineLabel(".empty_true")
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(16)

	if b.hasRelocTarget("joss_is_not_null", "fn_is_not_null") {
		// joss_is_not_null(x0 = val) -> x0 = 0 (null) or 1 (not null)
		b.defineLabel("joss_is_not_null")
		b.defineLabel("fn_is_not_null")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm64_not_null_false")
		b.emitLoadImm64(regX1, 0x400000)
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condLT, ".arm64_not_null_true")
		b.emitInst(0xD370FC10) // lsr x16, x0, #48
		b.emitCmp(regX16, regXZR)
		b.emitBranchCond(condNE, ".arm64_not_null_true")
		b.emitLdr(regX2, regX0, 0)
		b.emitLoadImm64(regX3, 0x8192A3B400000000)
		b.emitCmp(regX2, regX3)
		b.emitBranchCond(condEQ, ".arm64_not_null_false")
		b.defineLabel(".arm64_not_null_true")
		b.emitLoadImm64(regX0, 1)
		b.emitRet(regX30)
		b.defineLabel(".arm64_not_null_false")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}

	// fn_is_string(x0 = val) -> x0 = 1 if string/boxed-string pointer, 0 otherwise
	b.defineLabel("fn_is_string")
	b.emitProlog(32)
	b.emitStr(regX0, regX29, 16)
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".is_str_false")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".is_str_false")
	b.emitCall("fn_is_array")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".is_str_false")
	b.emitLdr(regX0, regX29, 16)
	b.emitCall("fn_is_map")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".is_str_false")
	b.emitLdr(regX0, regX29, 16)
	b.emitLdr(regX2, regX0, 0)
	b.emitLoadImm64(regX3, arm64MapMagic)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condEQ, ".is_str_false")
	b.emitLoadImm64(regX3, 0x4A0550024A055002)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condEQ, ".is_str_false")
	b.emitLoadImm64(regX3, 0xA11A4001A11A4001)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condEQ, ".is_str_false")
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".is_str_true")
	b.emitInst(0x92407C43) // and x3, x2, #0xffffffff
	b.emitCmpImm(regX3, 4) // JOSS_TAG_STRING
	b.emitBranchCond(condEQ, ".is_str_true")
	b.emitCmpImm(regX3, 8) // JOSS_TAG_BYTES
	b.emitBranchCond(condEQ, ".is_str_true")
	b.defineLabel(".is_str_false")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(32)
	b.defineLabel(".is_str_true")
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(32)

	// fn_is_int(x0 = val) -> x0 = 1 if unboxed int or boxed int (0x8192A3B400000001), 0 otherwise
	b.defineLabel("fn_is_int")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".is_int_true")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".is_int_true")
	b.emitLdr(regX2, regX0, 0)
	b.emitLoadImm64(regX3, 0x8192A3B400000001)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condEQ, ".is_int_true")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)
	b.defineLabel(".is_int_true")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)

	// __joss_os_alloc(x0 = size) -> x0 = zeroed memory pointer
	// Fast 4 MiB bump-pointer arena for allocations <= 65536 bytes (parity with x86_64);
	// falls back to the platform page allocator for larger allocations.
	b.defineLabel("__joss_os_alloc")
	b.emitProlog(32)
	b.emitLoadImm64(regX1, 16)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condGE, ".os_alloc_align")
	b.emitMovReg(regX0, regX1)
	b.defineLabel(".os_alloc_align")
	// Align size up to 8 bytes: x0 = (x0 + 7) & ~7
	b.emitAddImm(regX0, regX0, 7)
	b.emitInst(0x927DF000) // and x0, x0, #-8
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
		b.emitInst(0x9A9F27E0) // cset x0, cc
	} else {
		b.emitCmp(regX1, regXZR)
		b.emitBranchCond(condEQ, ".arm_free_pages_invalid_size")
		b.emitLoadImm64(regX8, 215) // SYS_munmap
		b.emitSyscall()
		b.emitCmp(regX0, regXZR)
		b.emitInst(0x9A9F17E0) // cset x0, eq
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

	// joss_to_string / fn_to_string / fn_strval (x0 = val)
	b.defineLabel("joss_to_string")
	b.defineLabel("fn_to_string")
	b.defineLabel("fn_strval")
	// Unbox if 0x400000 <= x0 < (1 << 48)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".tostr_convert_int")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".tostr_convert_int")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".tostr_convert_int")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".tostr_check_ptr")
	b.emitInst(0x92407C42)    // and x2, x2, #0xFFFFFFFF (tag)
	b.emitLoadImm64(regX4, 8) // tag == 8 (JOSS_TAG_BYTES)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".tostr_ret_fast")
	b.emitLdr(regX0, regX0, 8)
	b.emitCmp(regX2, regXZR) // tag == 0 (JOSS_TAG_NULL)
	b.emitBranchCond(condEQ, ".tostr_boxed_null")
	if b.prog != nil && b.prog.Functions["__joss_decimal_format"] != nil {
		b.emitCmpImm(regX2, nativeDecimalTag)
		b.emitBranchCond(condNE, ".tostr_non_decimal")
		b.emitBranch("fn___joss_decimal_format")
		b.defineLabel(".tostr_non_decimal")
	}
	b.emitLoadImm64(regX4, 1) // tag == 1 (JOSS_TAG_INT)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".tostr_convert_int")
	b.emitLoadImm64(regX4, 2) // tag == 2 (JOSS_TAG_FLOAT)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, "joss_f64_to_string")
	b.emitLoadImm64(regX4, 3) // tag == 3 (JOSS_TAG_BOOL)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".tostr_boxed_bool")
	b.emitLoadImm64(regX4, 4) // tag == 4 (JOSS_TAG_STRING)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".tostr_boxed_str")
	b.emitBranch(".tostr_convert_int")
	b.defineLabel(".tostr_boxed_null")
	b.emitLoadStringAddr(regX0, "")
	b.emitRet(regX30)
	b.defineLabel(".tostr_boxed_bool")
	b.defineLabel("joss_bool_to_str")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".tostr_bool_false")
	b.emitLoadStringAddr(regX0, "true")
	b.emitRet(regX30)
	b.defineLabel(".tostr_bool_false")
	b.emitLoadStringAddr(regX0, "false")
	b.emitRet(regX30)
	b.defineLabel(".tostr_boxed_str")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".tostr_boxed_null")
	b.emitRet(regX30)
	b.defineLabel(".tostr_check_ptr")
	// If x0 >= 0x400000 and (x0 >> 47) == 0, it is already a string pointer in rodata or heap, return it
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".tostr_convert_int")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condEQ, ".tostr_ret_fast")
	b.defineLabel("joss_i64_to_str")
	b.defineLabel("fn_joss_i64_to_str")
	b.defineLabel(".tostr_convert_int")

	b.emitProlog(64)
	b.emitStr(regX0, regSP, 16) // [sp, 16] = val

	b.emitLoadImm64(regX0, 32)
	b.emitCall("__joss_os_alloc")
	b.emitStr(regX0, regSP, 24) // [sp, 24] = origBuf
	b.emitStr(regX0, regSP, 32) // [sp, 32] = outPtr (current write cursor)

	b.emitLdr(regX1, regSP, 16) // x1 = val
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condNE, ".tostr_nonzero")

	// val == 0: write '0', '\0'
	b.emitLoadImm64(regX2, 0x30) // '0'
	b.emitStrb(regX2, regX0, 0)
	b.emitStrb(regXZR, regX0, 1)
	b.emitEpilog(64)

	b.defineLabel(".tostr_nonzero")
	// If val < 0: write '-', neg val, outPtr++
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condGE, ".tostr_pos")
	b.emitLoadImm64(regX2, 0x2D) // '-'
	b.emitStrb(regX2, regX0, 0)
	b.emitLoadImm64(regX3, 1)
	b.emitAdd(regX0, regX0, regX3)
	b.emitStr(regX0, regSP, 32)     // outPtr++
	b.emitSub(regX1, regXZR, regX1) // x1 = -x1

	b.defineLabel(".tostr_pos")
	// Digits loop: extract backwards from sp+60 down to sp+40
	b.emitLoadImm64(regX4, 60)
	b.emitAdd(regX9, regX29, regX4) // x9 = stack cursor (starts at sp+60)
	b.emitLoadImm64(regX10, 10)

	b.defineLabel(".tostr_digits")
	b.emitUDiv(regX2, regX1, regX10) // x2 = x1 / 10
	b.emitMul(regX3, regX2, regX10)  // x3 = x2 * 10
	b.emitSub(regX4, regX1, regX3)   // x4 = x1 - x3 (digit 0..9)
	b.emitLoadImm64(regX5, 0x30)     // '0'
	b.emitAdd(regX4, regX4, regX5)
	b.emitLoadImm64(regX5, 1)
	b.emitSub(regX9, regX9, regX5) // x9--
	b.emitStrb(regX4, regX9, 0)    // [x9] = digit
	b.emitMovReg(regX1, regX2)     // x1 = x2 (quotient)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condNE, ".tostr_digits")

	// Copy digits from x9 to [sp, 32] until x9 == sp + 60
	b.emitLdr(regX8, regSP, 32) // x8 = outPtr
	b.emitLoadImm64(regX7, 60)
	b.emitAdd(regX7, regX29, regX7) // x7 = sp + 60

	b.defineLabel(".tostr_copy")
	b.emitCmp(regX9, regX7)
	b.emitBranchCond(condGE, ".tostr_copy_done")
	b.emitLdrb(regX4, regX9, 0)
	b.emitStrb(regX4, regX8, 0)
	b.emitLoadImm64(regX5, 1)
	b.emitAdd(regX9, regX9, regX5)
	b.emitAdd(regX8, regX8, regX5)
	b.emitBranch(".tostr_copy")

	b.defineLabel(".tostr_copy_done")
	b.emitStrb(regXZR, regX8, 0) // null-terminate string
	b.emitLdr(regX0, regSP, 24)  // return origBuf
	b.emitEpilog(64)

	b.defineLabel(".tostr_ret_fast")
	b.emitRet(regX30)

	// joss_f64_to_string(x0 = float64_bits) -> x0 = heap-allocated string buffer
	b.defineLabel("joss_f64_to_string")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)

	b.emitMovReg(regX19, regX0)  // x19 = float bits
	b.emitFmovFromGen(0, regX19) // d0 = val
	b.emitFcvtzs(regX20, 0)      // x20 = int(val)
	b.emitMovReg(regX0, regX20)
	b.emitCall("joss_i64_to_str") // x0 = 32-byte buffer with int part
	b.emitMovReg(regX21, regX0)   // x21 = origBuf
	b.emitMovReg(regX22, regX0)   // x22 = cursor

	b.defineLabel(".arm64_f64_find_null")
	b.emitLdrb(regX1, regX22, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm64_f64_found_null")
	b.emitAddImm(regX22, regX22, 1)
	b.emitBranch(".arm64_f64_find_null")
	b.defineLabel(".arm64_f64_found_null")

	b.emitLoadImm64(regX1, 0x2E) // '.'
	b.emitStrb(regX1, regX22, 0)
	b.emitAddImm(regX22, regX22, 1)

	b.emitFmovFromGen(0, regX19) // d0 = val
	b.emitScvtf(1, regX20)       // d1 = float(intPart)
	b.emitFsub(0, 0, 1)          // d0 = frac
	b.emitLoadImm64(regX1, 0)
	b.emitFmovFromGen(2, regX1) // d2 = 0.0
	b.emitFcmp(0, 2)
	b.emitBranchCond(condGE, ".arm64_f64_frac_pos")
	b.emitFneg(0, 0)
	b.defineLabel(".arm64_f64_frac_pos")
	b.emitLoadImm64(regX1, 0x40C3880000000000) // 10000.0
	b.emitFmovFromGen(1, regX1)
	b.emitFmul(0, 0, 1)    // d0 = abs(frac) * 10000.0
	b.emitFcvtzs(regX1, 0) // x1 = 4-digit int

	b.emitStrb(regXZR, regX22, 4) // null terminator
	b.emitLoadImm64(regX2, 3)     // write index 3..0
	b.emitLoadImm64(regX3, 10)
	b.defineLabel(".arm64_f64_frac_loop")
	b.emitUDiv(regX4, regX1, regX3)
	b.emitMul(regX5, regX4, regX3)
	b.emitSub(regX6, regX1, regX5)
	b.emitAddImm(regX6, regX6, 0x30) // '0'
	b.emitAdd(regX7, regX22, regX2)
	b.emitStrb(regX6, regX7, 0)
	b.emitMovReg(regX1, regX4)
	b.emitLoadImm64(regX7, 1)
	b.emitSub(regX2, regX2, regX7)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condGE, ".arm64_f64_frac_loop")

	b.emitMovReg(regX0, regX21)
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitEpilog(64)

	b.defineLabel("joss_str_concat_i64")
	b.emitProlog(32)
	b.emitStr(regX0, regSP, 16)
	b.emitMovReg(regX0, regX1)
	b.emitCall("joss_i64_to_str")
	b.emitMovReg(regX1, regX0)
	b.emitLdr(regX0, regSP, 16)
	b.emitCall("joss_str_concat")
	b.emitEpilog(32)

	b.defineLabel("joss_str_concat")
	b.defineLabel("fn_str_concat")
	b.defineLabel("joss_i64_str_concat")
	b.defineLabel("joss_str_concat_f64")
	b.defineLabel("joss_f64_str_concat")
	b.emitProlog(64)
	b.emitStr(regX0, regSP, 16)
	b.emitStr(regX1, regSP, 24)
	b.emitLoadImm64(regX8, 0)
	b.emitStr(regX8, regSP, 48) // binary flag
	b.emitLoadImm64(regX2, 0x400000)
	b.emitCmp(regX0, regX2)
	b.emitBranchCond(condLT, ".arm_concat_a_text")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm_concat_a_text")
	b.emitLdr(regX2, regX0, 0)
	b.emitLoadImm64(regX3, 0x8192A3B400000008)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condNE, ".arm_concat_a_text")
	b.emitLoadImm64(regX8, 1)
	b.emitStr(regX8, regSP, 48)
	b.emitLdr(regX2, regX0, 8)
	b.emitStr(regX2, regSP, 16)
	b.emitLdr(regX2, regX0, 16)
	b.emitStr(regX2, regSP, 32)
	b.emitBranch(".arm_concat_a_ready")
	b.defineLabel(".arm_concat_a_text")
	b.emitCall("__joss_rt_strlen")
	b.emitStr(regX0, regSP, 32) // len1
	b.defineLabel(".arm_concat_a_ready")
	b.emitLdr(regX0, regSP, 24)
	b.emitLoadImm64(regX2, 0x400000)
	b.emitCmp(regX0, regX2)
	b.emitBranchCond(condLT, ".arm_concat_b_text")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm_concat_b_text")
	b.emitLdr(regX2, regX0, 0)
	b.emitLoadImm64(regX3, 0x8192A3B400000008)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condNE, ".arm_concat_b_text")
	b.emitLoadImm64(regX8, 1)
	b.emitStr(regX8, regSP, 48)
	b.emitLdr(regX2, regX0, 8)
	b.emitStr(regX2, regSP, 24)
	b.emitLdr(regX2, regX0, 16)
	b.emitStr(regX2, regSP, 40)
	b.emitBranch(".arm_concat_b_ready")
	b.defineLabel(".arm_concat_b_text")
	b.emitCall("__joss_rt_strlen")
	b.emitStr(regX0, regSP, 40) // len2
	b.defineLabel(".arm_concat_b_ready")
	b.emitLdr(regX0, regSP, 40)
	b.emitLdr(regX1, regSP, 32)
	b.emitAdd(regX0, regX0, regX1)
	b.emitLoadImm64(regX2, 1)
	b.emitAdd(regX0, regX0, regX2)
	b.emitLdr(regX8, regSP, 48)
	b.emitCmp(regX8, regXZR)
	b.emitBranchCond(condEQ, ".arm_concat_alloc")
	b.emitAddImm(regX0, regX0, 24)
	b.defineLabel(".arm_concat_alloc")
	b.emitCall("__joss_os_alloc")
	b.emitStr(regX0, regSP, 56) // return pointer
	b.emitMovReg(regX5, regX0)  // dstBuf
	b.emitLdr(regX8, regSP, 48)
	b.emitCmp(regX8, regXZR)
	b.emitBranchCond(condEQ, ".arm_concat_header_done")
	b.emitLoadImm64(regX8, 0x8192A3B400000008)
	b.emitStr(regX8, regX0, 0)
	b.emitAddImm(regX5, regX0, 24)
	b.emitStr(regX5, regX0, 8)
	b.emitLdr(regX1, regSP, 32)
	b.emitLdr(regX2, regSP, 40)
	b.emitAdd(regX1, regX1, regX2)
	b.emitStr(regX1, regX0, 16)
	b.defineLabel(".arm_concat_header_done")
	b.emitLdr(regX1, regSP, 16) // s1
	b.emitLdr(regX2, regSP, 32) // len1
	b.emitLoadImm64(regX3, 0)
	b.defineLabel(".concat_cp1")
	b.emitCmp(regX3, regX2)
	b.emitBranchCond(condGE, ".concat_cp2_init")
	b.emitAdd(regX6, regX1, regX3)
	b.emitLdrb(regX7, regX6, 0)
	b.emitAdd(regX6, regX5, regX3)
	b.emitStrb(regX7, regX6, 0)
	b.emitLoadImm64(regX4, 1)
	b.emitAdd(regX3, regX3, regX4)
	b.emitBranch(".concat_cp1")
	b.defineLabel(".concat_cp2_init")
	b.emitLdr(regX1, regSP, 24) // s2
	b.emitLdr(regX2, regSP, 40) // len2
	b.emitLdr(regX8, regSP, 32) // len1
	b.emitLoadImm64(regX3, 0)
	b.defineLabel(".concat_cp2")
	b.emitCmp(regX3, regX2)
	b.emitBranchCond(condGE, ".concat_done")
	b.emitAdd(regX6, regX1, regX3)
	b.emitLdrb(regX7, regX6, 0)
	b.emitAdd(regX6, regX5, regX8)
	b.emitAdd(regX6, regX6, regX3)
	b.emitStrb(regX7, regX6, 0)
	b.emitLoadImm64(regX4, 1)
	b.emitAdd(regX3, regX3, regX4)
	b.emitBranch(".concat_cp2")
	b.defineLabel(".concat_done")
	b.emitAdd(regX6, regX5, regX8)
	b.emitAdd(regX6, regX6, regX2)
	b.emitStrb(regXZR, regX6, 0)
	b.emitLdr(regX0, regSP, 56)
	b.emitEpilog(64)

	// Object, Array, and Map core helpers for AArch64
	b.defineLabel("joss_obj_new")
	b.emitProlog(32)
	b.emitStr(regX0, regSP, 16)
	b.emitLoadImm64(regX0, 256)
	b.emitCall("__joss_os_alloc")
	b.emitLdr(regX1, regSP, 16)
	b.emitStr(regX1, regX0, 0)
	b.emitEpilog(32)

	b.defineLabel("joss_obj_get_field_i64")
	b.defineLabel("joss_obj_get_field_str")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".obj_get_null")
	b.emitProlog(48)
	b.emitStr(regX0, regSP, 16) // obj
	b.emitStr(regX1, regSP, 24) // key
	b.emitCall("joss_unbox_value")
	b.emitStr(regX0, regSP, 16) // unboxed obj
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".obj_get_notfound")
	b.emitLdr(regX2, regX0, 8)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".obj_get_notfound")
	b.emitStr(regX2, regSP, 32) // currNode
	b.emitLdr(regX0, regSP, 24)
	b.emitCall("joss_unbox_value")
	b.emitStr(regX0, regSP, 24) // unboxed key

	b.defineLabel(".obj_get_loop")
	b.emitLdr(regX2, regSP, 32)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".obj_get_notfound")
	b.emitLdr(regX3, regX2, 0)  // nodeKey
	b.emitLdr(regX1, regSP, 24) // key
	b.emitCmp(regX3, regX1)
	b.emitBranchCond(condEQ, ".obj_get_found")
	b.emitLoadImm64(regX4, 0x10000)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condLT, ".obj_get_next")
	b.emitInst(0xD370FC70) // lsr x16, x3, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".obj_get_next")
	b.emitCmp(regX1, regX4)
	b.emitBranchCond(condLT, ".obj_get_next")
	b.emitInst(0xD370FC30) // lsr x16, x1, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".obj_get_next")
	b.emitMovReg(regX0, regX3)
	b.emitCall("__joss_rt_strcmp")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".obj_get_found")

	b.defineLabel(".obj_get_next")
	b.emitLdr(regX2, regSP, 32)
	b.emitLdr(regX2, regX2, 16) // next
	b.emitStr(regX2, regSP, 32)
	b.emitBranch(".obj_get_loop")

	b.defineLabel(".obj_get_found")
	b.emitLdr(regX2, regSP, 32)
	b.emitLdr(regX0, regX2, 8) // node.val
	b.emitEpilog(48)

	b.defineLabel(".obj_get_notfound")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(48)

	b.defineLabel(".obj_get_null")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	b.defineLabel("joss_obj_set_field_i64")
	b.defineLabel("joss_obj_set_field_str")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".obj_set_ret")
	b.emitProlog(64)
	b.emitStr(regX0, regSP, 16) // obj
	b.emitStr(regX1, regSP, 24) // key
	b.emitStr(regX2, regSP, 32) // val
	b.emitCall("joss_unbox_value")
	b.emitStr(regX0, regSP, 16)  // unboxed obj
	b.emitLdr(regX4, regX0, 8)   // head
	b.emitStr(regX4, regSP, 40)  // currNode
	b.emitStr(regXZR, regSP, 48) // prevNode
	b.emitLdr(regX0, regSP, 24)
	b.emitCall("joss_unbox_value")
	b.emitStr(regX0, regSP, 24) // unboxed key

	b.defineLabel(".obj_set_loop")
	b.emitLdr(regX2, regSP, 40)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".obj_set_alloc")
	b.emitLdr(regX3, regX2, 0)  // nodeKey
	b.emitLdr(regX1, regSP, 24) // key
	b.emitCmp(regX3, regX1)
	b.emitBranchCond(condEQ, ".obj_set_update")
	b.emitLoadImm64(regX4, 0x10000)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condLT, ".obj_set_next")
	b.emitInst(0xD370FC70) // lsr x16, x3, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".obj_set_next")
	b.emitCmp(regX1, regX4)
	b.emitBranchCond(condLT, ".obj_set_next")
	b.emitInst(0xD370FC30) // lsr x16, x1, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".obj_set_next")
	b.emitMovReg(regX0, regX3)
	b.emitCall("__joss_rt_strcmp")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".obj_set_update")
	// Keep string keys in the same lexical order as foreach in pkg/core.
	b.emitBranchCond(condGT, ".obj_set_alloc")

	b.defineLabel(".obj_set_next")
	b.emitLdr(regX2, regSP, 40)
	b.emitStr(regX2, regSP, 48)
	b.emitLdr(regX2, regX2, 16)
	b.emitStr(regX2, regSP, 40)
	b.emitBranch(".obj_set_loop")

	b.defineLabel(".obj_set_update")
	b.emitLdr(regX2, regSP, 40) // currNode
	b.emitLdr(regX3, regSP, 32) // val
	b.emitStr(regX3, regX2, 8)  // currNode.val = val
	b.emitEpilog(64)

	b.defineLabel(".obj_set_alloc")
	b.emitLoadImm64(regX0, 24)
	b.emitCall("__joss_os_alloc")
	b.emitLdr(regX1, regSP, 24) // key
	b.emitLdr(regX2, regSP, 32) // val
	b.emitLdr(regX3, regSP, 16) // obj
	b.emitStr(regX1, regX0, 0)
	b.emitStr(regX2, regX0, 8)
	b.emitLdr(regX4, regSP, 40) // successor
	b.emitStr(regX4, regX0, 16)
	b.emitLdr(regX5, regSP, 48) // predecessor
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condEQ, ".obj_set_insert_head")
	b.emitStr(regX0, regX5, 16)
	b.emitBranch(".obj_set_count")
	b.defineLabel(".obj_set_insert_head")
	b.emitStr(regX0, regX3, 8)
	b.defineLabel(".obj_set_count")
	b.emitLdr(regX5, regX3, 0)
	b.emitLoadImm64(regX6, arm64MapMagic)
	b.emitCmp(regX5, regX6)
	b.emitBranchCond(condNE, ".obj_set_skip_cnt")
	b.emitLdr(regX5, regX3, 16)
	b.emitAddImm(regX5, regX5, 1)
	b.emitStr(regX5, regX3, 16)
	b.defineLabel(".obj_set_skip_cnt")
	b.emitEpilog(64)

	b.defineLabel(".obj_set_ret")
	b.emitRet(regX30)

	b.defineLabel("joss_arr_new")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0) // requested capacity
	b.emitLoadImm64(regX1, 64)
	b.emitCmp(regX19, regX1)
	b.emitBranchCond(condCS, ".arm64_array_capacity_ready")
	b.emitMovReg(regX19, regX1)
	b.defineLabel(".arm64_array_capacity_ready")
	b.emitLoadImm64(regX0, 24) // [len, cap, dataPtr]
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX20, regX0)
	b.emitLoadImm64(regX1, 8)
	b.emitMul(regX0, regX19, regX1)
	b.emitCall("__joss_os_alloc")
	b.emitStr(regXZR, regX20, 0) // length = 0
	b.emitStr(regX19, regX20, 8) // capacity
	b.emitStr(regX0, regX20, 16) // dataPtr
	b.emitMovReg(regX0, regX20)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)

	// __joss_arr_ensure_cap(x0 = hdr, x1 = needed_cap)
	b.defineLabel("__joss_arr_ensure_cap")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arr_ensure_ret")
	b.emitLdr(regX2, regX0, 8) // current cap
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condLS, ".arr_ensure_ret")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	b.emitStr(regX22, regSP, 40)
	b.emitMovReg(regX19, regX0)
	b.emitAdd(regX20, regX2, regX2) // cap * 2
	b.emitCmp(regX20, regX1)
	b.emitBranchCond(condCS, ".arr_ensure_min_ok")
	b.emitMovReg(regX20, regX1)
	b.defineLabel(".arr_ensure_min_ok")
	b.emitLoadImm64(regX2, 16)
	b.emitCmp(regX20, regX2)
	b.emitBranchCond(condCS, ".arr_ensure_cap_ok")
	b.emitMovReg(regX20, regX2)
	b.defineLabel(".arr_ensure_cap_ok")
	b.emitLoadImm64(regX2, 8)
	b.emitMul(regX0, regX20, regX2)
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX21, regX0)  // newData
	b.emitLdr(regX2, regX19, 0)  // len
	b.emitLdr(regX3, regX19, 16) // oldData
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condEQ, ".arr_ensure_copy_done")
	b.emitLoadImm64(regX4, 0)
	b.defineLabel(".arr_ensure_copy_loop")
	b.emitCmp(regX4, regX2)
	b.emitBranchCond(condCS, ".arr_ensure_copy_done")
	b.emitLoadImm64(regX6, 8)
	b.emitMul(regX5, regX4, regX6)
	b.emitAdd(regX6, regX3, regX5)
	b.emitLdr(regX7, regX6, 0)
	b.emitAdd(regX6, regX21, regX5)
	b.emitStr(regX7, regX6, 0)
	b.emitAddImm(regX4, regX4, 1)
	b.emitBranch(".arr_ensure_copy_loop")
	b.defineLabel(".arr_ensure_copy_done")
	b.emitStr(regX20, regX19, 8)
	b.emitStr(regX21, regX19, 16)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.emitLdr(regX22, regSP, 40)
	b.emitEpilog(48)
	b.defineLabel(".arr_ensure_ret")
	b.emitRet(regX30)

	b.defineLabel("joss_map_new")
	b.emitProlog(16)
	b.emitLoadImm64(regX0, 24) // magic, linked-list head, count
	b.emitCall("__joss_os_alloc")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_map_new_done")
	b.emitLoadImm64(regX1, arm64MapMagic)
	b.emitStr(regX1, regX0, 0)
	b.defineLabel(".arm64_map_new_done")
	b.emitEpilog(16)

	b.defineLabel("joss_arr_len")
	b.defineLabel("joss_map_len")
	b.defineLabel("fn_joss_map_len")
	b.defineLabel("fn_len")
	b.defineLabel("fn_count")
	b.emitProlog(16)
	b.emitCall("joss_unbox_value")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arr_len_zero")
	b.emitLdr(regX1, regX0, 0)
	b.emitLoadImm64(regX2, arm64MapMagic)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condNE, ".arm64_length_ready")
	b.emitLdr(regX1, regX0, 16)
	b.defineLabel(".arm64_length_ready")
	b.emitMovReg(regX0, regX1)
	b.emitEpilog(16)
	b.defineLabel(".arr_len_zero")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(16)

	// fn_strlen(x0 = UTF-8 string) -> x0 = Unicode code-point count.
	// Keep this separate from __joss_rt_strlen, which returns byte length for I/O.
	b.defineLabel("fn_strlen")
	b.emitLoadImm64(regX1, 0) // byte offset
	b.emitLoadImm64(regX2, 0) // rune count
	b.emitLoadImm64(regX3, 0x400000)
	b.emitCmp(regX0, regX3)
	b.emitBranchCond(condLT, ".strlen_rune_done")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".strlen_rune_done")
	b.emitLdr(regX3, regX0, 0)
	b.emitLoadImm64(regX4, 0x8192A3B400000008)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".strlen_rune_loop")
	b.emitLdr(regX0, regX0, 16)
	b.emitRet(regX30)
	b.defineLabel(".strlen_rune_loop")
	b.emitAdd(regX3, regX0, regX1)
	b.emitLdrb(regX4, regX3, 0)
	b.emitCmpImm(regX4, 0)
	b.emitBranchCond(condEQ, ".strlen_rune_done")
	b.emitLoadImm64(regX5, 0xC0)
	b.emitLoadImm64(regX7, 0x80)
	b.emitAndW(regX6, regX4, regX5)
	b.emitCmp(regX6, regX7)
	b.emitBranchCond(condEQ, ".strlen_rune_next") // UTF-8 continuation byte
	b.emitAddImm(regX2, regX2, 1)
	b.defineLabel(".strlen_rune_next")
	b.emitAddImm(regX1, regX1, 1)
	b.emitBranch(".strlen_rune_loop")
	b.defineLabel(".strlen_rune_done")
	b.emitMovReg(regX0, regX2)
	b.emitRet(regX30)

	b.defineLabel("joss_arr_push_i64")
	b.defineLabel("fn_array_push")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arr_push_ret")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0)
	b.emitMovReg(regX20, regX1)
	b.emitLdr(regX1, regX19, 0)
	b.emitAddImm(regX1, regX1, 1)
	b.emitMovReg(regX0, regX19)
	b.emitCall("__joss_arr_ensure_cap")
	b.emitLdr(regX2, regX19, 0)  // len
	b.emitLdr(regX3, regX19, 16) // dataPtr
	b.emitLoadImm64(regX4, 8)
	b.emitMul(regX4, regX2, regX4)
	b.emitAdd(regX4, regX3, regX4)
	b.emitStr(regX20, regX4, 0)
	b.emitAddImm(regX2, regX2, 1)
	b.emitStr(regX2, regX19, 0)
	b.emitMovReg(regX0, regX19) // push returns the array, including after growth.
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)
	b.defineLabel(".arr_push_ret")
	b.emitRet(regX30)

	b.defineLabel("joss_arr_get_i64")
	b.defineLabel("joss_arr_get_str")
	b.emitProlog(32)
	b.emitStr(regX1, regSP, 16)
	b.emitCall("joss_unbox_value")
	b.emitStr(regX0, regSP, 24)
	b.emitLdr(regX0, regSP, 16)
	b.emitCall("joss_unbox_value")
	b.emitMovReg(regX1, regX0)
	b.emitLdr(regX0, regSP, 24)
	b.emitLoadImm64(regX2, 0x10000)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condLT, ".arr_get_by_idx")
	b.emitInst(0xD370FC30) // lsr x16, x1, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arr_get_by_idx")
	b.emitCall("joss_map_get_i64")
	b.emitEpilog(32)
	b.defineLabel(".arr_get_by_idx")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arr_get_zero")
	b.emitLdr(regX2, regX0, 0) // len
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condCS, ".arr_get_zero")
	b.emitLdr(regX3, regX0, 16) // dataPtr
	b.emitLoadImm64(regX4, 8)
	b.emitMul(regX4, regX1, regX4)
	b.emitAdd(regX4, regX3, regX4)
	b.emitLdr(regX0, regX4, 0)
	b.emitEpilog(32)
	b.defineLabel(".arr_get_zero")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(32)

	// fn_array_pop returns the last element without changing the array.
	b.defineLabel("fn_array_pop")
	b.emitProlog(16)
	b.emitCall("joss_unbox_value")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arr_pop_zero")
	b.emitLdr(regX1, regX0, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condLE, ".arr_pop_zero")
	b.emitSubImm(regX1, regX1, 1)
	b.emitCall("joss_arr_get_i64")
	b.emitEpilog(16)
	b.defineLabel(".arr_pop_zero")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(16)

	b.defineLabel("joss_arr_set_i64")
	b.defineLabel("joss_arr_set_str")
	b.emitProlog(48)
	b.emitStr(regX1, regSP, 16)
	b.emitStr(regX2, regSP, 24)
	b.emitCall("joss_unbox_value")
	b.emitStr(regX0, regSP, 32)
	b.emitLdr(regX0, regSP, 16)
	b.emitCall("joss_unbox_value")
	b.emitMovReg(regX1, regX0)
	b.emitLdr(regX0, regSP, 32)
	b.emitLdr(regX2, regSP, 24)
	b.emitLoadImm64(regX3, 0x10000)
	b.emitCmp(regX1, regX3)
	b.emitBranchCond(condLT, ".arr_set_by_idx")
	b.emitInst(0xD370FC30) // lsr x16, x1, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arr_set_by_idx")
	b.emitCall("joss_map_set_i64")
	b.emitEpilog(48)
	b.defineLabel(".arr_set_by_idx")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arr_set_ret")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condLT, ".arr_set_ret")
	b.emitStr(regX0, regSP, 32)
	b.emitStr(regX1, regSP, 16)
	b.emitStr(regX2, regSP, 24)
	b.emitAddImm(regX1, regX1, 1)
	b.emitCall("__joss_arr_ensure_cap")
	b.emitLdr(regX0, regSP, 32)
	b.emitLdr(regX1, regSP, 16)
	b.emitLdr(regX2, regSP, 24)
	b.emitLdr(regX3, regX0, 0)
	b.emitAddImm(regX4, regX1, 1)
	b.emitCmp(regX4, regX3)
	b.emitBranchCond(condLS, ".arr_set_len_ok")
	b.emitStr(regX4, regX0, 0)
	b.defineLabel(".arr_set_len_ok")
	b.emitLdr(regX3, regX0, 16) // dataPtr
	b.emitLoadImm64(regX4, 8)
	b.emitMul(regX4, regX1, regX4)
	b.emitAdd(regX4, regX3, regX4)
	b.emitStr(regX2, regX4, 0)
	b.defineLabel(".arr_set_ret")
	b.emitEpilog(48)

	b.defineLabel("joss_map_get_i64")
	b.defineLabel("joss_map_get_str")
	b.emitBranch("joss_obj_get_field_i64")

	b.defineLabel("joss_map_set_i64")
	b.defineLabel("joss_map_set_str")
	b.emitBranch("joss_obj_set_field_i64")

	// Remove a map/object entry by unlinking its node from the chain.
	b.defineLabel("joss_map_delete_i64")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".map_delete_null")
	b.emitProlog(48)
	b.emitStr(regX0, regSP, 16) // map/object
	b.emitStr(regX1, regSP, 24) // key
	b.emitLoadImm64(regX2, 0)
	b.emitStr(regX2, regSP, 32) // previous = nil
	b.emitLdr(regX2, regX0, 8)  // current = head
	b.emitStr(regX2, regSP, 40)
	b.defineLabel(".map_delete_loop")
	b.emitLdr(regX2, regSP, 40)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".map_delete_done")
	b.emitLdr(regX3, regX2, 0)  // node key
	b.emitLdr(regX1, regSP, 24) // requested key
	b.emitCmp(regX3, regX1)
	b.emitBranchCond(condEQ, ".map_delete_found")
	b.emitLoadImm64(regX4, 0x10000)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condLT, ".map_delete_next")
	b.emitInst(0xD370FC70) // lsr x16, x3, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".map_delete_next")
	b.emitCmp(regX1, regX4)
	b.emitBranchCond(condLT, ".map_delete_next")
	b.emitInst(0xD370FC30) // lsr x16, x1, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".map_delete_next")
	b.emitMovReg(regX0, regX3)
	b.emitCall("__joss_rt_strcmp")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".map_delete_found")
	b.defineLabel(".map_delete_next")
	b.emitLdr(regX2, regSP, 40)
	b.emitStr(regX2, regSP, 32) // previous = current
	b.emitLdr(regX2, regX2, 16) // current = current.next
	b.emitStr(regX2, regSP, 40)
	b.emitBranch(".map_delete_loop")
	b.defineLabel(".map_delete_found")
	b.emitLdr(regX2, regSP, 40) // current
	b.emitLdr(regX3, regX2, 16) // next
	b.emitLdr(regX4, regSP, 32) // previous
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condNE, ".map_delete_after_prev")
	b.emitLdr(regX5, regSP, 16)
	b.emitStr(regX3, regX5, 8) // map.head = next
	b.emitBranch(".map_delete_dec_count")
	b.defineLabel(".map_delete_after_prev")
	b.emitStr(regX3, regX4, 16) // previous.next = next
	b.defineLabel(".map_delete_dec_count")
	b.emitLdr(regX5, regSP, 16)
	b.emitLdr(regX6, regX5, 0)
	b.emitLoadImm64(regX7, arm64MapMagic)
	b.emitCmp(regX6, regX7)
	b.emitBranchCond(condNE, ".map_delete_done")
	b.emitLdr(regX6, regX5, 16) // map.count
	b.emitCmp(regX6, regXZR)
	b.emitBranchCond(condLE, ".map_delete_done")
	b.emitSubImm(regX6, regX6, 1)
	b.emitStr(regX6, regX5, 16)
	b.defineLabel(".map_delete_done")
	b.emitEpilog(48)
	b.defineLabel(".map_delete_null")
	b.emitRet(regX30)

	if b.hasRelocTarget("fn_cancel", "fn_check_cancellation") {
		b.emitFutureCancellation()
	}
	if b.hasRelocTarget("fn_async", "fn_await") {
		cancellableAwait := usesCancellableAwait(b.prog)
		taskBytes := uint64(futureCompleted)
		if cancellableAwait {
			taskBytes = futureBytes
			b.emitCancellableAwait()
		}
		b.emitFutureInvoke()
		workerLocals := int32(32)
		workerRegisters := []uint32{regX19}
		if b.isJITMode {
			workerLocals = 112 // fp/lr, x19..x28, task box, alignment
			workerRegisters = []uint32{regX19, regX20, regX21, regX22, regX23, regX24, regX25, regX26, regX27, regX28}
		}
		// __joss_thread_trampoline(x0 = taskBox) -> 0. Both pthread and
		// CreateThread use x0 for their single start argument on AArch64.
		b.defineLabel("__joss_thread_trampoline")
		b.emitProlog(workerLocals + nativeThreadContextBytes)
		for index, reg := range workerRegisters {
			b.emitStr(reg, regSP, uint32(16+index*8))
		}
		b.emitCall("joss_unbox_value")
		b.emitMovReg(regX19, regX0)
		b.emitCmp(regX19, regXZR)
		b.emitBranchCond(condEQ, ".arm_thread_done")
		b.emitAddImm(regX0, regSP, uint32(workerLocals))
		for _, offset := range nativeThreadZeroOffsets {
			b.emitStr(regXZR, regX0, offset)
		}
		b.emitStr(regX0, regX0, dataOffStackBottom)
		b.emitStr(regX19, regX0, dataOffGCWorkerFuture)
		b.emitCall("__joss_thread_context_install")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_thread_context_failed")
		if b.isJITMode {
			b.emitStr(regX19, regSP, 96)
			b.emitJITAbortBoundary(".arm_jit_worker_abort")
		}
		b.emitMovReg(regX0, regX19)
		b.emitCall("__joss_future_invoke")
		b.defineLabel(".arm_thread_cleanup")
		b.emitLoadDataAddr(regX1, dataOffRequestState)
		b.emitLoadImm64(regX0, nativeRequestShared)
		b.emitStr(regX0, regX1, 0)
		b.emitCall("joss_req_arena_release")
		b.emitLoadImm64(regX0, 0)
		b.emitCall("__joss_thread_context_install")
		b.emitBranch(".arm_thread_done")
		b.defineLabel(".arm_thread_context_failed")
		if b.isJITMode {
			const message = nativeThreadContextError + "\n"
			b.emitLoadImm64(regX0, 2)
			b.emitLoadStringAddr(regX1, message)
			b.emitLoadImm64(regX2, uint64(len(message)))
			b.emitCall("__joss_os_write")
			b.emitLoadImm64(regX0, 1)
			b.emitStr(regX0, regX19, futureFailureOffset)
			b.emitBranch(".arm_thread_done")
			b.defineLabel(".arm_jit_worker_abort")
			b.emitLdr(regX19, regSP, 96)
			b.emitStr(regX0, regX19, futureFailureOffset)
			b.emitBranch(".arm_thread_cleanup")
		} else {
			b.emitLoadStringAddr(regX0, nativeThreadContextError)
			b.emitCall("joss_panic")
		}
		b.defineLabel(".arm_thread_done")
		if cancellableAwait {
			b.emitCmp(regX19, regXZR)
			b.emitBranchCond(condEQ, ".arm_thread_no_future")
			b.emitMovReg(regX0, regX19)
			b.emitCall("__joss_future_complete")
			b.defineLabel(".arm_thread_no_future")
		}
		b.emitGCWorkerCountChange(".arm_thread_gc_release", false)
		b.emitLoadImm64(regX0, 0)
		for index, reg := range workerRegisters {
			b.emitLdr(reg, regSP, uint32(16+index*8))
		}
		b.emitEpilog(workerLocals + nativeThreadContextBytes)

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
		b.emitInst(0xAA030042) // orr x2, x2, x3
		b.emitStr(regX2, regX1, 0)
		b.emitStr(regX19, regX20, 0)
		b.emitStr(regXZR, regX20, 16)
		b.emitStr(regXZR, regX20, futureFailureOffset)
		b.emitStr(regXZR, regX20, futureJoinLock)
		b.emitLoadDataAddr(regX1, dataOffRequestState)
		b.emitLdr(regX2, regX1, 0)
		b.emitCmpImm(regX2, nativeRequestOpen)
		b.emitBranchCond(condNE, ".arm_async_request_marked")
		b.emitLoadDataAddr(regX1, dataOffRequestState)
		b.emitLoadImm64(regX2, nativeRequestShared)
		b.emitStr(regX2, regX1, 0)
		b.defineLabel(".arm_async_request_marked")
		b.emitGCWorkerCountChange(".arm_async_gc_reserve", true)
		b.emitLoadDataAddr(regX1, dataOffThreadContextKey)
		b.emitLdr(regX2, regX1, 0)
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm_async_sync_fallback")
		if b.target.OS == "windows" {
			b.emitLoadImm64(regX0, 0)
			b.emitLoadImm64(regX1, 0)
			b.emitLoadCodeAddr(regX2, "__joss_thread_trampoline")
			b.emitMovReg(regX3, regX20)
			b.emitLoadImm64(regX4, 0)
			b.emitLoadImm64(regX5, 0)
			b.emitDynamicImportCall("KERNEL32.dll", "CreateThread")
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condEQ, ".arm_async_sync_fallback")
			b.emitStr(regX0, regX20, 16)
		} else {
			b.emitAddImm(regX0, regX20, 16)
			b.emitLoadImm64(regX1, 0)
			b.emitLoadCodeAddr(regX2, "__joss_thread_trampoline")
			b.emitMovReg(regX3, regX20)
			b.emitDynamicImportCall("c", "pthread_create")
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condNE, ".arm_async_sync_fallback")
		}
		b.emitAtomicCountChange(dataOffGCThreadHandles, ".arm_async_handle_reserve", true)
		b.emitBranch(".arm_async_done")
		b.defineLabel(".arm_async_sync_fallback")
		b.emitGCWorkerCountChange(".arm_async_gc_release", false)
		b.emitMovReg(regX0, regX20)
		b.emitCall("__joss_future_invoke")
		if cancellableAwait {
			b.emitMovReg(regX0, regX20)
			b.emitCall("__joss_future_complete")
		}
		b.defineLabel(".arm_async_done")
		b.emitMovReg(regX0, regX20)
		b.emitLdr(regX19, regSP, 32)
		b.emitLdr(regX20, regSP, 40)
		b.emitEpilog(48)

		b.defineLabel("fn_await")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_await_null")
		b.emitProlog(32)
		b.emitStr(regX19, regSP, 16)
		b.emitCall("joss_unbox_value")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_await_zero")
		b.emitMovReg(regX19, regX0)
		if cancellableAwait {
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
	if b.hasRelocTarget("joss_closure_alloc", "joss_closure_prepare_call") {
		// joss_closure_alloc(x0 = fn_ptr, x1 = env_map) -> x0 = closureBox*
		b.defineLabel("joss_closure_alloc")
		b.emitProlog(32)
		b.emitStr(regX19, regX29, 16)
		b.emitStr(regX20, regX29, 24)
		b.emitMovReg(regX19, regX1) // raw env_map
		b.emitCall("joss_unbox_value")
		b.emitMovReg(regX20, regX0) // unboxed fn_ptr
		b.emitMovReg(regX0, regX19)
		b.emitCall("joss_unbox_value")
		b.emitMovReg(regX19, regX0) // unboxed env_map
		b.emitLoadImm64(regX0, 24)
		b.emitCall("__joss_os_alloc")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm64_closure_alloc_done")
		b.emitLoadImm64(regX1, 0x8192A3B400000009) // JOSS_TAG_CLOSURE = 9
		b.emitStr(regX1, regX0, 0)
		b.emitStr(regX20, regX0, 8)
		b.emitStr(regX19, regX0, 16)
		b.defineLabel(".arm64_closure_alloc_done")
		b.emitLdr(regX19, regX29, 16)
		b.emitLdr(regX20, regX29, 24)
		b.emitEpilog(32)

		// Return the entry in x0 and its environment in x10.
		b.defineLabel("joss_closure_prepare_call")
		b.emitLoadImm64(regX1, 0x400000)
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condLT, ".arm_closure_call_plain")
		b.emitInst(0xD370FC10) // lsr x16, x0, #48
		b.emitCmp(regX16, regXZR)
		b.emitBranchCond(condNE, ".arm_closure_call_plain")
		b.emitLdr(regX2, regX0, 0)
		b.emitLoadImm64(regX3, 0x8192A3B400000009)
		b.emitCmp(regX2, regX3)
		b.emitBranchCond(condNE, ".arm_closure_call_plain")
		b.emitLdr(regX10, regX0, 16)
		b.emitLdr(regX0, regX0, 8)
		b.emitRet(regX30)
		b.defineLabel(".arm_closure_call_plain")
		b.emitMovReg(regX10, regXZR)
		b.emitBranch("joss_unbox_value")
	}

	if b.hasRelocTarget("joss_set_active_session", "joss_get_active_session") {
		b.defineLabel("joss_set_active_session")
		b.emitLoadDataAddr(regX1, dataOffActiveSession)
		b.emitStr(regX0, regX1, 0)
		b.emitRet(regX30)

		b.defineLabel("joss_get_active_session")
		b.emitLoadDataAddr(regX1, dataOffActiveSession)
		b.emitLdr(regX0, regX1, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm64_active_sess_done")
		b.emitProlog(16)
		b.emitLoadImm64(regX0, 0)
		b.emitCall("joss_map_new")
		b.emitEpilog(16)
		b.defineLabel(".arm64_active_sess_done")
		b.emitRet(regX30)
	}

	if b.hasRelocTarget("joss_router_list_custom_middlewares", "joss_router_register_middleware") {
		b.defineLabel("joss_router_list_custom_middlewares")
		b.emitLoadStringAddr(regX0, "")
		b.emitRet(regX30)

		b.defineLabel("joss_router_register_middleware")
		b.emitLoadImm64(regX0, 1)
		b.emitRet(regX30)
	}

	if b.hasRelocTarget("joss_set_active_request", "joss_get_active_request") {
		b.defineLabel("joss_set_active_request")
		b.emitLoadDataAddr(regX1, dataOffActiveRequest)
		b.emitStr(regX0, regX1, 0)
		b.emitRet(regX30)

		b.defineLabel("joss_get_active_request")
		b.emitLoadDataAddr(regX1, dataOffActiveRequest)
		b.emitLdr(regX0, regX1, 0)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condNE, ".arm64_active_req_done")
		b.emitProlog(16)
		b.emitLoadImm64(regX0, 0)
		b.emitCall("joss_map_new")
		b.emitEpilog(16)
		b.defineLabel(".arm64_active_req_done")
		b.emitRet(regX30)
	}

	b.defineLabel("fn_joss_map_key_at")
	b.defineLabel("joss_map_key_at")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".map_key_null")
	b.emitLdr(regX2, regX0, 8) // head
	b.defineLabel(".map_key_loop")
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".map_key_null")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".map_key_hit")
	b.emitLoadImm64(regX3, 1)
	b.emitSub(regX1, regX1, regX3)
	b.emitLdr(regX2, regX2, 16)
	b.emitBranch(".map_key_loop")
	b.defineLabel(".map_key_hit")
	b.emitLdr(regX0, regX2, 0)
	b.emitRet(regX30)
	b.defineLabel(".map_key_null")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	b.defineLabel("fn_joss_map_val_at")
	b.defineLabel("joss_map_val_at")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".map_val_null")
	b.emitLdr(regX2, regX0, 8)
	b.defineLabel(".map_val_loop")
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".map_val_null")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".map_val_hit")
	b.emitLoadImm64(regX3, 1)
	b.emitSub(regX1, regX1, regX3)
	b.emitLdr(regX2, regX2, 16)
	b.emitBranch(".map_val_loop")
	b.defineLabel(".map_val_hit")
	b.emitLdr(regX0, regX2, 8)
	b.emitRet(regX30)
	b.defineLabel(".map_val_null")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	// fn_array_key_exists(x0 = key string, x1 = map) -> x0 = bool.
	// The ARM64 map representation is a linked list of key/value nodes; inspect
	// keys directly so null and zero values still count as present.
	b.defineLabel("fn_array_key_exists")
	b.emitProlog(48)
	b.emitStr(regX0, regSP, 16) // requested key
	b.emitStr(regX1, regSP, 24) // map
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".ake_arm_false")
	b.emitLdr(regX2, regX1, 8) // head
	b.emitStr(regX2, regSP, 32)
	b.defineLabel(".ake_arm_loop")
	b.emitLdr(regX2, regSP, 32)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".ake_arm_false")
	b.emitLdr(regX3, regX2, 0)  // node key
	b.emitLdr(regX1, regSP, 16) // requested key
	b.emitCmp(regX3, regX1)
	b.emitBranchCond(condEQ, ".ake_arm_true")
	b.emitLoadImm64(regX4, 0x10000)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condLT, ".ake_arm_next")
	b.emitInst(0xD370FC70) // lsr x16, x3, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".ake_arm_next")
	b.emitCmp(regX1, regX4)
	b.emitBranchCond(condLT, ".ake_arm_next")
	b.emitInst(0xD370FC30) // lsr x16, x1, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".ake_arm_next")
	b.emitMovReg(regX0, regX3)
	b.emitCall("__joss_rt_strcmp")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".ake_arm_true")
	b.defineLabel(".ake_arm_next")
	b.emitLdr(regX2, regSP, 32)
	b.emitLdr(regX2, regX2, 16) // next
	b.emitStr(regX2, regSP, 32)
	b.emitBranch(".ake_arm_loop")
	b.defineLabel(".ake_arm_true")
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(48)
	b.defineLabel(".ake_arm_false")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(48)

	// Exception helpers and stack-unwinding __joss_rt_throw
	b.defineLabel("fn_Exception_constructor")
	b.emitProlog(16)
	b.emitMovReg(regX2, regX1)
	b.emitLoadStringAddr(regX1, "message")
	b.emitCall("joss_obj_set_field_str")
	b.emitEpilog(16)

	b.defineLabel("fn_Exception_getMessage")
	b.emitProlog(16)
	b.emitLoadStringAddr(regX1, "message")
	b.emitCall("joss_obj_get_field_str")
	b.emitEpilog(16)

	b.defineLabel("fn_Exception_getCode")
	b.emitProlog(16)
	b.emitLoadStringAddr(regX1, "code")
	b.emitCall("joss_obj_get_field_i64")
	b.emitEpilog(16)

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
	if b.hasRelocTarget("fn___joss_string_byte_at") {
		b.emitNativeStringByteAt()
	}
	if b.hasRelocTarget("fn___joss_byte_string") {
		b.emitNativeByteString()
	}
	if b.hasRelocTarget("fn___joss_binary_length") {
		b.emitNativeBinaryLength()
	}
	b.defineLabel("fn_floatval")
	b.defineLabel("fn_doubleval")
	b.emitProlog(16)
	b.emitCall("joss_unbox_value")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".fval_as_int")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".fval_as_int")
	b.emitCall("fn_floatval_str")
	b.emitEpilog(16)
	b.defineLabel(".fval_as_int")
	b.emitScvtf(0, regX0)
	b.emitFmovToGen(regX0, 0)
	b.emitEpilog(16)

	b.defineLabel("fn_floatval_str")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condGE, ".fval_str_ptr_ok")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)
	b.defineLabel(".fval_str_ptr_ok")
	b.emitInst(0xD370FC10)
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condEQ, ".fval_str_parse")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)
	b.defineLabel(".fval_str_parse")
	b.emitLoadImm64(regX1, 0) // intAcc = 0
	b.emitLoadImm64(regX2, 0) // sign = 0 (positive)
	b.emitLdrb(regX3, regX0, 0)
	b.emitCmpImm(regX3, 45) // '-'
	b.emitBranchCond(condNE, ".fval_str_chk_plus")
	b.emitLoadImm64(regX2, 1)
	b.emitAddImm(regX0, regX0, 1)
	b.emitBranch(".fval_str_int_loop")
	b.defineLabel(".fval_str_chk_plus")
	b.emitCmpImm(regX3, 43) // '+'
	b.emitBranchCond(condNE, ".fval_str_int_loop")
	b.emitAddImm(regX0, regX0, 1)
	b.defineLabel(".fval_str_int_loop")
	b.emitLdrb(regX3, regX0, 0)
	b.emitCmpImm(regX3, 48)
	b.emitBranchCond(condLT, ".fval_str_chk_dot")
	b.emitCmpImm(regX3, 57)
	b.emitBranchCond(condGT, ".fval_str_chk_dot")
	b.emitLoadImm64(regX4, 10)
	b.emitMul(regX1, regX1, regX4)
	b.emitSubImm(regX3, regX3, 48)
	b.emitAdd(regX1, regX1, regX3)
	b.emitAddImm(regX0, regX0, 1)
	b.emitBranch(".fval_str_int_loop")
	b.defineLabel(".fval_str_chk_dot")
	b.emitScvtf(0, regX1) // d0 = float(intAcc)
	b.emitLdrb(regX3, regX0, 0)
	b.emitCmpImm(regX3, 46) // '.'
	b.emitBranchCond(condNE, ".fval_str_apply_sign")
	b.emitAddImm(regX0, regX0, 1)
	b.emitLoadImm64(regX4, 0) // fracAcc = 0
	b.emitLoadImm64(regX5, 1) // scale = 1
	b.defineLabel(".fval_str_frac_loop")
	b.emitLdrb(regX3, regX0, 0)
	b.emitCmpImm(regX3, 48)
	b.emitBranchCond(condLT, ".fval_str_frac_done")
	b.emitCmpImm(regX3, 57)
	b.emitBranchCond(condGT, ".fval_str_frac_done")
	b.emitLoadImm64(regX6, 10)
	b.emitMul(regX4, regX4, regX6)
	b.emitSubImm(regX3, regX3, 48)
	b.emitAdd(regX4, regX4, regX3)
	b.emitMul(regX5, regX5, regX6)
	b.emitAddImm(regX0, regX0, 1)
	b.emitBranch(".fval_str_frac_loop")
	b.defineLabel(".fval_str_frac_done")
	b.emitScvtf(1, regX4)
	b.emitScvtf(2, regX5)
	b.emitFdiv(1, 1, 2)
	b.emitFadd(0, 0, 1)
	b.defineLabel(".fval_str_apply_sign")
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".fval_str_ret")
	b.emitInst(0x1E614000) // fneg d0, d0
	b.defineLabel(".fval_str_ret")
	b.emitFmovToGen(regX0, 0)
	b.emitRet(regX30)

	if b.hasRelocTarget("__joss_file_get_bytes") || (b.target.OS != "windows" && b.hasRelocTarget("__joss_timezone_data")) {
		if b.target.OS != "windows" {
			b.emitNativeFileGetContents()
		}
		b.emitNativeFileBytes()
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
	b.emitInst(0xCB000000 | (regX0 << 16) | (regX0 << 5) | regX0) // neg x0,x0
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

func (b *ARM64Builder) emitNativeStringByteAt() {
	b.defineLabel("fn___joss_string_byte_at")
	b.emitLoadImm64(regX2, 0x400000)
	b.emitCmp(regX0, regX2)
	b.emitBranchCond(condLT, ".arm_string_byte_zero")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm_string_byte_zero")
	b.emitLdr(regX2, regX0, 0)
	b.emitLoadImm64(regX3, 0x8192A3B400000008)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condNE, ".arm_string_byte_plain")
	b.emitLdr(regX0, regX0, 8)
	b.defineLabel(".arm_string_byte_plain")
	b.emitAdd(regX2, regX0, regX1)
	b.emitLdrb(regX0, regX2, 0)
	b.emitRet(regX30)
	b.defineLabel(".arm_string_byte_zero")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)
}

func (b *ARM64Builder) emitNativeByteString() {
	b.defineLabel("fn___joss_byte_string")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0) // preserve byte across allocation
	b.emitLoadImm64(regX0, 2)
	b.emitCall("__joss_os_alloc")
	b.emitStrb(regX19, regX0, 0)
	b.emitStrb(regXZR, regX0, 1)
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)
}

func (b *ARM64Builder) emitNativeBinaryLength() {
	b.defineLabel("fn___joss_binary_length")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_binary_length_missing")
	b.emitLdr(regX1, regX0, 0)
	b.emitLoadImm64(regX2, 0x8192A3B400000008)
	b.emitCmp(regX1, regX2)
	b.emitBranchCond(condNE, ".arm_binary_length_missing")
	b.emitLdr(regX0, regX0, 16)
	b.emitRet(regX30)
	b.defineLabel(".arm_binary_length_missing")
	b.emitLoadImm64(regX0, ^uint64(0))
	b.emitRet(regX30)
}

func (b *ARM64Builder) emitNativeIntval() {
	b.defineLabel("fn_boolval")
	b.emitCmpImm(regX0, 0)
	b.emitLoadImm64(regX0, 0)
	b.emitBranchCond(condEQ, ".boolval_done")
	b.emitLoadImm64(regX0, 1)
	b.defineLabel(".boolval_done")
	b.emitRet(regX30)

	// Preserve integer inputs and parse a signed decimal prefix from strings.
	b.defineLabel("fn_intval")
	b.emitProlog(48)
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".intval_return_input")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".intval_return_input")
	// Inspect the tag before unboxing. A numeric payload, such as a Unix
	// timestamp, must return as a number even when it resembles an address.
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".intval_parse_string")
	b.emitInst(0x92407C42) // and x2, x2, #0xFFFFFFFF (tag)
	b.emitLdr(regX0, regX0, 8)
	b.emitCmp(regX2, regXZR) // JOSS_TAG_NULL
	b.emitBranchCond(condEQ, ".intval_return_zero")
	if b.prog != nil && b.prog.Functions["__joss_decimal_to_int"] != nil {
		b.emitCmpImm(regX2, nativeDecimalTag)
		b.emitBranchCond(condNE, ".intval_non_decimal")
		b.emitCall("fn___joss_decimal_to_int")
		b.emitEpilog(48)
		b.defineLabel(".intval_non_decimal")
	}
	b.emitCmpImm(regX2, 2) // JOSS_TAG_FLOAT
	b.emitBranchCond(condEQ, ".intval_convert_float")
	b.emitCmpImm(regX2, 4) // JOSS_TAG_STRING
	b.emitBranchCond(condNE, ".intval_return_input")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".intval_return_input")
	b.defineLabel(".intval_parse_string")
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	b.emitMovReg(regX19, regX0)
	b.emitLoadImm64(regX20, 0)
	b.emitLoadImm64(regX21, 0)
	b.emitLdrb(regX2, regX19, 0)
	b.emitCmpImm(regX2, 45)
	b.emitBranchCond(condEQ, ".intval_negative")
	b.emitCmpImm(regX2, 43)
	b.emitBranchCond(condEQ, ".intval_positive_sign")
	b.emitBranch(".intval_digits")
	b.defineLabel(".intval_negative")
	b.emitLoadImm64(regX21, 1)
	b.emitAddImm(regX19, regX19, 1)
	b.emitBranch(".intval_digits")
	b.defineLabel(".intval_positive_sign")
	b.emitAddImm(regX19, regX19, 1)
	b.defineLabel(".intval_digits")
	b.emitLdrb(regX2, regX19, 0)
	b.emitCmpImm(regX2, 48)
	b.emitBranchCond(condLT, ".intval_done")
	b.emitCmpImm(regX2, 57)
	b.emitBranchCond(condGT, ".intval_done")
	b.emitSubImm(regX3, regX2, 48)
	b.emitLoadImm64(regX4, 10)
	b.emitMul(regX20, regX20, regX4)
	b.emitAdd(regX20, regX20, regX3)
	b.emitAddImm(regX19, regX19, 1)
	b.emitBranch(".intval_digits")
	b.defineLabel(".intval_done")
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condEQ, ".intval_nonnegative")
	b.emitSub(regX0, regXZR, regX20)
	b.emitBranch(".intval_restore")
	b.defineLabel(".intval_nonnegative")
	b.emitMovReg(regX0, regX20)
	b.defineLabel(".intval_restore")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.defineLabel(".intval_return_input")
	b.emitEpilog(48)
	b.defineLabel(".intval_return_zero")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(48)
	b.defineLabel(".intval_convert_float")
	b.emitFmovFromGen(0, regX0)
	b.emitFcvtzs(regX0, 0)
	b.emitEpilog(48)
}

// emitNativeTime emits the standalone OS clock primitive used by time().
func (b *ARM64Builder) emitNativeTime() {
	// fn_rand(x0 = min, x1 = max) -> x0 in [min, max]
	b.defineLabel("fn_rand")
	b.emitCmp(regX1, regX0)
	b.emitBranchCond(condGE, ".arm64_rand_ok")
	b.emitLoadImm64(regX0, 0)
	b.emitLoadImm64(regX1, 0x7FFFFFFF)
	b.defineLabel(".arm64_rand_ok")
	b.emitSub(regX2, regX1, regX0)
	b.emitAddImm(regX2, regX2, 1) // span
	b.emitInst(0xD53BE043)        // mrs x3, cntvct_el0
	b.emitLoadImm64(regX4, 6364136223846793005)
	b.emitInst(0x9B047C63) // mul x3, x3, x4
	b.emitInst(0xD350FC63) // lsr x3, x3, #16
	b.emitInst(0x9AC20864) // udiv x4, x3, x2
	b.emitInst(0x9B028C83) // msub x3, x4, x2, x3 (rem)
	b.emitAdd(regX0, regX0, regX3)
	b.emitRet(regX30)

	if b.hasRelocTarget("fn_sleep") {
		b.emitTaskTimerEntry("fn_sleep", "__joss_sleep_platform", nanosPerSecond)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLE, ".arm64_sleep_done")
		b.emitProlog(32)
		if b.target.OS == "windows" {
			b.emitLoadImm64(regX1, 1000)
			b.emitMul(regX0, regX0, regX1)
			b.emitDynamicImportCall("KERNEL32.dll", "Sleep")
		} else {
			b.emitStr(regX0, regSP, 16)  // tv_sec
			b.emitStr(regXZR, regSP, 24) // tv_nsec = 0
			b.emitAddImm(regX0, regSP, 16)
			b.emitLoadImm64(regX1, 0)
			if b.target.OS == "darwin" {
				b.emitDynamicImportCall("/usr/lib/libSystem.B.dylib", "nanosleep")
			} else {
				b.emitLoadImm64(regX8, 101) // __NR_nanosleep
				b.emitSyscall()
			}
		}
		b.emitLoadImm64(regX0, 0)
		b.emitEpilog(32)
		b.defineLabel(".arm64_sleep_done")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}

	if b.hasRelocTarget("fn_usleep") {
		b.emitTaskTimerEntry("fn_usleep", "__joss_usleep_platform", nanosPerMicro)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLE, ".arm64_usleep_done")
		b.emitProlog(32)
		if b.target.OS == "windows" {
			b.emitLoadImm64(regX1, 1000)
			b.emitUDiv(regX0, regX0, regX1)
			b.emitDynamicImportCall("KERNEL32.dll", "Sleep")
		} else {
			b.emitLoadImm64(regX2, 1000000)
			b.emitUDiv(regX3, regX0, regX2) // tv_sec
			b.emitMul(regX4, regX3, regX2)
			b.emitSub(regX4, regX0, regX4) // rem micros
			b.emitLoadImm64(regX2, 1000)
			b.emitMul(regX4, regX4, regX2) // tv_nsec
			b.emitStr(regX3, regSP, 16)
			b.emitStr(regX4, regSP, 24)
			b.emitAddImm(regX0, regSP, 16)
			b.emitLoadImm64(regX1, 0)
			if b.target.OS == "darwin" {
				b.emitDynamicImportCall("/usr/lib/libSystem.B.dylib", "nanosleep")
			} else {
				b.emitLoadImm64(regX8, 101) // __NR_nanosleep
				b.emitSyscall()
			}
		}
		b.emitLoadImm64(regX0, 0)
		b.emitEpilog(32)
		b.defineLabel(".arm64_usleep_done")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}

	if usesCancellableTimers(b.prog) {
		b.emitTaskTimer()
	}

	if b.usesExtendedStdlib || b.hasRelocTarget("fn_abs", "fn_min", "fn_max") {
		b.defineLabel("fn_abs")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condGE, ".arm64_abs_done")
		b.emitSub(regX0, regXZR, regX0)
		b.defineLabel(".arm64_abs_done")
		b.emitRet(regX30)

		b.defineLabel("fn_min")
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condLE, ".arm64_min_done")
		b.emitMovReg(regX0, regX1)
		b.defineLabel(".arm64_min_done")
		b.emitRet(regX30)

		b.defineLabel("fn_max")
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condGE, ".arm64_max_done")
		b.emitMovReg(regX0, regX1)
		b.defineLabel(".arm64_max_done")
		b.emitRet(regX30)
	}

	for _, m := range []struct {
		lbl  string
		inst uint32
	}{
		{"fn_round", 0x1E644000}, // frintn d0, d0
		{"fn_floor", 0x1E654000}, // frintm d0, d0
		{"fn_ceil", 0x1E64C000},  // frintp d0, d0
	} {
		if b.hasRelocTarget(m.lbl) {
			b.defineLabel(m.lbl)
			b.emitInst(0x9E670000) // fmov d0, x0
			b.emitInst(m.inst)
			b.emitInst(0x9E660000) // fmov x0, d0
			b.emitRet(regX30)
		}
	}

	// fn_chr(x0 = code) -> x0 = 1-byte null-terminated string
	if b.hasRelocTarget("fn_chr") {
		b.defineLabel("fn_chr")
		b.emitProlog(32)
		b.emitStr(regX19, regX29, 16)
		b.emitMovReg(regX19, regX0)
		b.emitLoadImm64(regX0, 2)
		b.emitCall("__joss_os_alloc")
		b.emitStrb(regX19, regX0, 0)
		b.emitStrb(regXZR, regX0, 1)
		b.emitLdr(regX19, regX29, 16)
		b.emitEpilog(32)
	}

	if b.hasRelocTarget("fn_session") {
		b.defineLabel("fn_session")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}

	if b.hasRelocTarget("joss_zip_extract", "fn___joss_zip_extract") {
		b.defineLabel("joss_zip_extract")
		b.defineLabel("fn___joss_zip_extract")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}

	if b.hasRelocTarget("fn_mkdir") {
		b.defineLabel("fn_mkdir")
		if b.target.OS == "windows" {
			b.emitProlog(16)
			b.emitLoadImm64(regX1, 0)
			key := b.registerDynamicImport("KERNEL32.dll", "CreateDirectoryA")
			patchOffset := b.text.Len()
			b.emitInst(uint32(0xD2800000) | 16)
			b.emitInst(uint32(0xF2800000) | (1 << 21) | 16)
			b.emitInst(uint32(0xF2800000) | (2 << 21) | 16)
			b.relocs = append(b.relocs, arm64Reloc{kind: arm64RelocDynamicIAT, patchOffset: patchOffset, dynamicIATKey: key})
			b.emitInst(0xF9400210)
			b.emitInst(0xD63F0200)
			b.emitEpilog(16)
		} else {
			if b.target.OS == "darwin" {
				b.emitLoadImm64(regX1, 0755)
				b.emitLoadImm64(regX16, 136) // SYS_mkdir
			} else {
				b.emitMovReg(regX1, regX0)
				b.emitLoadImm64(regX0, ^uint64(99)) // AT_FDCWD (-100)
				b.emitLoadImm64(regX2, 0755)
				b.emitLoadImm64(regX8, 34) // __NR_mkdirat
			}
			b.emitSyscall()
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condNE, ".arm64_mkdir_failed")
			b.emitLoadImm64(regX0, 1)
			b.emitRet(regX30)
			b.defineLabel(".arm64_mkdir_failed")
			b.emitLoadImm64(regX0, 0)
			b.emitRet(regX30)
		}
	}

	b.defineLabel("fn_time")
	switch b.target.OS {
	case "linux", "android":
		b.asmListing.WriteString("; time(): CLOCK_REALTIME via clock_gettime syscall\n")
		b.emitSubImm(regSP, regSP, 16)
		b.emitLoadImm64(regX0, 0) // CLOCK_REALTIME
		b.emitAddImm(regX1, regSP, 0)
		b.emitLoadImm64(regX8, 113) // __NR_clock_gettime
		b.emitSyscall()
		b.emitLdr(regX0, regSP, 0)
		b.emitAddImm(regSP, regSP, 16)
		b.emitRet(regX30)
	case "darwin":
		b.asmListing.WriteString("; time(): gettimeofday syscall\n")
		b.emitSubImm(regSP, regSP, 16)
		b.emitAddImm(regX0, regSP, 0)
		b.emitLoadImm64(regX1, 0)
		b.emitLoadImm64(regX2, 0)    // optional mach_absolute_time output
		b.emitLoadImm64(regX16, 116) // SYS_gettimeofday
		b.emitSyscall()
		b.emitBranchCond(condCS, ".arm_time_darwin_failed")
		b.emitLdr(regX0, regSP, 0)
		b.emitAddImm(regSP, regSP, 16)
		b.emitRet(regX30)
		b.defineLabel(".arm_time_darwin_failed")
		b.emitLoadImm64(regX0, 0)
		b.emitAddImm(regSP, regSP, 16)
		b.emitRet(regX30)
	case "windows":
		b.asmListing.WriteString("; time(): Windows KUSER_SHARED_DATA SystemTime\n")
		b.emitLoadImm64(regX1, 0x7FFE0000)
		b.emitAddImm(regX1, regX1, 0x14)
		b.emitLdr(regX0, regX1, 0)
		b.emitLoadImm64(regX2, 10_000_000)
		b.emitUDiv(regX0, regX0, regX2)
		b.emitLoadImm64(regX2, 11_644_473_600)
		b.emitSub(regX0, regX0, regX2)
		b.emitRet(regX30)
	default:
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}
}

// emitNativeFileBytes materializes the exact file bytes as array<int> so Joss
// code can parse binary formats such as TZif without C-string truncation.
func (b *ARM64Builder) emitNativeFileBytes() {
	b.defineLabel("fn___joss_file_get_bytes")
	if b.target.OS == "windows" {
		// The timezone provider on Windows uses the KUSER_SHARED_DATA bias,
		// so it never needs a TZif file. A Windows ARM64 file API primitive
		// remains a separate platform capability.
		b.emitProlog(32)
		b.emitLoadImm64(regX0, 0)
		b.emitCall("joss_arr_new")
		b.emitEpilog(32)
		return
	}
	b.emitProlog(80)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	b.emitStr(regX22, regSP, 40)
	b.emitStr(regX23, regSP, 48)
	b.emitMovReg(regX19, regX0) // path
	b.emitCall("fn_file_get_contents")
	b.emitMovReg(regX20, regX0) // byte buffer
	b.emitMovReg(regX21, regX1) // byte length returned in x1
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condEQ, ".arm64_file_bytes_payload_ready")
	b.emitLdr(regX2, regX20, 0)
	b.emitLoadImm64(regX3, 0x8192A3B400000008) // JOSS_TAG_BYTES
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condNE, ".arm64_file_bytes_payload_ready")
	b.emitLdr(regX20, regX20, 8)
	b.defineLabel(".arm64_file_bytes_payload_ready")
	b.emitMovReg(regX0, regX21)
	b.emitCall("joss_arr_new")
	b.emitMovReg(regX22, regX0) // result array
	b.emitLoadImm64(regX23, 0)  // index
	b.defineLabel(".arm64_file_bytes_loop")
	b.emitCmp(regX23, regX21)
	b.emitBranchCond(condCS, ".arm64_file_bytes_done")
	b.emitAdd(regX1, regX20, regX23)
	b.emitLdrb(regX1, regX1, 0)
	b.emitMovReg(regX0, regX22)
	b.emitCall("joss_arr_push_i64")
	b.emitAddImm(regX23, regX23, 1)
	b.emitBranch(".arm64_file_bytes_loop")
	b.defineLabel(".arm64_file_bytes_done")
	b.emitMovReg(regX0, regX22)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.emitLdr(regX22, regSP, 40)
	b.emitLdr(regX23, regSP, 48)
	b.emitEpilog(80)
}

// -----------------------------------------------------------------------------
// Emisión de Funciones IR en AArch64
// -----------------------------------------------------------------------------

type arm64FrameLayout struct {
	frameSize         int32
	tempOffsets       map[int]int32
	allocaTemps       map[int]bool
	paramOffsets      map[string]int32
	regAlloc          *RegAllocResult
	savedCalleeRegs   []int
	calleeSaveOffsets map[int]int32
	inTryDepth        int
	tryFrameBase      uint32
	tryBlockDepth     map[*ir.BasicBlock]int
}

func (b *ARM64Builder) computeFrameLayout(fn *ir.Function) *arm64FrameLayout {
	layout := &arm64FrameLayout{
		tempOffsets:       make(map[int]int32),
		allocaTemps:       make(map[int]bool),
		paramOffsets:      make(map[string]int32),
		calleeSaveOffsets: make(map[int]int32),
	}

	hasTryCatch := false
	excludedTemps := make(map[int]bool)
	offset := int32(16 + len(fn.Params)*8)
	var scanBlocks func(blocks []*ir.BasicBlock)
	scanBlocks = func(blocks []*ir.BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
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
						layout.tempOffsets[res.ID] = offset
						offset += 8
					}
				}
				if tc, ok := inst.(*ir.TryCatchInst); ok {
					if tc.CatchVarPtr != nil {
						if temp, ok := tc.CatchVarPtr.(*ir.TempValue); ok {
							if _, exists := layout.tempOffsets[temp.ID]; !exists {
								layout.tempOffsets[temp.ID] = offset
								offset += 8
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
		regAlloc := AllocateRegisters(fn, ARM64CalleeSavedPool)
		usedSet := make(map[int]bool)
		for id, iv := range regAlloc.Intervals {
			if excludedTemps[id] {
				iv.Spilled = true
				iv.Reg = -1
			} else if !iv.Spilled && iv.Reg >= 0 {
				usedSet[iv.Reg] = true
			}
		}
		for _, r := range ARM64CalleeSavedPool {
			if usedSet[r] {
				layout.savedCalleeRegs = append(layout.savedCalleeRegs, r)
				layout.calleeSaveOffsets[r] = offset
				offset += 8
			}
		}
		layout.regAlloc = regAlloc
	}

	if hasTryCatch {
		tryBlockDepth, maxTryDepth := nativeTryBlockDepth(fn.Blocks)
		layout.tryBlockDepth = tryBlockDepth
		layout.tryFrameBase = uint32(offset)
		offset += int32(maxTryDepth * armTryFrameBytes)
	}
	layout.frameSize = (offset + 15) & ^15
	return layout
}

func (b *ARM64Builder) emitSaveCalleeRegs(layout *arm64FrameLayout) {
	if layout == nil {
		return
	}
	for _, r := range layout.savedCalleeRegs {
		b.emitStr(uint32(r), regX29, uint32(layout.calleeSaveOffsets[r]))
	}
}

func (b *ARM64Builder) emitRestoreCalleeRegs(layout *arm64FrameLayout) {
	if layout == nil {
		return
	}
	for i := len(layout.savedCalleeRegs) - 1; i >= 0; i-- {
		r := layout.savedCalleeRegs[i]
		b.emitLdr(uint32(r), regX29, uint32(layout.calleeSaveOffsets[r]))
	}
}

func (b *ARM64Builder) emitStoreTempReg(layout *arm64FrameLayout, srcReg uint32, dest *ir.TempValue) {
	if dest == nil {
		return
	}
	if reg, ok := layout.regAlloc.AssignedReg(dest.ID); ok {
		if uint32(reg) != srcReg {
			b.emitMovReg(uint32(reg), srcReg)
		}
		return
	}
	b.emitStr(srcReg, regX29, uint32(layout.tempOffsets[dest.ID]))
}

func (b *ARM64Builder) emitIRFunction(fn *ir.Function) error {
	fnLabel := "fn_" + fn.Name
	b.defineLabel(fnLabel)
	if fnLabel != fn.Name {
		b.defineLabel(fn.Name)
	}

	layout := b.computeFrameLayout(fn)
	b.emitProlog(layout.frameSize)
	b.emitSaveCalleeRegs(layout)

	for i, param := range fn.Params {
		if i < 8 {
			disp := int32(16 + i*8)
			b.emitStr(uint32(i), regX29, uint32(disp))
			pName := cleanName(param.Name)
			layout.paramOffsets[pName] = disp
			layout.paramOffsets[param.Name] = disp
		}
	}

	return b.emitBlocks(fn, layout, fn.Blocks)
}

func (b *ARM64Builder) emitBlocks(fn *ir.Function, layout *arm64FrameLayout, blocks []*ir.BasicBlock) error {
	for _, blk := range blocks {
		b.defineLabel(fmt.Sprintf(".L_%s_%s", fn.Name, blk.Label))
		for _, inst := range blk.Instructions {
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
		if blk.Terminator != nil {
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
				b.emitStr(regX0, regX29, uint32(disp))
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
	switch v := val.(type) {
	case *ir.ConstInt:
		b.emitLoadImm64(reg, uint64(v.Val))
	case *ir.ConstFloat:
		b.emitLoadImm64(reg, math.Float64bits(v.Val))
	case *ir.ConstBool:
		if v.Val {
			b.emitLoadImm64(reg, 1)
		} else {
			b.emitLoadImm64(reg, 0)
		}
	case *ir.ConstString:
		b.emitLoadStringAddr(reg, v.Val)
	case *ir.ConstFnPtr:
		target := v.FnName
		if !strings.HasPrefix(target, "fn_") {
			target = "fn_" + target
		}
		b.emitLoadCodeAddr(reg, target)
	case *ir.ConstNull:
		b.emitLoadImm64(reg, 0)
	case *ir.TempValue:
		if allocReg, ok := layout.regAlloc.AssignedReg(v.ID); ok {
			if uint32(allocReg) != reg {
				b.emitMovReg(reg, uint32(allocReg))
			}
		} else {
			disp := layout.tempOffsets[v.ID]
			b.emitLdr(reg, regX29, uint32(disp))
		}
	case *ir.ParamValue:
		disp, ok := layout.paramOffsets[cleanName(v.Name)]
		if !ok {
			disp = layout.paramOffsets[v.Name]
		}
		b.emitLdr(reg, regX29, uint32(disp))
	default:
		b.emitLoadImm64(reg, 0)
	}
}

func (b *ARM64Builder) emitInstruction(fn *ir.Function, layout *arm64FrameLayout, inst ir.Instruction) error {
	switch i := inst.(type) {
	case *ir.AllocaInst:
		if i.AllocType.Kind == ir.TypeKindString {
			b.emitLoadStringAddr(regX0, "")
		} else {
			b.emitLoadImm64(regX0, 0)
		}
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX0, regX29, uint32(disp))

	case *ir.StoreInst:
		if temp, ok := i.Ptr.(*ir.TempValue); ok && layout.allocaTemps[temp.ID] {
			dstOff := layout.tempOffsets[temp.ID]
			b.emitLoadValToReg(layout, regX0, i.Val)
			b.emitStr(regX0, regX29, uint32(dstOff))
		} else {
			b.emitLoadValToReg(layout, regX1, i.Ptr)
			b.emitLoadValToReg(layout, regX0, i.Val)
			b.emitStr(regX0, regX1, 0)
		}

	case *ir.LoadInst:
		if temp, ok := i.Ptr.(*ir.TempValue); ok && layout.allocaTemps[temp.ID] {
			srcOff := layout.tempOffsets[temp.ID]
			b.emitLdr(regX0, regX29, uint32(srcOff))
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

	case *ir.CastInst:
		sourceType := i.Val.Type()
		validArrayErase := sourceType.Kind == ir.TypeKindArray && i.TargetType.Kind == ir.TypeKindArray && i.TargetType.Elem == nil
		validRawPointerCast := (sourceType.IsInteger() && i.TargetType.Kind == ir.TypeKindPtr) ||
			(sourceType.Kind == ir.TypeKindMixed && i.TargetType.Kind == ir.TypeKindPtr) ||
			(sourceType.Kind == ir.TypeKindPtr && i.TargetType.IsInteger()) ||
			(sourceType.Kind == ir.TypeKindPtr && i.TargetType.Kind == ir.TypeKindMixed) ||
			(sourceType.Kind == ir.TypeKindPtr && i.TargetType.Kind == ir.TypeKindPtr) ||
			(sourceType.Kind == ir.TypeKindPtr && i.TargetType.Kind == ir.TypeKindString) ||
			(sourceType.Kind == ir.TypeKindString && i.TargetType.Kind == ir.TypeKindPtr) ||
			(sourceType.Kind == ir.TypeKindString && i.TargetType.Kind == ir.TypeKindMixed) ||
			(sourceType.Kind == ir.TypeKindMixed && i.TargetType.Kind == ir.TypeKindString) ||
			(sourceType.IsInteger() && i.TargetType.Kind == ir.TypeKindMixed) ||
			(sourceType.Kind == ir.TypeKindMixed && i.TargetType.IsInteger())
		if !validArrayErase && !validRawPointerCast {
			return fmt.Errorf("unsupported native cast from %s to %s", i.Val.Type(), i.TargetType)
		}
		b.emitLoadValToReg(layout, regX0, i.Val)
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.BoxValueInst:
		var tag uint64 = 1 // INT
		switch i.Val.Type().Kind {
		case ir.TypeKindBool:
			tag = 3
		case ir.TypeKindF64, ir.TypeKindF32:
			tag = 2
		case ir.TypeKindString:
			tag = 4
		case ir.TypeKindPtr:
			if i.Val.Type().Elem != nil && i.Val.Type().Elem.Kind == ir.TypeKindVoid {
				tag = 0
			} else {
				tag = 5
			}
		}
		if i.Dest.Type().Kind == ir.TypeKindDecimal {
			tag = nativeDecimalTag
		}
		b.emitLoadValToReg(layout, regX1, i.Val)
		b.emitLoadImm64(regX0, tag)
		b.emitCall("joss_box_value")
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.UnboxValueInst:
		b.emitLoadValToReg(layout, regX0, i.Val)
		b.emitCall("joss_unbox_value")
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.BinaryInst:
		isFloat := (i.Dest != nil && i.Dest.Type().Kind == ir.TypeKindF64) ||
			i.Left.Type().Kind == ir.TypeKindF64 || i.Right.Type().Kind == ir.TypeKindF64

		b.emitLoadValToReg(layout, regX0, i.Left)
		b.emitLoadValToReg(layout, regX1, i.Right)

		if isFloat {
			b.emitFmovFromGen(0, regX0)
			b.emitFmovFromGen(1, regX1)
			switch i.Op {
			case ir.OpAdd:
				b.emitFadd(2, 0, 1)
			case ir.OpSub:
				b.emitFsub(2, 0, 1)
			case ir.OpMul:
				b.emitFmul(2, 0, 1)
			case ir.OpDiv:
				b.emitFdiv(2, 0, 1)
			default:
				b.emitFadd(2, 0, 1)
			}
			b.emitFmovToGen(regX2, 2)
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

		switch i.Op {
		case ir.OpAdd:
			b.emitAdd(regX2, regX0, regX1)
		case ir.OpSub:
			b.emitSub(regX2, regX0, regX1)
		case ir.OpMul:
			b.emitMul(regX2, regX0, regX1)
		case ir.OpDiv:
			b.emitSDiv(regX2, regX0, regX1)
		case ir.OpMod:
			b.emitSDiv(regX3, regX0, regX1)
			b.emitMul(regX4, regX3, regX1)
			b.emitSub(regX2, regX0, regX4)
		case ir.OpShl:
			b.emitLslv(regX2, regX0, regX1)
		case ir.OpShr:
			b.emitAsrv(regX2, regX0, regX1)
		case ir.OpAnd:
			inst := uint32(0x8A000000) | (regX1 << 16) | (regX0 << 5) | regX2
			b.emitInst(inst)
		case ir.OpOr:
			inst := uint32(0xAA000000) | (regX1 << 16) | (regX0 << 5) | regX2
			b.emitInst(inst)
		case ir.OpXor:
			inst := uint32(0xCA000000) | (regX1 << 16) | (regX0 << 5) | regX2
			b.emitInst(inst)
		default:
			b.emitAdd(regX2, regX0, regX1)
		}

		b.emitStoreTempReg(layout, regX2, i.Dest)

	case *ir.UnaryInst:
		b.emitLoadValToReg(layout, regX0, i.Val)
		switch i.Op {
		case ir.OpNeg:
			if i.Val.Type().Kind == ir.TypeKindF64 || (i.Dest != nil && (i.Dest.Type().Kind == ir.TypeKindF64)) {
				b.emitFmovFromGen(0, regX0)
				b.emitFneg(0, 0)
				b.emitFmovToGen(regX1, 0)
			} else {
				b.emitSub(regX1, regXZR, regX0)
			}
		case ir.OpNot:
			b.emitCmp(regX0, regXZR)
			trueLabel := fmt.Sprintf(".L_not_true_%d", b.text.Len())
			endLabel := fmt.Sprintf(".L_not_end_%d", b.text.Len())
			b.emitBranchCond(condEQ, trueLabel)
			b.emitLoadImm64(regX1, 0)
			b.emitBranch(endLabel)
			b.defineLabel(trueLabel)
			b.emitLoadImm64(regX1, 1)
			b.defineLabel(endLabel)
		}
		b.emitStoreTempReg(layout, regX1, i.Dest)

	case *ir.CompareInst:
		_, leftIsNull := i.Left.(*ir.ConstNull)
		_, rightIsNull := i.Right.(*ir.ConstNull)
		if !leftIsNull && !rightIsNull && (i.Left.Type().Kind == ir.TypeKindString || i.Right.Type().Kind == ir.TypeKindString) && (i.Op == ir.OpCmpEq || i.Op == ir.OpCmpNe) {
			b.emitLoadValToReg(layout, regX0, i.Left)
			b.emitLoadValToReg(layout, regX1, i.Right)
			b.emitCall("__joss_rt_strcmp")
			b.emitCmp(regX0, regXZR)
			cond := condEQ
			if i.Op == ir.OpCmpNe {
				cond = condNE
			}
			trueLabel := fmt.Sprintf(".L_strcmp_true_%d", b.text.Len())
			endLabel := fmt.Sprintf(".L_strcmp_end_%d", b.text.Len())
			b.emitBranchCond(cond, trueLabel)
			b.emitLoadImm64(regX2, 0)
			b.emitBranch(endLabel)
			b.defineLabel(trueLabel)
			b.emitLoadImm64(regX2, 1)
			b.defineLabel(endLabel)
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
		if i.Op == ir.OpSpaceship {
			gtLabel := fmt.Sprintf(".L_sp_gt_%d", b.text.Len())
			ltLabel := fmt.Sprintf(".L_sp_lt_%d", b.text.Len())
			endLabel := fmt.Sprintf(".L_sp_end_%d", b.text.Len())
			b.emitBranchCond(condGT, gtLabel)
			b.emitBranchCond(condLT, ltLabel)
			b.emitLoadImm64(regX2, 0)
			b.emitBranch(endLabel)
			b.defineLabel(gtLabel)
			b.emitLoadImm64(regX2, 1)
			b.emitBranch(endLabel)
			b.defineLabel(ltLabel)
			b.emitLoadImm64(regX2, 1)
			b.emitSub(regX2, regXZR, regX2)
			b.defineLabel(endLabel)
			b.emitStoreTempReg(layout, regX2, i.Dest)
			return nil
		}

		cond := condEQ
		switch i.Op {
		case ir.OpCmpEq:
			cond = condEQ
		case ir.OpCmpNe:
			cond = condNE
		case ir.OpCmpLt:
			cond = condLT
		case ir.OpCmpLe:
			cond = condLE
		case ir.OpCmpGt:
			cond = condGT
		case ir.OpCmpGe:
			cond = condGE
		}
		trueLabel := fmt.Sprintf(".L_cmp_true_%d", b.text.Len())
		endLabel := fmt.Sprintf(".L_cmp_end_%d", b.text.Len())
		b.emitBranchCond(cond, trueLabel)
		b.emitLoadImm64(regX2, 0)
		b.emitBranch(endLabel)
		b.defineLabel(trueLabel)
		b.emitLoadImm64(regX2, 1)
		b.defineLabel(endLabel)
		b.emitStoreTempReg(layout, regX2, i.Dest)

	case *ir.CallBuiltinInst:
		if (i.BuiltinID == "__joss_bit_and" || i.BuiltinID == "__joss_bit_or" || i.BuiltinID == "__joss_bit_xor") && len(i.Args) == 2 {
			b.emitLoadValToReg(layout, regX0, i.Args[0])
			b.emitLoadValToReg(layout, regX1, i.Args[1])
			switch i.BuiltinID {
			case "__joss_bit_and":
				b.emitInst(0x8A010000) // AND X0, X0, X1
			case "__joss_bit_or":
				b.emitInst(0xAA010000) // ORR X0, X0, X1
			case "__joss_bit_xor":
				b.emitInst(0xCA010000) // EOR X0, X0, X1
			}
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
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
		if (i.BuiltinID == "__joss_http_dispatch" || i.BuiltinID == "__joss_get_embedded_asset") && b.prog.Functions[i.BuiltinID] == nil {
			if i.BuiltinID == "__joss_http_dispatch" && len(i.Args) >= 3 && b.prog.Functions["joss_ws_run_loop"] != nil {
				b.emitLoadValToReg(layout, regX0, i.Args[2])
				b.emitCall("fn_joss_ws_run_loop")
			} else {
				b.emitLoadStringAddr(regX0, "")
			}
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		if (i.BuiltinID == "floatval" || i.BuiltinID == "doubleval") && len(i.Args) > 0 {
			arg := i.Args[0]
			b.emitLoadValToReg(layout, regX0, arg)
			switch arg.Type().Kind {
			case ir.TypeKindI64:
				b.emitScvtf(0, regX0)
				b.emitFmovToGen(regX0, 0)
			case ir.TypeKindF64:
				// Float values already use their IEEE-754 bits in the IR slot.
			case ir.TypeKindString:
				b.emitCall("fn_floatval_str")
			default:
				// Keep the existing native parser for string inputs and other
				// conversions whose semantics are not a bit-preserving cast.
				goto callBuiltinNormally
			}
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
	callBuiltinNormally:
		if i.BuiltinID == "intval" && len(i.Args) > 0 && (i.Args[0].Type().IsInteger() || i.Args[0].Type().Kind == ir.TypeKindBool) {
			b.emitLoadValToReg(layout, regX0, i.Args[0])
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		if i.BuiltinID == "intval" && len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64) {
			b.emitLoadValToReg(layout, regX0, i.Args[0])
			b.emitFmovFromGen(0, regX0)
			b.emitFcvtzs(regX0, 0)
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
		for idx := 0; idx < 8; idx++ {
			if idx < len(i.Args) {
				b.emitLoadValToReg(layout, uint32(idx), i.Args[idx])
			} else if i.BuiltinID == "substr" && idx == 2 && len(i.Args) < 3 {
				// max int64 is the native sentinel for an omitted length.
				b.emitLoadImm64(uint32(idx), arm64SubstrOmittedLength)
			} else {
				b.emitLoadImm64(uint32(idx), 0)
			}
		}
		fnLabel := "fn_" + i.BuiltinID
		if i.BuiltinID == "__joss_zip_extract" {
			fnLabel = "joss_zip_extract"
		} else if i.BuiltinID == "cerr" {
			fnLabel = "fn_Console_error"
		} else if i.BuiltinID == "json_decode" && hasProgramFunction(b.prog, "__joss_host_JSON_decode") {
			fnLabel = "fn___joss_host_JSON_decode"
		} else if i.BuiltinID == "json_encode" && hasProgramFunction(b.prog, "__joss_host_JSON_encode") {
			fnLabel = "fn___joss_host_JSON_encode"
		} else if i.BuiltinID == "strtotime" && hasProgramFunction(b.prog, "__joss_strtotime") {
			fnLabel = "fn___joss_strtotime"
		} else if i.BuiltinID == "base64_decode" && hasProgramFunction(b.prog, "__joss_base64url_decode_str") {
			fnLabel = "fn___joss_base64url_decode_str"
		} else if i.BuiltinID == "file_put_contents" && hasProgramFunction(b.prog, "__joss_file_put_contents") {
			fnLabel = "fn___joss_file_put_contents"
		} else if i.BuiltinID == "unlink" && hasProgramFunction(b.prog, "__joss_unlink") {
			fnLabel = "fn___joss_unlink"
		} else if i.BuiltinID == "md5" && hasProgramFunction(b.prog, "__joss_md5") {
			fnLabel = "fn___joss_md5"
		} else if i.BuiltinID == "gmdate" && hasProgramFunction(b.prog, "__joss_gmdate") {
			fnLabel = "fn___joss_gmdate"
		} else if i.BuiltinID == "rsa_sign_sha256" && hasProgramFunction(b.prog, "__joss_rsa_sign_sha256") {
			fnLabel = "fn___joss_rsa_sign_sha256"
		}
		if i.BuiltinID == "is_not_null" || i.BuiltinID == "joss_is_not_null" {
			fnLabel = "joss_is_not_null"
		} else if i.BuiltinID == "to_string" || i.BuiltinID == "strval" {
			if len(i.Args) == 1 && i.Args[0].Type().Kind == ir.TypeKindBool {
				fnLabel = "joss_bool_to_str"
			} else if len(i.Args) == 1 && i.Args[0].Type().IsInteger() {
				fnLabel = "joss_i64_to_str"
			} else if len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64) {
				fnLabel = "joss_f64_to_string"
			} else {
				fnLabel = "joss_to_string"
			}
		}
		b.emitCall(fnLabel)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.CallPrimitiveMethodInst:
		if isNativePrimitiveMethod(i.TypeKind, i.MethodName) {
			fnLabel := "joss_arr_len"
			tk := strings.ToLower(i.TypeKind)
			if strings.HasPrefix(tk, "array") && i.MethodName == "push" {
				fnLabel = "joss_arr_push_i64"
			} else if strings.HasPrefix(tk, "array") && i.MethodName == "pop" {
				fnLabel = "fn_array_pop"
			} else if strings.HasPrefix(tk, "string") && i.MethodName == "length" {
				fnLabel = "fn_strlen"
			} else if strings.HasPrefix(tk, "map") {
				fnLabel = "joss_map_len"
			}
			for idx, arg := range i.Args {
				if idx < 8 {
					b.emitLoadValToReg(layout, uint32(idx), arg)
				}
			}
			b.emitCall(fnLabel)
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		return fmt.Errorf("%s", analyzer.FormatCapabilityError("primitive method "+i.TypeKind+"::"+i.MethodName))

	case *ir.CallHostServiceInst:
		if isSupportedHostService(b.target, i.ClassName, i.MethodName) || hasJossHostServiceImplementation(b.prog, i.ClassName, i.MethodName) {
			b.usesExtendedStdlib = true
			for idx := 0; idx < 8; idx++ {
				if idx < len(i.Args) {
					b.emitLoadValToReg(layout, uint32(idx), i.Args[idx])
				} else {
					b.emitLoadImm64(uint32(idx), 0)
				}
			}
			fnLabel := "fn_" + jossHostServiceFunctionName(b.prog, i.ClassName, i.MethodName)
			if i.ClassName == "View" && i.MethodName == "render" {
				fnLabel = "fn_view"
			}
			b.emitCall(fnLabel)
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
		if i.Callee == "__joss_http_dispatch" && b.prog.Functions["__joss_http_dispatch"] == nil {
			if len(i.Args) >= 3 && b.prog.Functions["joss_ws_run_loop"] != nil {
				b.emitLoadValToReg(layout, regX0, i.Args[2])
				b.emitCall("fn_joss_ws_run_loop")
			} else {
				b.emitLoadStringAddr(regX0, "")
			}
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		if i.Callee == "floatval" && len(i.Args) > 0 {
			arg := i.Args[0]
			b.emitLoadValToReg(layout, regX0, arg)
			switch arg.Type().Kind {
			case ir.TypeKindI64:
				b.emitScvtf(0, regX0)
				b.emitFmovToGen(regX0, 0)
			case ir.TypeKindF64:
			default:
				goto callNormally
			}
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
	callNormally:
		if i.Callee == "intval" && len(i.Args) > 0 && (i.Args[0].Type().IsInteger() || i.Args[0].Type().Kind == ir.TypeKindBool) {
			b.emitLoadValToReg(layout, regX0, i.Args[0])
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		if i.Callee == "intval" && len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64) {
			b.emitLoadValToReg(layout, regX0, i.Args[0])
			b.emitFmovFromGen(0, regX0)
			b.emitFcvtzs(regX0, 0)
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		if (i.Callee == "print" || i.Callee == "println" || i.Callee == "echo") && len(i.Args) > 0 {
			arg := i.Args[0]
			b.emitLoadValToReg(layout, regX0, arg)
			if arg.Type().Kind == ir.TypeKindString {
				b.emitCall("joss_print_string")
			} else if arg.Type().Kind == ir.TypeKindBool {
				b.emitCall("joss_print_bool")
			} else if arg.Type().Kind == ir.TypeKindI64 {
				b.emitCall("joss_print_i64")
			} else {
				b.emitCall("joss_print_mixed")
			}
			if i.Dest != nil {
				b.emitLoadImm64(regX0, 0)
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}

		if isExtendedStdlibCallee(i.Callee) || (b.prog != nil && b.prog.Functions[i.Callee] == nil) {
			b.usesExtendedStdlib = true
		}

		for idx := 0; idx < 8; idx++ {
			if idx < len(i.Args) {
				b.emitLoadValToReg(layout, uint32(idx), i.Args[idx])
			} else {
				b.emitLoadImm64(uint32(idx), 0)
			}
		}

		targetLabel := "fn_" + i.Callee
		if strings.HasPrefix(i.Callee, "fn_") {
			targetLabel = i.Callee
		}
		if i.Callee == "is_not_null" || i.Callee == "joss_is_not_null" {
			targetLabel = "joss_is_not_null"
		} else if i.Callee == "strtotime" && hasProgramFunction(b.prog, "__joss_strtotime") {
			targetLabel = "fn___joss_strtotime"
		} else if i.Callee == "base64_decode" && hasProgramFunction(b.prog, "__joss_base64url_decode_str") {
			targetLabel = "fn___joss_base64url_decode_str"
		} else if i.Callee == "file_put_contents" && hasProgramFunction(b.prog, "__joss_file_put_contents") {
			targetLabel = "fn___joss_file_put_contents"
		} else if i.Callee == "unlink" && hasProgramFunction(b.prog, "__joss_unlink") {
			targetLabel = "fn___joss_unlink"
		} else if i.Callee == "__joss_host_Plugin_call" && hasProgramFunction(b.prog, "__joss_plugin_dispatch") {
			targetLabel = "fn___joss_plugin_dispatch"
		} else if i.Callee == "md5" && hasProgramFunction(b.prog, "__joss_md5") {
			targetLabel = "fn___joss_md5"
		} else if i.Callee == "gmdate" && hasProgramFunction(b.prog, "__joss_gmdate") {
			targetLabel = "fn___joss_gmdate"
		} else if i.Callee == "rsa_sign_sha256" && hasProgramFunction(b.prog, "__joss_rsa_sign_sha256") {
			targetLabel = "fn___joss_rsa_sign_sha256"
		} else if i.Callee == "to_string" || i.Callee == "strval" {
			if len(i.Args) == 1 && i.Args[0].Type().Kind == ir.TypeKindBool {
				targetLabel = "joss_bool_to_str"
			} else if len(i.Args) == 1 && i.Args[0].Type().IsInteger() {
				targetLabel = "joss_i64_to_str"
			} else if len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64) {
				targetLabel = "joss_f64_to_string"
			} else {
				targetLabel = "joss_to_string"
			}
		}
		trackedCall := b.prog != nil && b.prog.Functions[i.Callee] != nil
		if trackedCall {
			b.emitPushNativeStackFrame(fn, fn.SourceLine)
		}
		b.emitCall(targetLabel)
		if trackedCall {
			b.emitPopNativeStackFrame()
		}

		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.CallIndirectInst:
		b.emitLoadValToReg(layout, regX0, i.CalleeVal)
		b.emitCall("joss_closure_prepare_call")
		b.emitMovReg(regX9, regX0)
		for idx := 0; idx < 8; idx++ {
			if idx < len(i.Args) {
				b.emitLoadValToReg(layout, uint32(idx), i.Args[idx])
			} else {
				b.emitLoadImm64(uint32(idx), 0)
			}
		}
		b.emitBlr(regX9)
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
		for idx := 0; idx < 8; idx++ {
			if idx < len(i.Args) {
				b.emitLoadValToReg(layout, uint32(idx), i.Args[idx])
			} else {
				b.emitLoadImm64(uint32(idx), 0)
			}
		}
		targetLabel := "joss_" + i.Func
		if i.Func == "is_not_null" || i.Func == "joss_is_not_null" {
			targetLabel = "joss_is_not_null"
		} else if i.Func == "to_string" || i.Func == "strval" {
			if len(i.Args) == 1 && i.Args[0].Type().Kind == ir.TypeKindBool {
				targetLabel = "joss_bool_to_str"
			} else if len(i.Args) == 1 && i.Args[0].Type().IsInteger() {
				targetLabel = "joss_i64_to_str"
			} else if len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64) {
				targetLabel = "joss_f64_to_string"
			} else {
				targetLabel = "joss_to_string"
			}
		} else if b.prog.Functions[i.Func] != nil || isNativeBuiltinHelper(i.Func) || isSupportedRuntimeCallee(i.Func) {
			targetLabel = "fn_" + i.Func
		} else if i.Func == "str_concat" {
			targetLabel = "joss_str_concat"
		} else if strings.HasPrefix(i.Func, "joss_") {
			targetLabel = i.Func
		}
		if i.Func == "joss_register_plugin_dispatcher" {
			return nil
		}
		if i.Func == "joss_dev_view_chunk" {
			if b.prog.Functions["__joss_dev_view_chunk"] != nil {
				b.emitCall("fn___joss_dev_view_chunk")
			} else {
				b.emitLoadStringAddr(regX0, "")
			}
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		if strings.Contains(i.Func, "__joss_http_dispatch") {
			if b.prog.Functions["__joss_http_dispatch"] != nil {
				b.emitCall("fn___joss_http_dispatch")
			} else if len(i.Args) >= 3 && b.prog.Functions["joss_ws_run_loop"] != nil {
				b.emitLoadValToReg(layout, regX0, i.Args[2])
				b.emitCall("fn_joss_ws_run_loop")
			} else {
				b.emitLoadStringAddr(regX0, "")
			}
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		if i.Func == "joss_ws_wrap" && len(i.Args) >= 1 {
			b.emitLoadValToReg(layout, regX0, i.Args[0])
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		b.emitCall(targetLabel)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.NewObjectInst:
		b.emitLoadStringAddr(regX0, i.ClassName)
		b.emitCall("joss_obj_new")
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.LoadFieldInst:
		b.emitLoadValToReg(layout, regX0, i.Obj)
		b.emitLoadStringAddr(regX1, i.FieldName)
		b.emitCall("joss_obj_get_field_i64")
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.StoreFieldInst:
		b.emitLoadValToReg(layout, regX0, i.Obj)
		b.emitLoadStringAddr(regX1, i.FieldName)
		b.emitLoadValToReg(layout, regX2, i.Val)
		b.emitCall("joss_obj_set_field_i64")

	case *ir.NewArrayInst:
		b.emitLoadImm64(regX0, uint64(len(i.Elements)))
		b.emitCall("joss_arr_new")
		b.emitStoreTempReg(layout, regX0, i.Dest)
		for _, el := range i.Elements {
			b.emitLoadValToReg(layout, regX1, el)
			b.emitLoadValToReg(layout, regX0, i.Dest)
			b.emitCall("joss_arr_push_i64")
		}

	case *ir.ArrayGetInst:
		b.emitLoadValToReg(layout, regX0, i.Array)
		b.emitLoadValToReg(layout, regX1, i.Index)
		b.emitCall("joss_arr_get_i64")
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.ArraySetInst:
		b.emitLoadValToReg(layout, regX0, i.Array)
		b.emitLoadValToReg(layout, regX1, i.Index)
		b.emitLoadValToReg(layout, regX2, i.Val)
		b.emitCall("joss_arr_set_i64")

	case *ir.NewMapInst:
		b.emitLoadImm64(regX0, uint64(len(i.Pairs)))
		b.emitCall("joss_map_new")
		b.emitStoreTempReg(layout, regX0, i.Dest)
		for _, pair := range i.Pairs {
			b.emitLoadValToReg(layout, regX1, pair[0])
			b.emitLoadValToReg(layout, regX2, pair[1])
			b.emitLoadValToReg(layout, regX0, i.Dest)
			helper := "joss_map_set_i64"
			if pair[1].Type().Kind == ir.TypeKindString {
				helper = "joss_map_set_str"
			}
			b.emitCall(helper)
		}

	case *ir.MapGetInst:
		b.emitLoadValToReg(layout, regX0, i.Map)
		b.emitLoadValToReg(layout, regX1, i.Key)
		helper := "joss_map_get_i64"
		if i.Dest.Type().Kind == ir.TypeKindString {
			helper = "joss_map_get_str"
		}
		b.emitCall(helper)
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.MapSetInst:
		b.emitLoadValToReg(layout, regX0, i.Map)
		b.emitLoadValToReg(layout, regX1, i.Key)
		b.emitLoadValToReg(layout, regX2, i.Val)
		b.emitCall("joss_map_set_i64")

	case *ir.MapDeleteInst:
		b.emitLoadValToReg(layout, regX0, i.Map)
		b.emitLoadValToReg(layout, regX1, i.Key)
		b.emitCall("joss_map_delete_i64")

	case *ir.AllocBufferInst:
		// Header: 24 bytes [0]=dataPtr, [8]=len(0), [16]=cap(>=16)
		b.emitLoadValToReg(layout, regX0, i.Cap)
		b.emitLoadImm64(regX1, 16)
		b.emitCmp(regX0, regX1)
		okLbl := fmt.Sprintf("arm_buf_cap_ok_%p", i)
		b.emitBranchCond(condGE, okLbl)
		b.emitMovReg(regX0, regX1)
		b.defineLabel(okLbl)
		b.emitSubImm(regSP, regSP, 16)
		b.emitStr(regX0, regSP, 0) // [sp+0] = cap
		b.emitCall("__joss_os_alloc")
		b.emitStr(regX0, regSP, 8) // [sp+8] = dataPtr
		b.emitLoadImm64(regX0, 24)
		b.emitCall("__joss_os_alloc")
		b.emitLdr(regX1, regSP, 8) // dataPtr
		b.emitLdr(regX2, regSP, 0) // cap
		b.emitAddImm(regSP, regSP, 16)
		b.emitStr(regX1, regX0, 0)
		b.emitStr(regXZR, regX0, 8)
		b.emitStr(regX2, regX0, 16)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.FreeBufferInst:
		b.emitLoadValToReg(layout, regX0, i.Buf)
		b.emitCall("joss_buf_free")

	case *ir.BufferLenInst:
		b.emitLoadValToReg(layout, regX0, i.Buf)
		b.emitCmp(regX0, regXZR)
		zLbl := fmt.Sprintf("arm_buflen_zero_%p", i)
		doneLbl := fmt.Sprintf("arm_buflen_done_%p", i)
		b.emitBranchCond(condEQ, zLbl)
		b.emitLdr(regX0, regX0, 8)
		b.emitBranch(doneLbl)
		b.defineLabel(zLbl)
		b.emitLoadImm64(regX0, 0)
		b.defineLabel(doneLbl)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.BufferGetInst:
		b.emitLoadValToReg(layout, regX1, i.Index)
		b.emitLoadValToReg(layout, regX0, i.Buf)
		zLbl := fmt.Sprintf("arm_bufget_zero_%p", i)
		doneLbl := fmt.Sprintf("arm_bufget_done_%p", i)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, zLbl)
		b.emitCmp(regX1, regXZR)
		b.emitBranchCond(condLT, zLbl)
		b.emitLdr(regX2, regX0, 8) // len
		b.emitCmp(regX1, regX2)
		b.emitBranchCond(condGE, zLbl)
		b.emitLdr(regX2, regX0, 0) // dataPtr
		b.emitAdd(regX2, regX2, regX1)
		b.emitLdrb(regX0, regX2, 0)
		b.emitBranch(doneLbl)
		b.defineLabel(zLbl)
		b.emitLoadImm64(regX0, 0)
		b.defineLabel(doneLbl)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}

	case *ir.BufferSetInst:
		b.emitLoadValToReg(layout, regX3, i.Val)
		b.emitLoadValToReg(layout, regX1, i.Index)
		b.emitLoadValToReg(layout, regX0, i.Buf)
		skipLbl := fmt.Sprintf("arm_bufset_skip_%p", i)
		noGrowLbl := fmt.Sprintf("arm_bufset_nogrow_%p", i)
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, skipLbl)
		b.emitCmp(regX1, regXZR)
		b.emitBranchCond(condLT, skipLbl)
		b.emitLdr(regX2, regX0, 16) // cap
		b.emitCmp(regX1, regX2)
		b.emitBranchCond(condGE, skipLbl)
		b.emitLdr(regX2, regX0, 0) // dataPtr
		b.emitAdd(regX4, regX2, regX1)
		b.emitStrb(regX3, regX4, 0)
		b.emitAddImm(regX1, regX1, 1)
		b.emitLdr(regX2, regX0, 8) // len
		b.emitCmp(regX1, regX2)
		b.emitBranchCond(condLE, noGrowLbl)
		b.emitStr(regX1, regX0, 8)
		b.defineLabel(noGrowLbl)
		b.defineLabel(skipLbl)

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

func (b *ARM64Builder) registerDynamicImport(dll, symbol string) string {
	key := PEImportKey(dll, symbol)
	if b.dynamicImportSeen == nil {
		b.dynamicImportSeen = make(map[string]bool)
	}
	if !b.dynamicImportSeen[key] {
		b.dynamicImportSeen[key] = true
		b.dynamicImports = append(b.dynamicImports, PEImportSpec{DLL: dll, Symbol: symbol})
	}
	return key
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
	b.emitInst(uint32(0xD2800000) | regX16)
	b.emitInst(uint32(0xF2800000) | (1 << 21) | regX16)
	b.emitInst(uint32(0xF2800000) | (2 << 21) | regX16)
	if b.target.OS == "linux" || b.target.OS == "android" {
		b.elfRelocs = append(b.elfRelocs, ELFRelocPatch{TextOffset: uint32(patchOffset), Symbol: symbol, IsARM64: true})
	} else {
		b.relocs = append(b.relocs, arm64Reloc{
			kind: arm64RelocDynamicIAT, patchOffset: patchOffset, dynamicIATKey: key,
		})
	}
	b.emitInst(0xF9400210) // ldr x16, [x16]
	b.emitInst(0xD63F0200) // blr x16
}

// Reserve a worker before publishing its entry point. The release on exit
// makes the worker's result visible before the collector resumes.
func (b *ARM64Builder) emitGCWorkerCountChange(retryLabel string, reserve bool) {
	b.emitAtomicCountChange(dataOffGCActiveThreads, retryLabel, reserve)
}

func (b *ARM64Builder) emitAtomicCountChange(offset uint32, retryLabel string, increment bool) {
	b.emitLoadDataAddr(regX1, offset)
	b.defineLabel(retryLabel)
	b.emitInst(0xC85FFC22) // ldaxr x2, [x1]
	if increment {
		b.emitAddImm(regX2, regX2, 1)
	} else {
		b.emitSubImm(regX2, regX2, 1)
	}
	b.emitInst(0xC803FC22) // stlxr w3, x2, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, retryLabel)
}

func (b *ARM64Builder) emitNativeMemoryHelpers() {
	b.emitNativeFileStreams()
	b.emitNativeProcess()
	if programUsesAny(b.prog, "joss_raw_map", "joss_raw_unmap", "joss_raw_zero", "joss_raw_copy") {
		b.emitRawMemoryPrimitives()
	}
	if programUsesAny(b.prog, "joss_file_remove") {
		b.emitFileRemove()
	}
	b.defineLabel("joss_buf_free")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_buf_free_ret")
	b.emitStr(regXZR, regX0, 0)
	b.emitStr(regXZR, regX0, 8)
	b.emitStr(regXZR, regX0, 16)
	b.defineLabel(".arm_buf_free_ret")
	b.emitRet(regX30)

	// joss_buf_append_byte(x0 = buf, x1 = byteVal)
	b.defineLabel("joss_buf_append_byte")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_buf_ab_ret")
	b.emitProlog(48)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitStr(regX21, regSP, 32)
	b.emitMovReg(regX19, regX0)  // buf
	b.emitMovReg(regX20, regX1)  // byteVal
	b.emitLdr(regX2, regX19, 8)  // len
	b.emitLdr(regX3, regX19, 16) // cap
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condLT, ".arm_buf_ab_write")
	b.emitMovReg(regX21, regX3)
	b.emitCmp(regX21, regXZR)
	b.emitBranchCond(condGT, ".arm_buf_ab_double")
	b.emitLoadImm64(regX21, 64)
	b.emitBranch(".arm_buf_ab_alloc")
	b.defineLabel(".arm_buf_ab_double")
	b.emitAdd(regX21, regX21, regX21)
	b.defineLabel(".arm_buf_ab_alloc")
	b.emitMovReg(regX0, regX21)
	b.emitCall("__joss_os_alloc")
	b.emitLoadImm64(regX4, 0)   // i
	b.emitLdr(regX5, regX19, 0) // oldPtr
	b.emitLdr(regX6, regX19, 8) // len
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condEQ, ".arm_buf_ab_copy_done")
	b.defineLabel(".arm_buf_ab_copy_loop")
	b.emitCmp(regX4, regX6)
	b.emitBranchCond(condGE, ".arm_buf_ab_copy_done")
	b.emitAdd(regX7, regX5, regX4)
	b.emitLdrb(regX8, regX7, 0)
	b.emitAdd(regX9, regX0, regX4)
	b.emitStrb(regX8, regX9, 0)
	b.emitAddImm(regX4, regX4, 1)
	b.emitBranch(".arm_buf_ab_copy_loop")
	b.defineLabel(".arm_buf_ab_copy_done")
	b.emitStr(regX0, regX19, 0)
	b.emitStr(regX21, regX19, 16)
	b.defineLabel(".arm_buf_ab_write")
	b.emitLdr(regX2, regX19, 0) // dataPtr
	b.emitLdr(regX3, regX19, 8) // len
	b.emitAdd(regX4, regX2, regX3)
	b.emitStrb(regX20, regX4, 0)
	b.emitAddImm(regX3, regX3, 1)
	b.emitStr(regX3, regX19, 8)
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitLdr(regX21, regSP, 32)
	b.emitEpilog(48)
	b.defineLabel(".arm_buf_ab_ret")
	b.emitRet(regX30)

	// joss_buf_append_cstr(x0 = buf, x1 = cstr)
	b.defineLabel("joss_buf_append_cstr")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm_buf_ac_ret")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_buf_ac_ret")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitStr(regX20, regSP, 24)
	b.emitMovReg(regX19, regX0)
	b.emitMovReg(regX20, regX1)
	b.defineLabel(".arm_buf_ac_loop")
	b.emitLdrb(regX1, regX20, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm_buf_ac_done")
	b.emitMovReg(regX0, regX19)
	b.emitCall("joss_buf_append_byte")
	b.emitAddImm(regX20, regX20, 1)
	b.emitBranch(".arm_buf_ac_loop")
	b.defineLabel(".arm_buf_ac_done")
	b.emitLdr(regX19, regSP, 16)
	b.emitLdr(regX20, regSP, 24)
	b.emitEpilog(32)
	b.defineLabel(".arm_buf_ac_ret")
	b.emitRet(regX30)

	// joss_buf_to_cstr(x0 = buf) -> x0 = NUL-terminated string
	b.defineLabel("joss_buf_to_cstr")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm_buf_tc_nonnull")
	b.emitLoadStringAddr(regX0, "")
	b.emitRet(regX30)
	b.defineLabel(".arm_buf_tc_nonnull")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0)
	b.emitLdr(regX0, regX19, 8) // len
	b.emitAddImm(regX0, regX0, 1)
	b.emitCall("__joss_os_alloc")
	b.emitLoadImm64(regX4, 0)
	b.emitLdr(regX5, regX19, 0) // dataPtr
	b.emitLdr(regX6, regX19, 8) // len
	b.emitCmp(regX5, regXZR)
	b.emitBranchCond(condEQ, ".arm_buf_tc_done")
	b.defineLabel(".arm_buf_tc_loop")
	b.emitCmp(regX4, regX6)
	b.emitBranchCond(condGE, ".arm_buf_tc_done")
	b.emitAdd(regX7, regX5, regX4)
	b.emitLdrb(regX8, regX7, 0)
	b.emitAdd(regX9, regX0, regX4)
	b.emitStrb(regX8, regX9, 0)
	b.emitAddImm(regX4, regX4, 1)
	b.emitBranch(".arm_buf_tc_loop")
	b.defineLabel(".arm_buf_tc_done")
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)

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
	b.emitInst(0x885FFC23) // ldaxr w3, [x1]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, ".arm_gc_alloc_lock_wait")
	b.emitInst(0x88047C22) // stxr w4, w2, [x1]
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".arm_gc_alloc_locked")
	b.emitBranch(".arm_gc_alloc_lock_try")
	b.defineLabel(".arm_gc_alloc_lock_wait")
	b.emitInst(0xD503203F) // yield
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
	b.emitInst(0x889FFC3F) // stlr wzr, [x1]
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
		b.emitInst(0xD370FC10) // lsr x16, x0, #48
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
		b.emitInst(0xAA0700C6) // orr x6, x6, x7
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
	b.defineLabel("joss_memory_gc_collect_raw")
	if parkedGC {
		b.emitLoadDataAddr(regX1, dataOffGCWorkerFuture)
		b.emitLdr(regX0, regX1, 0) // only the entry thread coordinates
	} else {
		b.emitLoadDataAddr(regX1, dataOffGCActiveThreads)
		b.emitInst(0xC8DFFC20) // ldar x0, [x1], acquiring published task results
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
		b.emitInst(0xC8DFFC20) // ldar x0, [x1]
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
	if indexedGC {
		b.emitInst(0x910003F3) // mov x19, sp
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
		b.emitLoadDataAddr(regX1, dataOffActiveRequest+8)
		b.emitStr(regX1, regSP, 136)
		b.emitLoadDataAddr(regX0, dataOffGCHead)
		b.emitLdr(regX0, regX0, 0)
		b.emitLoadDataAddr(regX1, dataOffGCObjectsLive)
		b.emitLdr(regX1, regX1, 0)
		b.emitAddImm(regX2, regSP, 96)
		b.emitLoadImm64(regX3, 3) // Stack, compiled globals, runtime roots.
		b.emitLoadDataAddr(regX4, dataOffGCParkedHead)
		b.emitLdr(regX4, regX4, 0)
		b.emitLoadDataAddr(regX5, dataOffGCParkedCount)
		b.emitLdr(regX5, regX5, 0)
		b.emitCall("fn___joss_gc_mark_native")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm_gc_collect_abort")
	} else {
		// Scan stack [sp .. dataOffStackBottom]
		b.emitInst(0x910003F3) // mov x19, sp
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
		b.emitLoadDataAddr(regX19, dataOffGranDBTables)
		b.emitLoadDataAddr(regX20, dataOffActiveRequest+8)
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
	b.emitInst(0x927FF042) // and x2, x2, #-2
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
	b.emitLoadDataAddr(regX1, dataOffGCBytesLive)
	b.emitLdr(regX0, regX1, 0)
	if hasProgramFunction(b.prog, "__joss_gc_next_threshold") {
		b.emitMovReg(regX1, regX28)
		b.emitLoadDataAddr(regX2, dataOffGCThreshold)
		b.emitLdr(regX2, regX2, 0)
		b.emitLoadDataAddr(regX3, dataOffPageBytes)
		b.emitLdr(regX3, regX3, 0)
		b.emitCall("fn___joss_gc_next_threshold")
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
		b.emitCall("joss_memory_arena_used_raw")
		b.emitLoadDataAddr(regX1, dataOffGCBytesLive)
		b.emitLdr(regX1, regX1, 0)
		b.emitAdd(regX0, regX0, regX1)
		b.emitLoadImm64(regX1, 4*1024*1024)
		b.emitAdd(regX0, regX0, regX1)
		b.emitEpilog(96)
	} else if b.target.OS == "darwin" && b.hasRelocTarget("joss_memory_rss_raw") {
		b.emitProlog(darwinTaskInfoSize + 16)
		b.emitDynamicImportCall("/usr/lib/libSystem.B.dylib", "getpid")
		b.emitLoadImm64(regX1, darwinTaskInfoFlavor)
		b.emitLoadImm64(regX2, 0) // arg
		b.emitAddImm(regX3, regSP, 16)
		b.emitLoadImm64(regX4, darwinTaskInfoSize)
		b.emitDynamicImportCall("/usr/lib/libSystem.B.dylib", "proc_pidinfo")
		b.emitCmpImm(regX0, darwinTaskInfoSize)
		b.emitBranchCond(condNE, ".arm_rss_darwin_unavailable")
		b.emitLdr(regX0, regSP, 16+darwinTaskInfoResidentOffset)
		b.emitBranch(".arm_rss_darwin_done")
		b.defineLabel(".arm_rss_darwin_unavailable")
		b.emitLoadImm64(regX0, 0)
		b.defineLabel(".arm_rss_darwin_done")
		b.emitEpilog(darwinTaskInfoSize + 16)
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
		b.emitCall("joss_memory_arena_used_raw")
		b.emitLoadDataAddr(regX1, dataOffGCBytesLive)
		b.emitLdr(regX1, regX1, 0)
		b.emitAdd(regX0, regX0, regX1)
		b.emitLoadImm64(regX1, 4*1024*1024)
		b.emitAdd(regX0, regX0, regX1)
		b.emitLdr(regX19, regSP, 16)
		b.emitEpilog(160)
	} else {
		b.emitProlog(16)
		b.emitCall("joss_memory_arena_used_raw")
		b.emitLoadDataAddr(regX1, dataOffGCBytesLive)
		b.emitLdr(regX1, regX1, 0)
		b.emitAdd(regX0, regX0, regX1)
		b.emitLoadImm64(regX1, 4*1024*1024)
		b.emitAdd(regX0, regX0, regX1)
		b.emitEpilog(16)
	}

	b.defineLabel("joss_memory_trim_raw")
	b.emitProlog(16)
	b.emitCall("joss_memory_gc_collect_raw")
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(16)

	b.defineLabel("joss_memory_size_of_raw")
	b.emitCmpImm(regX0, 0)
	b.emitBranchCond(condEQ, ".sz_8")
	b.emitCmpImm(regX0, 65536)
	b.emitBranchCond(condLS, ".sz_8")
	b.emitLoadImm64(regX0, 64)
	b.emitRet(regX30)
	b.defineLabel(".sz_8")
	b.emitLoadImm64(regX0, 8)
	b.emitRet(regX30)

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
		b.emitInst(uint32(0xD2800000) | 16)
		b.emitInst(uint32(0xF2800000) | (1 << 21) | 16)
		b.emitInst(uint32(0xF2800000) | (2 << 21) | 16)
		b.relocs = append(b.relocs, arm64Reloc{kind: arm64RelocDynamicIAT, patchOffset: patchOffset, dynamicIATKey: key})
		b.emitInst(0xF9400210)
		b.emitInst(0xD63F0200)
		b.emitEpilog(16)
	} else if b.target.OS == "linux" || b.target.OS == "android" {
		b.emitLoadImm64(regX2, 0)
		b.emitLoadImm64(regX8, 278) // __NR_getrandom
		b.emitSyscall()
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	} else if b.target.OS == "darwin" {
		if b.isJITMode {
			// In-memory macOS JIT: invoke Darwin SYS_getentropy (#500) directly in <=256B chunks
			// so no dynamic dyld stub is required during JIT execution.
			b.emitProlog(16)
			b.emitMovReg(regX9, regX0)  // dst ptr
			b.emitMovReg(regX10, regX1) // remaining bytes
			loopLbl := fmt.Sprintf("arm_csprng_jit_loop_%p", b)
			doneLbl := fmt.Sprintf("arm_csprng_jit_done_%p", b)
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
			b.emitAdd(regX9, regX9, regX11)
			b.emitSub(regX10, regX10, regX11)
			b.emitBranch(loopLbl)
			b.defineLabel(doneLbl)
			b.emitLoadImm64(regX0, 0)
			b.emitEpilog(16)
		} else {
			b.emitProlog(16)
			b.emitDynamicImportCall("/usr/lib/libSystem.B.dylib", "arc4random_buf")
			b.emitLoadImm64(regX0, 0)
			b.emitEpilog(16)
		}
	} else {
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}

	b.defineLabel("joss_bcrypt_verify_raw")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	// fn_Mutex_new() -> x0 = 16-byte zeroed persistent mutex handle
	b.defineLabel("fn_Mutex_new")
	b.emitProlog(16)
	b.emitLoadImm64(regX0, 16)
	b.emitCall("__joss_gc_alloc")
	b.emitEpilog(16)

	// fn_Mutex_lock(x0 = ptr)
	b.defineLabel("fn_Mutex_lock")
	b.emitCmp(regX0, regXZR)
	lockDoneLbl := fmt.Sprintf("arm_mutex_lock_done_%p", b)
	b.emitBranchCond(condEQ, lockDoneLbl)
	b.emitLoadImm64(regX1, 1)
	lockSpinLbl := fmt.Sprintf("arm_mutex_lock_spin_%p", b)
	b.defineLabel(lockSpinLbl)
	b.emitInst(0x885FFC02) // ldaxr w2, [x0]
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, lockSpinLbl)
	b.emitInst(0x88037C01) // stlxr w3, w1, [x0]
	b.emitCmp(regX3, regXZR)
	b.emitBranchCond(condNE, lockSpinLbl)
	b.defineLabel(lockDoneLbl)
	b.emitRet(regX30)

	// fn_Mutex_unlock(x0 = ptr)
	b.defineLabel("fn_Mutex_unlock")
	b.emitCmp(regX0, regXZR)
	unlockDoneLbl := fmt.Sprintf("arm_mutex_unlock_done_%p", b)
	b.emitBranchCond(condEQ, unlockDoneLbl)
	b.emitInst(0x889FFC1F) // stlr wzr, [x0]
	b.defineLabel(unlockDoneLbl)
	b.emitRet(regX30)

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

	// __joss_memeq(x0 = a, x1 = b, x2 = len) -> x0 = 1 if equal, 0 if different
	if b.hasRelocTarget("__joss_memeq") {
		b.defineLabel("__joss_memeq")
		b.defineLabel(".arm_memeq_loop")
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm_memeq_eq")
		b.emitLdrb(regX3, regX0, 0)
		b.emitLdrb(regX4, regX1, 0)
		b.emitCmp(regX3, regX4)
		b.emitBranchCond(condNE, ".arm_memeq_ne")
		b.emitAddImm(regX0, regX0, 1)
		b.emitAddImm(regX1, regX1, 1)
		b.emitSubImm(regX2, regX2, 1)
		b.emitBranch(".arm_memeq_loop")
		b.defineLabel(".arm_memeq_eq")
		b.emitLoadImm64(regX0, 1)
		b.emitRet(regX30)
		b.defineLabel(".arm_memeq_ne")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}
}

func (b *ARM64Builder) emitExternCall(layout *arm64FrameLayout, i *ir.ExternCallInst) {
	if _, isLocal := b.labels[i.Symbol]; isLocal && i.LibraryPath == "" {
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
	if b.target.OS != "windows" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(i.LibraryPath)), ".dll") {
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

	if b.target.OS == "windows" {
		dll := normalizeWindowsDLL(i.LibraryPath)
		key := b.registerDynamicImport(dll, i.Symbol)
		patchOffset := b.text.Len()
		// MOVZ X16, #0; MOVK X16, #0, LSL #16; MOVK X16, #0, LSL #32
		b.emitInst(uint32(0xD2800000) | 16)
		b.emitInst(uint32(0xF2800000) | (1 << 21) | 16)
		b.emitInst(uint32(0xF2800000) | (2 << 21) | 16)
		b.relocs = append(b.relocs, arm64Reloc{
			kind:          arm64RelocDynamicIAT,
			patchOffset:   patchOffset,
			dynamicIATKey: key,
		})
		b.emitInst(0xF9400210) // ldr x16, [x16]
		b.emitInst(0xD63F0200) // blr x16
	} else if _, ok := b.labels[i.Symbol]; ok {
		b.emitCall(i.Symbol)
	} else if (b.target.OS == "linux" || b.target.OS == "android") && i.Symbol != "" {
		lib := i.LibraryPath
		if lib == "" || lib == "c" || lib == "libc" {
			if b.target.OS == "android" {
				lib = "libc.so"
			} else {
				lib = "libc.so.6"
			}
		}
		b.registerDynamicImport(lib, i.Symbol)
		patchOffset := uint32(b.text.Len())
		b.emitInst(uint32(0xD2800000) | 16)             // MOVZ X16, #0
		b.emitInst(uint32(0xF2800000) | (1 << 21) | 16) // MOVK X16, #0, LSL #16
		b.emitInst(uint32(0xF2800000) | (2 << 21) | 16) // MOVK X16, #0, LSL #32
		b.elfRelocs = append(b.elfRelocs, ELFRelocPatch{
			TextOffset: patchOffset,
			Symbol:     i.Symbol,
			IsARM64:    true,
		})
		b.emitInst(0xF9400210) // ldr x16, [x16]
		b.emitInst(0xD63F0200) // blr x16
	} else if b.target.OS == "darwin" && i.Symbol != "" {
		lib := i.LibraryPath
		if lib == "" || lib == "c" || lib == "libc" {
			lib = "/usr/lib/libSystem.B.dylib"
		}
		key := b.registerDynamicImport(lib, i.Symbol)
		patchOffset := b.text.Len()
		b.emitInst(uint32(0xD2800000) | 16)
		b.emitInst(uint32(0xF2800000) | (1 << 21) | 16)
		b.emitInst(uint32(0xF2800000) | (2 << 21) | 16)
		b.relocs = append(b.relocs, arm64Reloc{
			kind: arm64RelocDynamicIAT, patchOffset: patchOffset, dynamicIATKey: key,
		})
		b.emitInst(0xF9400210) // ldr x16, [x16]
		b.emitInst(0xD63F0200) // blr x16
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
		b.emitRestoreCalleeRegs(layout)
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

func (b *ARM64Builder) hasRelocTarget(labels ...string) bool {
	for _, rel := range b.relocs {
		if rel.kind == arm64RelocBranch || rel.kind == arm64RelocCodeAddr || rel.kind == arm64RelocCondBranch {
			for _, lbl := range labels {
				if rel.targetLabel == lbl {
					return true
				}
			}
		}
	}
	if b.prog == nil {
		return false
	}
	match := func(callee string) bool {
		for _, label := range labels {
			if callee == label || "fn_"+callee == label || "joss_"+callee == label || strings.TrimPrefix(label, "fn_") == callee {
				return true
			}
		}
		return false
	}
	var scan func([]*ir.BasicBlock) bool
	scan = func(blocks []*ir.BasicBlock) bool {
		for _, block := range blocks {
			for _, instruction := range block.Instructions {
				switch call := instruction.(type) {
				case *ir.CallInst:
					if match(call.Callee) {
						return true
					}
				case *ir.CallBuiltinInst:
					if match(call.BuiltinID) {
						return true
					}
				case *ir.CallRuntimeInst:
					if match(call.Func) {
						return true
					}
				case *ir.CallHostServiceInst:
					if match(call.ClassName + "_" + call.MethodName) {
						return true
					}
				case *ir.CallIndirectInst:
					if match("joss_closure_prepare_call") {
						return true
					}
				case *ir.TryCatchInst:
					if scan(call.TryBlocks) || scan(call.CatchBlocks) {
						return true
					}
				}
			}
		}
		return false
	}
	for _, function := range b.prog.Functions {
		if scan(function.Blocks) {
			return true
		}
	}
	return false
}

func (b *ARM64Builder) emitNativeFileGetContents() {
	if b.nativeFileReaderEmitted {
		return
	}
	b.nativeFileReaderEmitted = true
	if b.target.OS == "windows" {
		b.emitWindowsARM64FileGetContents()
		return
	}
	// fn_file_get_contents(x0 = pathPtr) -> x0 = heap-allocated string buffer, or ""
	b.defineLabel("fn_file_get_contents")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".fgc_arm64_fail_fast")
	b.emitProlog(64)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)
	b.emitMovReg(regX19, regX0) // x19 = pathPtr
	b.emitLoadImm64(regX0, 0)
	b.emitLoadDataAddr(regX1, dataOffLastFileSize)
	b.emitStr(regX0, regX1, 0) // clear byte length for errors

	atFdcwd := uint64(0xFFFFFFFFFFFFFF9C) // Linux: AT_FDCWD = -100
	sysOpenat := uint64(56)
	sysLseek := uint64(62)
	sysRead := uint64(63)
	sysClose := uint64(57)
	if b.target.OS == "darwin" {
		atFdcwd = 0xFFFFFFFFFFFFFFFE // Darwin: AT_FDCWD = -2
		sysOpenat = 463              // Darwin SYS_openat
		sysLseek = 0x20000C7
		sysRead = 0x2000003
		sysClose = 0x2000006
	}

	emitSyscall := func(num uint64) {
		if b.target.OS == "darwin" {
			b.emitLoadImm64(regX16, num)
			b.emitSyscall()
		} else {
			b.emitLoadImm64(regX8, num)
			b.emitSyscall()
		}
	}

	// 1. openat(AT_FDCWD, pathPtr, O_RDONLY=0, 0)
	b.emitLoadImm64(regX0, atFdcwd)
	b.emitMovReg(regX1, regX19)
	b.emitLoadImm64(regX2, 0)
	b.emitLoadImm64(regX3, 0)
	emitSyscall(sysOpenat)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCS, ".fgc_arm64_fail")
	} else {
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, ".fgc_arm64_fail")
	}
	b.emitMovReg(regX20, regX0) // x20 = fd

	// 2. lseek(fd, 0, SEEK_END=2) -> x0 = fileSize
	b.emitMovReg(regX0, regX20)
	b.emitLoadImm64(regX1, 0)
	b.emitLoadImm64(regX2, 2)
	emitSyscall(sysLseek)
	if b.target.OS == "darwin" {
		b.emitBranchCond(condCS, ".fgc_arm64_close_fail")
	} else {
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condLT, ".fgc_arm64_close_fail")
	}
	b.emitMovReg(regX21, regX0) // x21 = fileSize
	b.emitLoadDataAddr(regX1, dataOffLastFileSize)
	b.emitStr(regX21, regX1, 0)

	// 3. lseek(fd, 0, SEEK_SET=0)
	b.emitMovReg(regX0, regX20)
	b.emitLoadImm64(regX1, 0)
	b.emitLoadImm64(regX2, 0)
	emitSyscall(sysLseek)

	// 4. __joss_os_alloc(fileSize + 1)
	b.emitAddImm(regX0, regX21, 1)
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX22, regX0) // x22 = bufPtr

	// 5. read(fd, bufPtr, fileSize)
	b.emitMovReg(regX0, regX20)
	b.emitMovReg(regX1, regX22)
	b.emitMovReg(regX2, regX21)
	emitSyscall(sysRead)

	// 6. close(fd)
	b.emitMovReg(regX0, regX20)
	emitSyscall(sysClose)

	// 7. Null-terminate: bufPtr[fileSize] = 0
	b.emitAdd(regX1, regX22, regX21)
	b.emitStrb(regXZR, regX1, 0)
	b.emitLoadImm64(regX2, 0)
	b.defineLabel(".fgc_arm64_scan_nul")
	b.emitCmp(regX2, regX21)
	b.emitBranchCond(condGE, ".fgc_arm64_text")
	b.emitAdd(regX3, regX22, regX2)
	b.emitLdrb(regX4, regX3, 0)
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".fgc_arm64_binary")
	b.emitAddImm(regX2, regX2, 1)
	b.emitBranch(".fgc_arm64_scan_nul")
	b.defineLabel(".fgc_arm64_binary")
	b.emitLoadImm64(regX0, 24)
	b.emitCall("__joss_os_alloc")
	b.emitLoadImm64(regX2, 0x8192A3B400000008)
	b.emitStr(regX2, regX0, 0)
	b.emitStr(regX22, regX0, 8)
	b.emitStr(regX21, regX0, 16)
	b.emitMovReg(regX1, regX21)
	b.emitBranch(".fgc_arm64_done")
	b.defineLabel(".fgc_arm64_text")
	b.emitMovReg(regX0, regX22)
	b.emitMovReg(regX1, regX21) // byte length in x1
	b.emitBranch(".fgc_arm64_done")

	b.defineLabel(".fgc_arm64_close_fail")
	b.emitMovReg(regX0, regX20)
	emitSyscall(sysClose)

	b.defineLabel(".fgc_arm64_fail")
	b.emitLoadStringAddr(regX0, "")
	b.emitLoadImm64(regX1, 0)

	b.defineLabel(".fgc_arm64_done")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitEpilog(64)

	b.defineLabel(".fgc_arm64_fail_fast")
	b.emitLoadStringAddr(regX0, "")
	b.emitLoadImm64(regX1, 0)
	b.emitRet(regX30)

}

func (b *ARM64Builder) emitWindowsARM64FileGetContents() {
	// File policy stays in Joss; this is only the minimal Win32 file ABI adapter.
	b.defineLabel("fn_file_get_contents")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".fgc_arm64_win_fail_fast")
	b.emitProlog(96)
	b.emitStr(regX19, regX29, 16)
	b.emitStr(regX20, regX29, 24)
	b.emitStr(regX21, regX29, 32)
	b.emitStr(regX22, regX29, 40)
	b.emitMovReg(regX19, regX0)
	b.emitLoadDataAddr(regX1, dataOffLastFileSize)
	b.emitStr(regXZR, regX1, 0)

	// CreateFileA(path, GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING,
	//             FILE_ATTRIBUTE_NORMAL, NULL)
	b.emitMovReg(regX0, regX19)
	b.emitLoadImm64(regX1, 0x80000000)
	b.emitLoadImm64(regX2, 1)
	b.emitLoadImm64(regX3, 0)
	b.emitLoadImm64(regX4, 3)
	b.emitLoadImm64(regX5, 0x80)
	b.emitLoadImm64(regX6, 0)
	b.emitDynamicImportCall("KERNEL32.dll", "CreateFileA")
	b.emitLoadImm64(regX1, ^uint64(0))
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condEQ, ".fgc_arm64_win_fail")
	b.emitMovReg(regX20, regX0)

	// GetFileSizeEx(handle, &size). Restrict reads to DWORD-sized buffers.
	b.emitStr(regXZR, regX29, 48)
	b.emitMovReg(regX0, regX20)
	b.emitAddImm(regX1, regX29, 48)
	b.emitDynamicImportCall("KERNEL32.dll", "GetFileSizeEx")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".fgc_arm64_win_close_fail")
	b.emitLdr(regX21, regX29, 48)
	b.emitLoadImm64(regX1, 0x7FFFFFFF)
	b.emitCmp(regX21, regX1)
	b.emitBranchCond(condHI, ".fgc_arm64_win_close_fail")

	b.emitAddImm(regX0, regX21, 1)
	b.emitCall("__joss_os_alloc")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".fgc_arm64_win_close_fail")
	b.emitMovReg(regX22, regX0)

	// ReadFile(handle, buffer, size, &bytesRead, NULL)
	b.emitStr(regXZR, regX29, 56)
	b.emitMovReg(regX0, regX20)
	b.emitMovReg(regX1, regX22)
	b.emitMovReg(regX2, regX21)
	b.emitAddImm(regX3, regX29, 56)
	b.emitLoadImm64(regX4, 0)
	b.emitDynamicImportCall("KERNEL32.dll", "ReadFile")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".fgc_arm64_win_close_fail")
	b.emitMovReg(regX0, regX20)
	b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")

	b.emitLdr(regX21, regX29, 56)
	b.emitAdd(regX1, regX22, regX21)
	b.emitStrb(regXZR, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffLastFileSize)
	b.emitStr(regX21, regX1, 0)
	b.emitLoadImm64(regX2, 0)
	b.defineLabel(".fgc_arm64_win_scan_nul")
	b.emitCmp(regX2, regX21)
	b.emitBranchCond(condGE, ".fgc_arm64_win_text")
	b.emitAdd(regX3, regX22, regX2)
	b.emitLdrb(regX4, regX3, 0)
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".fgc_arm64_win_binary")
	b.emitAddImm(regX2, regX2, 1)
	b.emitBranch(".fgc_arm64_win_scan_nul")
	b.defineLabel(".fgc_arm64_win_binary")
	b.emitLoadImm64(regX0, 24)
	b.emitCall("__joss_os_alloc")
	b.emitLoadImm64(regX2, 0x8192A3B400000008)
	b.emitStr(regX2, regX0, 0)
	b.emitStr(regX22, regX0, 8)
	b.emitStr(regX21, regX0, 16)
	b.emitMovReg(regX1, regX21)
	b.emitBranch(".fgc_arm64_win_done")
	b.defineLabel(".fgc_arm64_win_text")
	b.emitMovReg(regX0, regX22)
	b.emitMovReg(regX1, regX21)
	b.emitBranch(".fgc_arm64_win_done")

	b.defineLabel(".fgc_arm64_win_close_fail")
	b.emitMovReg(regX0, regX20)
	b.emitDynamicImportCall("KERNEL32.dll", "CloseHandle")
	b.defineLabel(".fgc_arm64_win_fail")
	b.emitLoadStringAddr(regX0, "")
	b.emitLoadImm64(regX1, 0)
	b.defineLabel(".fgc_arm64_win_done")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitEpilog(96)

	b.defineLabel(".fgc_arm64_win_fail_fast")
	b.emitLoadStringAddr(regX0, "")
	b.emitLoadImm64(regX1, 0)
	b.emitRet(regX30)
}

func (b *ARM64Builder) emitGranDBAndStdlibARM64() {
	b.emitNativeFileGetContents()
	b.emitNativeStringSearchSliceARM64()
	// fn_html_escape / fn_env / fn_request / fn_csrf_field / fn_isset / fn_Markdown_readFile / fn_GranDB_* / fn_Server_start
	b.defineLabel("fn_html_escape")
	b.emitBranch("joss_to_string")

	// __joss_load_env_file reads runtime configuration from env.joss or .env.
	b.defineLabel("__joss_load_env_file")
	b.emitProlog(80)
	b.emitStr(regX19, regX29, 16) // envMap
	b.emitStr(regX20, regX29, 24) // cursor / buf
	b.emitStr(regX21, regX29, 32) // keyStart
	b.emitStr(regX22, regX29, 40) // valStart
	b.emitStr(regX23, regX29, 48)

	// Check if dataOffEnvMap is already loaded
	b.emitLoadDataAddr(regX1, dataOffEnvMap)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm64_env_load_done")

	// Create new map
	b.emitCall("joss_map_new")
	b.emitLoadDataAddr(regX1, dataOffEnvMap)
	b.emitStr(regX0, regX1, 0)
	b.emitMovReg(regX19, regX0) // x19 = envMap

	// 1. Try env.joss
	b.emitLoadStringAddr(regX0, "env.joss")
	b.emitCall("fn_file_get_contents")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_try_dotenv")
	b.emitLdrb(regX1, regX0, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_try_dotenv")
	b.emitMovReg(regX20, regX0)
	b.emitBranch(".arm64_env_parse_buf")

	// 2. Try .env
	b.defineLabel(".arm64_env_try_dotenv")
	b.emitLoadStringAddr(regX0, ".env")
	b.emitCall("fn_file_get_contents")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_try_parent_joss")
	b.emitLdrb(regX1, regX0, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_try_parent_joss")
	b.emitMovReg(regX20, regX0)
	b.emitBranch(".arm64_env_parse_buf")

	// 3. Try ../env.joss
	b.defineLabel(".arm64_env_try_parent_joss")
	b.emitLoadStringAddr(regX0, "../env.joss")
	b.emitCall("fn_file_get_contents")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_try_parent_dotenv")
	b.emitLdrb(regX1, regX0, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_try_parent_dotenv")
	b.emitMovReg(regX20, regX0)
	b.emitBranch(".arm64_env_parse_buf")

	// 4. Try ../.env
	b.defineLabel(".arm64_env_try_parent_dotenv")
	b.emitLoadStringAddr(regX0, "../.env")
	b.emitCall("fn_file_get_contents")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_load_done")
	b.emitLdrb(regX1, regX0, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_load_done")
	b.emitMovReg(regX20, regX0)

	b.defineLabel(".arm64_env_parse_buf")
	// Parse lines from buffer in regX20
	b.defineLabel(".arm64_env_parse_line")
	b.emitLdrb(regX0, regX20, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_load_done")

	// Skip whitespace & comments
	b.defineLabel(".arm64_env_skip_ws")
	b.emitLdrb(regX0, regX20, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_load_done")
	b.emitCmpImm(regX0, 32) // ' '
	b.emitBranchCond(condEQ, ".arm64_env_adv_skip")
	b.emitCmpImm(regX0, 9) // '\t'
	b.emitBranchCond(condEQ, ".arm64_env_adv_skip")
	b.emitCmpImm(regX0, 13) // '\r'
	b.emitBranchCond(condEQ, ".arm64_env_adv_skip")
	b.emitCmpImm(regX0, 10) // '\n'
	b.emitBranchCond(condEQ, ".arm64_env_adv_skip")
	b.emitCmpImm(regX0, 35) // '#'
	b.emitBranchCond(condEQ, ".arm64_env_skip_to_nl")
	b.emitBranch(".arm64_env_have_key")

	b.defineLabel(".arm64_env_adv_skip")
	b.emitAddImm(regX20, regX20, 1)
	b.emitBranch(".arm64_env_skip_ws")

	b.defineLabel(".arm64_env_skip_to_nl")
	b.emitLdrb(regX0, regX20, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_load_done")
	b.emitCmpImm(regX0, 10) // '\n'
	b.emitBranchCond(condEQ, ".arm64_env_adv_skip")
	b.emitAddImm(regX20, regX20, 1)
	b.emitBranch(".arm64_env_skip_to_nl")

	b.defineLabel(".arm64_env_have_key")
	b.emitMovReg(regX21, regX20) // keyStart in x21

	// Scan until '='
	b.defineLabel(".arm64_env_find_eq")
	b.emitLdrb(regX0, regX20, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_load_done")
	b.emitCmpImm(regX0, 61) // '='
	b.emitBranchCond(condEQ, ".arm64_env_found_eq")
	b.emitCmpImm(regX0, 10) // '\n' before '=' -> invalid line, skip
	b.emitBranchCond(condEQ, ".arm64_env_adv_skip")
	b.emitAddImm(regX20, regX20, 1)
	b.emitBranch(".arm64_env_find_eq")

	b.defineLabel(".arm64_env_found_eq")
	b.emitStrb(regXZR, regX20, 0)   // null-terminate key
	b.emitAddImm(regX20, regX20, 1) // x20 points to val

	// Check if quoted with '"' or '\''
	b.emitLdrb(regX0, regX20, 0)
	b.emitCmpImm(regX0, 34) // '"'
	b.emitBranchCond(condEQ, ".arm64_env_quoted_dquote")
	b.emitCmpImm(regX0, 39) // '\''
	b.emitBranchCond(condEQ, ".arm64_env_quoted_squote")
	b.emitBranch(".arm64_env_unquoted_val")

	b.defineLabel(".arm64_env_quoted_dquote")
	b.emitAddImm(regX20, regX20, 1) // skip '"'
	b.emitMovReg(regX22, regX20)    // valStart in x22
	b.defineLabel(".arm64_env_find_dquote_end")
	b.emitLdrb(regX0, regX20, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_load_done")
	b.emitCmpImm(regX0, 34) // '"'
	b.emitBranchCond(condEQ, ".arm64_env_found_quote_end")
	b.emitAddImm(regX20, regX20, 1)
	b.emitBranch(".arm64_env_find_dquote_end")

	b.defineLabel(".arm64_env_quoted_squote")
	b.emitAddImm(regX20, regX20, 1) // skip '\''
	b.emitMovReg(regX22, regX20)    // valStart in x22
	b.defineLabel(".arm64_env_find_squote_end")
	b.emitLdrb(regX0, regX20, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_load_done")
	b.emitCmpImm(regX0, 39) // '\''
	b.emitBranchCond(condEQ, ".arm64_env_found_quote_end")
	b.emitAddImm(regX20, regX20, 1)
	b.emitBranch(".arm64_env_find_squote_end")

	b.defineLabel(".arm64_env_found_quote_end")
	b.emitStrb(regXZR, regX20, 0) // null-terminate val
	b.emitAddImm(regX20, regX20, 1)
	b.emitBranch(".arm64_env_store_pair")

	b.defineLabel(".arm64_env_unquoted_val")
	b.emitMovReg(regX22, regX20) // valStart in x22
	b.defineLabel(".arm64_env_find_unquoted_end")
	b.emitLdrb(regX0, regX20, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_store_pair")
	b.emitCmpImm(regX0, 13) // '\r'
	b.emitBranchCond(condEQ, ".arm64_env_found_unquoted_end")
	b.emitCmpImm(regX0, 10) // '\n'
	b.emitBranchCond(condEQ, ".arm64_env_found_unquoted_end")
	b.emitCmpImm(regX0, 32) // ' '
	b.emitBranchCond(condEQ, ".arm64_env_found_unquoted_end")
	b.emitCmpImm(regX0, 35) // '#'
	b.emitBranchCond(condEQ, ".arm64_env_found_unquoted_end")
	b.emitAddImm(regX20, regX20, 1)
	b.emitBranch(".arm64_env_find_unquoted_end")

	b.defineLabel(".arm64_env_found_unquoted_end")
	b.emitStrb(regXZR, regX20, 0) // null-terminate val
	b.emitAddImm(regX20, regX20, 1)

	b.defineLabel(".arm64_env_store_pair")
	// joss_map_set_i64(x0 = envMap, x1 = keyStart, x2 = valStart)
	b.emitMovReg(regX0, regX19)
	b.emitMovReg(regX1, regX21)
	b.emitMovReg(regX2, regX22)
	b.emitCall("joss_map_set_i64")
	b.emitBranch(".arm64_env_parse_line")

	b.defineLabel(".arm64_env_load_done")
	b.emitLdr(regX19, regX29, 16)
	b.emitLdr(regX20, regX29, 24)
	b.emitLdr(regX21, regX29, 32)
	b.emitLdr(regX22, regX29, 40)
	b.emitLdr(regX23, regX29, 48)
	b.emitEpilog(80)

	// fn_env(x0 = key, x1 = defaultVal) -> x0 = environment value or defaultVal
	b.defineLabel("fn_env")
	b.emitProlog(32)
	b.emitStr(regX0, regX29, 16) // key
	b.emitStr(regX1, regX29, 24) // defaultVal
	if b.target.OS == "darwin" && !b.isJITMode {
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm64_env_use_default")
		b.emitDynamicImportCall("c", "getenv")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm64_env_lookup_file")
		b.emitEpilog(32)
		b.defineLabel(".arm64_env_lookup_file")
	}

	b.emitLoadDataAddr(regX1, dataOffEnvMap)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm64_env_map_ready")
	b.emitCall("__joss_load_env_file")

	b.defineLabel(".arm64_env_map_ready")
	b.emitLoadDataAddr(regX1, dataOffEnvMap)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_use_default")

	b.emitLdr(regX1, regX29, 16) // key
	b.emitCall("joss_map_get_i64")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_use_default")
	b.emitEpilog(32)

	b.defineLabel(".arm64_env_use_default")
	b.emitLdr(regX0, regX29, 24) // defaultVal
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm64_env_ret_default")
	b.emitLoadStringAddr(regX0, "")
	b.defineLabel(".arm64_env_ret_default")
	b.emitEpilog(32)

	b.defineLabel("fn_request")
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm64_req_empty")
	b.emitMovReg(regX0, regX1)
	b.emitRet(regX30)
	b.defineLabel(".arm64_req_empty")
	b.emitLoadStringAddr(regX0, "")
	b.emitRet(regX30)

	// Request::input reads the request map injected by the compiled HTTP
	// dispatcher. The sentinel key returns the whole map for Joss-owned
	// Request::all/except policies; all other keys use the shared map helper.
	b.defineLabel("fn_Request_input")
	b.emitProlog(48)
	b.emitStr(regX0, regX29, 16) // key
	b.emitStr(regX1, regX29, 24) // default value
	requestParamsOffset, hasRequestParams := nativeGlobalOffset(b.prog, "__joss_request_params")
	if hasRequestParams {
		b.emitLoadDataAddr(regX2, requestParamsOffset)
		b.emitLdr(regX2, regX2, 0) // request map
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm64_request_input_default")
		b.emitLdr(regX3, regX29, 16) // key
		b.emitCmp(regX3, regXZR)
		b.emitBranchCond(condEQ, ".arm64_request_input_lookup")
		for index, value := range []byte("__joss_request_all_fields\x00") {
			b.emitLdrb(regX4, regX3, uint32(index))
			b.emitCmpImm(regX4, uint32(value))
			b.emitBranchCond(condNE, ".arm64_request_input_lookup")
		}
		b.emitMovReg(regX0, regX2) // return the whole request map
		b.emitEpilog(48)

		b.defineLabel(".arm64_request_input_lookup")
		b.emitMovReg(regX0, regX2)
		b.emitLdr(regX1, regX29, 16)
		b.emitCall("joss_map_get_i64")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm64_request_input_default")
		b.emitEpilog(48)
	}
	b.defineLabel(".arm64_request_input_default")
	b.emitLdr(regX0, regX29, 24)
	b.emitEpilog(48)

	b.defineLabel("fn_csrf_field")
	b.emitLoadStringAddr(regX0, "<input type=\"hidden\" name=\"_token\" value=\"joss-native-csrf\">")
	b.emitRet(regX30)

	b.defineLabel("fn_isset")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm64_isset_true")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)
	b.defineLabel(".arm64_isset_true")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)

	// Unimplemented intrinsics on ARM64 are rejected by validateSharedBackendCapabilities.
	// Never emit silent true/false/empty placeholders.
	for _, unimpl := range []string{
		"fn_Auth_check", "fn_Auth_id", "fn_Auth_user", "fn_Auth_logout",
		"fn_response", "fn_redirect", "fn_json", "fn_Turnstile_siteKey",
		"fn_Markdown_toHtml", "Markdown_toHtml",
	} {
		clean := strings.TrimPrefix(unimpl, "fn_")
		if !hasProgramFunction(b.prog, clean) && b.hasRelocTarget(unimpl) {
			b.defineLabel(unimpl)
			b.emitLoadStringAddr(regX0, "unimplemented native intrinsic on ARM64: "+clean)
			b.emitBranch("joss_panic")
		}
	}

	b.defineLabel("fn_Markdown_readFile")
	b.emitBranch("fn_file_get_contents")

	// fn_file_exists(x0 = pathPtr) -> x0 = 1 if exists, 0 otherwise
	b.defineLabel("fn_file_exists")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".fe_arm64_false")
	if b.target.OS == "windows" {
		b.emitProlog(16)
		key := b.registerDynamicImport("KERNEL32.dll", "GetFileAttributesA")
		patchOffset := b.text.Len()
		b.emitInst(uint32(0xD2800000) | 16)
		b.emitInst(uint32(0xF2800000) | (1 << 21) | 16)
		b.emitInst(uint32(0xF2800000) | (2 << 21) | 16)
		b.relocs = append(b.relocs, arm64Reloc{
			kind:          arm64RelocDynamicIAT,
			patchOffset:   patchOffset,
			dynamicIATKey: key,
		})
		b.emitInst(0xF9400210) // ldr x16, [x16]
		b.emitInst(0xD63F0200) // blr x16
		b.emitLoadImm64(regX1, 0xFFFFFFFF)
		b.emitInst(0x2A0003E0) // mov w0, w0 (zero-extend 32-bit result)
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condEQ, ".fe_arm64_win_false")
		b.emitLoadImm64(regX0, 1)
		b.emitEpilog(16)
		b.defineLabel(".fe_arm64_win_false")
		b.emitLoadImm64(regX0, 0)
		b.emitEpilog(16)
	} else {
		b.emitProlog(32)
		b.emitStr(regX19, regX29, 16)
		b.emitMovReg(regX19, regX0)
		atFdcwd := uint64(0xFFFFFFFFFFFFFF9C)
		sysOpenat := uint64(56)
		sysClose := uint64(57)
		if b.target.OS == "darwin" {
			atFdcwd = 0xFFFFFFFFFFFFFFFE
			sysOpenat = 463 // Darwin SYS_openat
			sysClose = 0x2000006
		}
		b.emitLoadImm64(regX0, atFdcwd)
		b.emitMovReg(regX1, regX19)
		b.emitLoadImm64(regX2, 0)
		b.emitLoadImm64(regX3, 0)
		if b.target.OS == "darwin" {
			b.emitLoadImm64(regX16, sysOpenat)
		} else {
			b.emitLoadImm64(regX8, sysOpenat)
		}
		b.emitSyscall()
		if b.target.OS == "darwin" {
			b.emitBranchCond(condCS, ".fe_arm64_posix_false")
		} else {
			b.emitCmp(regX0, regXZR)
			b.emitBranchCond(condLT, ".fe_arm64_posix_false")
		}
		b.emitLoadImm64(regX1, 0) // close(fd)
		if b.target.OS == "darwin" {
			b.emitLoadImm64(regX16, sysClose)
		} else {
			b.emitLoadImm64(regX8, sysClose)
		}
		b.emitSyscall()
		b.emitLoadImm64(regX0, 1)
		b.emitLdr(regX19, regX29, 16)
		b.emitEpilog(32)
		b.defineLabel(".fe_arm64_posix_false")
		b.emitLoadImm64(regX0, 0)
		b.emitLdr(regX19, regX29, 16)
		b.emitEpilog(32)
	}
	b.defineLabel(".fe_arm64_false")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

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

	if b.hasRelocTarget("fn___joss_storage_get", "fn___joss_storage_put", "fn___joss_storage_delete") {
		b.defineLabel("fn___joss_storage_get")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)

		b.defineLabel("fn___joss_storage_put")
		b.defineLabel("fn___joss_storage_delete")
		b.emitLoadImm64(regX0, 1)
		b.emitRet(regX30)
	}

	b.defineLabel("fn_math_unused_end")
	b.emitExtendedValueKind()
}

func (b *ARM64Builder) emitCollectionKind() {
	b.defineLabel("joss_is_map")
	b.defineLabel("fn_is_map")
	b.emitProlog(16)
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".arm64_is_map_false")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm64_is_map_false")
	b.emitLoadImm64(regX1, 7)
	b.emitInst(0x8A010002) // and x2, x0, x1
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm64_is_map_false")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".arm64_is_map_check_raw")
	b.emitInst(0x2A0203E2) // mov w2, w2
	b.emitLoadImm64(regX4, 6)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".arm64_is_map_true")
	b.emitLoadImm64(regX4, 7)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".arm64_is_map_true")
	b.emitBranch(".arm64_is_map_false")
	b.defineLabel(".arm64_is_map_check_raw")
	b.emitLoadImm64(regX3, arm64MapMagic)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condEQ, ".arm64_is_map_true")
	b.defineLabel(".arm64_is_map_false")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(16)
	b.defineLabel(".arm64_is_map_true")
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(16)

	b.defineLabel("joss_is_array")
	b.defineLabel("fn_is_array")
	b.emitProlog(16)
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".arm64_is_arr_false")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm64_is_arr_false")
	b.emitLoadImm64(regX1, 7)
	b.emitInst(0x8A010002) // and x2, x0, x1
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condNE, ".arm64_is_arr_false")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".arm64_is_arr_check_raw")
	b.emitInst(0x2A0203E2) // mov w2, w2
	b.emitLoadImm64(regX4, 5)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".arm64_is_arr_true")
	b.emitBranch(".arm64_is_arr_false")
	b.defineLabel(".arm64_is_arr_check_raw")
	b.emitLdr(regX4, regX0, 8) // cap
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condLE, ".arm64_is_arr_false")
	b.emitLoadImm64(regX3, 0x100000)
	b.emitCmp(regX4, regX3)
	b.emitBranchCond(condCS, ".arm64_is_arr_false")
	b.emitLdr(regX2, regX0, 0) // len
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condLT, ".arm64_is_arr_false")
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condGT, ".arm64_is_arr_false")
	b.defineLabel(".arm64_is_arr_true")
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(16)
	b.defineLabel(".arm64_is_arr_false")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(16)
}

func (b *ARM64Builder) emitExtendedValueKind() {
	// fn___joss_value_kind(x0 = tagged/mixed value) -> x0 = canonical kind.
	b.defineLabel("fn___joss_value_kind")
	b.emitProlog(32)
	b.emitStr(regX0, regX29, 16)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_value_kind_null")
	b.emitCall("fn_is_map")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm64_value_kind_map")
	b.emitLdr(regX0, regX29, 16)
	b.emitCall("fn_is_array")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condNE, ".arm64_value_kind_array")
	b.emitLdr(regX0, regX29, 16)
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".arm64_value_kind_int")
	b.emitInst(0xD370FC10) // lsr x16, x0, #48
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm64_value_kind_int")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".arm64_value_kind_string")
	b.emitInst(0x92407C42) // and x2, x2, #0xFFFFFFFF (tag)
	b.emitLoadImm64(regX4, 3)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".arm64_value_kind_bool")
	b.emitLoadImm64(regX4, 2)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".arm64_value_kind_float")
	b.emitLoadImm64(regX4, 4)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".arm64_value_kind_string")
	b.emitLoadImm64(regX4, 8)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".arm64_value_kind_string")
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".arm64_value_kind_null")
	b.emitLoadImm64(regX4, 1)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".arm64_value_kind_int")
	b.emitCmpImm(regX2, nativeDecimalTag)
	b.emitBranchCond(condEQ, ".arm64_value_kind_decimal")
	b.emitLoadImm64(regX0, 8)
	b.emitBranch(".arm64_value_kind_done")
	b.defineLabel(".arm64_value_kind_null")
	b.emitLoadImm64(regX0, 0)
	b.emitBranch(".arm64_value_kind_done")
	b.defineLabel(".arm64_value_kind_int")
	b.emitLoadImm64(regX0, 1)
	b.emitBranch(".arm64_value_kind_done")
	b.defineLabel(".arm64_value_kind_float")
	b.emitLoadImm64(regX0, 2)
	b.emitBranch(".arm64_value_kind_done")
	b.defineLabel(".arm64_value_kind_bool")
	b.emitLoadImm64(regX0, 3)
	b.emitBranch(".arm64_value_kind_done")
	b.defineLabel(".arm64_value_kind_decimal")
	b.emitLoadImm64(regX0, nativeDecimalTag)
	b.emitBranch(".arm64_value_kind_done")
	b.defineLabel(".arm64_value_kind_string")
	b.emitLoadImm64(regX0, 4)
	b.emitBranch(".arm64_value_kind_done")
	b.defineLabel(".arm64_value_kind_array")
	b.emitLoadImm64(regX0, 6)
	b.emitBranch(".arm64_value_kind_done")
	b.defineLabel(".arm64_value_kind_map")
	b.emitLoadImm64(regX0, 7)
	b.defineLabel(".arm64_value_kind_done")
	b.emitEpilog(32)

	// String and Math helper passthroughs
	b.defineLabel("fn_trim")
	b.defineLabel("fn_ltrim")
	b.defineLabel("fn_rtrim")
	b.defineLabel("fn_Math_ceil")
	b.defineLabel("fn_rsa_sign_sha256")
	b.defineLabel("fn_urldecode")
	b.defineLabel("fn_gmdate")
	b.emitRet(regX30)

	for _, pair := range []struct {
		label  string
		target string
	}{
		{"fn_rawurlencode", "__joss_builtin_rawurlencode"},
		{"fn_rawurldecode", "__joss_builtin_rawurldecode"},
		{"fn_date", "__joss_date"},
		{"fn_sha256_base64", "__joss_builtin_sha256_base64"},
		{"fn_sha1_base64", "__joss_builtin_sha1_base64"},
		{"fn_Http_request", "__joss_host_Http_request"},
		{"fn_Http_get", "__joss_host_Http_get"},
		{"fn_Http_post", "__joss_host_Http_post"},
		{"fn_Http_json", "__joss_host_Http_json"},
	} {
		b.defineLabel(pair.label)
		if hasProgramFunction(b.prog, pair.target) {
			b.emitBranch("fn_" + pair.target)
		} else {
			b.emitRet(regX30)
		}
	}

	if b.hasRelocTarget("fn_Server_start", "Server_start", "fn_Socket_listen", "Socket_listen", "fn_Socket_tcp", "Socket_tcp", "fn_Socket_tls", "Socket_tls", "fn_Socket_send", "Socket_send") {
		b.emitNativeServer()
	}
}

func (b *ARM64Builder) patchMovzMovk64(textBytes []byte, patchOffset int, absAddr uint64) {
	orig := binary.LittleEndian.Uint32(textBytes[patchOffset : patchOffset+4])
	reg := orig & 0x1F
	c0 := uint32(absAddr & 0xFFFF)
	c1 := uint32((absAddr >> 16) & 0xFFFF)
	c2 := uint32((absAddr >> 32) & 0xFFFF)
	inst0 := uint32(0xD2800000) | (c0 << 5) | reg
	inst1 := uint32(0xF2A00000) | (c1 << 5) | reg
	inst2 := uint32(0xF2C00000) | (c2 << 5) | reg
	binary.LittleEndian.PutUint32(textBytes[patchOffset:patchOffset+4], inst0)
	binary.LittleEndian.PutUint32(textBytes[patchOffset+4:patchOffset+8], inst1)
	binary.LittleEndian.PutUint32(textBytes[patchOffset+8:patchOffset+12], inst2)
}

// patchAdrpAdd replaces the three-instruction absolute-address placeholder
// with a position-independent ADRP+ADD pair and a NOP. Mach-O ARM64 is emitted
// as PIE, so embedding machoBaseAddr in MOVZ/MOVK would break under ASLR.
func (b *ARM64Builder) patchAdrpAdd(textBytes []byte, patchOffset int, instRVA, targetRVA uint32) {
	original := binary.LittleEndian.Uint32(textBytes[patchOffset : patchOffset+4])
	reg := original & 0x1F
	pageDelta := (int64(targetRVA&^0xFFF) - int64(instRVA&^0xFFF)) >> 12
	imm := uint64(pageDelta) & 0x1FFFFF
	immLo := imm & 0x3
	immHi := (imm >> 2) & 0x7FFFF
	adrp := uint32(0x90000000) | uint32(immLo<<29) | uint32(immHi<<5) | reg
	add := uint32(0x91000000) | ((targetRVA & 0xFFF) << 10) | (reg << 5) | reg
	binary.LittleEndian.PutUint32(textBytes[patchOffset:patchOffset+4], adrp)
	binary.LittleEndian.PutUint32(textBytes[patchOffset+4:patchOffset+8], add)
	binary.LittleEndian.PutUint32(textBytes[patchOffset+8:patchOffset+12], 0xD503201F)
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

	for _, rel := range b.relocs {
		targetAddr := uint32(0)
		if strings.HasPrefix(rel.targetLabel, "str_") {
			var strOff uint32
			_, _ = fmt.Sscanf(rel.targetLabel, "str_%d", &strOff)
			targetAddr = rodataRVA + strOff
		} else if targetOffset, exists := b.labels[rel.targetLabel]; exists {
			targetAddr = textRVA + uint32(targetOffset)
		} else if rel.kind == arm64RelocBranch || rel.kind == arm64RelocCondBranch || rel.kind == arm64RelocCodeAddr {
			return fmt.Errorf("símbolo nativo no resuelto: %s", rel.targetLabel)
		}

		instAddr := textRVA + uint32(rel.patchOffset)

		switch rel.kind {
		case arm64RelocBranch:
			diff := int32(targetAddr - instAddr)
			imm26 := (diff / 4) & 0x03FFFFFF
			orig := binary.LittleEndian.Uint32(textBytes[rel.patchOffset : rel.patchOffset+4])
			patched := (orig & 0xFC000000) | uint32(imm26)
			binary.LittleEndian.PutUint32(textBytes[rel.patchOffset:rel.patchOffset+4], patched)

		case arm64RelocCondBranch:
			diff := int32(targetAddr - instAddr)
			imm19 := (diff / 4) & 0x7FFFF
			orig := binary.LittleEndian.Uint32(textBytes[rel.patchOffset : rel.patchOffset+4])
			patched := (orig & 0xFF00001F) | (uint32(imm19) << 5)
			binary.LittleEndian.PutUint32(textBytes[rel.patchOffset:rel.patchOffset+4], patched)

		case arm64RelocDataOffset:
			targetRVA := rodataRVA + rel.targetOff
			if b.target.OS == "darwin" {
				b.patchAdrpAdd(textBytes, rel.patchOffset, instAddr, targetRVA)
			} else {
				b.patchMovzMovk64(textBytes, rel.patchOffset, baseAddr+uint64(targetRVA))
			}

		case arm64RelocDataSection:
			targetRVA := dataRVA + rel.targetOff
			if b.target.OS == "darwin" {
				b.patchAdrpAdd(textBytes, rel.patchOffset, instAddr, targetRVA)
			} else {
				b.patchMovzMovk64(textBytes, rel.patchOffset, baseAddr+uint64(targetRVA))
			}

		case arm64RelocCodeAddr:
			if b.target.OS == "darwin" {
				b.patchAdrpAdd(textBytes, rel.patchOffset, instAddr, targetAddr)
			} else {
				b.patchMovzMovk64(textBytes, rel.patchOffset, baseAddr+uint64(targetAddr))
			}

		case arm64RelocDynamicIAT:
			rva, ok := b.dynamicIATRVAs[rel.dynamicIATKey]
			if !ok {
				return fmt.Errorf("símbolo IAT ARM64 dinámico no resuelto: %s", rel.dynamicIATKey)
			}
			if b.target.OS == "darwin" {
				b.patchAdrpAdd(textBytes, rel.patchOffset, instAddr, rva)
			} else {
				b.patchMovzMovk64(textBytes, rel.patchOffset, baseAddr+uint64(rva))
			}
		}
	}
	return nil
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
	b.emitCollectionKind()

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

	if b.usesExtendedStdlib {
		b.emitGranDBAndStdlibARM64()
	} else if b.hasRelocTarget("fn_Server_start", "Server_start", "fn_Socket_listen", "Socket_listen", "fn_Socket_tcp", "Socket_tcp", "fn_Socket_tls", "Socket_tls", "fn_Socket_send", "Socket_send") {
		b.emitNativeServer()
	}
	// Arithmetic and ordering on mixed values emit implicit conversion calls.
	if b.hasRelocTarget("fn_intval", "fn_boolval") {
		b.emitNativeIntval()
	}
	return nil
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
		elfBytes := EmitELF64DynamicExecutable(elfLayout, textBytes, rodataBytes, dataFixedSize, elfImports, b.elfRelocs, "arm64")
		return elfBytes, b.asmListing.String(), nil
	}
	elfBytes := EmitELF64Executable(elfLayout, textBytes, rodataBytes, dataFixedSize, "arm64")
	return elfBytes, b.asmListing.String(), nil
}
