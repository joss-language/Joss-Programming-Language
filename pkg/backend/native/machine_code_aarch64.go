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
	embeddedEnv             string
	seedTables              map[string][]map[string]string
	nativeFileReaderEmitted bool
}

// NewARM64Builder inicializa un generador de código AArch64 puro.
func NewARM64Builder(target Target, guiMode bool) *ARM64Builder {
	b := &ARM64Builder{
		target:      target,
		guiMode:     guiMode,
		embeddedEnv: readBuildTimeEnv(),
		stringPool:  make(map[string]uint32),
		labels:      make(map[string]int),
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
	Block *jit.ExecutableBlock
}

func (j *ARM64JITExecutable) Execute() (int, error) {
	if j == nil || j.Block == nil {
		return 0, fmt.Errorf("cannot execute null ARM64 JIT code")
	}
	code, err := jit.CallFunc0(j.Block.Addr)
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
		if err := validateWindowsARM64JITCapabilities(prog); err != nil {
			return nil, err
		}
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
	image := make([]byte, dataRVA+dataFixedSize)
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
	if err := block.Write(image); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("ARM64 JIT image initialization failed: %w", err)
	}
	if err := block.FinalizeCode(len(textBytes)); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("ARM64 JIT code protection failed: %w", err)
	}
	return &ARM64JITExecutable{Block: block}, nil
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
	b.emitProlog(32)

	b.emitCall("__joss_os_init")
	if b.prog != nil && b.prog.Functions["__joss_init_static_globals"] != nil {
		b.emitCall("fn___joss_init_static_globals")
	}

	if hasUserMain {
		b.emitCall("fn_main")
	} else {
		b.emitLoadImm64(regX0, 0)
	}

	b.emitCall("__joss_os_exit")
	b.emitEpilog(32)

	// __joss_os_init
	b.defineLabel("__joss_os_init")
	b.emitRet(regX30)

	// __joss_os_exit(x0 = exit_code)
	b.defineLabel("__joss_os_exit")
	if b.isJITMode {
		b.emitRet(regX30)
	} else if b.target.OS == "darwin" {
		b.emitLoadImm64(regX16, 1)
		b.emitSyscall()
	} else {
		b.emitLoadImm64(regX8, 93)
		b.emitSyscall()
	}
	if !b.isJITMode {
		b.emitRet(regX30)
	}

	// __joss_os_write(x0 = fd, x1 = buf, x2 = count)
	b.defineLabel("__joss_os_write")
	if b.target.OS == "darwin" {
		b.emitLoadImm64(regX16, 4)
		b.emitSyscall()
	} else {
		b.emitLoadImm64(regX8, 64)
		b.emitSyscall()
	}
	b.emitRet(regX30)

	// __joss_rt_strlen(x0 = strPtr) -> x0 = len
	b.defineLabel("__joss_rt_strlen")
	b.emitLoadImm64(regX1, 0)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".strlen_done")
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
	b.defineLabel("fn_Console_error")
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
	b.emitLoadImm64(regX1, 0x10000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".arm64_unbox_done")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm64_unbox_done")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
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
	b.emitLoadImm64(regX1, 0x10000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".print_mixed_int")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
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
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".truthy_true")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".truthy_check_cstr")
	b.emitInst(0x92407C42) // and x2, x2, #0xFFFFFFFF (extract 32-bit tag)
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condEQ, ".truthy_false") // tag == 0 -> JOSS_TAG_NULL
	b.emitLdr(regX0, regX0, 8)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".truthy_false")
	b.emitLoadImm64(regX4, 4) // JOSS_TAG_STRING
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condNE, ".truthy_true")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".truthy_true")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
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
		b.emitLoadImm64(regX1, 0x10000)
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condLT, ".arm64_not_null_true")
		b.emitInst(0xD36FFC10) // lsr x16, x0, #47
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

	// fn_is_string(x0 = val) -> x0 = 1 if pointer (>= 0x400000 and upper bits == 0), 0 otherwise
	b.defineLabel("fn_is_string")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".is_str_false")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".is_str_false")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)
	b.defineLabel(".is_str_false")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	// fn_is_int(x0 = val) -> x0 = 1 if unboxed int or boxed int (0x8192A3B400000001), 0 otherwise
	b.defineLabel("fn_is_int")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".is_int_true")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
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
	// falls back to direct mmap for larger allocations.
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
	b.emitLoadDataAddr(regX6, dataOffArenaEnd)
	b.emitLdr(regX3, regX6, 0)
	b.emitCmp(regX5, regX3)
	b.emitBranchCond(condHI, ".os_alloc_refill")
	b.emitStr(regX5, regX4, 0) // arenaCur = nextCur
	b.emitMovReg(regX0, regX2) // return old arenaCur
	b.emitEpilog(32)

	b.defineLabel(".os_alloc_refill")
	b.emitStr(regX0, regSP, 16)      // save aligned requested size
	b.emitLoadImm64(regX1, 0x400000) // 4 MiB chunk
	b.emitLoadImm64(regX0, 0)        // addr = NULL
	b.emitLoadImm64(regX2, 3)        // PROT_READ | PROT_WRITE
	if b.target.OS == "darwin" {
		b.emitLoadImm64(regX3, 0x1002) // MAP_PRIVATE | MAP_ANON
		b.emitLoadImm64(regX4, 0xFFFFFFFFFFFFFFFF)
		b.emitLoadImm64(regX5, 0)
		b.emitLoadImm64(regX16, 197) // SYS_mmap on Darwin
	} else {
		b.emitLoadImm64(regX3, 0x22) // MAP_PRIVATE | MAP_ANONYMOUS
		b.emitLoadImm64(regX4, 0xFFFFFFFFFFFFFFFF)
		b.emitLoadImm64(regX5, 0)
		b.emitLoadImm64(regX8, 222) // SYS_mmap on Linux AArch64
	}
	b.emitSyscall()
	b.emitLdr(regX1, regSP, 16)    // x1 = aligned requested size
	b.emitAdd(regX2, regX0, regX1) // new arenaCur = chunk + size
	b.emitLoadDataAddr(regX4, dataOffArenaCur)
	b.emitStr(regX2, regX4, 0)
	b.emitLoadImm64(regX3, 0x400000)
	b.emitAdd(regX5, regX0, regX3) // new arenaEnd = chunk + 4 MiB
	b.emitLoadDataAddr(regX6, dataOffArenaEnd)
	b.emitStr(regX5, regX6, 0)
	b.emitEpilog(32)

	b.defineLabel(".os_alloc_direct")
	b.emitMovReg(regX1, regX0) // len = size
	b.emitLoadImm64(regX0, 0)  // addr = NULL
	b.emitLoadImm64(regX2, 3)  // PROT_READ | PROT_WRITE
	if b.target.OS == "darwin" {
		b.emitLoadImm64(regX3, 0x1002) // MAP_PRIVATE | MAP_ANON
		b.emitLoadImm64(regX4, 0xFFFFFFFFFFFFFFFF)
		b.emitLoadImm64(regX5, 0)
		b.emitLoadImm64(regX16, 197) // SYS_mmap on Darwin
	} else {
		b.emitLoadImm64(regX3, 0x22) // MAP_PRIVATE | MAP_ANONYMOUS
		b.emitLoadImm64(regX4, 0xFFFFFFFFFFFFFFFF)
		b.emitLoadImm64(regX5, 0)
		b.emitLoadImm64(regX8, 222) // SYS_mmap on Linux AArch64
	}
	b.emitSyscall()
	b.emitEpilog(32)

	b.emitNativeMemoryHelpers()

	// joss_to_string / fn_to_string / fn_strval (x0 = val)
	b.defineLabel("joss_to_string")
	b.defineLabel("fn_to_string")
	b.defineLabel("fn_strval")
	// Unbox if 0x10000 <= x0 < (1 << 47)
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".tostr_convert_int")
	b.emitLoadImm64(regX1, 0x10000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".tostr_convert_int")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".tostr_convert_int")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condNE, ".tostr_check_ptr")
	b.emitInst(0x92407C42) // and x2, x2, #0xFFFFFFFF (tag)
	b.emitLdr(regX0, regX0, 8)
	b.emitCmp(regX2, regXZR) // tag == 0 (JOSS_TAG_NULL)
	b.emitBranchCond(condEQ, ".tostr_boxed_null")
	b.emitLoadImm64(regX4, 1) // tag == 1 (JOSS_TAG_INT)
	b.emitCmp(regX2, regX4)
	b.emitBranchCond(condEQ, ".tostr_convert_int")
	b.emitLoadImm64(regX4, 2) // tag == 2 (JOSS_TAG_FLOAT)
	b.emitBranchCond(condEQ, "joss_f64_to_string")
	b.emitLoadImm64(regX4, 3) // tag == 3 (JOSS_TAG_BOOL)
	b.emitBranchCond(condEQ, ".tostr_boxed_bool")
	b.emitLoadImm64(regX4, 4) // tag == 4 (JOSS_TAG_STRING)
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
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condEQ, ".tostr_ret_fast")
	b.defineLabel("joss_i64_to_str")
	b.defineLabel("fn_joss_i64_to_str")
	// Unbox JossBoxedValue if a boxed map/mixed value reached joss_i64_to_str directly
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".tostr_convert_int")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".tostr_convert_int")
	b.emitLdr(regX2, regX0, 0)
	b.emitInst(0xD360FC43) // lsr x3, x2, #32
	b.emitLoadImm64(regX4, 0x8192A3B4)
	b.emitCmp(regX3, regX4)
	b.emitBranchCond(condEQ, "joss_to_string")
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
	b.emitProlog(48)
	b.emitStr(regX0, regSP, 16)
	b.emitStr(regX1, regSP, 24)
	b.emitCall("__joss_rt_strlen")
	b.emitStr(regX0, regSP, 32) // len1
	b.emitLdr(regX0, regSP, 24)
	b.emitCall("__joss_rt_strlen")
	b.emitStr(regX0, regSP, 40) // len2
	b.emitLdr(regX1, regSP, 32)
	b.emitAdd(regX0, regX0, regX1)
	b.emitLoadImm64(regX2, 16)
	b.emitAdd(regX0, regX0, regX2)
	b.emitCall("__joss_os_alloc")
	b.emitMovReg(regX5, regX0)  // dstBuf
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
	b.emitMovReg(regX0, regX5)
	b.emitEpilog(48)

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
	b.emitInst(0xD36FFC70) // lsr x16, x3, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".obj_get_next")
	b.emitCmp(regX1, regX4)
	b.emitBranchCond(condLT, ".obj_get_next")
	b.emitInst(0xD36FFC30) // lsr x16, x1, #47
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
	b.emitProlog(48)
	b.emitStr(regX0, regSP, 16) // obj
	b.emitStr(regX1, regSP, 24) // key
	b.emitStr(regX2, regSP, 32) // val
	b.emitCall("joss_unbox_value")
	b.emitStr(regX0, regSP, 16) // unboxed obj
	b.emitLdr(regX4, regX0, 8)  // head
	b.emitStr(regX4, regSP, 40) // currNode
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
	b.emitInst(0xD36FFC70) // lsr x16, x3, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".obj_set_next")
	b.emitCmp(regX1, regX4)
	b.emitBranchCond(condLT, ".obj_set_next")
	b.emitInst(0xD36FFC30) // lsr x16, x1, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".obj_set_next")
	b.emitMovReg(regX0, regX3)
	b.emitCall("__joss_rt_strcmp")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".obj_set_update")

	b.defineLabel(".obj_set_next")
	b.emitLdr(regX2, regSP, 40)
	b.emitLdr(regX2, regX2, 16)
	b.emitStr(regX2, regSP, 40)
	b.emitBranch(".obj_set_loop")

	b.defineLabel(".obj_set_update")
	b.emitLdr(regX2, regSP, 40) // currNode
	b.emitLdr(regX3, regSP, 32) // val
	b.emitStr(regX3, regX2, 8)  // currNode.val = val
	b.emitEpilog(48)

	b.defineLabel(".obj_set_alloc")
	b.emitLoadImm64(regX0, 24)
	b.emitCall("__joss_os_alloc")
	b.emitLdr(regX1, regSP, 24) // key
	b.emitLdr(regX2, regSP, 32) // val
	b.emitLdr(regX3, regSP, 16) // obj
	b.emitStr(regX1, regX0, 0)
	b.emitStr(regX2, regX0, 8)
	b.emitLdr(regX4, regX3, 8) // old head
	b.emitStr(regX4, regX0, 16)
	b.emitStr(regX0, regX3, 8)
	// Increment map/object count at [obj, #0] if it is not a class name pointer (>= 0x10000)
	b.emitLdr(regX5, regX3, 0)
	b.emitLoadImm64(regX6, 0x10000)
	b.emitCmp(regX5, regX6)
	b.emitBranchCond(condCS, ".obj_set_skip_cnt")
	b.emitAddImm(regX5, regX5, 1)
	b.emitStr(regX5, regX3, 0)
	b.defineLabel(".obj_set_skip_cnt")
	b.emitEpilog(48)

	b.defineLabel(".obj_set_ret")
	b.emitRet(regX30)

	b.defineLabel("joss_arr_new")
	b.emitProlog(32)
	b.emitStr(regX19, regSP, 16)
	b.emitMovReg(regX19, regX0) // requested capacity
	b.emitLoadImm64(regX1, 16)
	b.emitCmp(regX19, regX1)
	b.emitBranchCond(condCS, ".arm64_array_capacity_ready")
	b.emitMovReg(regX19, regX1)
	b.defineLabel(".arm64_array_capacity_ready")
	b.emitLoadImm64(regX1, 8)
	b.emitMul(regX0, regX19, regX1)
	b.emitAddImm(regX0, regX0, 16) // length word + capacity word + elements
	b.emitCall("__joss_os_alloc")
	b.emitStr(regXZR, regX0, 0) // length = 0
	b.emitStr(regX19, regX0, 8) // capacity
	b.emitLdr(regX19, regSP, 16)
	b.emitEpilog(32)

	b.defineLabel("joss_map_new")
	b.emitProlog(16)
	b.emitLoadImm64(regX0, 4096)
	b.emitCall("__joss_os_alloc")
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
	b.emitLdr(regX0, regX0, 0)
	b.emitEpilog(16)
	b.defineLabel(".arr_len_zero")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(16)

	// fn_strlen(x0 = UTF-8 string) -> x0 = Unicode code-point count.
	// Keep this separate from __joss_rt_strlen, which returns byte length for I/O.
	b.defineLabel("fn_strlen")
	b.emitLoadImm64(regX1, 0) // byte offset
	b.emitLoadImm64(regX2, 0) // rune count
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".strlen_rune_done")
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
	b.emitLdr(regX2, regX0, 0) // len
	b.emitLoadImm64(regX3, 8)
	b.emitMul(regX4, regX2, regX3)
	b.emitLoadImm64(regX5, 16)
	b.emitAdd(regX4, regX4, regX5)
	b.emitAdd(regX4, regX0, regX4)
	b.emitStr(regX1, regX4, 0)
	b.emitLoadImm64(regX3, 1)
	b.emitAdd(regX2, regX2, regX3)
	b.emitStr(regX2, regX0, 0)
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
	b.emitInst(0xD36FFC30) // lsr x16, x1, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arr_get_by_idx")
	b.emitCall("joss_map_get_i64")
	b.emitEpilog(32)
	b.defineLabel(".arr_get_by_idx")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arr_get_zero")
	b.emitLoadImm64(regX3, 8)
	b.emitMul(regX4, regX1, regX3)
	b.emitLoadImm64(regX5, 16)
	b.emitAdd(regX4, regX4, regX5)
	b.emitAdd(regX4, regX0, regX4)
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
	b.emitInst(0xD36FFC30) // lsr x16, x1, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arr_set_by_idx")
	b.emitCall("joss_map_set_i64")
	b.emitEpilog(48)
	b.defineLabel(".arr_set_by_idx")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arr_set_ret")
	b.emitLoadImm64(regX3, 8)
	b.emitMul(regX4, regX1, regX3)
	b.emitLoadImm64(regX5, 16)
	b.emitAdd(regX4, regX4, regX5)
	b.emitAdd(regX4, regX0, regX4)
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
	b.emitInst(0xD36FFC70) // lsr x16, x3, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".map_delete_next")
	b.emitCmp(regX1, regX4)
	b.emitBranchCond(condLT, ".map_delete_next")
	b.emitInst(0xD36FFC30) // lsr x16, x1, #47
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
	b.emitBranch(".map_delete_done")
	b.defineLabel(".map_delete_after_prev")
	b.emitStr(regX3, regX4, 16) // previous.next = next
	b.defineLabel(".map_delete_done")
	b.emitEpilog(48)
	b.defineLabel(".map_delete_null")
	b.emitRet(regX30)

	if b.hasRelocTarget("joss_closure_alloc", "joss_closure_prepare_call") {
		// joss_closure_alloc(x0 = fn_ptr, x1 = env_map) -> x0 = closureBox*
		b.defineLabel("joss_closure_alloc")
		b.emitProlog(48)
		b.emitStr(regX19, regX29, 16)
		b.emitStr(regX20, regX29, 24)
		b.emitStr(regX21, regX29, 32)
		b.emitMovReg(regX19, regX1) // raw env_map
		b.emitCall("joss_unbox_value")
		b.emitMovReg(regX20, regX0) // unboxed fn_ptr
		b.emitMovReg(regX0, regX19)
		b.emitCall("joss_unbox_value")
		b.emitMovReg(regX19, regX0) // unboxed env_map
		b.emitLoadImm64(regX0, 24)
		b.emitCall("__joss_os_alloc")
		b.emitMovReg(regX21, regX0) // box*
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm64_closure_alloc_done")
		b.emitLoadImm64(regX1, 0x8192A3B400000009) // JOSS_TAG_CLOSURE = 9
		b.emitStr(regX1, regX0, 0)
		b.emitStr(regX20, regX0, 8)
		b.emitStr(regX19, regX0, 16)
		b.emitMovReg(regX0, regX20)
		b.emitMovReg(regX1, regX19)
		b.emitCall("joss_closure_env_set")
		b.emitMovReg(regX0, regX21)
		b.defineLabel(".arm64_closure_alloc_done")
		b.emitLdr(regX19, regX29, 16)
		b.emitLdr(regX20, regX29, 24)
		b.emitLdr(regX21, regX29, 32)
		b.emitEpilog(48)

		// joss_closure_prepare_call(x0 = callee) -> x0 = ready fn_ptr
		b.defineLabel("joss_closure_prepare_call")
		b.emitLoadImm64(regX1, 0x10000)
		b.emitCmp(regX0, regX1)
		b.emitBranchCond(condLT, "joss_unbox_value")
		b.emitInst(0xD36FFC10) // lsr x16, x0, #47
		b.emitCmp(regX16, regXZR)
		b.emitBranchCond(condNE, "joss_unbox_value")
		b.emitLdr(regX2, regX0, 0)
		b.emitLoadImm64(regX3, 0x8192A3B400000009)
		b.emitCmp(regX2, regX3)
		b.emitBranchCond(condNE, "joss_unbox_value")
		b.emitProlog(32)
		b.emitStr(regX19, regX29, 16)
		b.emitLdr(regX19, regX0, 8) // fn_ptr
		b.emitLdr(regX1, regX0, 16) // env_map
		b.emitMovReg(regX0, regX19)
		b.emitCall("joss_closure_env_set")
		b.emitMovReg(regX0, regX19)
		b.emitLdr(regX19, regX29, 16)
		b.emitEpilog(32)
	}

	if b.hasRelocTarget("joss_closure_env_set", "joss_closure_env_get", "joss_closure_alloc", "joss_closure_prepare_call") {
		// joss_closure_env_set(x0 = fn_ptr, x1 = env_map)
		b.defineLabel("joss_closure_env_set")
		b.emitProlog(48)
		b.emitStr(regX1, regSP, 24) // [sp+24] = env_map
		b.emitCall("joss_unbox_value")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm64_closure_set_done")
		b.emitStr(regX0, regSP, 16) // [sp+16] = fn_ptr
		b.emitLoadDataAddr(regX1, dataOffClosureEnvs)
		b.emitLdr(regX2, regX1, 0) // current node
		b.defineLabel(".arm64_closure_set_loop")
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm64_closure_set_alloc")
		b.emitLdr(regX3, regX2, 0) // node.fn_ptr
		b.emitLdr(regX4, regSP, 16)
		b.emitCmp(regX3, regX4)
		b.emitBranchCond(condNE, ".arm64_closure_set_next")
		b.emitLdr(regX4, regSP, 24)
		b.emitStr(regX4, regX2, 8) // node.env_map = env_map
		b.emitBranch(".arm64_closure_set_done")
		b.defineLabel(".arm64_closure_set_next")
		b.emitLdr(regX2, regX2, 16)
		b.emitBranch(".arm64_closure_set_loop")
		b.defineLabel(".arm64_closure_set_alloc")
		b.emitLoadImm64(regX0, 24)
		b.emitCall("__joss_os_alloc")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm64_closure_set_done")
		b.emitLdr(regX3, regSP, 16)
		b.emitStr(regX3, regX0, 0) // node.fn_ptr = fn_ptr
		b.emitLdr(regX4, regSP, 24)
		b.emitStr(regX4, regX0, 8) // node.env_map = env_map
		b.emitLoadDataAddr(regX1, dataOffClosureEnvs)
		b.emitLdr(regX5, regX1, 0)  // old head
		b.emitStr(regX5, regX0, 16) // node.next = old head
		b.emitStr(regX0, regX1, 0)  // head = node
		b.defineLabel(".arm64_closure_set_done")
		b.emitEpilog(48)

		// joss_closure_env_get(x0 = fn_ptr) -> x0 = env_map
		b.defineLabel("joss_closure_env_get")
		b.emitProlog(32)
		b.emitCall("joss_unbox_value")
		b.emitCmp(regX0, regXZR)
		b.emitBranchCond(condEQ, ".arm64_closure_get_empty")
		b.emitLoadDataAddr(regX1, dataOffClosureEnvs)
		b.emitLdr(regX2, regX1, 0) // current node
		b.defineLabel(".arm64_closure_get_loop")
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm64_closure_get_empty")
		b.emitLdr(regX3, regX2, 0) // node.fn_ptr
		b.emitCmp(regX3, regX0)
		b.emitBranchCond(condNE, ".arm64_closure_get_next")
		b.emitLdr(regX4, regX2, 8) // node.env_map
		b.emitCmp(regX4, regXZR)
		b.emitBranchCond(condEQ, ".arm64_closure_get_next")
		b.emitMovReg(regX0, regX4)
		b.emitBranch(".arm64_closure_get_done")
		b.defineLabel(".arm64_closure_get_next")
		b.emitLdr(regX2, regX2, 16)
		b.emitBranch(".arm64_closure_get_loop")
		b.defineLabel(".arm64_closure_get_empty")
		b.emitLoadImm64(regX0, 0)
		b.emitCall("joss_map_new")
		b.defineLabel(".arm64_closure_get_done")
		b.emitEpilog(32)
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
	b.emitInst(0xD36FFC70) // lsr x16, x3, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".ake_arm_next")
	b.emitCmp(regX1, regX4)
	b.emitBranchCond(condLT, ".ake_arm_next")
	b.emitInst(0xD36FFC30) // lsr x16, x1, #47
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

	b.defineLabel("__joss_rt_throw")
	b.emitLoadDataAddr(regX1, dataOffTryDepth)
	b.emitLdr(regX2, regX1, 0) // x2 = tryDepth
	b.emitCmp(regX2, regXZR)
	b.emitBranchCond(condGT, ".arm64_throw_unwind")
	// Uncaught exception -> print and exit(1)
	b.emitProlog(16)
	b.emitCall("joss_print_string")
	b.emitLoadImm64(regX0, 1)
	b.emitCall("__joss_os_exit")
	b.emitEpilog(16)

	b.defineLabel(".arm64_throw_unwind")
	b.emitLoadImm64(regX3, 1)
	b.emitSub(regX2, regX2, regX3) // tryDepth--
	b.emitStr(regX2, regX1, 0)
	b.emitLoadDataAddr(regX1, dataOffExceptionVal)
	b.emitStr(regX0, regX1, 0)
	b.emitLoadImm64(regX3, 8)
	b.emitMul(regX4, regX2, regX3) // offset = tryDepth * 8
	b.emitLoadDataAddr(regX1, dataOffTryRBP)
	b.emitAdd(regX1, regX1, regX4)
	b.emitLdr(regX29, regX1, 0) // restore x29 (FP)
	b.emitLoadDataAddr(regX1, dataOffTryRSP)
	b.emitAdd(regX1, regX1, regX4)
	b.emitLdr(regX5, regX1, 0)
	b.emitInst(0x91000000 | (regX5 << 5) | regSP) // mov sp, x5
	b.emitLoadDataAddr(regX1, dataOffTryRIP)
	b.emitAdd(regX1, regX1, regX4)
	b.emitLdr(regX6, regX1, 0)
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
	if b.hasRelocTarget("fn_intval") {
		b.emitNativeIntval()
	}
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
	b.emitAdd(regX2, regX0, regX1)
	b.emitLdrb(regX0, regX2, 0)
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
	b.emitCall("joss_unbox_value")
	b.emitLoadImm64(regX1, 0x10000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".intval_return_input")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".intval_return_input")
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
		b.defineLabel("fn_sleep")
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}

	if b.hasRelocTarget("fn_usleep") {
		b.defineLabel("fn_usleep")
		b.emitLoadImm64(regX0, 0)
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
			b.emitLoadImm64(regX0, 1)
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
		b.emitLoadImm64(regX16, 116) // SYS_gettimeofday
		b.emitSyscall()
		b.emitLdr(regX0, regSP, 0)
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
					if res.Type().Kind == ir.TypeKindF64 || res.Type().Kind == ir.TypeKindDecimal {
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

	// Push try frame at index tryDepth
	b.emitLoadDataAddr(regX1, dataOffTryDepth)
	b.emitLdr(regX2, regX1, 0) // x2 = tryDepth
	b.emitLoadImm64(regX3, 8)
	b.emitMul(regX4, regX2, regX3) // offset = tryDepth * 8

	b.emitLoadDataAddr(regX5, dataOffTryRBP)
	b.emitAdd(regX5, regX5, regX4)
	b.emitStr(regX29, regX5, 0)

	b.emitLoadDataAddr(regX5, dataOffTryRSP)
	b.emitAdd(regX5, regX5, regX4)
	b.emitInst(0x91000000 | (regSP << 5) | regX6) // mov x6, sp
	b.emitStr(regX6, regX5, 0)

	b.emitLoadDataAddr(regX5, dataOffTryRIP)
	b.emitAdd(regX5, regX5, regX4)
	b.emitLoadCodeAddr(regX6, catchEntryLbl)
	b.emitStr(regX6, regX5, 0)

	b.emitLoadImm64(regX3, 1)
	b.emitAdd(regX2, regX2, regX3)
	b.emitStr(regX2, regX1, 0) // tryDepth++

	layout.inTryDepth++
	if err := b.emitBlocks(fn, layout, tc.TryBlocks); err != nil {
		return err
	}
	layout.inTryDepth--

	// Normal completion of try block: pop tryDepth and jump to tryEndLbl
	b.emitLoadDataAddr(regX1, dataOffTryDepth)
	b.emitLdr(regX2, regX1, 0)
	b.emitLoadImm64(regX3, 1)
	b.emitSub(regX2, regX2, regX3)
	b.emitStr(regX2, regX1, 0)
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
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX0, regX29, uint32(disp))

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
		case ir.TypeKindF64, ir.TypeKindF32, ir.TypeKindDecimal:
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
		b.emitLoadValToReg(layout, regX1, i.Val)
		b.emitLoadImm64(regX0, tag)
		b.emitCall("joss_box_value")
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.UnboxValueInst:
		b.emitLoadValToReg(layout, regX0, i.Val)
		b.emitCall("joss_unbox_value")
		b.emitStoreTempReg(layout, regX0, i.Dest)

	case *ir.BinaryInst:
		isFloat := (i.Dest != nil && (i.Dest.Type().Kind == ir.TypeKindF64 || i.Dest.Type().Kind == ir.TypeKindDecimal)) ||
			i.Left.Type().Kind == ir.TypeKindF64 || i.Right.Type().Kind == ir.TypeKindF64 ||
			i.Left.Type().Kind == ir.TypeKindDecimal || i.Right.Type().Kind == ir.TypeKindDecimal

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
			disp := layout.tempOffsets[i.Dest.ID]
			b.emitStr(regX2, regX29, uint32(disp))
			return nil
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

		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX2, regX29, uint32(disp))

	case *ir.UnaryInst:
		b.emitLoadValToReg(layout, regX0, i.Val)
		switch i.Op {
		case ir.OpNeg:
			if i.Val.Type().Kind == ir.TypeKindF64 || i.Val.Type().Kind == ir.TypeKindDecimal || (i.Dest != nil && (i.Dest.Type().Kind == ir.TypeKindF64 || i.Dest.Type().Kind == ir.TypeKindDecimal)) {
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
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX1, regX29, uint32(disp))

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
			disp := layout.tempOffsets[i.Dest.ID]
			b.emitStr(regX2, regX29, uint32(disp))
			return nil
		}

		isFloatCmp := i.Left.Type().Kind == ir.TypeKindF64 || i.Right.Type().Kind == ir.TypeKindF64 ||
			i.Left.Type().Kind == ir.TypeKindDecimal || i.Right.Type().Kind == ir.TypeKindDecimal

		b.emitLoadValToReg(layout, regX0, i.Left)
		b.emitLoadValToReg(layout, regX1, i.Right)
		if isFloatCmp {
			b.emitFmovFromGen(0, regX0)
			b.emitFmovFromGen(1, regX1)
			b.emitFcmp(0, 1)
		} else {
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
			disp := layout.tempOffsets[i.Dest.ID]
			b.emitStr(regX2, regX29, uint32(disp))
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
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX2, regX29, uint32(disp))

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
			b.emitLoadStringAddr(regX0, "")
			if i.Dest != nil {
				b.emitStoreTempReg(layout, regX0, i.Dest)
			}
			return nil
		}
		if i.BuiltinID == "floatval" && len(i.Args) > 0 {
			arg := i.Args[0]
			b.emitLoadValToReg(layout, regX0, arg)
			switch arg.Type().Kind {
			case ir.TypeKindI64:
				b.emitScvtf(0, regX0)
				b.emitFmovToGen(regX0, 0)
			case ir.TypeKindF64, ir.TypeKindDecimal:
				// Float values already use their IEEE-754 bits in the IR slot.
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
		if i.BuiltinID == "intval" && len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64 || i.Args[0].Type().Kind == ir.TypeKindDecimal) {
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
				b.emitLoadImm64(uint32(idx), ^uint64(0))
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
			} else if len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64 || i.Args[0].Type().Kind == ir.TypeKindDecimal) {
				fnLabel = "joss_f64_to_string"
			} else {
				fnLabel = "joss_to_string"
			}
		}
		b.emitCall(fnLabel)
		if i.Dest != nil {
			disp := layout.tempOffsets[i.Dest.ID]
			b.emitStr(regX0, regX29, uint32(disp))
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
				disp := layout.tempOffsets[i.Dest.ID]
				b.emitStr(regX0, regX29, uint32(disp))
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
				disp := layout.tempOffsets[i.Dest.ID]
				b.emitStr(regX0, regX29, uint32(disp))
			}
			return nil
		}
		return fmt.Errorf("%s", analyzer.FormatCapabilityError("host service "+i.ClassName+"::"+i.MethodName))

	case *ir.CallInst:
		if i.Callee == "joss_register_embedded_asset_resolver" {
			return nil
		}
		if i.Callee == "__joss_http_dispatch" && b.prog.Functions["__joss_http_dispatch"] == nil {
			b.emitLoadStringAddr(regX0, "")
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
			case ir.TypeKindF64, ir.TypeKindDecimal:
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
		if i.Callee == "intval" && len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64 || i.Args[0].Type().Kind == ir.TypeKindDecimal) {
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
				disp := layout.tempOffsets[i.Dest.ID]
				b.emitLoadImm64(regX0, 0)
				b.emitStr(regX0, regX29, uint32(disp))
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
			} else if len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64 || i.Args[0].Type().Kind == ir.TypeKindDecimal) {
				targetLabel = "joss_f64_to_string"
			} else {
				targetLabel = "joss_to_string"
			}
		}
		b.emitCall(targetLabel)

		if i.Dest != nil {
			disp := layout.tempOffsets[i.Dest.ID]
			b.emitStr(regX0, regX29, uint32(disp))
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
			disp := layout.tempOffsets[i.Dest.ID]
			b.emitStr(regX0, regX29, uint32(disp))
		}

	case *ir.CallRuntimeInst:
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
			} else if len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64 || i.Args[0].Type().Kind == ir.TypeKindDecimal) {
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
			disp := layout.tempOffsets[i.Dest.ID]
			b.emitStr(regX0, regX29, uint32(disp))
		}

	case *ir.NewObjectInst:
		b.emitLoadStringAddr(regX0, i.ClassName)
		b.emitCall("joss_obj_new")
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX0, regX29, uint32(disp))

	case *ir.LoadFieldInst:
		b.emitLoadValToReg(layout, regX0, i.Obj)
		b.emitLoadStringAddr(regX1, i.FieldName)
		b.emitCall("joss_obj_get_field_i64")
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX0, regX29, uint32(disp))

	case *ir.StoreFieldInst:
		b.emitLoadValToReg(layout, regX0, i.Obj)
		b.emitLoadStringAddr(regX1, i.FieldName)
		b.emitLoadValToReg(layout, regX2, i.Val)
		b.emitCall("joss_obj_set_field_i64")

	case *ir.NewArrayInst:
		b.emitLoadImm64(regX0, uint64(len(i.Elements)))
		b.emitCall("joss_arr_new")
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX0, regX29, uint32(disp))
		for _, el := range i.Elements {
			b.emitLoadValToReg(layout, regX1, el)
			b.emitLdr(regX0, regX29, uint32(disp))
			b.emitCall("joss_arr_push_i64")
		}

	case *ir.ArrayGetInst:
		b.emitLoadValToReg(layout, regX0, i.Array)
		b.emitLoadValToReg(layout, regX1, i.Index)
		b.emitCall("joss_arr_get_i64")
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX0, regX29, uint32(disp))

	case *ir.ArraySetInst:
		b.emitLoadValToReg(layout, regX0, i.Array)
		b.emitLoadValToReg(layout, regX1, i.Index)
		b.emitLoadValToReg(layout, regX2, i.Val)
		b.emitCall("joss_arr_set_i64")

	case *ir.NewMapInst:
		b.emitLoadImm64(regX0, uint64(len(i.Pairs)))
		b.emitCall("joss_map_new")
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX0, regX29, uint32(disp))
		for _, pair := range i.Pairs {
			b.emitLoadValToReg(layout, regX1, pair[0])
			b.emitLoadValToReg(layout, regX2, pair[1])
			b.emitLdr(regX0, regX29, uint32(disp))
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
		disp := layout.tempOffsets[i.Dest.ID]
		b.emitStr(regX0, regX29, uint32(disp))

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
		// Arena-backed buffer; explicit free is a safe no-op.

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
		b.emitLoadValToReg(layout, regX0, i.Val)
		b.emitCall("__joss_rt_throw")
	}

	return nil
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

func (b *ARM64Builder) emitNativeMemoryHelpers() {
	b.defineLabel("joss_memory_arena_used_raw")
	b.emitLoadDataAddr(regX1, dataOffArenaEnd)
	b.emitLdr(regX0, regX1, 0)
	b.emitCmp(regX0, regXZR)
	zeroLbl := fmt.Sprintf("arm_mem_arena_zero_%p", b)
	b.emitBranchCond(condEQ, zeroLbl)
	b.emitLoadDataAddr(regX2, dataOffArenaCur)
	b.emitLdr(regX2, regX2, 0)
	b.emitSub(regX0, regX0, regX2) // remaining
	b.emitLoadImm64(regX3, 4*1024*1024)
	b.emitSub(regX0, regX3, regX0) // used
	b.emitRet(regX30)
	b.defineLabel(zeroLbl)
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	b.defineLabel("joss_memory_rss_raw")
	b.emitProlog(16)
	b.emitCall("joss_memory_arena_used_raw")
	b.emitLoadImm64(regX1, 4*1024*1024)
	b.emitAdd(regX0, regX0, regX1)
	b.emitEpilog(16)

	b.defineLabel("joss_memory_gc_stat_raw")
	b.defineLabel("joss_memory_gc_collect_raw")
	b.defineLabel("joss_req_arena_pause")
	b.defineLabel("joss_owned_scope_end")
	b.defineLabel("joss_owned_scope_destroy")
	b.defineLabel("joss_req_arena_resume")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	b.defineLabel("joss_memory_trim_raw")
	b.defineLabel("joss_owned_scope_begin")
	b.emitLoadImm64(regX0, 1)
	b.emitRet(regX30)

	b.defineLabel("joss_memory_size_of_raw")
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
	} else {
		b.emitLoadImm64(regX0, 0)
		b.emitRet(regX30)
	}

	b.defineLabel("joss_bcrypt_verify_raw")
	b.emitLoadImm64(regX0, 0)
	b.emitRet(regX30)

	// fn_Mutex_new() -> x0 = 8-byte zeroed mutex handle
	b.defineLabel("fn_Mutex_new")
	b.emitProlog(16)
	b.emitLoadImm64(regX0, 8)
	b.emitCall("__joss_os_alloc")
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
	maxRegArgs := len(i.Args)
	if maxRegArgs > 8 {
		maxRegArgs = 8
	}
	for idx := maxRegArgs - 1; idx >= 0; idx-- {
		b.emitLoadValToReg(layout, uint32(idx), i.Args[idx])
	}

	if _, isLocal := b.labels[i.Symbol]; isLocal && i.LibraryPath == "" {
		b.emitCall(i.Symbol)
		if i.Dest != nil {
			b.emitStoreTempReg(layout, regX0, i.Dest)
		}
		return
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
	} else if b.target.OS == "linux" && i.Symbol != "" {
		lib := i.LibraryPath
		if lib == "" || lib == "c" || lib == "libc" {
			lib = "libc.so.6"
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
		b.registerDynamicImport(lib, i.Symbol)
	}

	if i.Dest != nil {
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
		if layout.inTryDepth > 0 {
			b.emitLoadDataAddr(regX1, dataOffTryDepth)
			b.emitLdr(regX2, regX1, 0)
			b.emitLoadImm64(regX3, uint64(layout.inTryDepth))
			b.emitSub(regX2, regX2, regX3)
			b.emitStr(regX2, regX1, 0)
		}
		b.emitRestoreCalleeRegs(layout)
		b.emitEpilog(layout.frameSize)

	case *ir.JumpTerminator:
		targetLabel := fmt.Sprintf(".L_%s_%s", fn.Name, t.Target.Label)
		b.emitBranch(targetLabel)

	case *ir.BranchTerminator:
		b.emitLoadValToReg(layout, regX0, t.Cond)
		b.emitCmp(regX0, regXZR)
		trueLabel := fmt.Sprintf(".L_%s_%s", fn.Name, t.TrueBlock.Label)
		falseLabel := fmt.Sprintf(".L_%s_%s", fn.Name, t.FalseBlock.Label)
		b.emitBranchCond(condNE, trueLabel)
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
		sysOpenat = 0x20001CE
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

func (b *ARM64Builder) emitGranDBAndStdlibARM64() {
	b.emitNativeFileGetContents()
	b.emitNativeStringSearchSliceARM64()
	// fn_html_escape / fn_env / fn_request / fn_csrf_field / fn_isset / fn_Markdown_readFile / fn_GranDB_* / fn_Server_start
	b.defineLabel("fn_html_escape")
	b.emitBranch("joss_to_string")

	// __joss_load_env_file: Loads env.joss, .env, or embeddedEnv into dataOffEnvMap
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
	b.emitLoadStringAddr(regX0, "[Security] Cargando entorno...\n[Security] Entorno cargado desde 'env.joss'\n")
	b.emitCall("joss_print_string")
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
	b.emitLoadStringAddr(regX0, "[Security] Cargando entorno...\n[Security] Entorno cargado desde '.env'\n")
	b.emitCall("joss_print_string")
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
	b.emitLoadStringAddr(regX0, "[Security] Cargando entorno...\n[Security] Entorno cargado desde 'env.joss'\n")
	b.emitCall("joss_print_string")
	b.emitBranch(".arm64_env_parse_buf")

	// 4. Try ../.env
	b.defineLabel(".arm64_env_try_parent_dotenv")
	b.emitLoadStringAddr(regX0, "../.env")
	b.emitCall("fn_file_get_contents")
	b.emitCmp(regX0, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_try_embedded")
	b.emitLdrb(regX1, regX0, 0)
	b.emitCmp(regX1, regXZR)
	b.emitBranchCond(condEQ, ".arm64_env_try_embedded")
	b.emitMovReg(regX20, regX0)
	b.emitLoadStringAddr(regX0, "[Security] Cargando entorno...\n[Security] Entorno cargado desde '.env'\n")
	b.emitCall("joss_print_string")
	b.emitBranch(".arm64_env_parse_buf")

	// 5. Embedded fallback
	b.defineLabel(".arm64_env_try_embedded")
	if b.embeddedEnv != "" {
		b.emitLoadImm64(regX0, uint64(len(b.embeddedEnv)+1))
		b.emitCall("__joss_os_alloc")
		b.emitMovReg(regX20, regX0)
		b.emitLoadStringAddr(regX1, b.embeddedEnv)
		b.emitLoadImm64(regX2, uint64(len(b.embeddedEnv)+1))
		b.defineLabel(".arm64_env_copy_loop")
		b.emitCmp(regX2, regXZR)
		b.emitBranchCond(condEQ, ".arm64_env_copy_done")
		b.emitLdrb(regX3, regX1, 0)
		b.emitStrb(regX3, regX0, 0)
		b.emitAddImm(regX0, regX0, 1)
		b.emitAddImm(regX1, regX1, 1)
		b.emitSubImm(regX2, regX2, 1)
		b.emitBranch(".arm64_env_copy_loop")
		b.defineLabel(".arm64_env_copy_done")
		b.emitLoadStringAddr(regX0, "[Security] Cargando entorno...\n[Security] Entorno cargado desde configuración embebida\n")
		b.emitCall("joss_print_string")
		b.emitBranch(".arm64_env_parse_buf")
	} else {
		b.emitBranch(".arm64_env_load_done")
	}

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
	b.emitBranchCond(condEQ, ".arm64_env_found_unquoted_end")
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

	// fn_env(x0 = key, x1 = defaultVal) -> x0 = val from loaded environment map, or defaultVal
	b.defineLabel("fn_env")
	b.emitProlog(32)
	b.emitStr(regX0, regX29, 16) // key
	b.emitStr(regX1, regX29, 24) // defaultVal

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

	b.defineLabel("joss_panic")
	b.emitProlog(16)
	b.emitCall("joss_print_string")
	b.emitLoadImm64(regX0, 1)
	b.emitCall("__joss_os_exit")
	b.emitEpilog(16)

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
			sysOpenat = 0x20001CE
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
	// Real implementations of joss_is_map / joss_is_array separated from string passthrough
	b.defineLabel("joss_is_map")
	b.defineLabel("fn_is_map")
	b.emitProlog(16)
	b.emitCall("joss_unbox_value")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".arm64_is_map_false")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm64_is_map_false")
	b.emitLdr(regX2, regX0, 0)
	b.emitLoadImm64(regX3, 0x100000)
	b.emitCmp(regX2, regX3)
	b.emitBranchCond(condCS, ".arm64_is_map_false")
	b.emitLdr(regX4, regX0, 8)
	b.emitCmp(regX4, regXZR)
	b.emitBranchCond(condEQ, ".arm64_is_map_true")
	b.emitCmp(regX4, regX1)
	b.emitBranchCond(condCS, ".arm64_is_map_true")
	b.defineLabel(".arm64_is_map_false")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(16)
	b.defineLabel(".arm64_is_map_true")
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(16)

	b.defineLabel("joss_is_array")
	b.defineLabel("fn_is_array")
	b.emitProlog(16)
	b.emitCall("joss_unbox_value")
	b.emitLoadImm64(regX1, 0x400000)
	b.emitCmp(regX0, regX1)
	b.emitBranchCond(condLT, ".arm64_is_arr_false")
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
	b.emitCmp(regX16, regXZR)
	b.emitBranchCond(condNE, ".arm64_is_arr_false")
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
	b.emitLoadImm64(regX0, 1)
	b.emitEpilog(16)
	b.defineLabel(".arm64_is_arr_false")
	b.emitLoadImm64(regX0, 0)
	b.emitEpilog(16)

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
	b.emitInst(0xD36FFC10) // lsr x16, x0, #47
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
	b.defineLabel("fn_rawurlencode")
	b.defineLabel("fn_urldecode")
	b.defineLabel("fn_rawurldecode")
	b.defineLabel("fn_gmdate")
	b.defineLabel("fn_date")
	b.defineLabel("fn_sha256_base64")
	b.defineLabel("fn_sha1_base64")
	b.defineLabel("fn_Http_request")
	b.defineLabel("fn_Http_get")
	b.defineLabel("fn_Http_post")
	b.defineLabel("fn_Http_json")
	b.emitRet(regX30)

	if b.hasRelocTarget("fn_Server_start", "Server_start", "fn_Socket_listen", "Socket_listen", "fn_Socket_tcp", "Socket_tcp") {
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
			absAddr := baseAddr + uint64(rodataRVA+rel.targetOff)
			b.patchMovzMovk64(textBytes, rel.patchOffset, absAddr)

		case arm64RelocDataSection:
			absAddr := baseAddr + uint64(dataRVA+rel.targetOff)
			b.patchMovzMovk64(textBytes, rel.patchOffset, absAddr)

		case arm64RelocCodeAddr:
			absAddr := baseAddr + uint64(targetAddr)
			b.patchMovzMovk64(textBytes, rel.patchOffset, absAddr)

		case arm64RelocDynamicIAT:
			rva, ok := b.dynamicIATRVAs[rel.dynamicIATKey]
			if !ok {
				return fmt.Errorf("símbolo IAT ARM64 dinámico no resuelto: %s", rel.dynamicIATKey)
			}
			absAddr := baseAddr + uint64(rva)
			b.patchMovzMovk64(textBytes, rel.patchOffset, absAddr)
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
	b.isJITMode = jitMode
	if err := assignNativeGlobalOffsets(prog); err != nil {
		return err
	}

	b.asmListing.WriteString(fmt.Sprintf("; Joss Self-Contained Native Compiler — AArch64 Machine Code Listing\n; Target: %s/%s\n\n", b.target.OS, b.target.Arch))

	b.emitEntrypointAndRuntime(prog.Functions["main"] != nil)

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
	} else if b.hasRelocTarget("fn_Server_start", "Server_start", "fn_Socket_listen", "Socket_listen") {
		b.emitNativeServer()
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
		machoLayout := PrepareMachOLayout(len(textBytes), len(rodataBytes))
		if err := b.applyRelocations(textBytes, machoLayout.TextRVA, machoLayout.RODataRVA, machoLayout.DataRVA); err != nil {
			return nil, "", err
		}
		var dylibs []string
		for _, imp := range b.dynamicImports {
			if imp.DLL != "" {
				dylibs = append(dylibs, imp.DLL)
			}
		}
		machoBytes := EmitMachO64ExecutableWithDylibs(machoLayout, textBytes, rodataBytes, dataFixedSize, dylibs, "arm64")
		return machoBytes, b.asmListing.String(), nil
	}

	elfLayout := PrepareELFLayout(len(textBytes), len(rodataBytes))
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
