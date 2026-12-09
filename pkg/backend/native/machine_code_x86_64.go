package native

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
)

// Fixed offsets in .data section (all 8-byte aligned)
const (
	dataOffStdout           uint32 = 0x0000
	dataOffStderr           uint32 = 0x0008
	dataOffHeap             uint32 = 0x0010
	dataOffTryFrame         uint32 = 0x0018
	dataOffExceptionVal     uint32 = 0x0020
	dataOffProcessEnv       uint32 = 0x0628
	dataOffArenaCur         uint32 = 0x0630
	dataOffArenaEnd         uint32 = 0x0638
	dataOffKernel32         uint32 = 0x0640
	dataOffCreateFileA      uint32 = 0x0648
	dataOffGetFileSize      uint32 = 0x0650
	dataOffReadFile         uint32 = 0x0658
	dataOffCloseHandle      uint32 = 0x0660
	dataOffCreateThread     uint32 = 0x0668
	dataOffWaitSingleObject uint32 = 0x0670
	dataOffGetEnvVar        uint32 = 0x0678
	dataOffGCActiveThreads  uint32 = 0x0688
	dataOffPageBytes        uint32 = 0x0698
	dataOffWs2_32           uint32 = 0x06C0
	dataOffWSAStartup       uint32 = 0x06C8
	dataOffSocket           uint32 = 0x06D0
	dataOffSetsockopt       uint32 = 0x06D8
	dataOffBind             uint32 = 0x06E0
	dataOffListen           uint32 = 0x06E8
	dataOffAccept           uint32 = 0x06F0
	dataOffRecv             uint32 = 0x06F8
	dataOffSend             uint32 = 0x0700
	dataOffClosesocket      uint32 = 0x0708
	dataOffActiveSession    uint32 = 0x0718
	dataOffActiveRequest    uint32 = 0x0720
	dataOffGCThreadsStarted uint32 = 0x0728
	dataOffGCBytesAllocated uint32 = 0x0730
	dataOffGCAllocLock      uint32 = 0x0738
	dataOffActiveArena      uint32 = 0x0740
	dataOffHeapFree         uint32 = 0x0748
	dataOffGCBytesReserved  uint32 = 0x0750
	dataOffGCBytesReusable  uint32 = 0x0758
	dataOffGCBytesReleased  uint32 = 0x0760
	dataOffGCThreadHandles  uint32 = 0x0768
	dataOffReqArena         uint32 = 0x0770 // [0]=headChunk, [8]=curChunk, [16]=usedOutsideCurrent, [24]=chunkCount
	dataOffReqArenaActive   uint32 = 0x0790 // 0 or 1
	dataOffStackBottom      uint32 = 0x0798
	dataOffGCHead           uint32 = 0x07A0
	dataOffGCObjectsLive    uint32 = 0x07A8
	dataOffGCBytesLive      uint32 = 0x07B0
	dataOffGCTotalAllocs    uint32 = 0x07B8
	dataOffGCTotalFreed     uint32 = 0x07C0
	dataOffGCCollections    uint32 = 0x07C8
	dataOffGCThreshold      uint32 = 0x07D0
	dataOffGCCollecting     uint32 = 0x07D8
	dataOffGCFreeList       uint32 = 0x07E0
	dataOffGCSlabCur        uint32 = 0x07E8
	dataOffGCSlabEnd        uint32 = 0x07F0
	dataOffK32GetProcMem    uint32 = 0x07F8
	dataOffCallStackDepth   uint32 = 0x0800
	dataOffCallStackFrames  uint32 = 0x0808 // 30 * 8 bytes (0x0808 .. 0x08F8)
	dataFixedSize           uint32 = 0x1000 // 4096 bytes reserved for runtime + globals
)

const nativeCallStackMaxFrames = 30
const nativeGCFutureFlag = 4 // A dead Future may still own a joinable thread.
const nativeGCBytesFlag = 8  // The payload contains bytes and no managed references.

func closureEnvironment(fn *ir.Function) bool {
	for _, instruction := range fn.EntryBlock.Instructions {
		if call, ok := instruction.(*ir.CallRuntimeInst); ok && call.Func == "joss_closure_env_get" {
			return true
		}
	}
	return false
}

// Native GC statistic offsets, in the order used by std/mem/diagnostics.joss.
var nativeGCStatOffsets = [...]uint32{
	dataOffGCObjectsLive, dataOffGCBytesLive, dataOffGCTotalAllocs,
	dataOffGCTotalFreed, dataOffGCCollections, dataOffGCThreshold,
	dataOffGCBytesAllocated, dataOffGCBytesReserved, dataOffGCBytesReusable,
	dataOffGCBytesReleased, dataOffGCThreadHandles, dataOffGCParkedCount,
}

// Darwin's proc_pidinfo(PROC_PIDTASKINFO) returns struct proc_taskinfo.
const (
	darwinTaskInfoFlavor         = 4
	darwinTaskInfoSize           = 96
	darwinTaskInfoResidentOffset = 8
)

func nativeStackFrameText(fn *ir.Function, line int) string {
	if fn == nil {
		return ""
	}
	if line <= 0 {
		line = fn.SourceLine
	}
	file := fn.SourceFile
	if idx := strings.LastIndexAny(file, `/\`); idx >= 0 {
		file = file[idx+1:]
	}
	if file == "" {
		file = "main.joss"
	}
	return fmt.Sprintf("  at %s (%s:%d)\n", fn.Name, file, line)
}

type relocKind int

const (
	relocTextLabel relocKind = iota
	relocROData
	relocData
	relocIAT
	relocDynamicIAT
)

type machineReloc struct {
	kind          relocKind
	patchOffset   int
	targetLabel   string
	targetOff     uint32
	iatSlot       WinImportSlot
	dynamicIATKey string
}

// MachineCodeBuilder compiles a verified *ir.Program directly into native x86_64 machine code
// and links it into a standalone PE32+ (Windows) or ELF64 (Linux) executable without invoking
// any external compiler, assembler, or linker (no Go, no GCC, no Clang, no MSVC).
type MachineCodeBuilder struct {
	target             Target
	guiMode            bool
	isJITMode          bool
	usesExtendedStdlib bool
	usesAsync          bool
	sharesRequestArena bool
	prog               *ir.Program
	text               bytes.Buffer
	rodata             bytes.Buffer
	stringPool         map[string]uint32
	labels             map[string]int
	relocs             []machineReloc
	dynamicImports     []PEImportSpec
	dynamicImportSeen  map[string]bool
	dynamicIATRVAs     map[string]uint32
	elfRelocs          []ELFRelocPatch
	asmListing         bytes.Buffer
	inlineLabelID      int
	cachedRAXVal       ir.Value
	cachedXMM0Val      ir.Value
	cachedRCXVal       ir.Value
	cachedDataPtrArr   ir.Value
	seedTables         map[string][]map[string]string
}

func (b *MachineCodeBuilder) invalidateRegCache() {
	b.cachedRAXVal = nil
	b.cachedXMM0Val = nil
	b.cachedRCXVal = nil
	b.cachedDataPtrArr = nil
}

func (b *MachineCodeBuilder) nextInlineLabelID() int {
	b.inlineLabelID++
	return b.inlineLabelID
}

func NewMachineCodeBuilder(target Target, guiMode bool) *MachineCodeBuilder {
	if target.OS == "" && target.Arch == "" {
		target = HostTarget()
	}
	b := &MachineCodeBuilder{
		target:     target,
		guiMode:    guiMode,
		stringPool: make(map[string]uint32),
		labels:     make(map[string]int),
	}
	// Pre-intern common runtime strings
	b.internString("")
	b.internString("\n")
	b.internString("null")
	b.internString("true")
	b.internString("false")
	b.internString("Panic: ")
	b.internString("message")
	b.internString("code")
	return b
}

// NeedsHostBridge is retained for API compatibility. Standalone native binaries
// never use or depend on a host bridge.
func (b *MachineCodeBuilder) NeedsHostBridge() bool {
	return false
}

// SetSeedTables configures pre-seeded tables for GranDB native compilation.
func (b *MachineCodeBuilder) SetSeedTables(tables map[string][]map[string]string) {
	b.seedTables = tables
	if len(tables) > 0 {
		b.usesExtendedStdlib = true
	}
}

// UsesExtendedStdlib reports whether the program relies on functions beyond basic machine code.
func (b *MachineCodeBuilder) UsesExtendedStdlib() bool {
	return b.usesExtendedStdlib
}

// programUsesAny reports whether any IR instruction in b.prog references one of the given names.
func (b *MachineCodeBuilder) programUsesAny(names ...string) bool {
	return programUsesAny(b.prog, names...)
}

func programUsesAny(program *ir.Program, names ...string) bool {
	if program == nil || len(names) == 0 {
		return false
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	var scanBlocks func(blocks []*ir.BasicBlock) bool
	scanBlocks = func(blocks []*ir.BasicBlock) bool {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *ir.CallInst:
					if want[i.Callee] || want["fn_"+i.Callee] {
						return true
					}
				case *ir.CallBuiltinInst:
					if want[i.BuiltinID] || want["fn_"+i.BuiltinID] {
						return true
					}
				case *ir.CallRuntimeInst:
					if want[i.Func] || want["fn_"+i.Func] {
						return true
					}
				case *ir.ExternCallInst:
					if want[i.Symbol] || want["fn_"+i.Symbol] {
						return true
					}
				case *ir.AllocBufferInst, *ir.FreeBufferInst:
					if want["joss_buf_free"] {
						return true
					}
				case *ir.TryCatchInst:
					if scanBlocks(i.TryBlocks) || scanBlocks(i.CatchBlocks) {
						return true
					}
				}
			}
		}
		return false
	}
	for _, fn := range program.Functions {
		if scanBlocks(fn.Blocks) {
			return true
		}
	}
	return false
}

// SupportsNativeTarget returns true if the integrated native code generator supports the target OS/Arch.
func SupportsNativeTarget(t Target) bool {
	if t.OS == "" && t.Arch == "" {
		t = HostTarget()
	}
	capability, ok := LookupTargetCapabilities(t)
	return ok && capability.AOT
}

// Compile translates an *ir.Program into a complete standalone executable binary image ([]byte)
// and a human-readable native assembly listing.
func (b *MachineCodeBuilder) Compile(prog *ir.Program) ([]byte, string, error) {
	if !SupportsNativeTarget(b.target) {
		return nil, "", fmt.Errorf("ERROR: native target not available (%s/%s)", b.target.OS, b.target.Arch)
	}
	if err := b.emitSharedCode(prog); err != nil {
		return nil, "", err
	}

	// 4. Resolve all relocations and emit the final executable container (PE32+, ELF64, or Mach-O)
	textBytes := append([]byte(nil), b.text.Bytes()...)
	rodataBytes := b.rodata.Bytes()

	if b.target.OS == "windows" {
		peLayout := PreparePERDataWithImports(len(textBytes), rodataBytes, false, b.dynamicImports)
		b.dynamicIATRVAs = peLayout.DynamicIATRVAs
		if err := b.applyRelocations(textBytes, peLayout.TextRVA, peLayout.RODataRVA, peLayout.DataRVA, peLayout.IATRVAs[:]); err != nil {
			return nil, "", err
		}
		exeBytes := EmitPE32PlusExecutable(peLayout, textBytes, dataFixedSize, b.guiMode, false)
		return exeBytes, b.asmListing.String(), nil
	}

	if b.target.OS == "darwin" {
		machoLayout := PrepareMachOLayoutWithImports(len(textBytes), len(rodataBytes), dataFixedSize, b.dynamicImports)
		b.dynamicIATRVAs = machoLayout.DynamicIATRVAs
		if err := b.applyRelocations(textBytes, machoLayout.TextRVA, machoLayout.RODataRVA, machoLayout.DataRVA, nil); err != nil {
			return nil, "", err
		}
		machoBytes := EmitMachO64DynamicExecutable(machoLayout, textBytes, rodataBytes, dataFixedSize, b.dynamicImports, b.target.Arch)
		return machoBytes, b.asmListing.String(), nil
	}

	var elfLayout *ELFImageLayout
	if len(b.elfRelocs) > 0 {
		elfLayout = PrepareDynamicELFLayout(len(textBytes), len(rodataBytes), len(b.dynamicImports))
	} else {
		elfLayout = PrepareELFLayout(len(textBytes), len(rodataBytes))
	}
	if err := b.applyRelocations(textBytes, elfLayout.TextRVA, elfLayout.RODataRVA, elfLayout.DataRVA, nil); err != nil {
		return nil, "", err
	}
	if len(b.elfRelocs) > 0 {
		var elfImports []ELFImportSpec
		for _, imp := range b.dynamicImports {
			elfImports = append(elfImports, ELFImportSpec{Library: imp.DLL, Symbol: imp.Symbol})
		}
		elfBytes := EmitELF64DynamicExecutable(elfLayout, textBytes, rodataBytes, dataFixedSize, elfImports, b.elfRelocs, b.target.Arch)
		return elfBytes, b.asmListing.String(), nil
	}
	elfBytes := EmitELF64Executable(elfLayout, textBytes, rodataBytes, dataFixedSize, b.target.Arch)
	return elfBytes, b.asmListing.String(), nil
}

// emitSharedCode is the single x86_64 instruction-emission path used by both
// the in-memory JIT and standalone AOT. The callers differ only in how they
// lay out and publish the resulting code/data image.
func (b *MachineCodeBuilder) emitSharedCode(prog *ir.Program) error {
	if err := ir.NewVerifier().Verify(prog); err != nil {
		return fmt.Errorf("backend nativo: IR no verificado: %w", err)
	}
	if err := validateSharedBackendCapabilities(prog, b.target, b.isJITMode); err != nil {
		return err
	}
	b.prog = prog
	b.usesAsync = b.hasRelocTarget("fn_async", "fn_await")
	b.sharesRequestArena = b.usesAsync || b.programUsesAny("joss_channel_share_request")
	if err := assignNativeGlobalOffsets(prog); err != nil {
		return err
	}
	b.asmListing.WriteString(fmt.Sprintf("; Joss Self-Contained Native Compiler — %s Machine Code Listing\n; Target: %s/%s\n\n", b.target.Arch, b.target.OS, b.target.Arch))

	if err := b.validateProgramCalls(prog); err != nil {
		return err
	}
	b.emitEntrypointAndRuntime(prog.Functions["main"] != nil)
	if b.usesAsync {
		b.emitThreadContextHelpers()
		b.emitGCParkedWorkers()
	}
	if b.sharesRequestArena {
		b.emitPromoteSharedRequestArena()
	}
	b.emitChannelEvents(prog)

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

	b.emitValueLengthAndTypeHelpers()
	if b.usesExtendedStdlib || b.hasRelocTarget("joss_is_truthy", "fn_is_truthy", "fn_is_empty", "joss_is_not_null", "fn_is_not_null", "fn_boolval") {
		b.emitTruthinessHelpers()
	}
	if b.usesExtendedStdlib || b.hasRelocTarget("fn_Console_error") {
		b.emitConsoleErrorHelper()
	}
	if b.usesExtendedStdlib || b.hasRelocTarget("joss_print_f64", "joss_print_mixed") {
		b.emitExtraPrintHelpers()
	}
	if b.usesAsync || b.usesExtendedStdlib || b.hasRelocTarget("joss_panic", "__joss_rt_throw", "fn_cancel", "fn_check_cancellation") {
		b.emitPanicHelpers()
	}
	if b.usesExtendedStdlib || b.hasRelocTarget("joss_str_concat", "joss_str_concat_i64") {
		b.emitStringOpsHelpers()
	}
	if b.usesExtendedStdlib || b.hasRelocTarget("joss_is_map", "fn_is_map", "joss_is_array", "fn_is_array", "fn_is_string", "fn_is_int", "joss_to_string", "fn_strval", "fn___joss_value_kind") {
		b.emitTypeCheckHelpers()
	}
	if b.usesExtendedStdlib || b.hasRelocTarget("joss_arr_new", "__joss_arr_ensure_cap", "fn_array_fill", "joss_arr_push_i64", "joss_arr_push_str", "fn_array_push", "fn_append", "joss_arr_get_i64", "joss_arr_get_str", "joss_arr_set_i64", "joss_arr_set_str") {
		b.emitArrayRuntimeHelpers()
	}
	if b.usesExtendedStdlib || b.hasRelocTarget("fn_Exception_constructor", "fn_Exception_getMessage", "fn_Exception_getCode") {
		b.emitExceptionHelpers()
	}
	if b.usesExtendedStdlib || b.hasRelocTarget("joss_map_new", "joss_obj_new", "joss_map_set_i64", "joss_map_set_str", "joss_map_delete_i64", "joss_closure_alloc", "joss_closure_prepare_call", "fn_async", "fn_await", "joss_set_active_session", "joss_get_active_session", "joss_router_list_custom_middlewares", "joss_router_register_middleware", "joss_set_active_request", "joss_get_active_request", "joss_map_get_i64", "fn_array_key_exists", "joss_map_get_str", "joss_obj_set_field_i64", "joss_obj_set_field_str", "joss_obj_get_field_i64", "joss_obj_get_field_str") {
		b.emitMapAndObjectHelpers()
	}
	if b.usesExtendedStdlib || b.hasRelocTarget("fn_floatval_str", "fn_array_pop", "fn_joss_map_len", "joss_map_len", "fn_microtime") {
		b.emitExtendedMiscBuiltins()
	}
	if b.usesExtendedStdlib || b.hasRelocTarget("fn_time", "fn_rand", "fn_sleep", "fn_usleep", "fn_chr", "fn_mkdir", "fn___joss_zip_extract", "joss_zip_extract") {
		b.emitNativeTime()
	}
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
	if b.hasRelocTarget("__joss_file_get_bytes") || (b.target.OS != "windows" && b.hasRelocTarget("__joss_timezone_data")) {
		b.emitNativeFileBytes()
	}
	b.emitToStringStub()
	if b.usesExtendedStdlib || b.hasRelocTarget("joss_f64_to_string", "joss_to_string") {
		b.emitF64ToStringStub()
	}
	if b.usesExtendedStdlib {
		if b.hasRelocTarget("fn_Server_start", "Server_start", "fn_Socket_listen", "Socket_listen", "fn_Socket_tcp", "Socket_tcp", "fn_Socket_tls", "Socket_tls", "fn_Socket_send", "Socket_send") {
			b.emitNativeServer()
		}
		if b.hasRelocTarget("fn___joss_storage_get", "fn___joss_storage_put", "fn___joss_storage_delete") {
			b.emitStorageIntrinsics()
		}
		b.emitNativeIntrinsics()
	}
	return nil
}

// JITExecutable represents compiled machine code and data loaded directly into RAM.
type JITExecutable struct {
	Block             *jit.ExecutableBlock
	DataArea          []byte
	inheritProcessEnv bool
}

// Free releases executable pages allocated by the JIT compiler.
func (j *JITExecutable) Free() error {
	if j == nil || j.Block == nil {
		return nil
	}
	return j.Block.Free()
}

// Execute runs the JIT compiled entrypoint (_start) and returns the exit code.
func (j *JITExecutable) Execute() (int, error) {
	if j == nil || j.Block == nil {
		return 0, fmt.Errorf("cannot execute null JIT code")
	}
	ret, err := callNativeEntry(j.Block.Addr, j.inheritProcessEnv)
	return int(ret), err
}

// CompileInMemory translates an *ir.Program into native machine code directly in RAM
// and returns an executable image ready for zero-latency execution.
func (b *MachineCodeBuilder) CompileInMemory(prog *ir.Program) (InMemoryExecutable, error) {
	host := HostTarget()
	if b.target.OS == "" && b.target.Arch == "" {
		b.target = host
	}
	if host.Arch != "amd64" || b.target != host {
		return nil, fmt.Errorf("in-memory JIT requires the current AMD64 host target (host %s, requested %s)", host, b.target)
	}
	b.isJITMode = true
	if err := b.emitSharedCode(prog); err != nil {
		return nil, err
	}

	// 4. Memory Layout in RAM:
	// [.text code bytes]
	// [.rodata string constants, page-aligned]
	// [.data runtime globals + IAT table slots, page-aligned]
	textBytes := append([]byte(nil), b.text.Bytes()...)
	rodataBytes := b.rodata.Bytes()

	textLen := uint32(len(textBytes))
	rodataLen := uint32(len(rodataBytes))

	textRVA := uint32(0)
	pageSize := uint32(os.Getpagesize())
	rodataRVA := alignUpU32(textLen, pageSize)
	dataRVA := alignUpU32(rodataRVA+rodataLen, pageSize)

	// Allocate IAT slots inside .data section
	var iatRVAs [iatSlotCount]uint32
	// Keep the JIT-only host IAT outside the fixed runtime data block. The
	// 0x0800..0x08FF range is owned by the native shadow call/try stacks.
	iatBaseOff := dataFixedSize
	for i := 0; i < int(iatSlotCount); i++ {
		iatRVAs[i] = dataRVA + iatBaseOff + uint32(i*8)
	}
	dynIATBaseOff := iatBaseOff + uint32(iatSlotCount)*8
	if len(b.dynamicImports) > 0 {
		b.dynamicIATRVAs = make(map[string]uint32, len(b.dynamicImports))
		for idx, spec := range b.dynamicImports {
			b.dynamicIATRVAs[PEImportKey(spec.DLL, spec.Symbol)] = dataRVA + dynIATBaseOff + uint32(idx*8)
		}
	}

	// 5. Resolve relative RIP relocations
	if err := b.applyRelocations(textBytes, textRVA, rodataRVA, dataRVA, iatRVAs[:]); err != nil {
		return nil, err
	}

	// 6. Build combined contiguous memory block: [text] + [padding] + [rodata] + [padding] + [data] + [dynamic IAT]
	totalSize := dataRVA + dynIATBaseOff + uint32(len(b.dynamicImports))*8
	fullImage := make([]byte, totalSize)

	// Copy .text
	copy(fullImage[textRVA:], textBytes)
	// Copy .rodata
	copy(fullImage[rodataRVA:], rodataBytes)

	// Populate .data with IAT function pointers
	iatPointers := getPlatformIATPointers()

	for i, ptr := range iatPointers {
		slotOff := dataRVA + iatBaseOff + uint32(i*8)
		binary.LittleEndian.PutUint64(fullImage[slotOff:slotOff+8], uint64(ptr))
	}
	for idx, spec := range b.dynamicImports {
		addr, err := resolveDynamicImportAddress(spec.DLL, spec.Symbol)
		if err != nil {
			return nil, err
		}
		slotOff := dataRVA + dynIATBaseOff + uint32(idx*8)
		binary.LittleEndian.PutUint64(fullImage[slotOff:slotOff+8], uint64(addr))
	}

	// 7. Allocate executable memory page and copy full image
	block, err := jit.AllocateJITImage(len(fullImage))
	if err != nil {
		return nil, fmt.Errorf("jit allocation failed: %w", err)
	}
	if err := block.Write(fullImage); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("jit write failed: %w", err)
	}
	if err := block.FinalizeCode(len(textBytes)); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("jit finalize code failed: %w", err)
	}

	lastSizeAddr := block.Addr + uintptr(dataRVA+dataOffLastFileSize)
	jit.SetLastFileSizeAddress(lastSizeAddr)

	return &JITExecutable{
		Block:             block,
		DataArea:          fullImage[dataRVA:],
		inheritProcessEnv: b.target.OS != "windows" && b.programUsesAny("joss_process_run"),
	}, nil
}

// isSupportedHostService reports host-service calls with a concrete AOT implementation.
func isSupportedHostService(target Target, className, methodName string) bool {
	// Request::input is a backend context primitive. Both ISA emitters load the
	// request map injected by the shared HTTP dispatcher; OS formats do not
	// change this in-process map ABI.
	if className == "Request" && methodName == "input" {
		return SupportsNativeTarget(target)
	}
	if className != "Socket" {
		return false
	}
	switch methodName {
	case "tcp", "tls":
		if target.Arch == "amd64" {
			return target.OS == "windows" || target.OS == "linux" || target.OS == "darwin"
		}
		return target.Arch == "arm64" && (target.OS == "windows" || target.OS == "linux" || target.OS == "darwin" || target.OS == "android")
	case "listen", "accept", "receive", "send", "close":
	default:
		return false
	}
	// Socket intrinsics use Winsock on Windows and platform syscalls/libc on Unix.
	switch target.Arch {
	case "amd64":
		return target.OS == "windows" || target.OS == "linux" || target.OS == "android" || target.OS == "darwin"
	case "arm64":
		return target.OS == "windows" || target.OS == "linux" || target.OS == "android" || target.OS == "darwin"
	default:
		return false
	}
}

func (b *MachineCodeBuilder) hostServiceAvailable(className, methodName string) bool {
	if b.isJITMode {
		return b.hasNativeHostService(className, methodName) ||
			hasJossHostServiceImplementation(b.prog, className, methodName) ||
			jit.SupportsInProcessHostBridge() && jit.HasHostBridgeHandler(className+"::"+methodName)
	}
	return b.hasNativeHostService(className, methodName) || hasJossHostServiceImplementation(b.prog, className, methodName)
}

func jitBuiltinBridgeHandler(id string) (string, bool) {
	switch id {
	case "json", "json_encode", "json_decode", "rsa_sign_sha256",
		"rawurlencode", "rawurldecode", "gmdate", "date", "sha256_base64", "sha1_base64",
		"__joss_db_is_connected", "__joss_db_query", "__joss_db_execute":
		return id, true
	default:
		return "", false
	}
}

func (b *MachineCodeBuilder) hasNativeHostService(className, methodName string) bool {
	return isSupportedHostService(b.target, className, methodName)
}

func (b *MachineCodeBuilder) hasNativeIntrinsic(className, methodName string) bool {
	if className == "Session" && methodName == "get" {
		return false
	}
	switch className {
	case "Socket", "Server", "Math", "Request", "Response", "Session", "Auth", "Turnstile", "Markdown", "Router", "Schema", "View":
		return true
	}
	return false
}

// isHostBridgeBuiltin reports builtins that can be routed through the C-ABI host bridge in JIT mode.
func isHostBridgeBuiltin(id string) bool {
	return true
}

// isExtendedStdlibCallee reports functions/methods emitted by native intrinsics and server modules.
func isExtendedStdlibCallee(name string) bool {
	switch name {
	case "env", "request", "csrf_field", "html_escape", "view", "__joss_http_dispatch", "__joss_get_embedded_asset",
		"joss_register_embedded_asset_resolver",
		"__joss_file_get_bytes",
		"joss_map_key_at", "joss_map_val_at", "fn_joss_map_key_at", "fn_joss_map_val_at",
		"__joss_db_query", "__joss_db_execute", "__joss_db_is_connected":
		return true
	}
	if strings.HasPrefix(name, "Server_") ||
		strings.HasPrefix(name, "Router_") || strings.HasPrefix(name, "Schema_") ||
		strings.HasPrefix(name, "Markdown_") ||
		strings.HasPrefix(name, "Auth_") || strings.HasPrefix(name, "Turnstile_") ||
		strings.HasPrefix(name, "Request_") || strings.HasPrefix(name, "Response_") ||
		strings.HasPrefix(name, "Session_") ||
		strings.HasPrefix(name, "Math_") || strings.HasPrefix(name, "View_") ||
		strings.HasPrefix(name, "__joss_view_") {
		return true
	}
	return false
}

// validateProgramCalls rejects, with an explicit JOSS-NATIVE-001 diagnostic, every IR call
// whose target the backend cannot materialize as machine code. There is no silent stub: a
// construct that reaches the backend without a native implementation is a compile error.
func (b *MachineCodeBuilder) validateProgramCalls(prog *ir.Program) error {
	var gaps []string
	seen := map[string]bool{}
	report := func(feature string) {
		if !seen[feature] {
			seen[feature] = true
			gaps = append(gaps, feature)
		}
	}
	var scan func(blocks []*ir.BasicBlock)
	scan = func(blocks []*ir.BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *ir.CallHostServiceInst:
					if b.hostServiceAvailable(i.ClassName, i.MethodName) {
						b.usesExtendedStdlib = true
					} else {
						report("host service " + i.ClassName + "::" + i.MethodName)
					}
				case *ir.CallPrimitiveMethodInst:
					if isNativePrimitiveMethod(i.TypeKind, i.MethodName) {
						// Native direct
					} else {
						report("primitive method " + i.TypeKind + "::" + i.MethodName)
					}
				case *ir.CallBuiltinInst:
					if !b.isJITMode && isDatabaseHostBridgeRuntime(i.BuiltinID) && !hasProgramFunction(b.prog, i.BuiltinID) {
						report("standalone database runtime " + i.BuiltinID + " (HostBridge is unavailable in AOT)")
						continue
					}
					if b.isJITMode {
						hasJossImpl := hasProgramFunction(b.prog, i.BuiltinID) ||
							(i.BuiltinID == "json_decode" && hasProgramFunction(b.prog, "__joss_host_JSON_decode")) ||
							(i.BuiltinID == "json_encode" && hasProgramFunction(b.prog, "__joss_builtin_json_encode")) ||
							(i.BuiltinID == "json" && hasProgramFunction(b.prog, "__joss_builtin_json")) ||
							(i.BuiltinID == "rawurlencode" && hasProgramFunction(b.prog, "__joss_builtin_rawurlencode")) ||
							(i.BuiltinID == "rawurldecode" && hasProgramFunction(b.prog, "__joss_builtin_rawurldecode")) ||
							(i.BuiltinID == "date" && hasProgramFunction(b.prog, "__joss_date")) ||
							(i.BuiltinID == "gmdate" && hasProgramFunction(b.prog, "__joss_gmdate")) ||
							(i.BuiltinID == "sha1_base64" && hasProgramFunction(b.prog, "__joss_builtin_sha1_base64")) ||
							(i.BuiltinID == "sha256_base64" && hasProgramFunction(b.prog, "__joss_builtin_sha256_base64")) ||
							(i.BuiltinID == "rsa_sign_sha256" && hasProgramFunction(b.prog, "__joss_rsa_sign_sha256"))
						if !hasJossImpl {
							if handler, bridged := jitBuiltinBridgeHandler(i.BuiltinID); bridged &&
								(!jit.SupportsInProcessHostBridge() || !jit.HasHostBridgeHandler(handler)) {
								report("JIT builtin " + i.BuiltinID + " (host callback unavailable)")
								continue
							}
						}
					}
					if isNativeBuiltin(i.BuiltinID) {
						if isExtendedStdlibCallee(i.BuiltinID) {
							b.usesExtendedStdlib = true
						}
					} else {
						b.usesExtendedStdlib = true
					}
				case *ir.CallRuntimeInst:
					if !b.isJITMode && isDatabaseHostBridgeRuntime(i.Func) && !hasProgramFunction(b.prog, i.Func) {
						report("standalone database runtime " + i.Func + " (HostBridge is unavailable in AOT)")
						continue
					}
					if isExtendedStdlibCallee(i.Func) {
						b.usesExtendedStdlib = true
					}
				case *ir.CallInst:
					if !b.isJITMode && isDatabaseHostBridgeRuntime(i.Callee) && !hasProgramFunction(b.prog, i.Callee) {
						report("standalone database runtime " + i.Callee + " (HostBridge is unavailable in AOT)")
						continue
					}
					if isExtendedStdlibCallee(i.Callee) {
						b.usesExtendedStdlib = true
					} else if !isNativeBuiltin(i.Callee) && !isNativeBuiltinHelper(i.Callee) {
						if _, exists := prog.Functions[i.Callee]; !exists {
							// Fluent method calls on dynamic/untyped receivers (e.g. $table->id() in Schema migrations)
							b.usesExtendedStdlib = true
						}
					}
				case *ir.TryCatchInst:
					scan(i.TryBlocks)
					scan(i.CatchBlocks)
				}
			}
		}
	}
	names := make([]string, 0, len(prog.Functions))
	for name := range prog.Functions {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		scan(prog.Functions[name].Blocks)
	}
	if len(gaps) == 0 {
		return nil
	}
	sort.Strings(gaps)
	return fmt.Errorf("%s\n\nConstructos sin implementación nativa (AOT implementation gap): %s", analyzer.FormatCapabilityError(gaps[0]), strings.Join(gaps, ", "))
}

// isNativeBuiltin reports builtins the backend emits as real machine code.
func isNativeBuiltin(id string) bool {
	switch id {
	case "strlen", "len", "count", "array_push", "append", "to_string", "strval", "is_not_null",
		"abs", "min", "max", "intval", "floatval", "boolval", "is_string", "__joss_value_kind", "array_pop", "array_key_exists", "time", "microtime", "array_fill",
		"__joss_local_utc_offset", "__joss_timezone_data", "__joss_string_byte_at", "__joss_byte_string",
		"file_get_contents", "__joss_file_get_bytes", "async", "await",
		"env", "request", "csrf_field", "html_escape", "view",
		"joss_map_len", "joss_map_key_at", "joss_map_val_at",
		"__joss_db_get_table", "__joss_db_set_table", "__joss_db_is_connected",
		"__joss_db_query", "__joss_db_execute",
		"__joss_storage_get", "__joss_storage_put", "__joss_storage_delete", "__joss_syscall",
		"__joss_bit_and", "__joss_bit_or", "__joss_bit_xor":
		return true
	}
	return false
}

// isNativeBuiltinHelper reports internal runtime helpers emitted directly as machine code.
func isNativeBuiltinHelper(name string) bool {
	switch name {
	case "Exception_constructor", "Exception_getMessage", "Exception_getCode":
		return true
	}
	return false
}

func isNativePrimitiveMethod(typeKind, methodName string) bool {
	tk := strings.ToLower(typeKind)
	switch {
	case strings.HasPrefix(tk, "array"):
		switch methodName {
		case "length", "count", "push", "pop":
			return true
		}
	case strings.HasPrefix(tk, "string"):
		switch methodName {
		case "length":
			return true
		}
	case strings.HasPrefix(tk, "map"):
		switch methodName {
		case "length", "count":
			return true
		}
	}
	return false
}

func isSupportedRuntimeCallee(name string) bool {
	switch name {
	case "Exception_constructor", "Exception_getMessage", "Exception_getCode":
		return true
	default:
		return false
	}
}

func (b *MachineCodeBuilder) internString(s string) uint32 {
	if off, ok := b.stringPool[s]; ok {
		return off
	}
	off := uint32(b.rodata.Len())
	b.rodata.WriteString(s)
	b.rodata.WriteByte(0)
	b.stringPool[s] = off
	return off
}

func (b *MachineCodeBuilder) AsmListing() string {
	return b.asmListing.String()
}

func (b *MachineCodeBuilder) defineLabel(name string) {
	b.invalidateRegCache()
	b.labels[name] = b.text.Len()
	b.asmListing.WriteString(fmt.Sprintf("%s: ; [offset 0x%04x]\n", name, b.text.Len()))
}

func (b *MachineCodeBuilder) emitCallHostBridge(target string) {
	if !b.isJITMode {
		panic("AOT compilation cannot call the JIT host bridge")
	}
	b.emitLeaRCXString(target)
	b.emitCallIAT(IATGetProcAddress + 1) // In JIT mode, slot 7 holds procHostBridgePtr in RAM
}

func (b *MachineCodeBuilder) emitCallHostBridgeWithArgs(layout *fnFrameLayout, target string, args []ir.Value) {
	if len(args) >= 3 {
		b.emitLoadValToRAX(layout, args[2])
		b.emitBytes(0x49, 0x89, 0xC1) // mov r9, rax
	}
	if len(args) >= 2 {
		b.emitLoadValToR8(layout, args[1])
	}
	if len(args) >= 1 {
		b.emitLoadValToRDX(layout, args[0])
	}
	b.emitCallHostBridge(target)
}

func (b *MachineCodeBuilder) applyRelocations(textBytes []byte, textRVA, rodataRVA, dataRVA uint32, iatRVAs []uint32) error {
	for _, r := range b.relocs {
		ripNext := int64(textRVA) + int64(r.patchOffset) + 4
		var targetRVA int64
		switch r.kind {
		case relocTextLabel:
			off, ok := b.labels[r.targetLabel]
			if !ok {
				return fmt.Errorf("símbolo nativo no resuelto: %s", r.targetLabel)
			}
			targetRVA = int64(textRVA) + int64(off)
		case relocROData:
			targetRVA = int64(rodataRVA) + int64(r.targetOff)
		case relocData:
			targetRVA = int64(dataRVA) + int64(r.targetOff)
		case relocIAT:
			if int(r.iatSlot) >= len(iatRVAs) {
				return fmt.Errorf("slot IAT fuera de rango: %d", r.iatSlot)
			}
			targetRVA = int64(iatRVAs[r.iatSlot])
		case relocDynamicIAT:
			rva, ok := b.dynamicIATRVAs[r.dynamicIATKey]
			if !ok {
				return fmt.Errorf("símbolo IAT dinámico no resuelto: %s", r.dynamicIATKey)
			}
			targetRVA = int64(rva)
		}
		disp := int32(targetRVA - ripNext)
		binary.LittleEndian.PutUint32(textBytes[r.patchOffset:r.patchOffset+4], uint32(disp))
	}
	return nil
}

// emitEntrypointAndRuntime emits _start and all Native Joss Runtime routines in x86_64 machine code.
// emitUnboxRCXIfBoxed unboxes a JossBoxedValue* in rcx in-place (leaf-safe: only uses r10/r11).
func (b *MachineCodeBuilder) emitUnboxRCXMapArr(nullLabel, doneLabel string) {
	b.emitBytes(0x49, 0x89, 0xCB)                         // mov r11, rcx
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30)                   // shr r11, 48
	b.emitJneLabel(nullLabel)                             // non-canonical pointer
	b.emitBytes(0x4C, 0x8B, 0x11)                         // mov r10, [rcx]
	b.emitBytes(0x4D, 0x89, 0xD3)                         // mov r11, r10
	b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
	b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
	b.emitJneLabel(doneLabel)
	b.emitBytes(0x48, 0x8B, 0x49, 0x08)                   // mov rcx, [rcx + 8]
	b.emitBytes(0x48, 0x85, 0xC9)                         // test rcx, rcx
	b.emitJeLabel(nullLabel)                              // boxed null
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(nullLabel)                              // boxed scalar
	b.emitBytes(0x49, 0x89, 0xCB)                         // mov r11, rcx
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30)                   // shr r11, 48
	b.emitJneLabel(nullLabel)                             // non-canonical unboxed pointer
	b.defineLabel(doneLabel)
}

func (b *MachineCodeBuilder) emitEntrypointAndRuntime(hasUserMain bool) {
	// =========================================================================
	// 1. _start (Executable Entrypoint at offset 0 of .text)
	// =========================================================================
	b.defineLabel("_start")
	if b.target.OS != "windows" && b.programUsesAny("joss_process_run") {
		if b.isJITMode {
			b.emitBytes(0x48, 0x89, 0xFA) // mov rdx, rdi (JIT envp argument)
		} else if b.target.OS != "darwin" {
			b.emitBytes(0x48, 0x8B, 0x04, 0x24)     // mov rax, [rsp] (argc)
			b.emitBytes(0x48, 0x8D, 0x54, 0xC4, 16) // lea rdx, [rsp+rax*8+16] (envp)
		}
		// Darwin LC_MAIN enters with envp in the third argument.
		b.emitMovDataRDX(dataOffProcessEnv)
	}
	if b.isJITMode {
		// Save callee-saved registers to protect Go's runtime stack and registers
		b.emitBytes(0x55)                   // push rbp
		b.emitBytes(0x48, 0x89, 0xE5)       // mov rbp, rsp
		b.emitBytes(0x53)                   // push rbx
		b.emitBytes(0x56)                   // push rsi
		b.emitBytes(0x57)                   // push rdi
		b.emitBytes(0x41, 0x54)             // push r12
		b.emitBytes(0x41, 0x55)             // push r13
		b.emitBytes(0x41, 0x56)             // push r14
		b.emitBytes(0x41, 0x57)             // push r15
		b.emitBytes(0x48, 0x83, 0xE4, 0xF0) // and rsp, -16
		b.emitBytes(0x48, 0x83, 0xEC, 0x20) // sub rsp, 32
		b.emitCallLabel("__joss_os_init")
		b.emitJITAbortBoundary(".jit_entry_return")
		if b.prog != nil && b.prog.Functions["__joss_init_static_globals"] != nil {
			b.emitCallLabel("fn___joss_init_static_globals")
		}
		if hasUserMain {
			b.emitCallLabel("fn_main")
			b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax
		} else {
			b.emitBytes(0x31, 0xC9) // xor ecx, ecx
		}
		b.emitCallLabel("__joss_os_exit")
		b.emitBytes(0x48, 0x89, 0xC8) // mov rax, rcx (exit code in rax)
		b.defineLabel(".jit_entry_return")
		b.emitBytes(0x48, 0x8D, 0x65, 0xC8) // lea rsp, [rbp - 56] (point to saved r15)
		b.emitBytes(0x41, 0x5F)             // pop r15
		b.emitBytes(0x41, 0x5E)             // pop r14
		b.emitBytes(0x41, 0x5D)             // pop r13
		b.emitBytes(0x41, 0x5C)             // pop r12
		b.emitBytes(0x5F)                   // pop rdi
		b.emitBytes(0x5E)                   // pop rsi
		b.emitBytes(0x5B)                   // pop rbx
		b.emitBytes(0x5D)                   // pop rbp
		b.emitBytes(0xC3)                   // ret
	} else {
		b.emitBytes(0x55)                   // push rbp
		b.emitBytes(0x48, 0x89, 0xE5)       // mov rbp, rsp
		b.emitBytes(0x48, 0x83, 0xE4, 0xF0) // and rsp, -16
		b.emitBytes(0x48, 0x83, 0xEC, 0x20) // sub rsp, 32
		b.emitCallLabel("__joss_os_init")
		if b.prog != nil && b.prog.Functions["__joss_init_static_globals"] != nil {
			b.emitCallLabel("fn___joss_init_static_globals")
		}
		if hasUserMain {
			b.emitCallLabel("fn_main")
			b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax
		} else {
			b.emitBytes(0x31, 0xC9) // xor ecx, ecx
		}
		b.emitCallLabel("__joss_os_exit")
		b.emitBytes(0x0F, 0x0B) // ud2
	}

	// =========================================================================
	// 2. OS Abstraction Layer (__joss_os_init, __joss_os_write, __joss_os_alloc, __joss_os_exit)
	// =========================================================================
	b.defineLabel("__joss_os_init")
	b.emitNativePageSize()
	if b.usesAsync {
		b.emitThreadContextInit()
	}
	b.emitBytes(0x48, 0x89, 0xE2) // mov rdx, rsp
	b.emitMovDataRDX(dataOffStackBottom)
	b.emitBytes(0xBA, 0x00, 0x00, 0x10, 0x00) // mov edx, 1048576 (1 MiB)
	b.emitMovDataRDX(dataOffGCThreshold)
	if b.target.OS == "windows" {
		b.emitBytes(0x55)                   // push rbp
		b.emitBytes(0x48, 0x89, 0xE5)       // mov rbp, rsp
		b.emitBytes(0x48, 0x83, 0xEC, 0x20) // sub rsp, 32
		// GetStdHandle(-11) -> stdout
		b.emitBytes(0xB9, 0xF5, 0xFF, 0xFF, 0xFF) // mov ecx, -11
		b.emitCallIAT(IATGetStdHandle)
		b.emitMovDataRAX(dataOffStdout)
		// GetStdHandle(-12) -> stderr
		b.emitBytes(0xB9, 0xF4, 0xFF, 0xFF, 0xFF) // mov ecx, -12
		b.emitCallIAT(IATGetStdHandle)
		b.emitMovDataRAX(dataOffStderr)
		// GetProcessHeap() -> heap
		b.emitCallIAT(IATGetProcessHeap)
		b.emitMovDataRAX(dataOffHeap)
		// LoadLibraryA("KERNEL32.dll") -> hKernel32
		b.emitLeaRCXString("KERNEL32.dll")
		b.emitCallIAT(IATLoadLibraryA)
		b.emitMovDataRAX(dataOffKernel32)
		// Resolve CreateFileA, GetFileSize, ReadFile, CloseHandle, CreateThread, WaitForSingleObject
		b.emitMovRCXData(dataOffKernel32)
		b.emitLeaRDXString("CreateFileA")
		b.emitCallIAT(IATGetProcAddress)
		b.emitMovDataRAX(dataOffCreateFileA)

		b.emitMovRCXData(dataOffKernel32)
		b.emitLeaRDXString("GetFileSize")
		b.emitCallIAT(IATGetProcAddress)
		b.emitMovDataRAX(dataOffGetFileSize)

		b.emitMovRCXData(dataOffKernel32)
		b.emitLeaRDXString("ReadFile")
		b.emitCallIAT(IATGetProcAddress)
		b.emitMovDataRAX(dataOffReadFile)

		b.emitMovRCXData(dataOffKernel32)
		b.emitLeaRDXString("CloseHandle")
		b.emitCallIAT(IATGetProcAddress)
		b.emitMovDataRAX(dataOffCloseHandle)

		b.emitMovRCXData(dataOffKernel32)
		b.emitLeaRDXString("CreateThread")
		b.emitCallIAT(IATGetProcAddress)
		b.emitMovDataRAX(dataOffCreateThread)

		b.emitMovRCXData(dataOffKernel32)
		b.emitLeaRDXString("WaitForSingleObject")
		b.emitCallIAT(IATGetProcAddress)
		b.emitMovDataRAX(dataOffWaitSingleObject)

		b.emitMovRCXData(dataOffKernel32)
		b.emitLeaRDXString("GetEnvironmentVariableA")
		b.emitCallIAT(IATGetProcAddress)
		b.emitMovDataRAX(dataOffGetEnvVar)

		b.emitMovRCXData(dataOffKernel32)
		b.emitLeaRDXString("HeapFree")
		b.emitCallIAT(IATGetProcAddress)
		b.emitMovDataRAX(dataOffHeapFree)

		b.emitMovRCXData(dataOffKernel32)
		b.emitLeaRDXString("K32GetProcessMemoryInfo")
		b.emitCallIAT(IATGetProcAddress)
		b.emitMovDataRAX(dataOffK32GetProcMem)

		// Initialize Winsock (ws2_32.dll) if needed
		if b.usesExtendedStdlib {
			b.emitLeaRCXString("WS2_32.dll")
			b.emitCallIAT(IATLoadLibraryA)
			b.emitMovDataRAX(dataOffWs2_32)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".os_init_ws2_done")

			b.emitMovRCXData(dataOffWs2_32)
			b.emitLeaRDXString("WSAStartup")
			b.emitCallIAT(IATGetProcAddress)
			b.emitMovDataRAX(dataOffWSAStartup)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".os_init_ws2_done")

			b.emitBytes(0xB9, 0x00, 0x02, 0x00, 0x00) // mov ecx, 512
			b.emitCallLabel("__joss_os_alloc")
			b.emitBytes(0x48, 0x89, 0xC2)             // mov rdx, rax (wsaData)
			b.emitBytes(0xB9, 0x02, 0x02, 0x00, 0x00) // mov ecx, 0x0202
			b.emitMovRAXData(dataOffWSAStartup)
			b.emitBytes(0xFF, 0xD0) // call WSAStartup

			sockProcs := []struct {
				name string
				off  uint32
			}{
				{"socket", dataOffSocket},
				{"setsockopt", dataOffSetsockopt},
				{"bind", dataOffBind},
				{"listen", dataOffListen},
				{"accept", dataOffAccept},
				{"recv", dataOffRecv},
				{"send", dataOffSend},
				{"closesocket", dataOffClosesocket},
			}
			for _, sp := range sockProcs {
				b.emitMovRCXData(dataOffWs2_32)
				b.emitLeaRDXString(sp.name)
				b.emitCallIAT(IATGetProcAddress)
				b.emitMovDataRAX(sp.off)
			}
			b.defineLabel(".os_init_ws2_done")
		}

		b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3) // mov rsp, rbp; pop rbp; ret
	} else {
		b.emitBytes(0xC3) // ret
	}

	// __joss_os_write(rcx = fd_kind (0=stdout, 1=stderr), rdx = bufPtr, r8 = length)
	b.defineLabel("__joss_os_write")
	if b.target.OS == "windows" {
		b.emitBytes(0x55)                   // push rbp
		b.emitBytes(0x48, 0x89, 0xE5)       // mov rbp, rsp
		b.emitBytes(0x48, 0x83, 0xEC, 0x30) // sub rsp, 48
		b.emitBytes(0x48, 0x85, 0xC9)       // test rcx, rcx
		b.emitJneLabel(".os_write_stderr")
		b.emitMovRCXData(dataOffStdout)
		b.emitJmpLabel(".os_write_do")
		b.defineLabel(".os_write_stderr")
		b.emitMovRCXData(dataOffStderr)
		b.defineLabel(".os_write_do")
		b.emitBytes(0x4C, 0x8D, 0x4D, 0xF8)                               // lea r9, [rbp - 8] (&bytesWritten)
		b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x20, 0x00, 0x00, 0x00, 0x00) // mov qword ptr [rsp + 32], 0
		b.emitCallIAT(IATWriteFile)
		b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3) // mov rsp, rbp; pop rbp; ret
	} else {
		// Linux / Darwin x86_64: sys_write(fd = rcx+1, buf = rdx, count = r8)
		b.emitBytes(0x56, 0x57)             // push rsi; push rdi
		b.emitBytes(0x48, 0x8D, 0x79, 0x01) // lea rdi, [rcx + 1]
		b.emitBytes(0x48, 0x89, 0xD6)       // mov rsi, rdx
		b.emitBytes(0x4C, 0x89, 0xC2)       // mov rdx, r8
		if b.target.OS == "darwin" {
			b.emitBytes(0xB8, 0x04, 0x00, 0x00, 0x02) // mov eax, 0x2000004 (Darwin sys_write)
		} else {
			b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00) // mov eax, 1 (Linux sys_write)
		}
		b.emitBytes(0x0F, 0x05)       // syscall
		b.emitBytes(0x5F, 0x5E, 0xC3) // pop rdi; pop rsi; ret
	}

	// __joss_os_alloc_pages(rcx = size) -> rax = zeroed page-aligned pointer
	b.defineLabel("__joss_os_alloc_pages")
	if b.target.OS == "windows" {
		b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20) // push rbp; mov rbp, rsp; sub rsp, 32
		b.emitBytes(0x49, 0x89, 0xC8)                               // mov r8, rcx (dwBytes)
		b.emitBytes(0xBA, 0x08, 0x00, 0x00, 0x00)                   // mov edx, 8 (HEAP_ZERO_MEMORY)
		b.emitMovRCXData(dataOffHeap)
		b.emitCallIAT(IATHeapAlloc)
		b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3) // mov rsp, rbp; pop rbp; ret
	} else {
		b.emitBytes(0x56, 0x57)                   // push rsi; push rdi
		b.emitBytes(0x48, 0x89, 0xCE)             // mov rsi, rcx (len)
		b.emitBytes(0x31, 0xFF)                   // xor edi, edi (addr = NULL)
		b.emitBytes(0xBA, 0x03, 0x00, 0x00, 0x00) // mov edx, 3 (PROT_READ|PROT_WRITE)
		if b.target.OS == "darwin" {
			b.emitBytes(0x41, 0xBA, 0x02, 0x10, 0x00, 0x00)       // mov r10d, 0x1002
			b.emitBytes(0x49, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF) // mov r8, -1
			b.emitBytes(0x45, 0x31, 0xC9)                         // xor r9d, r9d
			b.emitBytes(0xB8, 0xC5, 0x00, 0x00, 0x02)             // mov eax, 0x20000C5
		} else {
			b.emitBytes(0x41, 0xBA, 0x22, 0x00, 0x00, 0x00)       // mov r10d, 0x22
			b.emitBytes(0x49, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF) // mov r8, -1
			b.emitBytes(0x45, 0x31, 0xC9)                         // xor r9d, r9d
			b.emitBytes(0xB8, 0x09, 0x00, 0x00, 0x00)             // mov eax, 9 (sys_mmap)
		}
		b.emitBytes(0x0F, 0x05) // syscall
		if b.target.OS == "darwin" {
			b.emitJaeLabel(".os_alloc_pages_done") // Darwin reports errors in carry
		} else {
			b.emitBytes(0x48, 0x85, 0xC0)          // test rax, rax
			b.emitJgeLabel(".os_alloc_pages_done") // Linux returns a negative errno
		}
		b.emitBytes(0x31, 0xC0) // xor eax, eax
		b.defineLabel(".os_alloc_pages_done")
		b.emitBytes(0x5F, 0x5E, 0xC3) // pop rdi; pop rsi; ret
	}

	// __joss_os_free_pages(rcx = ptr, rdx = size) -> rax = success
	b.defineLabel("__joss_os_free_pages")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".os_free_pages_invalid")
	if b.target.OS == "windows" {
		b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20) // push rbp; mov rbp, rsp; sub rsp, 32
		b.emitBytes(0x49, 0x89, 0xC8)                               // mov r8, rcx (lpMem)
		b.emitBytes(0x31, 0xD2)                                     // xor edx, edx (dwFlags = 0)
		b.emitMovRCXData(dataOffHeap)
		b.emitMovRAXData(dataOffHeapFree)
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJeLabel(".os_free_win_done")
		b.emitBytes(0xFF, 0xD0) // call rax
		b.defineLabel(".os_free_win_done")
		b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)
	} else {
		b.emitBytes(0x48, 0x85, 0xD2) // test rdx, rdx
		b.emitJeLabel(".os_free_pages_invalid")
		b.emitBytes(0x56, 0x57)       // push rsi; push rdi
		b.emitBytes(0x48, 0x89, 0xCF) // mov rdi, rcx
		b.emitBytes(0x48, 0x89, 0xD6) // mov rsi, rdx
		if b.target.OS == "darwin" {
			b.emitBytes(0xB8, 0x49, 0x00, 0x00, 0x02) // mov eax, 0x2000049 (sys_munmap)
		} else {
			b.emitBytes(0xB8, 0x0B, 0x00, 0x00, 0x00) // mov eax, 11 (sys_munmap)
		}
		b.emitBytes(0x0F, 0x05) // syscall
		if b.target.OS == "darwin" {
			b.emitBytes(0x0F, 0x93, 0xC0) // setnc al
		} else {
			b.emitBytes(0x48, 0x85, 0xC0, 0x0F, 0x94, 0xC0) // test rax, rax; setz al
		}
		b.emitBytes(0x0F, 0xB6, 0xC0) // movzx eax, al
		b.emitBytes(0x5F, 0x5E)       // pop rdi; pop rsi
	}
	b.emitBytes(0xC3)
	b.defineLabel(".os_free_pages_invalid")
	b.emitBytes(0x31, 0xC0, 0xC3) // xor eax, eax; ret

	// __joss_os_alloc(rcx = size) -> rax = zeroed memory pointer
	b.defineLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0x83, 0xF9, 0x10) // cmp rcx, 16
	b.emitJgeLabel(".os_alloc_align")
	b.emitBytes(0x48, 0xC7, 0xC1, 0x10, 0x00, 0x00, 0x00) // mov rcx, 16
	b.defineLabel(".os_alloc_align")
	b.emitBytes(0x48, 0x83, 0xC1, 0x07) // add rcx, 7
	b.emitBytes(0x48, 0x83, 0xE1, 0xF8) // and rcx, -8
	// Fast bump-pointer arena path for allocations <= 65536 bytes
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x01, 0x00) // cmp rcx, 65536
	b.emitJgLabel(".os_alloc_direct")
	if b.usesAsync {
		b.emitThreadDataAddress(8, dataOffArenaCur)
		b.emitBytes(0x49, 0x8B, 0) // mov rax,[r8]
	} else {
		b.emitMovRAXData(dataOffArenaCur)
	}
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".os_alloc_refill")
	b.emitBytes(0x48, 0x8D, 0x14, 0x08) // lea rdx, [rax + rcx]
	if b.usesAsync {
		b.emitBytes(0x49, 0x3B, 0x50, byte(dataOffArenaEnd-dataOffArenaCur)) // cmp rdx,[r8+arenaEnd]
		b.emitJaLabel(".os_alloc_refill")
		b.emitBytes(0x49, 0x89, 0x10) // mov [r8],rdx
	} else {
		b.emitBytes(0x4C, 0x8B, 0x05) // mov r8, [rip + dataOffArenaEnd]
		patchArenaEnd := b.text.Len()
		b.emitU32(0)
		b.relocs = append(b.relocs, machineReloc{kind: relocData, patchOffset: patchArenaEnd, targetOff: dataOffArenaEnd})
		b.emitBytes(0x4C, 0x39, 0xC2) // cmp rdx, r8
		b.emitJaLabel(".os_alloc_refill")
		b.emitMovDataRDX(dataOffArenaCur)
	}
	b.emitBytes(0xC3) // ret (fast path)

	b.defineLabel(".os_alloc_refill")
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55) // push rbx; push r12; push r13
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)       // sub rsp, 32
	b.emitBytes(0x48, 0x89, 0xCB)             // mov rbx, rcx (save aligned size)
	b.emitMovRAXData(dataOffActiveArena)
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJneLabel(".refill_have_arena")
	b.emitBytes(0x48, 0x89, 0xD9) // mov rcx, rbx
	b.emitCallLabel("__joss_gc_alloc")
	b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0xC3)
	b.defineLabel(".refill_have_arena")
	b.emitBytes(0x49, 0x89, 0xC4)             // mov r12, rax (arena)
	b.emitBytes(0x49, 0x8B, 0x4C, 0x24, 0x08) // mov rcx, [r12 + 8] (curChunk)
	b.emitBytes(0x48, 0x85, 0xC9)             // test rcx, rcx
	b.emitJeLabel(".refill_no_prev")
	b.emitMovRAXData(dataOffArenaCur)
	b.emitBytes(0x48, 0x89, 0x41, 0x10)                   // mov [rcx + 16], rax
	b.emitBytes(0x48, 0x29, 0xC8, 0x48, 0x83, 0xE8, 0x20) // used = cur - chunk - header
	b.emitBytes(0x49, 0x01, 0x44, 0x24, 0x10)             // arena.usedOutsideCurrent += used
	b.defineLabel(".refill_no_prev")
	// Start with one page and grow to fit the allocation. Larger requests
	// already take the dedicated-chunk path.
	b.emitBytes(0x48, 0x8D, 0x4B, nativeArenaChunkHeaderBytes+nativeGCHeaderBytes) // lea rcx, [rbx + headers]
	b.emitRoundUpToNativePage()
	b.emitBytes(0x49, 0x89, 0xCD)             // mov r13, rcx
	b.emitBytes(0x49, 0x8B, 0x44, 0x24, 0x08) // rax = previous bump chunk
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".refill_size_ready")
	b.emitBytes(0x48, 0x8B, 0x40, 0x18, 0x48, 0x01, 0xC0) // candidate = previous size * 2
	b.emitBytes(0xBA, 0, 0, 1, 0)                         // maximum growth on the small allocation path
	b.emitBytes(0x48, 0x39, 0xD0, 0x48, 0x0F, 0x47, 0xC2) // min(candidate, 65536)
	b.emitBytes(0x49, 0x39, 0xC5, 0x4C, 0x0F, 0x42, 0xE8) // max(required, candidate)
	b.defineLabel(".refill_size_ready")
	b.emitBytes(0x4C, 0x89, 0xE9) // rcx = mapping size
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitBytes(0x48, 0x83, 0xC0, nativeGCHeaderBytes) // skip the managed header
	b.emitBytes(0x49, 0x8B, 0x0C, 0x24)                // mov rcx, [r12 + 0] (headChunk)
	b.emitBytes(0x48, 0x89, 0x08)                      // mov [rax + 0], rcx
	b.emitBytes(0x4A, 0x8D, 0x54, 0x28, 0xE8)          // lea rdx, [rax+r13-24]
	b.emitBytes(0x48, 0x89, 0x50, 0x08)                // mov [rax + 8], rdx
	b.emitBytes(0x4C, 0x89, 0x68, 0x18)                // mov [rax + 24], r13
	b.emitBytes(0x4C, 0x8D, 0x6C, 0x18, 0x20)          // lea r13, [rax + rbx + 32]
	b.emitBytes(0x4C, 0x89, 0x68, 0x10)                // mov [rax + 16], r13
	b.emitBytes(0x49, 0x89, 0x04, 0x24)                // mov [r12 + 0], rax
	b.emitBytes(0x49, 0x89, 0x44, 0x24, 0x08)          // mov [r12 + 8], rax
	b.emitBytes(0x49, 0xFF, 0x44, 0x24, 0x18)          // inc qword ptr [r12 + 24]
	b.emitBytes(0x4C, 0x89, 0xEA)                      // mov rdx, r13
	b.emitMovDataRDX(dataOffArenaCur)
	b.emitBytes(0x48, 0x8B, 0x50, 0x08) // mov rdx, [rax + 8] (end)
	b.emitMovDataRDX(dataOffArenaEnd)
	b.emitBytes(0x48, 0x83, 0xC0, 0x20) // add rax, 32
	b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0xC3)

	b.defineLabel(".os_alloc_direct")
	b.emitBytes(0x53, 0x41, 0x54)       // push rbx; push r12
	b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
	b.emitBytes(0x48, 0x89, 0xCB)       // mov rbx, rcx
	b.emitMovRAXData(dataOffActiveArena)
	b.emitBytes(0x49, 0x89, 0xC4) // mov r12, rax
	b.emitBytes(0x4D, 0x85, 0xE4) // test r12, r12
	b.emitJeLabel(".os_alloc_direct_global")
	b.emitBytes(0x48, 0x8D, 0x4B, nativeArenaChunkHeaderBytes+nativeGCHeaderBytes) // lea rcx, [rbx + headers]
	b.emitRoundUpToNativePage()
	b.emitBytes(0x48, 0x89, 0xCB) // mov rbx, rcx (totalAlloc)
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitBytes(0x48, 0x83, 0xC0, nativeGCHeaderBytes) // skip the managed header
	b.emitBytes(0x49, 0x8B, 0x0C, 0x24)                // mov rcx, [r12 + 0]
	b.emitBytes(0x48, 0x89, 0x08)                      // mov [rax + 0], rcx
	b.emitBytes(0x48, 0x8D, 0x54, 0x18, 0xE8)          // lea rdx, [rax+rbx-24]
	b.emitBytes(0x48, 0x89, 0x50, 0x08)                // mov [rax + 8], rdx
	b.emitBytes(0x48, 0x89, 0x50, 0x10)                // mov [rax + 16], rdx
	b.emitBytes(0x48, 0x89, 0x58, 0x18)                // mov [rax + 24], rbx
	b.emitBytes(0x49, 0x89, 0x04, 0x24)                // mov [r12 + 0], rax
	b.emitBytes(0x49, 0xFF, 0x44, 0x24, 0x18)          // inc qword ptr [r12 + 24]
	b.emitBytes(0x48, 0x8D, 0x53, 0xC8)                // lea rdx, [rbx - 56] (dedicated payload capacity)
	b.emitBytes(0x49, 0x01, 0x54, 0x24, 0x10)          // arena.usedOutsideCurrent += capacity
	b.emitBytes(0x48, 0x83, 0xC0, 0x20)                // add rax, 32
	b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x41, 0x5C, 0x5B, 0xC3)
	b.defineLabel(".os_alloc_direct_global")
	b.emitBytes(0x48, 0x89, 0xD9) // mov rcx, rbx
	b.emitCallLabel("__joss_gc_alloc")
	b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x41, 0x5C, 0x5B, 0xC3)

	// __joss_os_exit(rcx = exitCode)
	b.defineLabel("__joss_os_exit")
	if b.isJITMode {
		b.emitBytes(0x48, 0x89, 0xC8) // mov rax, rcx (return exitCode in rax)
		b.emitBytes(0xC3)             // ret
	} else if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
		b.emitCallIAT(IATExitProcess)
		b.emitBytes(0x0F, 0x0B)
	} else {
		b.emitBytes(0x48, 0x89, 0xCF) // mov rdi, rcx
		if b.target.OS == "darwin" {
			b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x02) // mov eax, 0x2000001 (Darwin sys_exit)
		} else {
			b.emitBytes(0xB8, 0xE7, 0x00, 0x00, 0x00) // mov eax, 231 (Linux exit_group)
		}
		b.emitBytes(0x0F, 0x05) // syscall
		b.emitBytes(0x0F, 0x0B)
	}

	b.emitNativeMemoryHelpers()

	// =========================================================================
	// 3. String Helpers (__joss_rt_strlen, __joss_rt_strcmp, joss_str_concat)
	// =========================================================================
	// __joss_rt_strlen(rcx = str) -> rax = length
	b.defineLabel("__joss_rt_strlen")
	b.emitBytes(0x31, 0xC0)                               // xor eax, eax
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".strlen_done")
	b.emitBytes(0x4C, 0x8B, 0x11) // mov r10, [rcx]
	b.emitBytes(0x49, 0xBB)       // movabs r11, JOSS_TAG_BYTES
	b.emitU64(0x8192A3B400000008)
	b.emitBytes(0x4D, 0x39, 0xDA) // cmp r10, r11
	b.emitJneLabel(".strlen_loop")
	b.emitBytes(0x48, 0x8B, 0x41, 0x10, 0xC3) // mov rax, [rcx+16]; ret
	b.defineLabel(".strlen_loop")
	b.emitBytes(0x80, 0x3C, 0x01, 0x00) // cmp byte ptr [rcx + rax], 0
	b.emitJeLabel(".strlen_done")
	b.emitBytes(0x48, 0xFF, 0xC0) // inc rax
	b.emitJmpLabel(".strlen_loop")
	b.defineLabel(".strlen_done")
	b.emitBytes(0xC3) // ret

	// __joss_rt_strcmp(rcx = a, rdx = b) -> rax = 0 if equal, 1 if different
	b.defineLabel("__joss_rt_strcmp")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJgeLabel(".strcmp_a_ok")
	b.emitLeaRCXString("")
	b.defineLabel(".strcmp_a_ok")
	b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x01, 0x00) // cmp rdx, 0x10000
	b.emitJgeLabel(".strcmp_b_ok")
	b.emitLeaRDXString("")
	b.defineLabel(".strcmp_b_ok")
	b.defineLabel(".strcmp_loop")
	b.emitBytes(0x8A, 0x01)       // mov al, [rcx]
	b.emitBytes(0x44, 0x8A, 0x02) // mov r8b, [rdx]
	b.emitBytes(0x44, 0x38, 0xC0) // cmp al, r8b
	b.emitJneLabel(".strcmp_diff")
	b.emitBytes(0x84, 0xC0) // test al, al
	b.emitJeLabel(".strcmp_eq")
	b.emitBytes(0x48, 0xFF, 0xC1) // inc rcx
	b.emitBytes(0x48, 0xFF, 0xC2) // inc rdx
	b.emitJmpLabel(".strcmp_loop")
	b.defineLabel(".strcmp_eq")
	b.emitBytes(0x31, 0xC0, 0xC3) // xor eax, eax; ret
	b.defineLabel(".strcmp_diff")
	b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00, 0xC3) // mov eax, 1; ret

	// __joss_memeq(rcx = a, rdx = b, r8 = len) -> rax = 1 if equal, 0 if different
	b.defineLabel("__joss_memeq")
	if b.target.OS != "windows" {
		b.emitBytes(0x49, 0x89, 0xD0) // mov r8, rdx (arg3)
		b.emitBytes(0x48, 0x89, 0xF2) // mov rdx, rsi (arg2)
		b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi (arg1)
	}
	b.defineLabel(".memeq_loop")
	b.emitBytes(0x4D, 0x85, 0xC0) // test r8, r8
	b.emitJeLabel(".memeq_eq")
	b.emitBytes(0x8A, 0x01)       // mov al, [rcx]
	b.emitBytes(0x44, 0x8A, 0x0A) // mov r9b, [rdx]
	b.emitBytes(0x44, 0x38, 0xC8) // cmp al, r9b
	b.emitJneLabel(".memeq_ne")
	b.emitBytes(0x48, 0xFF, 0xC1) // inc rcx
	b.emitBytes(0x48, 0xFF, 0xC2) // inc rdx
	b.emitBytes(0x49, 0xFF, 0xC8) // dec r8
	b.emitJmpLabel(".memeq_loop")
	b.defineLabel(".memeq_eq")
	b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00, 0xC3) // mov eax, 1; ret
	b.defineLabel(".memeq_ne")
	b.emitBytes(0x31, 0xC0, 0xC3) // xor eax, eax; ret
	b.emitTruthyAndPrintHelpers()
}

func (b *MachineCodeBuilder) emitStringOpsHelpers() {
	// joss_str_concat(rcx = a, rdx = b) -> rax = newStr
	b.defineLabel("joss_str_concat")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)                         // sub rsp, 32
	b.emitBytes(0x49, 0x89, 0xCC)                               // mov r12, rcx (a)
	b.emitBytes(0x49, 0x89, 0xD5)                               // mov r13, rdx (b)
	b.emitBytes(0x48, 0xC7, 0x04, 0x24, 0x00, 0x00, 0x00, 0x00) // binary flag = 0
	b.emitBytes(0x49, 0x81, 0xFC, 0x00, 0x00, 0x40, 0x00)       // cmp r12, 0x400000
	b.emitJlLabel(".concat_a_text")
	b.emitBytes(0x4D, 0x89, 0xE3)       // mov r11, r12
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".concat_a_text")
	b.emitBytes(0x49, 0x8B, 0x04, 0x24) // mov rax, [r12]
	b.emitBytes(0x49, 0xBB)
	b.emitU64(0x8192A3B400000008)
	b.emitBytes(0x4C, 0x39, 0xD8)
	b.emitJneLabel(".concat_a_text")
	b.emitBytes(0x48, 0xC7, 0x04, 0x24, 0x01, 0x00, 0x00, 0x00) // binary flag = 1
	b.emitBytes(0x4D, 0x8B, 0x74, 0x24, 0x10)                   // r14 = [r12+16]
	b.emitBytes(0x4D, 0x8B, 0x64, 0x24, 0x08)                   // r12 = [r12+8]
	b.emitJmpLabel(".concat_a_ready")
	b.defineLabel(".concat_a_text")
	b.emitCallLabel("__joss_rt_strlen")
	b.emitBytes(0x49, 0x89, 0xC6) // mov r14, rax
	b.defineLabel(".concat_a_ready")
	b.emitBytes(0x49, 0x81, 0xFD, 0x00, 0x00, 0x40, 0x00) // cmp r13, 0x400000
	b.emitJlLabel(".concat_b_text")
	b.emitBytes(0x4D, 0x89, 0xEB)       // mov r11, r13
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".concat_b_text")
	b.emitBytes(0x49, 0x8B, 0x45, 0x00) // mov rax, [r13]
	b.emitBytes(0x49, 0xBB)
	b.emitU64(0x8192A3B400000008)
	b.emitBytes(0x4C, 0x39, 0xD8)
	b.emitJneLabel(".concat_b_text")
	b.emitBytes(0x48, 0xC7, 0x04, 0x24, 0x01, 0x00, 0x00, 0x00)
	b.emitBytes(0x4D, 0x8B, 0x7D, 0x10) // r15 = [r13+16]
	b.emitBytes(0x4D, 0x8B, 0x6D, 0x08) // r13 = [r13+8]
	b.emitJmpLabel(".concat_b_ready")
	b.defineLabel(".concat_b_text")
	b.emitBytes(0x4C, 0x89, 0xE9) // mov rcx, r13
	b.emitCallLabel("__joss_rt_strlen")
	b.emitBytes(0x49, 0x89, 0xC7) // mov r15, rax
	b.defineLabel(".concat_b_ready")
	b.emitBytes(0x4C, 0x89, 0xF1)             // mov rcx, r14
	b.emitBytes(0x4C, 0x01, 0xF9)             // add rcx, r15
	b.emitBytes(0x48, 0xFF, 0xC1)             // inc rcx
	b.emitBytes(0x48, 0x83, 0x3C, 0x24, 0x00) // cmp qword [rsp], 0
	b.emitJeLabel(".concat_alloc")
	b.emitBytes(0x48, 0x83, 0xC1, 0x18) // add rcx, 24
	b.defineLabel(".concat_alloc")
	b.emitCallLabel("__joss_os_alloc")        // rax = dst
	b.emitBytes(0x48, 0x89, 0x44, 0x24, 0x08) // save return pointer
	b.emitBytes(0x49, 0x89, 0xC0)             // mov r8, rax (cursor = dst)
	b.emitBytes(0x48, 0x83, 0x3C, 0x24, 0x00)
	b.emitJeLabel(".concat_header_done")
	b.emitBytes(0x49, 0xBB)
	b.emitU64(0x8192A3B400000008)
	b.emitBytes(0x4C, 0x89, 0x18)                   // [rax] = tag
	b.emitBytes(0x4C, 0x8D, 0x40, 0x18)             // r8 = rax+24
	b.emitBytes(0x4C, 0x89, 0x40, 0x08)             // [rax+8] = payload
	b.emitBytes(0x4C, 0x89, 0xF1, 0x4C, 0x01, 0xF9) // rcx = lenA+lenB
	b.emitBytes(0x48, 0x89, 0x48, 0x10)             // [rax+16] = total len
	b.defineLabel(".concat_header_done")
	b.emitBytes(0x4D, 0x89, 0xE1) // mov r9, r12 (src = a)
	b.emitBytes(0x4C, 0x89, 0xF1) // mov rcx, r14 (count = lenA)
	b.defineLabel(".concat_cp_a")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".concat_cp_a_end")
	b.emitBytes(0x41, 0x8A, 0x11) // mov dl, [r9]
	b.emitBytes(0x41, 0x88, 0x10) // mov [r8], dl
	b.emitBytes(0x49, 0xFF, 0xC1) // inc r9
	b.emitBytes(0x49, 0xFF, 0xC0) // inc r8
	b.emitBytes(0x48, 0xFF, 0xC9) // dec rcx
	b.emitJmpLabel(".concat_cp_a")
	b.defineLabel(".concat_cp_a_end")
	b.emitBytes(0x4D, 0x89, 0xE9) // mov r9, r13 (src = b)
	b.emitBytes(0x4C, 0x89, 0xF9) // mov rcx, r15 (count = lenB)
	b.defineLabel(".concat_cp_b")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".concat_cp_b_end")
	b.emitBytes(0x41, 0x8A, 0x11) // mov dl, [r9]
	b.emitBytes(0x41, 0x88, 0x10) // mov [r8], dl
	b.emitBytes(0x49, 0xFF, 0xC1) // inc r9
	b.emitBytes(0x49, 0xFF, 0xC0) // inc r8
	b.emitBytes(0x48, 0xFF, 0xC9) // dec rcx
	b.emitJmpLabel(".concat_cp_b")
	b.defineLabel(".concat_cp_b_end")
	b.emitBytes(0x41, 0xC6, 0x00, 0x00)                         // mov byte ptr [r8], 0
	b.emitBytes(0x48, 0x8B, 0x44, 0x24, 0x08)                   // rax = return pointer
	b.emitBytes(0x48, 0x83, 0xC4, 0x20)                         // add rsp, 32
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C) // pop r15..r12
	b.emitBytes(0x5D, 0xC3)                                     // pop rbp; ret

	// joss_str_concat_i64(rcx = strA, rdx = intB) -> rax = newStr
	b.defineLabel("joss_str_concat_i64")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x56, 0x57)       // push rbx; push rsi; push rdi
	b.emitBytes(0x41, 0x54, 0x41, 0x55) // push r12; push r13
	b.emitBytes(0x48, 0x83, 0xEC, 0x48) // sub rsp, 72
	b.emitBytes(0x49, 0x89, 0xCC)       // mov r12, rcx (strA)
	b.emitBytes(0x49, 0x89, 0xD5)       // mov r13, rdx (intB)
	b.emitCallLabel("__joss_rt_strlen") // rax = lenA
	b.emitBytes(0x48, 0x89, 0xC3)       // mov rbx, rax (lenA)
	b.emitBytes(0x48, 0x8D, 0x48, 0x20) // lea rcx, [rax + 32]
	b.emitCallLabel("__joss_os_alloc")  // rax = dst
	b.emitBytes(0x48, 0x89, 0xC6)       // mov rsi, rax (origDst)
	b.emitBytes(0x48, 0x89, 0xC7)       // mov rdi, rax (cursor)
	// Copy lenA bytes from r12 to rdi
	b.emitBytes(0x4C, 0x89, 0xE2) // mov rdx, r12
	b.emitBytes(0x48, 0x89, 0xD9) // mov rcx, rbx
	b.defineLabel(".strcat_i64_cp_a")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".strcat_i64_cp_a_done")
	b.emitBytes(0x8A, 0x02)       // mov al, [rdx]
	b.emitBytes(0x88, 0x07)       // mov [rdi], al
	b.emitBytes(0x48, 0xFF, 0xC2) // inc rdx
	b.emitBytes(0x48, 0xFF, 0xC7) // inc rdi
	b.emitBytes(0x48, 0xFF, 0xC9) // dec rcx
	b.emitJmpLabel(".strcat_i64_cp_a")
	b.defineLabel(".strcat_i64_cp_a_done")
	// Format r13 (intB) into rdi
	b.emitBytes(0x4D, 0x85, 0xED) // test r13, r13
	b.emitJneLabel(".strcat_i64_nonzero")
	b.emitBytes(0xC6, 0x07, 0x30)       // mov byte ptr [rdi], '0'
	b.emitBytes(0xC6, 0x47, 0x01, 0x00) // mov byte ptr [rdi+1], 0
	b.emitJmpLabel(".strcat_i64_done")
	b.defineLabel(".strcat_i64_nonzero")
	b.emitBytes(0x4D, 0x85, 0xED) // test r13, r13
	b.emitJnsLabel(".strcat_i64_pos")
	b.emitBytes(0xC6, 0x07, 0x2D) // mov byte ptr [rdi], '-'
	b.emitBytes(0x48, 0xFF, 0xC7) // inc rdi
	b.emitBytes(0x49, 0xF7, 0xDD) // neg r13
	b.defineLabel(".strcat_i64_pos")
	b.emitBytes(0x4C, 0x8D, 0x4D, 0xD0) // lea r9, [rbp - 48]
	b.emitBytes(0x4C, 0x89, 0xE8)       // mov rax, r13
	b.defineLabel(".strcat_i64_digits")
	b.emitBytes(0x31, 0xD2)                               // xor edx, edx
	b.emitBytes(0x49, 0xC7, 0xC3, 0x0A, 0x00, 0x00, 0x00) // mov r11, 10
	b.emitBytes(0x49, 0xF7, 0xF3)                         // div r11
	b.emitBytes(0x80, 0xC2, 0x30)                         // add dl, '0'
	b.emitBytes(0x49, 0xFF, 0xC9)                         // dec r9
	b.emitBytes(0x41, 0x88, 0x11)                         // mov [r9], dl
	b.emitBytes(0x48, 0x85, 0xC0)                         // test rax, rax
	b.emitJneLabel(".strcat_i64_digits")
	b.emitBytes(0x4C, 0x8D, 0x45, 0xD0) // lea r8, [rbp - 48]
	b.defineLabel(".strcat_i64_copy_digits")
	b.emitBytes(0x4D, 0x39, 0xC1) // cmp r9, r8
	b.emitJgeLabel(".strcat_i64_term")
	b.emitBytes(0x41, 0x8A, 0x11) // mov dl, [r9]
	b.emitBytes(0x88, 0x17)       // mov [rdi], dl
	b.emitBytes(0x49, 0xFF, 0xC1) // inc r9
	b.emitBytes(0x48, 0xFF, 0xC7) // inc rdi
	b.emitJmpLabel(".strcat_i64_copy_digits")
	b.defineLabel(".strcat_i64_term")
	b.emitBytes(0xC6, 0x07, 0x00) // mov byte ptr [rdi], 0
	b.defineLabel(".strcat_i64_done")
	b.emitBytes(0x48, 0x89, 0xF0)                         // mov rax, rsi (origDst)
	b.emitBytes(0x48, 0x83, 0xC4, 0x48)                   // add rsp, 72
	b.emitBytes(0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E, 0x5B) // pop r13, r12, rdi, rsi, rbx
	b.emitBytes(0x5D, 0xC3)
}

func (b *MachineCodeBuilder) emitTruthyAndPrintHelpers() {
	b.emitConsolePrintHelpers()
}

func (b *MachineCodeBuilder) emitTruthinessHelpers() {
	// joss_is_truthy(rcx = val) -> rax = 1 (truthy) or 0 (falsy)
	b.defineLabel("joss_is_truthy")
	b.defineLabel("fn_is_truthy")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".truthy_false")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".truthy_true")
	b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".truthy_true")
	b.emitBytes(0x4C, 0x8B, 0x11)                         // mov r10, [rcx]
	b.emitBytes(0x4D, 0x89, 0xD3)                         // mov r11, r10
	b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
	b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
	b.emitJneLabel(".truthy_cstr")
	b.emitBytes(0x45, 0x85, 0xD2) // test r10d, r10d (tag == 0 -> JOSS_TAG_NULL)
	b.emitJeLabel(".truthy_false")
	b.emitBytes(0x48, 0x8B, 0x49, 0x08) // mov rcx, [rcx + 8] (unbox payload)
	if b.prog != nil && b.prog.Functions["__joss_decimal_truthy"] != nil {
		b.emitBytes(0x41, 0x83, 0xFA, nativeDecimalTag) // cmp r10d, decimal tag
		b.emitJeLabel("fn___joss_decimal_truthy")
	}
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".truthy_false")
	b.emitBytes(0x41, 0x83, 0xFA, 0x04) // cmp r10d, 4 (JOSS_TAG_STRING)
	b.emitJneLabel(".truthy_true")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".truthy_true")
	b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".truthy_true")
	b.defineLabel(".truthy_cstr")
	b.emitBytes(0x80, 0x39, 0x00) // cmp byte ptr [rcx], 0
	b.emitJeLabel(".truthy_false")
	b.defineLabel(".truthy_true")
	b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00, 0xC3) // mov eax, 1; ret
	b.defineLabel(".truthy_false")
	b.emitBytes(0x31, 0xC0, 0xC3) // xor eax, eax; ret

	// joss_is_empty(rcx = val) -> rax = 1 (empty/zero/null) or 0 (not empty)
	b.defineLabel("joss_is_empty")
	b.defineLabel("fn_is_empty")
	b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
	b.emitCallLabel("joss_is_truthy")
	b.emitBytes(0x83, 0xF0, 0x01)       // xor eax, 1
	b.emitBytes(0x48, 0x83, 0xC4, 0x28) // add rsp, 40
	b.emitBytes(0xC3)                   // ret

	if b.hasRelocTarget("joss_is_not_null", "fn_is_not_null") {
		// joss_is_not_null(rcx = val) -> rax = 0 (null) or 1 (not null)
		b.defineLabel("joss_is_not_null")
		b.defineLabel("fn_is_not_null")
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".not_null_false")
		b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
		b.emitJlLabel(".not_null_true")
		b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
		b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
		b.emitJneLabel(".not_null_true")
		b.emitBytes(0x4C, 0x8B, 0x11) // mov r10, [rcx]
		b.emitBytes(0x49, 0xBB)       // movabs r11, 0x8192A3B400000000
		b.emitU64(0x8192A3B400000000)
		b.emitBytes(0x4D, 0x39, 0xDA) // cmp r10, r11
		b.emitJeLabel(".not_null_false")
		b.defineLabel(".not_null_true")
		b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00, 0xC3) // mov eax, 1; ret
		b.defineLabel(".not_null_false")
		b.emitBytes(0x31, 0xC0, 0xC3) // xor eax, eax; ret
	}
}

func (b *MachineCodeBuilder) emitConsolePrintHelpers() {
	// =========================================================================
	// 4. Console I/O (joss_print_string, joss_print_i64, joss_print_bool, joss_panic)
	// =========================================================================
	// joss_print_string(rcx = strPtr)
	b.defineLabel("joss_print_string")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
	b.emitBytes(0x53)                   // push rbx
	b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40 (8+40 = 48, 16-byte aligned)
	b.emitBytes(0x48, 0x85, 0xC9)       // test rcx, rcx
	b.emitJneLabel(".print_str_nonnull")
	b.emitLeaRCXString("null")
	b.defineLabel(".print_str_nonnull")
	b.emitBytes(0x48, 0x89, 0xCB) // mov rbx, rcx
	b.emitCallLabel("__joss_rt_strlen")
	b.emitBytes(0x49, 0x89, 0xC0) // mov r8, rax (len)
	b.emitBytes(0x48, 0x89, 0xDA) // mov rdx, rbx (buf)
	b.emitBytes(0x31, 0xC9)       // xor ecx, ecx (stdout = 0)
	b.emitCallLabel("__joss_os_write")
	b.emitBytes(0x31, 0xC9) // xor ecx, ecx
	b.emitLeaRDXString("\n")
	b.emitBytes(0x49, 0xC7, 0xC0, 0x01, 0x00, 0x00, 0x00) // mov r8, 1
	b.emitCallLabel("__joss_os_write")
	b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x5B, 0x5D, 0xC3) // add rsp, 40; pop rbx; pop rbp; ret
	b.emitConsolePrintI64AndBool()
}

func (b *MachineCodeBuilder) emitConsoleErrorHelper() {
	// fn_Console_error(rcx = strPtr) -> writes line to stderr (fd_kind = 1)
	b.defineLabel("fn_Console_error")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
	b.emitBytes(0x53)                   // push rbx
	b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
	b.emitBytes(0x48, 0x85, 0xC9)       // test rcx, rcx
	b.emitJneLabel(".stderr_str_nonnull")
	b.emitLeaRCXString("null")
	b.defineLabel(".stderr_str_nonnull")
	b.emitBytes(0x48, 0x89, 0xCB) // mov rbx, rcx
	b.emitCallLabel("__joss_rt_strlen")
	b.emitBytes(0x49, 0x89, 0xC0)             // mov r8, rax (len)
	b.emitBytes(0x48, 0x89, 0xDA)             // mov rdx, rbx (buf)
	b.emitBytes(0xB9, 0x01, 0x00, 0x00, 0x00) // mov ecx, 1 (stderr)
	b.emitCallLabel("__joss_os_write")
	b.emitBytes(0xB9, 0x01, 0x00, 0x00, 0x00) // mov ecx, 1 (stderr)
	b.emitLeaRDXString("\n")
	b.emitBytes(0x49, 0xC7, 0xC0, 0x01, 0x00, 0x00, 0x00) // mov r8, 1
	b.emitCallLabel("__joss_os_write")
	b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x5B, 0x5D, 0xC3) // add rsp, 40; pop rbx; pop rbp; ret
}

func (b *MachineCodeBuilder) emitConsolePrintI64AndBool() {
	// joss_print_i64(rcx = val)
	b.defineLabel("joss_print_i64")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
	b.emitBytes(0x48, 0x83, 0xEC, 0x40) // sub rsp, 64
	b.emitBytes(0x4C, 0x8D, 0x4D, 0xFF) // lea r9, [rbp - 1]
	b.emitBytes(0x41, 0xC6, 0x01, 0x0A) // mov byte ptr [r9], 10 ('\n')
	b.emitBytes(0x48, 0x89, 0xC8)       // mov rax, rcx
	b.emitBytes(0x45, 0x31, 0xD2)       // xor r10d, r10d (is_neg = 0)
	b.emitBytes(0x48, 0x85, 0xC0)       // test rax, rax
	b.emitJnsLabel(".print_i64_pos")
	b.emitBytes(0x48, 0xF7, 0xD8)                   // neg rax
	b.emitBytes(0x41, 0xBA, 0x01, 0x00, 0x00, 0x00) // mov r10d, 1
	b.defineLabel(".print_i64_pos")
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJneLabel(".print_i64_loop")
	b.emitBytes(0x49, 0xFF, 0xC9)       // dec r9
	b.emitBytes(0x41, 0xC6, 0x01, 0x30) // mov byte ptr [r9], '0'
	b.emitJmpLabel(".print_i64_sign")
	b.defineLabel(".print_i64_loop")
	b.emitBytes(0x31, 0xD2)                               // xor edx, edx
	b.emitBytes(0x49, 0xC7, 0xC3, 0x0A, 0x00, 0x00, 0x00) // mov r11, 10
	b.emitBytes(0x49, 0xF7, 0xF3)                         // div r11
	b.emitBytes(0x80, 0xC2, 0x30)                         // add dl, '0'
	b.emitBytes(0x49, 0xFF, 0xC9)                         // dec r9
	b.emitBytes(0x41, 0x88, 0x11)                         // mov [r9], dl
	b.emitBytes(0x48, 0x85, 0xC0)                         // test rax, rax
	b.emitJneLabel(".print_i64_loop")
	b.defineLabel(".print_i64_sign")
	b.emitBytes(0x45, 0x85, 0xD2) // test r10d, r10d
	b.emitJeLabel(".print_i64_write")
	b.emitBytes(0x49, 0xFF, 0xC9)       // dec r9
	b.emitBytes(0x41, 0xC6, 0x01, 0x2D) // mov byte ptr [r9], '-'
	b.defineLabel(".print_i64_write")
	b.emitBytes(0x49, 0x89, 0xE8) // mov r8, rbp
	b.emitBytes(0x4D, 0x29, 0xC8) // sub r8, r9 (len = rbp - r9)
	b.emitBytes(0x4C, 0x89, 0xCA) // mov rdx, r9 (buf = r9)
	b.emitBytes(0x31, 0xC9)       // xor ecx, ecx (stdout = 0)
	b.emitCallLabel("__joss_os_write")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3) // mov rsp, rbp; pop rbp; ret

	// joss_print_bool(rcx = val)
	b.defineLabel("joss_print_bool")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".print_bool_false")
	b.emitLeaRCXString("true")
	b.emitJmpLabel(".print_bool_do")
	b.defineLabel(".print_bool_false")
	b.emitLeaRCXString("false")
	b.defineLabel(".print_bool_do")
	b.emitCallLabel("joss_print_string")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)

	// joss_box_value(rcx = tag, rdx = payload) -> rax = JossBoxedValue* [magic|tag, payload]
	b.defineLabel("joss_box_value")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x53, 0x41, 0x54, 0x48, 0x83, 0xEC, 0x20)
	b.emitBytes(0x48, 0x89, 0xCB)             // mov rbx, rcx (tag)
	b.emitBytes(0x49, 0x89, 0xD4)             // mov r12, rdx (payload)
	b.emitBytes(0xB9, 0x10, 0x00, 0x00, 0x00) // mov ecx, 16
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0xB9, 0x00, 0x00, 0x00, 0x00, 0xB4, 0xA3, 0x92, 0x81) // mov rcx, 0x8192A3B400000000
	b.emitBytes(0x48, 0x09, 0xD9)                                           // or rcx, rbx
	b.emitBytes(0x48, 0x89, 0x08)                                           // mov [rax], rcx
	b.emitBytes(0x4C, 0x89, 0x60, 0x08)                                     // mov [rax+8], r12
	b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x41, 0x5C, 0x5B, 0x5D, 0xC3)

	// joss_unbox_value(rcx = val) -> rax = payload if boxed, else val
	b.defineLabel("joss_unbox_value")
	b.emitBytes(0x48, 0x89, 0xC8)                         // mov rax, rcx
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".unbox_done")
	b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".unbox_done")       // non-user-space pointer
	b.emitBytes(0x4C, 0x8B, 0x11)       // mov r10, [rcx]
	b.emitBytes(0x49, 0xBB)             // movabs r11, JOSS_TAG_BYTES
	b.emitU64(0x8192A3B400000008)
	b.emitBytes(0x4D, 0x39, 0xDA)                         // cmp r10, r11
	b.emitJeLabel(".unbox_done")                          // bytes wrappers carry length and must remain intact
	b.emitBytes(0x4D, 0x89, 0xD3)                         // mov r11, r10
	b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
	b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
	b.emitJneLabel(".unbox_done")
	b.emitBytes(0x48, 0x8B, 0x41, 0x08) // mov rax, [rcx + 8]
	b.defineLabel(".unbox_done")
	b.emitBytes(0xC3)
	b.emitArrayAndValueHelpers()
}

func (b *MachineCodeBuilder) emitExtraPrintHelpers() {
	// joss_print_mixed(rcx = val) -> checks JossBoxedValue magic header before falling back to string/int
	// joss_print_f64(rcx = IEEE-754 bits) -> format then print as text.
	b.defineLabel("joss_print_f64")
	b.emitCallLabel("joss_f64_to_string")
	b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax
	b.emitCallLabel("joss_print_string")
	b.emitBytes(0xC3)

	// joss_print_mixed(rcx = val) -> checks JossBoxedValue magic header before falling back to string/int
	b.defineLabel("joss_print_mixed")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel("joss_print_i64")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel("joss_print_i64")
	b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel("joss_print_i64")
	b.emitBytes(0x4C, 0x8B, 0x11)                         // mov r10, [rcx]
	b.emitBytes(0x4D, 0x89, 0xD3)                         // mov r11, r10
	b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
	b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
	b.emitJneLabel("joss_print_string")
	b.emitBytes(0x44, 0x89, 0xD0)       // mov eax, r10d (tag)
	b.emitBytes(0x48, 0x8B, 0x49, 0x08) // mov rcx, [rcx + 8] (payload)
	if b.prog != nil && b.prog.Functions["__joss_decimal_format"] != nil {
		b.emitBytes(0x83, 0xF8, nativeDecimalTag) // cmp eax, decimal tag
		b.emitJeLabel(".print_mixed_decimal")
	}
	b.emitBytes(0x83, 0xF8, 0x01) // cmp eax, 1 (INT)
	b.emitJeLabel("joss_print_i64")
	b.emitBytes(0x83, 0xF8, 0x03) // cmp eax, 3 (BOOL)
	b.emitJeLabel("joss_print_bool")
	b.emitBytes(0x83, 0xF8, 0x04) // cmp eax, 4 (STRING)
	b.emitJeLabel("joss_print_string")
	b.emitBytes(0x83, 0xF8, 0x00) // cmp eax, 0 (NULL)
	b.emitJeLabel(".print_mixed_null")
	b.emitJmpLabel("joss_print_i64")
	b.defineLabel(".print_mixed_null")
	b.emitBytes(0xC3)
	if b.prog != nil && b.prog.Functions["__joss_decimal_format"] != nil {
		b.defineLabel(".print_mixed_decimal")
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // align stack and reserve shadow space
		b.emitCallLabel("fn___joss_decimal_format")
		b.emitBytes(0x48, 0x83, 0xC4, 0x28)
		b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax
		b.emitJmpLabel("joss_print_string")
	}
}

func (b *MachineCodeBuilder) emitPanicHelpers() {
	// joss_panic(rcx = msg)
	b.defineLabel("joss_panic")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x53, 0x48, 0x83, 0xEC, 0x28)
	b.emitBytes(0x48, 0x89, 0xCB)             // mov rbx, rcx
	b.emitBytes(0xB9, 0x01, 0x00, 0x00, 0x00) // stderr = 1
	b.emitLeaRDXString("Panic: ")
	b.emitBytes(0x49, 0xC7, 0xC0, 0x07, 0x00, 0x00, 0x00) // len = 7
	b.emitCallLabel("__joss_os_write")
	b.emitBytes(0x48, 0x89, 0xD9) // mov rcx, rbx
	b.emitCallLabel("__joss_rt_strlen")
	b.emitBytes(0x49, 0x89, 0xC0)             // mov r8, rax
	b.emitBytes(0x48, 0x89, 0xDA)             // mov rdx, rbx
	b.emitBytes(0xB9, 0x01, 0x00, 0x00, 0x00) // stderr = 1
	b.emitCallLabel("__joss_os_write")
	b.emitBytes(0xB9, 0x01, 0x00, 0x00, 0x00) // stderr = 1
	b.emitLeaRDXString("\n")
	b.emitBytes(0x49, 0xC7, 0xC0, 0x01, 0x00, 0x00, 0x00) // len = 1
	b.emitCallLabel("__joss_os_write")
	b.emitBytes(0xB9, 0x01, 0x00, 0x00, 0x00) // stderr = 1
	b.emitLeaRDXString("Stack trace:\n")
	b.emitBytes(0x49, 0xC7, 0xC0, 0x0D, 0x00, 0x00, 0x00) // len = 13
	b.emitCallLabel("__joss_os_write")
	b.emitMovRAXData(dataOffCallStackDepth)
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJleLabel(".panic_trace_done")
	b.emitBytes(0x48, 0x83, 0xF8, nativeCallStackMaxFrames) // cmp rax, frame capacity
	b.emitJleLabel(".panic_trace_count_ready")
	b.emitBytes(0xB8, nativeCallStackMaxFrames, 0, 0, 0) // mov eax, frame capacity
	b.defineLabel(".panic_trace_count_ready")
	b.emitBytes(0x49, 0x89, 0xC4) // mov r12, rax
	b.emitBytes(0x49, 0xFF, 0xCC) // dec r12
	b.defineLabel(".panic_trace_loop")
	b.emitBytes(0x4D, 0x85, 0xE4) // test r12, r12
	b.emitJlLabel(".panic_trace_done")
	b.emitLeaRDXData(dataOffCallStackFrames)
	b.emitBytes(0x4A, 0x8B, 0x0C, 0xE2) // mov rcx, [rdx + r12*8]
	b.emitBytes(0x48, 0x89, 0xCB)       // mov rbx, rcx
	b.emitCallLabel("__joss_rt_strlen")
	b.emitBytes(0x49, 0x89, 0xC0)             // mov r8, rax
	b.emitBytes(0x48, 0x89, 0xDA)             // mov rdx, rbx
	b.emitBytes(0xB9, 0x01, 0x00, 0x00, 0x00) // stderr = 1
	b.emitCallLabel("__joss_os_write")
	b.emitBytes(0x49, 0xFF, 0xCC) // dec r12
	b.emitJmpLabel(".panic_trace_loop")
	b.defineLabel(".panic_trace_done")
	if b.isJITMode {
		b.defineLabel("__joss_jit_abort")
		b.emitMovRAXData(dataOffJITAbortFP)
		b.emitMovRCXData(dataOffJITAbortPC)
		b.emitBytes(0x48, 0x89, 0xC5) // mov rbp, rax
		b.emitBytes(0xB8, 1, 0, 0, 0) // mov eax, 1
		b.emitBytes(0xFF, 0xE1)       // jmp rcx
	} else {
		b.emitBytes(0xB9, 1, 0, 0, 0) // exit(1)
		b.emitCallLabel("__joss_os_exit")
	}

	// __joss_rt_throw(rcx = exceptionVal)
	b.defineLabel("__joss_rt_throw")
	b.emitMovRAXData(dataOffTryFrame)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel("joss_panic")
	b.emitMovX64(8, 0)
	b.emitMovDataRCX(dataOffExceptionVal)
	b.emitTryFrameRegister(0, tryFramePrev, true)
	b.emitMovDataRAX(dataOffTryFrame)
	b.emitTryFrameRegister(0, tryFrameCallDepth, true)
	b.emitMovDataRAX(dataOffCallStackDepth)
	for idx, reg := range x64TrySavedRegisters {
		b.emitTryFrameRegister(reg, byte(tryFrameRegisters+idx*8), true)
	}
	b.emitTryFrameRegister(5, tryFrameFP, true)
	b.emitTryFrameRegister(10, tryFrameSP, true)
	b.emitTryFrameRegister(11, tryFramePC, true)
	b.emitMovX64(4, 10)
	b.emitBytes(0x41, 0xFF, 0xE3) // jmp r11
}

// Map buckets keep their original 15-bit ordering. The 256 directory slots
// each point to a lazily allocated leaf of 128 bucket heads.
const x64MapLeafBytes = 128 * 8
const x64MapDirectoryBytes = 256 * 8

// emitMapLeaf loads r10 from directory[bucket/128] and puts
// bucket%128 in r11. The caller decides how to handle an absent leaf.
func (b *MachineCodeBuilder) emitMapLeaf(mapReg, bucketReg byte, noDirectory string) {
	if mapReg == 1 {
		b.emitBytes(0x4C, 0x8B, 0x51, 16) // mov r10, [rcx+16]
	} else {
		b.emitBytes(0x4D, 0x8B, 0x54, 0x24, 16) // mov r10, [r12+16]
	}
	b.emitBytes(0x4D, 0x85, 0xD2)
	b.emitJeLabel(noDirectory)
	b.emitBytes(0x4D, 0x89, 0xC3|(bucketReg<<3)) // mov r11, bucketReg (r8..r15)
	b.emitBytes(0x49, 0xC1, 0xEB, 7)             // shr r11, 7
	b.emitBytes(0x4F, 0x8B, 0x14, 0xDA)          // mov r10, [r10+r11*8]
	b.emitBytes(0x4D, 0x89, 0xC3|(bucketReg<<3)) // mov r11, bucketReg
	b.emitBytes(0x41, 0x83, 0xE3, 127)
}

func (b *MachineCodeBuilder) emitMapAndObjectHelpers() {
	// =========================================================================
	// 5. Objects & Maps Runtime (joss_obj_*, joss_map_*)
	// =========================================================================
	// joss_map_new() -> [magic, count, sparse bucket directory]
	b.defineLabel("joss_map_new")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
	b.emitBytes(0xB9)
	b.emitU32(24)
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".map_new_return")
	// Set magic marker: [rax] = 0x4A4F53534D415021 ("JOSSMAP!")
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x4A4F53534D415021)
	b.emitBytes(0x4C, 0x89, 0x10) // mov [rax], r10
	b.defineLabel(".map_new_return")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)

	// joss_obj_new(rcx = className) -> rax = ptr (16 bytes: [0]=className, [8]=headNode)
	b.defineLabel("joss_obj_new")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x53, 0x48, 0x83, 0xEC, 0x28)
	b.emitBytes(0x48, 0x89, 0xCB)             // mov rbx, rcx
	b.emitBytes(0xB9, 0x10, 0x00, 0x00, 0x00) // mov ecx, 16
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0x89, 0x18)                         // mov [rax], rbx
	b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x5B, 0x5D, 0xC3) // add rsp, 40; pop rbx; pop rbp; ret

	// joss_map_set_i64 / joss_map_set_str (rcx = mapPtr, rdx = keyStr, r8 = val64)
	b.defineLabel("joss_map_set_i64")
	b.defineLabel("joss_map_set_str")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".map_set_ret_null")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".map_set_ret_null")
	b.emitUnboxRCXMapArr(".map_set_ret_null", ".map_set_unboxed")
	// If rcx is an Object (NOT a map), delegate to joss_obj_set_field_i64
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x4A4F53534D415021)
	b.emitBytes(0x4C, 0x39, 0x11) // cmp [rcx], r10
	b.emitJneLabel("joss_obj_set_field_i64")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x56)                                     // push rbx; push rsi
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)                         // sub rsp, 32
	b.emitBytes(0x49, 0x89, 0xCC)                               // mov r12, rcx (mapPtr)
	b.emitBytes(0x49, 0x89, 0xD5)                               // mov r13, rdx (keyStr)
	b.emitBytes(0x4D, 0x89, 0xC6)                               // mov r14, r8  (val64)
	// Compute FNV-1a 64-bit hash of keyStr
	b.emitBytes(0x48, 0xB8) // movabs rax, 0xCBF29CE484222325
	b.emitU64(0xCBF29CE484222325)
	b.emitBytes(0x49, 0xBA) // movabs r10, 0x100000001B3
	b.emitU64(0x00000100000001B3)
	b.emitBytes(0x4C, 0x89, 0xEA)                         // mov rdx, r13
	b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x01, 0x00) // cmp rdx, 0x10000
	b.emitJlLabel(".map_set_hash_done")
	b.defineLabel(".map_set_hash_loop")
	b.emitBytes(0x0F, 0xB6, 0x0A) // movzx ecx, byte ptr [rdx]
	b.emitBytes(0x85, 0xC9)       // test ecx, ecx
	b.emitJeLabel(".map_set_hash_done")
	b.emitBytes(0x48, 0x31, 0xC8)       // xor rax, rcx
	b.emitBytes(0x49, 0x0F, 0xAF, 0xC2) // imul rax, r10
	b.emitBytes(0x48, 0xFF, 0xC2)       // inc rdx
	b.emitJmpLabel(".map_set_hash_loop")
	b.defineLabel(".map_set_hash_done")
	b.emitBytes(0x48, 0x89, 0xC3)                         // mov rbx, rax (hash64)
	b.emitBytes(0x48, 0x89, 0xC6)                         // mov rsi, rax
	b.emitBytes(0x48, 0x81, 0xE6, 0xFF, 0x7F, 0x00, 0x00) // and rsi, 32767 (bucketIdx)
	b.emitBytes(0x49, 0x89, 0xF7)                         // mov r15, rsi
	b.emitBytes(0x49, 0x83, 0x7C, 0x24, 16, 0)            // cmp qword ptr [r12+16], 0
	b.emitJneLabel(".map_set_have_directory")
	b.emitBytes(0xB9)
	b.emitU32(x64MapDirectoryBytes)
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".map_set_done")
	b.emitBytes(0x49, 0x89, 0x44, 0x24, 16) // mov [r12+16], rax
	b.defineLabel(".map_set_have_directory")
	b.emitBytes(0x49, 0x89, 0xF7) // r15 = bucket index
	b.emitMapLeaf(4, 7, ".map_set_done")
	b.emitBytes(0x4D, 0x85, 0xD2)
	b.emitJneLabel(".map_set_have_leaf")
	b.emitBytes(0xB9)
	b.emitU32(x64MapLeafBytes)
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".map_set_done")
	b.emitBytes(0x49, 0x89, 0xF3, 0x49, 0xC1, 0xEB, 7) // r11 = bucket / 128
	b.emitBytes(0x4D, 0x8B, 0x54, 0x24, 16)            // r10 = directory
	b.emitBytes(0x4B, 0x89, 0x04, 0xDA)                // directory[r11] = leaf
	b.emitBytes(0x49, 0x89, 0xC2)                      // r10 = leaf
	b.emitBytes(0x49, 0x89, 0xF3, 0x41, 0x83, 0xE3, 127)
	b.defineLabel(".map_set_have_leaf")
	b.emitBytes(0x4B, 0x8D, 0x34, 0xDA) // rsi = address of bucket head
	b.emitBytes(0x4C, 0x8B, 0x3E)       // r15 = bucket head
	b.defineLabel(".map_set_chain_loop")
	b.emitBytes(0x4D, 0x85, 0xFF) // test r15, r15
	b.emitJeLabel(".map_set_alloc")
	b.emitBytes(0x49, 0x39, 0x5F, 0x18) // cmp [r15 + 24], rbx (node.hash vs hash64)
	b.emitJneLabel(".map_set_next")
	b.emitBytes(0x49, 0x8B, 0x0F) // mov rcx, [r15 + 0] (node.key)
	b.emitBytes(0x4C, 0x89, 0xEA) // mov rdx, r13 (keyStr)
	b.emitBytes(0x48, 0x39, 0xD1) // cmp rcx, rdx (pointer equality)
	b.emitJeLabel(".map_set_found")
	b.emitCallLabel("__joss_rt_strcmp")
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".map_set_found")
	b.defineLabel(".map_set_next")
	b.emitBytes(0x4D, 0x8B, 0x7F, 0x10) // mov r15, [r15 + 16] (node.next)
	b.emitJmpLabel(".map_set_chain_loop")
	b.defineLabel(".map_set_found")
	b.emitBytes(0x4D, 0x89, 0x77, 0x08) // mov [r15 + 8], r14 (node.val = val)
	b.emitJmpLabel(".map_set_done")
	b.defineLabel(".map_set_alloc")
	b.emitBytes(0xB9, 0x20, 0x00, 0x00, 0x00) // mov ecx, 32 (node size: [0]=key, [8]=val, [16]=next, [24]=hash)
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".map_set_done")
	b.emitBytes(0x4C, 0x89, 0x28)             // mov [rax + 0], r13 (key)
	b.emitBytes(0x4C, 0x89, 0x70, 0x08)       // mov [rax + 8], r14 (val)
	b.emitBytes(0x48, 0x8B, 0x0E)             // mov rcx, [rsi] (old bucket head)
	b.emitBytes(0x48, 0x89, 0x48, 0x10)       // mov [rax + 16], rcx (next)
	b.emitBytes(0x48, 0x89, 0x58, 0x18)       // mov [rax + 24], rbx (hash)
	b.emitBytes(0x48, 0x89, 0x06)             // mov [rsi], rax (new bucket head)
	b.emitBytes(0x49, 0xFF, 0x44, 0x24, 0x08) // inc qword ptr [r12 + 8] (count++)
	b.defineLabel(".map_set_done")
	b.emitBytes(0x48, 0x83, 0xC4, 0x20)                                     // add rsp, 32
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5E, 0x5B) // pop r15..r12, rsi, rbx
	b.emitBytes(0x5D)                                                       // pop rbp
	b.defineLabel(".map_set_ret_null")
	b.emitBytes(0xC3)

	// joss_map_delete_i64 (rcx = mapPtr, rdx = keyStr). Unlink the matching
	// bucket node and decrement the map's live entry count.
	b.defineLabel("joss_map_delete_i64")
	b.emitBytes(0x48, 0x85, 0xC9)
	b.emitJeLabel(".map_delete_ret")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x01, 0x00)
	b.emitJlLabel(".map_delete_ret")
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x4A4F53534D415021)
	b.emitBytes(0x4C, 0x39, 0x11)
	b.emitJneLabel(".map_delete_ret")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)
	b.emitBytes(0x53, 0x56, 0x57)
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57)
	b.emitBytes(0x48, 0x83, 0xEC, 0x28)
	b.emitBytes(0x49, 0x89, 0xCC) // r12 = map
	b.emitBytes(0x49, 0x89, 0xD5) // r13 = key
	b.emitBytes(0x45, 0x31, 0xF6) // r14 = previous node = nil
	b.emitBytes(0x48, 0xB8)
	b.emitU64(0xCBF29CE484222325)
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x00000100000001B3)
	b.emitBytes(0x4C, 0x89, 0xEA)
	b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x01, 0x00)
	b.emitJlLabel(".map_delete_hash_done")
	b.defineLabel(".map_delete_hash_loop")
	b.emitBytes(0x0F, 0xB6, 0x0A)
	b.emitBytes(0x85, 0xC9)
	b.emitJeLabel(".map_delete_hash_done")
	b.emitBytes(0x48, 0x31, 0xC8)
	b.emitBytes(0x49, 0x0F, 0xAF, 0xC2)
	b.emitBytes(0x48, 0xFF, 0xC2)
	b.emitJmpLabel(".map_delete_hash_loop")
	b.defineLabel(".map_delete_hash_done")
	b.emitBytes(0x48, 0x89, 0xC3)                         // rbx = hash
	b.emitBytes(0x48, 0x89, 0xC6)                         // rsi = hash
	b.emitBytes(0x48, 0x81, 0xE6, 0xFF, 0x7F, 0x00, 0x00) // bucket index
	b.emitBytes(0x49, 0x89, 0xF7)
	b.emitMapLeaf(4, 7, ".map_delete_done")
	b.emitBytes(0x4D, 0x85, 0xD2)
	b.emitJeLabel(".map_delete_done")
	b.emitBytes(0x4B, 0x8D, 0x34, 0xDA) // rsi = address of bucket head
	b.emitBytes(0x4C, 0x8B, 0x3E)
	b.emitBytes(0x45, 0x31, 0xF6) // r14 = nil prev
	b.defineLabel(".map_delete_chain_loop")
	b.emitBytes(0x4D, 0x85, 0xFF)
	b.emitJeLabel(".map_delete_done")
	b.emitBytes(0x49, 0x39, 0x5F, 0x18)
	b.emitJneLabel(".map_delete_next")
	b.emitBytes(0x49, 0x8B, 0x0F)
	b.emitBytes(0x4C, 0x89, 0xEA)
	b.emitBytes(0x48, 0x39, 0xD1)
	b.emitJeLabel(".map_delete_found")
	b.emitCallLabel("__joss_rt_strcmp")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".map_delete_found")
	b.defineLabel(".map_delete_next")
	b.emitBytes(0x4D, 0x89, 0xFE)       // r14 = current
	b.emitBytes(0x4D, 0x8B, 0x7F, 0x10) // r15 = current.next
	b.emitJmpLabel(".map_delete_chain_loop")
	b.defineLabel(".map_delete_found")
	b.emitBytes(0x49, 0x8B, 0x47, 0x10) // rax = current.next
	b.emitBytes(0x4D, 0x85, 0xF6)
	b.emitJneLabel(".map_delete_unlink_after_prev")
	b.emitBytes(0x48, 0x89, 0x06) // bucket head = next
	b.emitJmpLabel(".map_delete_dec_count")
	b.defineLabel(".map_delete_unlink_after_prev")
	b.emitBytes(0x49, 0x89, 0x46, 0x10) // previous.next = next
	b.defineLabel(".map_delete_dec_count")
	b.emitBytes(0x49, 0xFF, 0x4C, 0x24, 0x08) // count--
	b.defineLabel(".map_delete_done")
	b.emitBytes(0x48, 0x83, 0xC4, 0x28)
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E, 0x5B)
	b.emitBytes(0x5D)
	b.defineLabel(".map_delete_ret")
	b.emitBytes(0xC3)

	if b.hasRelocTarget("joss_closure_alloc", "joss_closure_prepare_call", "fn_async", "fn_await") {
		// joss_closure_alloc(rcx = fn_ptr, rdx = env_map) -> rax = closureBox*
		b.defineLabel("joss_closure_alloc")
		b.emitBytes(0x55, 0x48, 0x89, 0xE5)       // push rbp; mov rbp, rsp
		b.emitBytes(0x53, 0x41, 0x54)             // push rbx; push r12
		b.emitBytes(0x48, 0x83, 0xEC, 0x20)       // sub rsp, 32
		b.emitBytes(0x49, 0x89, 0xD4)             // mov r12, rdx (raw env_map)
		b.emitCallLabel("joss_unbox_value")       // rcx = fn_ptr -> rax = unboxed fn_ptr
		b.emitBytes(0x48, 0x89, 0xC3)             // mov rbx, rax
		b.emitBytes(0x4C, 0x89, 0xE1)             // mov rcx, r12
		b.emitCallLabel("joss_unbox_value")       // rax = unboxed env_map
		b.emitBytes(0x49, 0x89, 0xC4)             // mov r12, rax
		b.emitBytes(0xB9, 0x18, 0x00, 0x00, 0x00) // mov ecx, 24
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJeLabel(".closure_alloc_done")
		b.emitBytes(0x48, 0xB9) // mov rcx, 0x8192A3B400000009 (JOSS_TAG_CLOSURE = 9)
		b.emitU64(0x8192A3B400000009)
		b.emitBytes(0x48, 0x89, 0x08)       // mov [rax], rcx
		b.emitBytes(0x48, 0x89, 0x58, 0x08) // mov [rax + 8], rbx
		b.emitBytes(0x4C, 0x89, 0x60, 0x10) // mov [rax + 16], r12
		b.defineLabel(".closure_alloc_done")
		b.emitBytes(0x48, 0x83, 0xC4, 0x20)
		b.emitBytes(0x41, 0x5C, 0x5B, 0x5D, 0xC3)

		// Return the entry in RAX and its environment in R10.
		b.defineLabel("joss_closure_prepare_call")
		b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
		b.emitJlLabel(".closure_call_plain")
		b.emitBytes(0x49, 0x89, 0xCB, 0x49, 0xC1, 0xEB, 0x30) // mov r11, rcx; shr r11, 48
		b.emitJneLabel(".closure_call_plain")
		b.emitBytes(0x4C, 0x8B, 0x11, 0x49, 0xBB) // mov r10, [rcx]; movabs r11, closure tag
		b.emitU64(0x8192A3B400000009)
		b.emitBytes(0x4D, 0x39, 0xDA) // cmp r10, r11
		b.emitJneLabel(".closure_call_plain")
		b.emitBytes(0x48, 0x8B, 0x41, 0x08, 0x4C, 0x8B, 0x51, 0x10, 0xC3) // mov rax, [rcx+8]; mov r10, [rcx+16]; ret
		b.defineLabel(".closure_call_plain")
		b.emitBytes(0x48, 0x83, 0xEC, 0x28)
		b.emitCallLabel("joss_unbox_value")
		b.emitBytes(0x45, 0x31, 0xD2, 0x48, 0x83, 0xC4, 0x28, 0xC3) // xor r10d,r10d; add rsp,40; ret
	}

	if b.hasRelocTarget("joss_set_active_session", "joss_get_active_session") {
		b.defineLabel("joss_set_active_session")
		b.emitMovDataRCX(dataOffActiveSession)
		b.emitBytes(0xC3)

		b.defineLabel("joss_get_active_session")
		b.emitMovRAXData(dataOffActiveSession)
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJneLabel(".active_sess_done")
		b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
		b.emitCallLabel("joss_map_new")
		b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x5D)
		b.defineLabel(".active_sess_done")
		b.emitBytes(0xC3)
	}

	if b.hasRelocTarget("joss_router_list_custom_middlewares", "joss_router_register_middleware") {
		b.defineLabel("joss_router_list_custom_middlewares")
		b.emitLeaRAXString("")
		b.emitBytes(0xC3)

		b.defineLabel("joss_router_register_middleware")
		b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00) // mov eax, 1
		b.emitBytes(0xC3)
	}

	if b.hasRelocTarget("joss_set_active_request", "joss_get_active_request") {
		b.defineLabel("joss_set_active_request")
		b.emitMovDataRCX(dataOffActiveRequest)
		b.emitBytes(0xC3)

		b.defineLabel("joss_get_active_request")
		b.emitMovRAXData(dataOffActiveRequest)
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJneLabel(".active_req_done")
		b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
		b.emitCallLabel("joss_map_new")
		b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x5D)
		b.defineLabel(".active_req_done")
		b.emitBytes(0xC3)
	}

	// joss_map_get_i64 (rcx = mapPtr, rdx = keyStr) -> rax = val64 (0 if missing)
	b.defineLabel("joss_map_get_i64")
	b.emitBytes(0x31, 0xC0)       // xor eax, eax
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".map_get_ret_null")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".map_get_ret_null")
	b.emitUnboxRCXMapArr(".map_get_ret_null", ".map_get_unboxed")
	// If rcx is an Object (NOT a map), delegate to joss_obj_get_field_i64
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x4A4F53534D415021)
	b.emitBytes(0x4C, 0x39, 0x11) // cmp [rcx], r10
	b.emitJneLabel("joss_obj_get_field_i64")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
	b.emitBytes(0x53)                                           // push rbx
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x28)                         // sub rsp, 40
	b.emitBytes(0x49, 0x89, 0xCC)                               // mov r12, rcx (mapPtr)
	b.emitBytes(0x49, 0x89, 0xD5)                               // mov r13, rdx (keyStr)
	// Compute FNV-1a 64-bit hash of keyStr
	b.emitBytes(0x48, 0xB8) // movabs rax, 0xCBF29CE484222325
	b.emitU64(0xCBF29CE484222325)
	b.emitBytes(0x49, 0xBA) // movabs r10, 0x100000001B3
	b.emitU64(0x00000100000001B3)
	b.emitBytes(0x4C, 0x89, 0xEA)                         // mov rdx, r13
	b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x01, 0x00) // cmp rdx, 0x10000
	b.emitJlLabel(".map_get_hash_done")
	b.defineLabel(".map_get_hash_loop")
	b.emitBytes(0x0F, 0xB6, 0x0A) // movzx ecx, byte ptr [rdx]
	b.emitBytes(0x85, 0xC9)       // test ecx, ecx
	b.emitJeLabel(".map_get_hash_done")
	b.emitBytes(0x48, 0x31, 0xC8)       // xor rax, rcx
	b.emitBytes(0x49, 0x0F, 0xAF, 0xC2) // imul rax, r10
	b.emitBytes(0x48, 0xFF, 0xC2)       // inc rdx
	b.emitJmpLabel(".map_get_hash_loop")
	b.defineLabel(".map_get_hash_done")
	b.emitBytes(0x48, 0x89, 0xC3)                   // mov rbx, rax (hash64)
	b.emitBytes(0x48, 0x25, 0xFF, 0x7F, 0x00, 0x00) // and rax, 32767 (bucketIdx)
	b.emitBytes(0x49, 0x89, 0xC7)
	b.emitMapLeaf(4, 7, ".map_get_notfound")
	b.emitBytes(0x4D, 0x85, 0xD2)
	b.emitJeLabel(".map_get_notfound")
	b.emitBytes(0x4F, 0x8B, 0x3C, 0xDA) // r15 = bucket head
	b.defineLabel(".map_get_chain_loop")
	b.emitBytes(0x4D, 0x85, 0xFF) // test r15, r15
	b.emitJeLabel(".map_get_notfound")
	b.emitBytes(0x49, 0x39, 0x5F, 0x18) // cmp [r15 + 24], rbx (node.hash vs hash64)
	b.emitJneLabel(".map_get_next")
	b.emitBytes(0x49, 0x8B, 0x0F) // mov rcx, [r15 + 0] (node.key)
	b.emitBytes(0x4C, 0x89, 0xEA) // mov rdx, r13 (keyStr)
	b.emitBytes(0x48, 0x39, 0xD1) // cmp rcx, rdx (pointer equality)
	b.emitJeLabel(".map_get_found")
	b.emitCallLabel("__joss_rt_strcmp")
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".map_get_found")
	b.defineLabel(".map_get_next")
	b.emitBytes(0x4D, 0x8B, 0x7F, 0x10) // mov r15, [r15 + 16] (node.next)
	b.emitJmpLabel(".map_get_chain_loop")
	b.defineLabel(".map_get_found")
	b.emitBytes(0x49, 0x8B, 0x47, 0x08) // mov rax, [r15 + 8] (node.val)
	b.emitJmpLabel(".map_get_exit")
	b.defineLabel(".map_get_notfound")
	b.emitBytes(0x31, 0xC0) // xor eax, eax
	b.defineLabel(".map_get_exit")
	b.emitBytes(0x48, 0x83, 0xC4, 0x28)                               // add rsp, 40
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B) // pop r15..r12, rbx
	b.emitBytes(0x5D)                                                 // pop rbp
	b.defineLabel(".map_get_ret_null")
	b.emitBytes(0xC3)

	// fn_array_key_exists(rcx = key string, rdx = map) -> rax = bool.
	// Inspect the hash chain directly so a present key with a null/zero value
	// remains distinguishable from an absent key.
	b.defineLabel("fn_array_key_exists")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x56)                                     // preserve rbx, rsi
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // preserve r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)                         // sub rsp, 32
	b.emitBytes(0x49, 0x89, 0xD4)                               // r12 = map
	b.emitBytes(0x49, 0x89, 0xCD)                               // r13 = key
	b.emitBytes(0x48, 0x85, 0xD2)                               // test map
	b.emitJeLabel(".ake_false")
	b.emitBytes(0x4C, 0x89, 0xE1) // mov rcx, r12
	b.emitCallLabel("joss_unbox_value")
	b.emitBytes(0x49, 0x89, 0xC4) // mov r12, rax
	b.emitBytes(0x4D, 0x85, 0xE4) // test r12, r12
	b.emitJeLabel(".ake_false")
	b.emitBytes(0x49, 0x81, 0xFC, 0x00, 0x00, 0x01, 0x00) // cmp r12, 0x10000
	b.emitJlLabel(".ake_false")
	b.emitBytes(0x4D, 0x89, 0xE3)       // mov r11, r12
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".ake_false")
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x4A4F53534D415021)
	b.emitBytes(0x4D, 0x39, 0x14, 0x24) // cmp [r12], JOSSMAP!
	b.emitJneLabel(".ake_false")
	b.emitBytes(0x48, 0xB8)
	b.emitU64(0xCBF29CE484222325) // FNV-1a offset basis
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x00000100000001B3) // FNV-1a prime
	b.emitBytes(0x4C, 0x89, 0xEA) // rdx = key
	b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x01, 0x00)
	b.emitJlLabel(".ake_hash_done")
	b.defineLabel(".ake_hash_loop")
	b.emitBytes(0x0F, 0xB6, 0x0A) // movzx ecx, byte [rdx]
	b.emitBytes(0x85, 0xC9)
	b.emitJeLabel(".ake_hash_done")
	b.emitBytes(0x48, 0x31, 0xC8)       // xor rax, rcx
	b.emitBytes(0x49, 0x0F, 0xAF, 0xC2) // imul rax, r10
	b.emitBytes(0x48, 0xFF, 0xC2)       // inc rdx
	b.emitJmpLabel(".ake_hash_loop")
	b.defineLabel(".ake_hash_done")
	b.emitBytes(0x48, 0x89, 0xC3)                   // rbx = full hash
	b.emitBytes(0x48, 0x89, 0xC6)                   // rsi = hash
	b.emitBytes(0x48, 0x81, 0xE6, 0xFF, 0x7F, 0, 0) // rsi &= 32767
	b.emitBytes(0x49, 0x89, 0xF7)
	b.emitMapLeaf(4, 7, ".ake_false")
	b.emitBytes(0x4D, 0x85, 0xD2)
	b.emitJeLabel(".ake_false")
	b.emitBytes(0x4F, 0x8B, 0x3C, 0xDA) // r15 = bucket head
	b.defineLabel(".ake_chain_loop")
	b.emitBytes(0x4D, 0x85, 0xFF)
	b.emitJeLabel(".ake_false")
	b.emitBytes(0x49, 0x39, 0x5F, 0x18) // compare node hash
	b.emitJneLabel(".ake_next")
	b.emitBytes(0x49, 0x8B, 0x0F) // rcx = node key
	b.emitBytes(0x4C, 0x89, 0xEA) // rdx = requested key
	b.emitBytes(0x48, 0x39, 0xD1)
	b.emitJeLabel(".ake_true")
	b.emitCallLabel("__joss_rt_strcmp")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".ake_true")
	b.defineLabel(".ake_next")
	b.emitBytes(0x4D, 0x8B, 0x7F, 0x10) // r15 = node.next
	b.emitJmpLabel(".ake_chain_loop")
	b.defineLabel(".ake_true")
	b.emitBytes(0xB8, 1, 0, 0, 0)
	b.emitJmpLabel(".ake_done")
	b.defineLabel(".ake_false")
	b.emitBytes(0x31, 0xC0)
	b.defineLabel(".ake_done")
	b.emitBytes(0x48, 0x83, 0xC4, 0x20)
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5E, 0x5B, 0x5D, 0xC3)

	// joss_map_get_str -> returns "" if missing/null
	b.defineLabel("joss_map_get_str")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
	b.emitCallLabel("joss_map_get_i64")
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJneLabel(".map_get_str_ok")
	b.emitLeaRAXString("")
	b.defineLabel(".map_get_str_ok")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)

	// __joss_rt_kv_set(rcx = obj, rdx = keyStr, r8 = val64)
	b.defineLabel("joss_obj_set_field_i64")
	b.defineLabel("joss_obj_set_field_str")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".kv_set_leaf_ret")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".kv_set_leaf_ret")
	// If rcx is a Map (magic 0x4A4F53534D415021), delegate to joss_map_set_i64
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x4A4F53534D415021)
	b.emitBytes(0x4C, 0x39, 0x11) // cmp [rcx], r10
	b.emitJeLabel("joss_map_set_i64")
	// Fast leaf path: check if head node exists and matches key pointer directly
	b.emitBytes(0x4C, 0x8B, 0x49, 0x08) // mov r9, [rcx + 8] (head)
	b.emitBytes(0x4D, 0x85, 0xC9)       // test r9, r9
	b.emitJeLabel(".kv_set_need_frame")
	b.emitBytes(0x49, 0x81, 0xF9, 0x00, 0x00, 0x01, 0x00) // cmp r9, 0x10000
	b.emitJlLabel(".kv_set_need_frame")
	b.emitBytes(0x49, 0x39, 0x11) // cmp [r9], rdx (head.key vs key)
	b.emitJneLabel(".kv_set_need_frame")
	b.emitBytes(0x4D, 0x89, 0x41, 0x08) // mov [r9 + 8], r8 (head.val = val)
	b.defineLabel(".kv_set_leaf_ret")
	b.emitBytes(0xC3) // ret
	b.defineLabel(".kv_set_need_frame")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)                         // sub rsp, 32
	b.emitBytes(0x49, 0x89, 0xCC)                               // mov r12, rcx (obj)
	b.emitBytes(0x49, 0x89, 0xD5)                               // mov r13, rdx (key)
	b.emitBytes(0x4D, 0x89, 0xC6)                               // mov r14, r8  (val)
	b.emitBytes(0x4D, 0x8B, 0x7C, 0x24, 0x08)                   // mov r15, [r12 + 8] (head)
	b.defineLabel(".kv_set_loop")
	b.emitBytes(0x4D, 0x85, 0xFF) // test r15, r15
	b.emitJeLabel(".kv_set_alloc")
	b.emitBytes(0x49, 0x8B, 0x0F) // mov rcx, [r15] (node.key)
	b.emitBytes(0x4C, 0x89, 0xEA) // mov rdx, r13   (key)
	b.emitBytes(0x48, 0x39, 0xD1) // cmp rcx, rdx (pointer equality)
	b.emitJeLabel(".kv_set_found")
	b.emitCallLabel("__joss_rt_strcmp")
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".kv_set_found")
	b.emitBytes(0x4D, 0x8B, 0x7F, 0x10) // mov r15, [r15 + 16] (node.next)
	b.emitJmpLabel(".kv_set_loop")
	b.defineLabel(".kv_set_found")
	b.emitBytes(0x4D, 0x89, 0x77, 0x08) // mov [r15 + 8], r14
	b.emitJmpLabel(".kv_set_done")
	b.defineLabel(".kv_set_alloc")
	b.emitBytes(0xB9, 0x18, 0x00, 0x00, 0x00) // mov ecx, 24
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x4C, 0x89, 0x28)             // mov [rax + 0], r13 (key)
	b.emitBytes(0x4C, 0x89, 0x70, 0x08)       // mov [rax + 8], r14 (val)
	b.emitBytes(0x49, 0x8B, 0x4C, 0x24, 0x08) // mov rcx, [r12 + 8] (old head)
	b.emitBytes(0x48, 0x89, 0x48, 0x10)       // mov [rax + 16], rcx
	b.emitBytes(0x49, 0x89, 0x44, 0x24, 0x08) // mov [r12 + 8], rax (new head)
	b.defineLabel(".kv_set_done")
	b.emitBytes(0x48, 0x83, 0xC4, 0x20)                         // add rsp, 32
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C) // pop r15..r12
	b.emitBytes(0x5D, 0xC3)

	// __joss_rt_kv_get_i64(rcx = obj, rdx = keyStr) -> rax = val64 (0 if missing)
	b.defineLabel("joss_obj_get_field_i64")
	b.emitBytes(0x31, 0xC0)       // xor eax, eax
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".kv_get_leaf_ret")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".kv_get_leaf_ret")
	// If rcx is a Map (magic 0x4A4F53534D415021), delegate to joss_map_get_i64
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x4A4F53534D415021)
	b.emitBytes(0x4C, 0x39, 0x11) // cmp [rcx], r10
	b.emitJeLabel("joss_map_get_i64")
	// Fast leaf path: check if head node exists and matches key pointer directly
	b.emitBytes(0x4C, 0x8B, 0x49, 0x08) // mov r9, [rcx + 8] (head)
	b.emitBytes(0x4D, 0x85, 0xC9)       // test r9, r9
	b.emitJeLabel(".kv_get_leaf_ret")
	b.emitBytes(0x49, 0x81, 0xF9, 0x00, 0x00, 0x01, 0x00) // cmp r9, 0x10000
	b.emitJlLabel(".kv_get_leaf_ret")
	b.emitBytes(0x49, 0x39, 0x11) // cmp [r9], rdx (head.key vs key)
	b.emitJneLabel(".kv_get_need_frame")
	b.emitBytes(0x49, 0x8B, 0x41, 0x08) // mov rax, [r9 + 8] (head.val)
	b.defineLabel(".kv_get_leaf_ret")
	b.emitBytes(0xC3) // ret
	b.defineLabel(".kv_get_need_frame")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)                         // sub rsp, 32
	b.emitBytes(0x49, 0x89, 0xD5)                               // mov r13, rdx (key)
	b.emitBytes(0x4C, 0x8B, 0x79, 0x08)                         // mov r15, [rcx + 8] (head)
	b.defineLabel(".kv_get_loop")
	b.emitBytes(0x4D, 0x85, 0xFF) // test r15, r15
	b.emitJeLabel(".kv_get_notfound")
	b.emitBytes(0x49, 0x8B, 0x0F) // mov rcx, [r15] (node.key)
	b.emitBytes(0x4C, 0x89, 0xEA) // mov rdx, r13   (key)
	b.emitBytes(0x48, 0x39, 0xD1) // cmp rcx, rdx (pointer equality)
	b.emitJeLabel(".kv_get_found")
	b.emitCallLabel("__joss_rt_strcmp")
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".kv_get_found")
	b.emitBytes(0x4D, 0x8B, 0x7F, 0x10) // mov r15, [r15 + 16]
	b.emitJmpLabel(".kv_get_loop")
	b.defineLabel(".kv_get_found")
	b.emitBytes(0x49, 0x8B, 0x47, 0x08) // mov rax, [r15 + 8]
	b.emitJmpLabel(".kv_get_exit")
	b.defineLabel(".kv_get_notfound")
	b.emitBytes(0x31, 0xC0) // xor eax, eax
	b.defineLabel(".kv_get_exit")
	b.emitBytes(0x48, 0x83, 0xC4, 0x20)
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C)
	b.emitBytes(0x5D, 0xC3)

	// joss_obj_get_field_str -> returns "" if missing/null
	b.defineLabel("joss_obj_get_field_str")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
	b.emitCallLabel("joss_obj_get_field_i64")
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJneLabel(".kv_get_str_ok")
	b.emitLeaRAXString("")
	b.defineLabel(".kv_get_str_ok")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)
}

func (b *MachineCodeBuilder) emitArrayAndValueHelpers() {
}

func (b *MachineCodeBuilder) emitArrayRuntimeHelpers() {
	// =========================================================================
	// 6. Array Runtime (joss_arr_new, joss_arr_push_*, joss_arr_get_*, joss_arr_set_*, joss_arr_len)
	// =========================================================================
	// joss_arr_new(rcx = cap) -> rax = arrPtr (24 bytes: [0]=len, [8]=cap, [16]=dataPtr)
	b.defineLabel("joss_arr_new")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x41, 0x54, 0x41, 0x55, 0x48, 0x83, 0xEC, 0x20)
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x01, 0x00, 0x00) // cmp rcx, 256
	b.emitJgeLabel(".arr_cap_ok")
	b.emitBytes(0x48, 0xC7, 0xC1, 0x00, 0x01, 0x00, 0x00) // mov rcx, 256
	b.defineLabel(".arr_cap_ok")
	b.emitBytes(0x49, 0x89, 0xCC)             // mov r12, rcx (cap)
	b.emitBytes(0xB9, 0x18, 0x00, 0x00, 0x00) // mov ecx, 24
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x49, 0x89, 0xC5)       // mov r13, rax (arrHeader)
	b.emitBytes(0x4C, 0x89, 0xE1)       // mov rcx, r12
	b.emitBytes(0x48, 0xC1, 0xE1, 0x03) // shl rcx, 3 (cap * 8)
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x49, 0xC7, 0x45, 0x00, 0x00, 0x00, 0x00, 0x00) // [r13 + 0] = 0 (len)
	b.emitBytes(0x4D, 0x89, 0x65, 0x08)                         // [r13 + 8] = r12 (cap)
	b.emitBytes(0x49, 0x89, 0x45, 0x10)                         // [r13 + 16] = rax (dataPtr)
	b.emitBytes(0x4C, 0x89, 0xE8)                               // mov rax, r13
	b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x41, 0x5D, 0x41, 0x5C, 0x5D, 0xC3)

	// __joss_arr_ensure_cap(rcx = arrPtr, rdx = minCap)
	b.defineLabel("__joss_arr_ensure_cap")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)                         // sub rsp, 32
	b.emitBytes(0x49, 0x89, 0xCC)                               // mov r12, rcx (arrPtr)
	b.emitBytes(0x4D, 0x8B, 0x6C, 0x24, 0x08)                   // mov r13, [r12 + 8] (oldCap)
	b.emitBytes(0x49, 0xD1, 0xE5)                               // shl r13, 1 (newCap = oldCap * 2)
	b.emitBytes(0x49, 0x39, 0xD5)                               // cmp r13, rdx
	b.emitJgeLabel(".arr_grow_alloc")
	b.emitBytes(0x49, 0x89, 0xD5) // mov r13, rdx
	b.emitBytes(0x49, 0xD1, 0xE5) // shl r13, 1
	b.defineLabel(".arr_grow_alloc")
	b.emitBytes(0x4C, 0x89, 0xE9)       // mov rcx, r13
	b.emitBytes(0x48, 0xC1, 0xE1, 0x03) // shl rcx, 3 (newCap * 8)
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x49, 0x89, 0xC6)             // mov r14, rax (newData)
	b.emitBytes(0x4D, 0x8B, 0x7C, 0x24, 0x10) // mov r15, [r12 + 16] (oldData)
	b.emitBytes(0x49, 0x8B, 0x0C, 0x24)       // mov rcx, [r12 + 0] (len)
	b.emitBytes(0x31, 0xD2)                   // xor edx, edx
	b.defineLabel(".arr_grow_copy")
	b.emitBytes(0x48, 0x39, 0xCA) // cmp rdx, rcx
	b.emitJgeLabel(".arr_grow_commit")
	b.emitBytes(0x49, 0x8B, 0x04, 0xD7) // mov rax, [r15 + rdx*8]
	b.emitBytes(0x49, 0x89, 0x04, 0xD6) // mov [r14 + rdx*8], rax
	b.emitBytes(0x48, 0xFF, 0xC2)       // inc rdx
	b.emitJmpLabel(".arr_grow_copy")
	b.defineLabel(".arr_grow_commit")
	b.emitBytes(0x4D, 0x89, 0x6C, 0x24, 0x08)                   // mov [r12 + 8], r13 (cap)
	b.emitBytes(0x4D, 0x89, 0x74, 0x24, 0x10)                   // mov [r12 + 16], r14 (dataPtr)
	b.emitBytes(0x48, 0x83, 0xC4, 0x20)                         // add rsp, 32
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C) // pop r15..r12
	b.emitBytes(0x5D, 0xC3)

	// fn_array_fill (rcx = startIdx, rdx = num, r8 = val) -> rax = arrPtr
	if b.hasRelocTarget("fn_array_fill") {
		b.defineLabel("fn_array_fill")
		b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
		b.emitBytes(0x57, 0x56)                                     // push rdi; push rsi
		b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12..r15
		b.emitBytes(0x48, 0x83, 0xEC, 0x20)                         // sub rsp, 32
		b.emitBytes(0x49, 0x89, 0xCC)                               // mov r12, rcx (startIdx)
		b.emitBytes(0x49, 0x89, 0xD5)                               // mov r13, rdx (num)
		b.emitBytes(0x4D, 0x89, 0xC6)                               // mov r14, r8 (val)
		b.emitBytes(0x4D, 0x8D, 0x0C, 0x2C)                         // lea r9, [r12 + r13] (total = startIdx + num)
		b.emitBytes(0x4C, 0x89, 0xC9)                               // mov rcx, r9 (cap)
		b.emitCallLabel("joss_arr_new")
		b.emitBytes(0x49, 0x89, 0xC7)       // mov r15, rax (arrPtr)
		b.emitBytes(0x4D, 0x8D, 0x0C, 0x2C) // lea r9, [r12 + r13]
		b.emitBytes(0x4D, 0x89, 0x0F)       // mov [r15 + 0], r9 (len = total)
		b.emitBytes(0x49, 0x8B, 0x7F, 0x10) // mov rdi, [r15 + 16] (dataPtr)
		b.emitBytes(0x4D, 0x85, 0xED)       // test r13, r13 (num <= 0?)
		b.emitJleLabel(".arr_fill_done")
		b.emitBytes(0x49, 0xC1, 0xE4, 0x03) // shl r12, 3 (startIdx * 8)
		b.emitBytes(0x4C, 0x01, 0xE7)       // add rdi, r12
		b.emitBytes(0x4C, 0x89, 0xE9)       // mov rcx, r13 (count = num)
		b.emitBytes(0x4C, 0x89, 0xF0)       // mov rax, r14 (val)
		b.emitBytes(0xF3, 0x48, 0xAB)       // rep stosq
		b.defineLabel(".arr_fill_done")
		b.emitBytes(0x4C, 0x89, 0xF8)                                                 // mov rax, r15 (return arrPtr)
		b.emitBytes(0x48, 0x83, 0xC4, 0x20)                                           // add rsp, 32
		b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5E, 0x5F, 0x5D) // pop r15..r12, rsi, rdi, rbp
		b.emitBytes(0xC3)                                                             // ret
	}

	// joss_arr_push_i64 / joss_arr_push_str / fn_array_push / fn_append (rcx = arrPtr, rdx = val64) -> rax = arrPtr
	b.defineLabel("joss_arr_push_i64")
	b.defineLabel("joss_arr_push_str")
	b.defineLabel("fn_array_push")
	b.defineLabel("fn_append")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x41, 0x54, 0x41, 0x55, 0x48, 0x83, 0xEC, 0x20)
	b.emitBytes(0x31, 0xC0)       // xor eax, eax
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".arr_push_done")
	b.emitBytes(0x49, 0x89, 0xCC)             // mov r12, rcx (arrPtr)
	b.emitBytes(0x49, 0x89, 0xD5)             // mov r13, rdx (val64)
	b.emitBytes(0x49, 0x8B, 0x14, 0x24)       // mov rdx, [r12 + 0] (len)
	b.emitBytes(0x48, 0xFF, 0xC2)             // inc rdx (minCap = len + 1)
	b.emitBytes(0x49, 0x3B, 0x54, 0x24, 0x08) // cmp rdx, [r12 + 8] (minCap vs cap)
	b.emitJleLabel(".arr_push_store")
	b.emitBytes(0x4C, 0x89, 0xE1) // mov rcx, r12
	b.emitCallLabel("__joss_arr_ensure_cap")
	b.defineLabel(".arr_push_store")
	b.emitBytes(0x4D, 0x8B, 0x04, 0x24)       // mov r8, [r12 + 0] (len)
	b.emitBytes(0x4D, 0x8B, 0x54, 0x24, 0x10) // mov r10, [r12 + 16] (dataPtr)
	b.emitBytes(0x4F, 0x89, 0x2C, 0xC2)       // mov [r10 + r8*8], r13
	b.emitBytes(0x49, 0xFF, 0x04, 0x24)       // inc qword ptr [r12 + 0]
	b.emitBytes(0x4C, 0x89, 0xE0)             // mov rax, r12 (return arrPtr)
	b.defineLabel(".arr_push_done")
	b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x41, 0x5D, 0x41, 0x5C, 0x5D, 0xC3)

	// joss_arr_get_i64 (rcx = arrPtr, rdx = idx) -> rax = val64
	b.defineLabel("joss_arr_get_i64")
	b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x40, 0x00) // cmp rdx, 0x400000 (string pointer key on mixed map?)
	b.emitJgeLabel("joss_map_get_i64")
	b.emitBytes(0x31, 0xC0)       // xor eax, eax
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".arr_get_done")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".arr_get_done")
	b.emitUnboxRCXMapArr(".arr_get_done", ".arr_get_unboxed")
	// If rcx is a Map (magic marker 0x4A4F53534D415021), delegate to joss_map_get_i64
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x4A4F53534D415021)
	b.emitBytes(0x4C, 0x39, 0x11) // cmp [rcx], r10
	b.emitJeLabel("joss_map_get_i64")
	b.emitBytes(0x48, 0x85, 0xD2) // test rdx, rdx
	b.emitJlLabel(".arr_get_done")
	b.emitBytes(0x48, 0x3B, 0x11) // cmp rdx, [rcx + 0] (idx vs len)
	b.emitJgeLabel(".arr_get_done")
	b.emitBytes(0x4C, 0x8B, 0x41, 0x10) // mov r8, [rcx + 16] (dataPtr)
	b.emitBytes(0x49, 0x8B, 0x04, 0xD0) // mov rax, [r8 + rdx*8]
	b.defineLabel(".arr_get_done")
	b.emitBytes(0xC3)

	// joss_arr_get_str (rcx = arrPtr, rdx = idx) -> rax = strPtr
	b.defineLabel("joss_arr_get_str")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
	b.emitCallLabel("joss_arr_get_i64")
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJneLabel(".arr_get_str_ok")
	b.emitLeaRAXString("")
	b.defineLabel(".arr_get_str_ok")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)

	// joss_arr_set_i64 / joss_arr_set_str (rcx = arrPtr, rdx = idx, r8 = val64)
	b.defineLabel("joss_arr_set_i64")
	b.defineLabel("joss_arr_set_str")
	b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x40, 0x00) // cmp rdx, 0x400000 (string pointer key on mixed map?)
	b.emitJgeLabel("joss_map_set_i64")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".arr_set_leaf_ret")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".arr_set_leaf_ret")
	b.emitUnboxRCXMapArr(".arr_set_leaf_ret", ".arr_set_unboxed")
	// If rcx is a Map (magic marker 0x4A4F53534D415021), delegate to joss_map_set_i64
	b.emitBytes(0x49, 0xBA)
	b.emitU64(0x4A4F53534D415021)
	b.emitBytes(0x4C, 0x39, 0x11) // cmp [rcx], r10
	b.emitJeLabel("joss_map_set_i64")
	b.emitBytes(0x48, 0x85, 0xD2) // test rdx, rdx
	b.emitJlLabel(".arr_set_leaf_ret")
	b.emitBytes(0x48, 0x3B, 0x51, 0x08) // cmp rdx, [rcx + 8] (idx vs cap)
	b.emitJgeLabel(".arr_set_need_grow")
	// Fast leaf path: idx < cap
	b.emitBytes(0x48, 0x8D, 0x42, 0x01) // lea rax, [rdx + 1]
	b.emitBytes(0x48, 0x3B, 0x01)       // cmp rax, [rcx + 0]
	b.emitJleLabel(".arr_set_fast_store")
	b.emitBytes(0x48, 0x89, 0x01) // mov [rcx + 0], rax (len = idx + 1)
	b.defineLabel(".arr_set_fast_store")
	b.emitBytes(0x4C, 0x8B, 0x49, 0x10) // mov r9, [rcx + 16] (dataPtr)
	b.emitBytes(0x4D, 0x89, 0x04, 0xD1) // mov [r9 + rdx*8], r8
	b.defineLabel(".arr_set_leaf_ret")
	b.emitBytes(0xC3) // ret
	b.defineLabel(".arr_set_need_grow")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12..r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)                         // sub rsp, 32
	b.emitBytes(0x49, 0x89, 0xCC)                               // mov r12, rcx (arrPtr)
	b.emitBytes(0x49, 0x89, 0xD5)                               // mov r13, rdx (idx)
	b.emitBytes(0x4D, 0x89, 0xC6)                               // mov r14, r8  (val64)
	b.emitBytes(0x49, 0x8D, 0x55, 0x01)                         // lea rdx, [r13 + 1] (minCap)
	b.emitBytes(0x4C, 0x89, 0xE1)                               // mov rcx, r12
	b.emitCallLabel("__joss_arr_ensure_cap")
	b.emitBytes(0x49, 0x8D, 0x45, 0x01) // lea rax, [r13 + 1]
	b.emitBytes(0x49, 0x3B, 0x04, 0x24) // cmp rax, [r12 + 0]
	b.emitJleLabel(".arr_set_grow_write")
	b.emitBytes(0x49, 0x89, 0x04, 0x24) // mov [r12 + 0], rax
	b.defineLabel(".arr_set_grow_write")
	b.emitBytes(0x4D, 0x8B, 0x4C, 0x24, 0x10)                   // mov r9, [r12 + 16] (dataPtr)
	b.emitBytes(0x4F, 0x89, 0x34, 0xE9)                         // mov [r9 + r13*8], r14
	b.emitBytes(0x48, 0x83, 0xC4, 0x20)                         // add rsp, 32
	b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C) // pop r15..r12
	b.emitBytes(0x5D, 0xC3)
}

func (b *MachineCodeBuilder) emitValueLengthAndTypeHelpers() {
	if b.usesExtendedStdlib || b.hasRelocTarget("joss_arr_len", "joss_map_len", "fn_joss_map_len", "fn_len", "fn_count") {
		// joss_arr_len(rcx = arrPtr) -> rax = len
		b.defineLabel("joss_arr_len")
		b.defineLabel("joss_map_len")
		b.defineLabel("fn_joss_map_len")
		b.defineLabel("fn_len")
		b.defineLabel("fn_count")
		b.emitBytes(0x31, 0xC0)       // xor eax, eax
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".arr_len_done")
		b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
		b.emitJlLabel(".arr_len_done")
		b.emitUnboxRCXMapArr(".arr_len_done", ".arr_len_unboxed")
		b.emitBytes(0x49, 0xBA)
		b.emitU64(0x4A4F53534D415021)
		b.emitBytes(0x4C, 0x39, 0x11) // cmp [rcx], r10
		b.emitJeLabel(".arr_len_map")
		b.emitBytes(0x48, 0x8B, 0x01) // mov rax, [rcx + 0] (array len)
		b.emitJmpLabel(".arr_len_done")
		b.defineLabel(".arr_len_map")
		b.emitBytes(0x48, 0x8B, 0x41, 0x08) // mov rax, [rcx + 8] (map count)
		b.defineLabel(".arr_len_done")
		b.emitBytes(0xC3)
	}

	// fn_strlen(rcx = strPtr) -> rax = UTF-8 rune count (skipping 10xxxxxx continuation bytes)
	if b.usesExtendedStdlib || b.hasRelocTarget("fn_strlen") {
		b.defineLabel("fn_strlen")
		b.emitBytes(0x31, 0xC0)                               // xor eax, eax
		b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
		b.emitJlLabel(".utf8_strlen_done")
		b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
		b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
		b.emitJneLabel(".utf8_strlen_done")
		b.emitBytes(0x4C, 0x8B, 0x01) // mov r8, [rcx]
		b.emitBytes(0x49, 0xB9)
		b.emitU64(0x8192A3B400000008)
		b.emitBytes(0x4D, 0x39, 0xC8)
		b.emitJneLabel(".utf8_strlen_loop")
		b.emitBytes(0x48, 0x8B, 0x41, 0x10, 0xC3) // binary length is byte length
		b.defineLabel(".utf8_strlen_loop")
		b.emitBytes(0x0F, 0xB6, 0x11) // movzx edx, byte ptr [rcx]
		b.emitBytes(0x85, 0xD2)       // test edx, edx
		b.emitJeLabel(".utf8_strlen_done")
		b.emitBytes(0x48, 0xFF, 0xC1)      // inc rcx
		b.emitBytes(0x80, 0xE2, 0xC0)      // and dl, 0xC0
		b.emitBytes(0x80, 0xFA, 0x80)      // cmp dl, 0x80
		b.emitJeLabel(".utf8_strlen_loop") // continuation byte: do not increment rune count
		b.emitBytes(0x48, 0xFF, 0xC0)      // inc rax
		b.emitJmpLabel(".utf8_strlen_loop")
		b.defineLabel(".utf8_strlen_done")
		b.emitBytes(0xC3)
	}

	// fn_abs(rcx = val) -> rax = abs(val)
	if b.usesExtendedStdlib || b.hasRelocTarget("fn_abs", "fn_min", "fn_max") {
		b.defineLabel("fn_abs")
		b.emitBytes(0x48, 0x89, 0xC8) // mov rax, rcx
		b.emitBytes(0x48, 0x99)       // cqo
		b.emitBytes(0x48, 0x31, 0xD0) // xor rax, rdx
		b.emitBytes(0x48, 0x29, 0xD0) // sub rax, rdx
		b.emitBytes(0xC3)

		// fn_min(rcx = a, rdx = b) -> rax = min(a, b)
		b.defineLabel("fn_min")
		b.emitBytes(0x48, 0x89, 0xC8)       // mov rax, rcx
		b.emitBytes(0x48, 0x39, 0xD0)       // cmp rax, rdx
		b.emitBytes(0x48, 0x0F, 0x4F, 0xC2) // cmovg rax, rdx
		b.emitBytes(0xC3)

		// fn_max(rcx = a, rdx = b) -> rax = max(a, b)
		b.defineLabel("fn_max")
		b.emitBytes(0x48, 0x89, 0xC8)       // mov rax, rcx
		b.emitBytes(0x48, 0x39, 0xD0)       // cmp rax, rdx
		b.emitBytes(0x48, 0x0F, 0x4C, 0xC2) // cmovl rax, rdx
		b.emitBytes(0xC3)
	}

	// fn_intval(rcx = val) -> rax = integer value (unboxes JossBoxedValue or parses ASCII if string pointer >= 0x10000)
	if b.usesExtendedStdlib || b.hasRelocTarget("fn_intval") {
		b.defineLabel("fn_intval")
		b.emitBytes(0x48, 0x89, 0xC8)                         // mov rax, rcx
		b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
		b.emitJlLabel(".intval_done")
		b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
		b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
		b.emitJneLabel(".intval_done")
		b.emitBytes(0x4C, 0x8B, 0x11)                         // mov r10, [rcx]
		b.emitBytes(0x4D, 0x89, 0xD3)                         // mov r11, r10
		b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
		b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
		b.emitJneLabel(".intval_not_boxed")
		b.emitBytes(0x44, 0x89, 0xD0)       // mov eax, r10d (tag)
		b.emitBytes(0x48, 0x8B, 0x49, 0x08) // mov rcx, [rcx + 8] (payload)
		if b.prog != nil && b.prog.Functions["__joss_decimal_to_int"] != nil {
			b.emitBytes(0x83, 0xF8, nativeDecimalTag)
			b.emitJeLabel("fn___joss_decimal_to_int")
		}
		b.emitBytes(0x83, 0xF8, 0x02) // cmp eax, 2 (JOSS_TAG_FLOAT)
		b.emitJneLabel(".intval_not_float")
		b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xC1) // movq xmm0, rcx (IEEE-754 payload)
		b.emitBytes(0xF2, 0x48, 0x0F, 0x2C, 0xC0) // cvttsd2si rax, xmm0
		b.emitJmpLabel(".intval_done")
		b.defineLabel(".intval_not_float")
		b.emitBytes(0x83, 0xF8, 0x04) // cmp eax, 4 (JOSS_TAG_STRING)
		b.emitJeLabel(".intval_boxed_str")
		b.emitBytes(0x83, 0xF8, 0x00) // cmp eax, 0 (JOSS_TAG_NULL)
		b.emitJeLabel(".intval_boxed_null")
		b.emitBytes(0x48, 0x89, 0xC8) // mov rax, rcx (INT / BOOL payload)
		b.emitJmpLabel(".intval_done")
		b.defineLabel(".intval_boxed_null")
		b.emitBytes(0x31, 0xC0) // xor eax, eax
		b.emitJmpLabel(".intval_done")
		b.defineLabel(".intval_boxed_str")
		b.emitBytes(0x48, 0x89, 0xC8)                         // mov rax, rcx
		b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
		b.emitJlLabel(".intval_done")
		b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
		b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
		b.emitJneLabel(".intval_done")
		b.defineLabel(".intval_not_boxed")
		b.emitBytes(0x31, 0xC0)                         // xor eax, eax (acc = 0)
		b.emitBytes(0x41, 0xB8, 0x01, 0x00, 0x00, 0x00) // mov r8d, 1 (sign = 1)
		b.defineLabel(".intval_skip_ws")
		b.emitBytes(0x0F, 0xB6, 0x11) // movzx edx, byte ptr [rcx]
		b.emitBytes(0x80, 0xFA, 0x20) // cmp dl, ' '
		b.emitJeLabel(".intval_ws_next")
		b.emitBytes(0x80, 0xFA, 0x09) // cmp dl, '\t'
		b.emitJeLabel(".intval_ws_next")
		b.emitBytes(0x80, 0xFA, 0x0D) // cmp dl, '\r'
		b.emitJneLabel(".intval_check_sign")
		b.defineLabel(".intval_ws_next")
		b.emitBytes(0x48, 0xFF, 0xC1) // inc rcx
		b.emitJmpLabel(".intval_skip_ws")
		b.defineLabel(".intval_check_sign")
		b.emitBytes(0x80, 0xFA, 0x2D) // cmp dl, '-'
		b.emitJneLabel(".intval_check_plus")
		b.emitBytes(0x49, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF) // mov r8, -1
		b.emitBytes(0x48, 0xFF, 0xC1)                         // inc rcx
		b.emitJmpLabel(".intval_loop")
		b.defineLabel(".intval_check_plus")
		b.emitBytes(0x80, 0xFA, 0x2B) // cmp dl, '+'
		b.emitJneLabel(".intval_loop")
		b.emitBytes(0x48, 0xFF, 0xC1) // inc rcx
		b.defineLabel(".intval_loop")
		b.emitBytes(0x0F, 0xB6, 0x11) // movzx edx, byte ptr [rcx]
		b.emitBytes(0x80, 0xEA, 0x30) // sub dl, '0'
		b.emitBytes(0x80, 0xFA, 0x09) // cmp dl, 9
		b.emitJaLabel(".intval_apply_sign")
		b.emitBytes(0x48, 0x6B, 0xC0, 0x0A) // imul rax, rax, 10
		b.emitBytes(0x48, 0x01, 0xD0)       // add rax, rdx
		b.emitBytes(0x48, 0xFF, 0xC1)       // inc rcx
		b.emitJmpLabel(".intval_loop")
		b.defineLabel(".intval_apply_sign")
		b.emitBytes(0x49, 0x0F, 0xAF, 0xC0) // imul rax, r8
		b.defineLabel(".intval_done")
		b.emitBytes(0xC3)
	}

	// fn_boolval(rcx = val) -> rax = bool(val)
	if b.usesExtendedStdlib || b.hasRelocTarget("fn_boolval") {
		b.defineLabel("fn_boolval")
		b.emitBytes(0x31, 0xC0)       // xor eax, eax
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitBytes(0x0F, 0x95, 0xC0) // setne al
		b.emitBytes(0xC3)
	}

	// joss_is_map / fn_is_map(rcx = val) -> rax = 1 if JossMap header magic matches, 0 otherwise
	b.emitExtendedValueKindAndFloatval()
}

func (b *MachineCodeBuilder) emitTypeCheckHelpers() {
	b.defineLabel("joss_is_map")
	b.defineLabel("fn_is_map")
	b.emitBytes(0x45, 0x31, 0xD2)                         // xor r10d, r10d
	b.emitBytes(0x48, 0x89, 0xC8)                         // mov rax, rcx
	b.emitBytes(0x48, 0x81, 0xF8, 0x00, 0x00, 0x40, 0x00) // cmp rax, 0x400000
	b.emitJlLabel(".is_map_ret")
	b.emitBytes(0x49, 0x89, 0xC3)       // mov r11, rax
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".is_map_ret")
	b.emitBytes(0x48, 0xF7, 0xC0, 0x07, 0x00, 0x00, 0x00) // test rax, 7
	b.emitJneLabel(".is_map_ret")
	b.emitBytes(0x4C, 0x8B, 0x08)                         // mov r9, [rax]
	b.emitBytes(0x4D, 0x89, 0xCB)                         // mov r11, r9
	b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
	b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
	b.emitJneLabel(".is_map_check_raw")
	b.emitBytes(0x41, 0x83, 0xF9, 0x06) // cmp r9d, 6 (JOSS_TAG_MAP)
	b.emitJeLabel(".is_map_yes")
	b.emitBytes(0x41, 0x83, 0xF9, 0x07) // cmp r9d, 7 (JOSS_TAG_OBJECT)
	b.emitJeLabel(".is_map_yes")
	b.emitJmpLabel(".is_map_ret")
	b.defineLabel(".is_map_check_raw")
	b.emitBytes(0x49, 0xBB, 0x02, 0x50, 0x05, 0x4A, 0x02, 0x50, 0x05, 0x4A) // mov r11, 0x4A0550024A055002
	b.emitBytes(0x4C, 0x39, 0x18)                                           // cmp [rax], r11
	b.emitJeLabel(".is_map_yes")
	b.emitBytes(0x49, 0xBB, 0x21, 0x50, 0x41, 0x4D, 0x53, 0x53, 0x4F, 0x4A) // mov r11, 0x4A4F53534D415021
	b.emitBytes(0x4C, 0x39, 0x18)                                           // cmp [rax], r11
	b.emitJneLabel(".is_map_ret")
	b.defineLabel(".is_map_yes")
	b.emitBytes(0x41, 0xBA, 0x01, 0x00, 0x00, 0x00) // mov r10d, 1
	b.defineLabel(".is_map_ret")
	b.emitBytes(0x4C, 0x89, 0xD0) // mov rax, r10
	b.emitBytes(0xC3)

	// joss_is_array / fn_is_array(rcx = val) -> rax = 1 if valid non-map JossArray header, 0 otherwise
	b.defineLabel("joss_is_array")
	b.defineLabel("fn_is_array")
	b.emitBytes(0x45, 0x31, 0xD2)                         // xor r10d, r10d
	b.emitBytes(0x48, 0x89, 0xC8)                         // mov rax, rcx
	b.emitBytes(0x48, 0x81, 0xF8, 0x00, 0x00, 0x40, 0x00) // cmp rax, 0x400000
	b.emitJlLabel(".is_arr_ret")
	b.emitBytes(0x49, 0x89, 0xC3)       // mov r11, rax
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".is_arr_ret")
	b.emitBytes(0x48, 0xF7, 0xC0, 0x07, 0x00, 0x00, 0x00) // test rax, 7
	b.emitJneLabel(".is_arr_ret")
	b.emitBytes(0x4C, 0x8B, 0x08)                         // mov r9, [rax]
	b.emitBytes(0x4D, 0x89, 0xCB)                         // mov r11, r9
	b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
	b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
	b.emitJneLabel(".is_arr_check_raw")
	b.emitBytes(0x41, 0x83, 0xF9, 0x05) // cmp r9d, 5 (JOSS_TAG_ARRAY)
	b.emitJeLabel(".is_arr_yes")
	b.emitJmpLabel(".is_arr_ret")
	b.defineLabel(".is_arr_check_raw")
	b.emitBytes(0x49, 0xBB, 0x01, 0x40, 0x1A, 0xA1, 0x01, 0x40, 0x1A, 0xA1) // mov r11, 0xA11A4001A11A4001
	b.emitBytes(0x4C, 0x39, 0x18)                                           // cmp [rax], r11
	b.emitJeLabel(".is_arr_yes")
	b.emitBytes(0x48, 0x8B, 0x08)       // mov rcx, [rax + 0] (len)
	b.emitBytes(0x48, 0x8B, 0x50, 0x08) // mov rdx, [rax + 8] (cap)
	b.emitBytes(0x48, 0x83, 0xFA, 0x01) // cmp rdx, 1
	b.emitJlLabel(".is_arr_ret")
	b.emitBytes(0x48, 0x81, 0xFA, 0x00, 0x00, 0x10, 0x00) // cmp rdx, 0x100000
	b.emitJgeLabel(".is_arr_ret")
	b.emitBytes(0x48, 0x83, 0xF9, 0x00) // cmp rcx, 0
	b.emitJlLabel(".is_arr_ret")
	b.emitBytes(0x48, 0x39, 0xCA) // cmp rdx, rcx (reject if cap < len)
	b.emitJlLabel(".is_arr_ret")
	b.defineLabel(".is_arr_yes")
	b.emitBytes(0x41, 0xBA, 0x01, 0x00, 0x00, 0x00) // mov r10d, 1
	b.defineLabel(".is_arr_ret")
	b.emitBytes(0x4C, 0x89, 0xD0) // mov rax, r10
	b.emitBytes(0xC3)

	// fn_is_string(rcx = val) -> rax = 1 if string/boxed-string pointer, 0 otherwise
	b.defineLabel("fn_is_string")
	b.emitBytes(0x56)                                     // push rsi
	b.emitBytes(0x48, 0x89, 0xCE)                         // mov rsi, rcx
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".is_str_false")
	b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".is_str_false")
	b.emitBytes(0x48, 0x83, 0xEC, 0x20) // sub rsp, 32
	b.emitCallLabel("fn_is_array")
	b.emitBytes(0x48, 0x83, 0xC4, 0x20) // add rsp, 32
	b.emitBytes(0x48, 0x85, 0xC0)       // test rax, rax
	b.emitJneLabel(".is_str_false")
	b.emitBytes(0x48, 0x89, 0xF1)                                           // mov rcx, rsi
	b.emitBytes(0x4C, 0x8B, 0x11)                                           // mov r10, [rcx]
	b.emitBytes(0x49, 0xBB, 0x21, 0x50, 0x41, 0x4D, 0x53, 0x53, 0x4F, 0x4A) // mov r11, 0x4A4F53534D415021
	b.emitBytes(0x4D, 0x39, 0xDA)                                           // cmp r10, r11
	b.emitJeLabel(".is_str_false")
	b.emitBytes(0x49, 0xBB, 0x02, 0x50, 0x05, 0x4A, 0x02, 0x50, 0x05, 0x4A) // mov r11, 0x4A0550024A055002
	b.emitBytes(0x4D, 0x39, 0xDA)                                           // cmp r10, r11
	b.emitJeLabel(".is_str_false")
	b.emitBytes(0x49, 0xBB, 0x01, 0x40, 0x1A, 0xA1, 0x01, 0x40, 0x1A, 0xA1) // mov r11, 0xA11A4001A11A4001
	b.emitBytes(0x4D, 0x39, 0xDA)                                           // cmp r10, r11
	b.emitJeLabel(".is_str_false")
	b.emitBytes(0x4D, 0x89, 0xD3)                         // mov r11, r10
	b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
	b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
	b.emitJneLabel(".is_str_plain")
	b.emitBytes(0x41, 0x83, 0xFA, 0x04) // cmp r10d, 4 (JOSS_TAG_STRING)
	b.emitJeLabel(".is_str_plain")
	b.emitBytes(0x41, 0x83, 0xFA, 0x08) // cmp r10d, 8 (JOSS_TAG_BYTES)
	b.emitJneLabel(".is_str_false")
	b.defineLabel(".is_str_plain")
	b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00) // mov eax, 1
	b.emitJmpLabel(".is_str_done")
	b.defineLabel(".is_str_false")
	b.emitBytes(0x31, 0xC0) // xor eax, eax
	b.defineLabel(".is_str_done")
	b.emitBytes(0x5E) // pop rsi
	b.emitBytes(0xC3)

	// fn_is_int(rcx = val) -> rax = 1 if unboxed int (< 0x400000 or high bits != 0) or boxed int (0x8192A3B400000001), 0 otherwise
	b.defineLabel("fn_is_int")
	b.emitBytes(0x31, 0xC0)                               // xor eax, eax
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".is_int_true")
	b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".is_int_true")
	b.emitBytes(0x4C, 0x8B, 0x11) // mov r10, [rcx]
	b.emitBytes(0x49, 0xBB)       // movabs r11, 0x8192A3B400000001
	b.emitU64(0x8192A3B400000001)
	b.emitBytes(0x4D, 0x39, 0xDA) // cmp r10, r11
	b.emitJneLabel(".is_int_done")
	b.defineLabel(".is_int_true")
	b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00) // mov eax, 1
	b.defineLabel(".is_int_done")
	b.emitBytes(0xC3)
}

func (b *MachineCodeBuilder) emitExtendedValueKindAndFloatval() {
	// fn___joss_value_kind(rcx = tagged/mixed value) -> rax = canonical kind.
	// Policy stays in std/mem/value_semantics.joss; this exposes representation only.
	if b.usesExtendedStdlib || b.hasRelocTarget("fn___joss_value_kind") {
		b.defineLabel("fn___joss_value_kind")
		b.emitBytes(0x56)             // push rsi
		b.emitBytes(0x48, 0x89, 0xCE) // mov rsi, rcx
		b.emitBytes(0x48, 0x85, 0xF6) // test rsi, rsi
		b.emitJeLabel(".value_kind_null")
		b.emitCallLabel("fn_is_map")
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJneLabel(".value_kind_map")
		b.emitBytes(0x48, 0x89, 0xF1) // mov rcx, rsi
		b.emitCallLabel("fn_is_array")
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJneLabel(".value_kind_array")
		b.emitBytes(0x48, 0x89, 0xF1)                         // mov rcx, rsi
		b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
		b.emitJlLabel(".value_kind_int")
		b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
		b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
		b.emitJneLabel(".value_kind_int")
		b.emitBytes(0x4C, 0x8B, 0x11)                         // mov r10, [rcx]
		b.emitBytes(0x4D, 0x89, 0xD3)                         // mov r11, r10
		b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
		b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
		b.emitJneLabel(".value_kind_string")
		b.emitBytes(0x45, 0x89, 0xD3)       // mov r11d, r10d (tag)
		b.emitBytes(0x41, 0x83, 0xFB, 0x03) // cmp r11d, 3
		b.emitJeLabel(".value_kind_bool")
		b.emitBytes(0x41, 0x83, 0xFB, 0x02) // cmp r11d, 2
		b.emitJeLabel(".value_kind_float")
		b.emitBytes(0x41, 0x83, 0xFB, 0x04) // cmp r11d, 4
		b.emitJeLabel(".value_kind_string")
		b.emitBytes(0x41, 0x83, 0xFB, 0x08) // cmp r11d, 8
		b.emitJeLabel(".value_kind_string")
		b.emitBytes(0x41, 0x83, 0xFB, 0x00) // cmp r11d, 0
		b.emitJeLabel(".value_kind_null")
		b.emitBytes(0x41, 0x83, 0xFB, 0x01) // cmp r11d, 1
		b.emitJeLabel(".value_kind_int")
		b.emitBytes(0x41, 0x83, 0xFB, nativeDecimalTag)
		b.emitJeLabel(".value_kind_decimal")
		b.emitBytes(0xB8, 0x08, 0x00, 0x00, 0x00) // mov eax, 8
		b.emitJmpLabel(".value_kind_done")
		b.defineLabel(".value_kind_null")
		b.emitBytes(0x31, 0xC0) // xor eax, eax
		b.emitJmpLabel(".value_kind_done")
		b.defineLabel(".value_kind_int")
		b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00)
		b.emitJmpLabel(".value_kind_done")
		b.defineLabel(".value_kind_float")
		b.emitBytes(0xB8, 0x02, 0x00, 0x00, 0x00)
		b.emitJmpLabel(".value_kind_done")
		b.defineLabel(".value_kind_bool")
		b.emitBytes(0xB8, 0x03, 0x00, 0x00, 0x00)
		b.emitJmpLabel(".value_kind_done")
		b.defineLabel(".value_kind_decimal")
		b.emitBytes(0xB8, nativeDecimalTag, 0x00, 0x00, 0x00)
		b.emitJmpLabel(".value_kind_done")
		b.defineLabel(".value_kind_string")
		b.emitBytes(0xB8, 0x04, 0x00, 0x00, 0x00)
		b.emitJmpLabel(".value_kind_done")
		b.defineLabel(".value_kind_array")
		b.emitBytes(0xB8, 0x06, 0x00, 0x00, 0x00)
		b.emitJmpLabel(".value_kind_done")
		b.defineLabel(".value_kind_map")
		b.emitBytes(0xB8, 0x07, 0x00, 0x00, 0x00)
		b.defineLabel(".value_kind_done")
		b.emitBytes(0x5E) // pop rsi
		b.emitBytes(0xC3)
	}

	// fn_floatval(rcx = intVal) -> rax = float64 bits
	if b.usesExtendedStdlib || b.hasRelocTarget("fn_floatval") {
		b.defineLabel("fn_floatval")
		b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC1) // cvtsi2sd xmm0, rcx
		b.emitBytes(0x66, 0x48, 0x0F, 0x7E, 0xC0) // movq rax, xmm0
		b.emitBytes(0xC3)
	}
	b.emitExtendedRuntimeAndExceptions()
}

func (b *MachineCodeBuilder) emitExtendedMiscBuiltins() {
	// fn_floatval_str(rcx = strPtr) -> rax = float64 bits parsed from ASCII decimal string
	b.defineLabel("fn_floatval_str")
	b.emitBytes(0x31, 0xC0)                               // xor eax, eax
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".fval_str_done")
	b.emitBytes(0x41, 0xB8, 0x01, 0x00, 0x00, 0x00) // mov r8d, 1 (sign = 1)
	b.defineLabel(".fval_skip_ws")
	b.emitBytes(0x0F, 0xB6, 0x11) // movzx edx, byte ptr [rcx]
	b.emitBytes(0x80, 0xFA, 0x20) // cmp dl, ' '
	b.emitJeLabel(".fval_ws_next")
	b.emitBytes(0x80, 0xFA, 0x09) // cmp dl, '\t'
	b.emitJeLabel(".fval_ws_next")
	b.emitBytes(0x80, 0xFA, 0x0D) // cmp dl, '\r'
	b.emitJneLabel(".fval_check_sign")
	b.defineLabel(".fval_ws_next")
	b.emitBytes(0x48, 0xFF, 0xC1) // inc rcx
	b.emitJmpLabel(".fval_skip_ws")
	b.defineLabel(".fval_check_sign")
	b.emitBytes(0x80, 0xFA, 0x2D) // cmp dl, '-'
	b.emitJneLabel(".fval_check_plus")
	b.emitBytes(0x49, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF) // mov r8, -1
	b.emitBytes(0x48, 0xFF, 0xC1)                         // inc rcx
	b.emitJmpLabel(".fval_int_loop")
	b.defineLabel(".fval_check_plus")
	b.emitBytes(0x80, 0xFA, 0x2B) // cmp dl, '+'
	b.emitJneLabel(".fval_int_loop")
	b.emitBytes(0x48, 0xFF, 0xC1) // inc rcx
	b.defineLabel(".fval_int_loop")
	b.emitBytes(0x0F, 0xB6, 0x11) // movzx edx, byte ptr [rcx]
	b.emitBytes(0x80, 0xEA, 0x30) // sub dl, '0'
	b.emitBytes(0x80, 0xFA, 0x09) // cmp dl, 9
	b.emitJaLabel(".fval_check_dot")
	b.emitBytes(0x48, 0x6B, 0xC0, 0x0A) // imul rax, rax, 10
	b.emitBytes(0x48, 0x01, 0xD0)       // add rax, rdx
	b.emitBytes(0x48, 0xFF, 0xC1)       // inc rcx
	b.emitJmpLabel(".fval_int_loop")
	b.defineLabel(".fval_check_dot")
	b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC0) // cvtsi2sd xmm0, rax (intPart)
	b.emitBytes(0x80, 0x39, 0x2E)             // cmp byte ptr [rcx], '.'
	b.emitJneLabel(".fval_apply_sign")
	b.emitBytes(0x48, 0xFF, 0xC1)                   // inc rcx
	b.emitBytes(0x45, 0x31, 0xC9)                   // xor r9d, r9d (fracAcc = 0)
	b.emitBytes(0x41, 0xBA, 0x01, 0x00, 0x00, 0x00) // mov r10d, 1 (fracScale = 1)
	b.defineLabel(".fval_frac_loop")
	b.emitBytes(0x0F, 0xB6, 0x11) // movzx edx, byte ptr [rcx]
	b.emitBytes(0x80, 0xEA, 0x30) // sub dl, '0'
	b.emitBytes(0x80, 0xFA, 0x09) // cmp dl, 9
	b.emitJaLabel(".fval_frac_done")
	b.emitBytes(0x4D, 0x6B, 0xC9, 0x0A) // imul r9, r9, 10
	b.emitBytes(0x49, 0x01, 0xD1)       // add r9, rdx
	b.emitBytes(0x4D, 0x6B, 0xD2, 0x0A) // imul r10, r10, 10
	b.emitBytes(0x48, 0xFF, 0xC1)       // inc rcx
	b.emitJmpLabel(".fval_frac_loop")
	b.defineLabel(".fval_frac_done")
	b.emitBytes(0xF2, 0x49, 0x0F, 0x2A, 0xC9) // cvtsi2sd xmm1, r9 (fracAcc)
	b.emitBytes(0xF2, 0x49, 0x0F, 0x2A, 0xD2) // cvtsi2sd xmm2, r10 (fracScale)
	b.emitBytes(0xF2, 0x0F, 0x5E, 0xCA)       // divsd xmm1, xmm2
	b.emitBytes(0xF2, 0x0F, 0x58, 0xC1)       // addsd xmm0, xmm1
	b.defineLabel(".fval_apply_sign")
	b.emitBytes(0xF2, 0x49, 0x0F, 0x2A, 0xC8) // cvtsi2sd xmm1, r8 (sign)
	b.emitBytes(0xF2, 0x0F, 0x59, 0xC1)       // mulsd xmm0, xmm1
	b.emitBytes(0x66, 0x48, 0x0F, 0x7E, 0xC0) // movq rax, xmm0
	b.defineLabel(".fval_str_done")
	b.emitBytes(0xC3)

	// fn_array_pop(rcx = arrPtr) -> rax = last element (value semantics)
	b.defineLabel("fn_array_pop")
	b.emitBytes(0x31, 0xC0)       // xor eax, eax
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".arr_pop_done")
	b.emitBytes(0x48, 0x8B, 0x11)       // mov rdx, [rcx + 0] (len)
	b.emitBytes(0x48, 0x85, 0xD2)       // test rdx, rdx
	b.emitJleLabel(".arr_pop_done")     // if len <= 0, return 0
	b.emitBytes(0x48, 0xFF, 0xCA)       // dec rdx
	b.emitBytes(0x4C, 0x8B, 0x41, 0x10) // mov r8, [rcx + 16] (dataPtr)
	b.emitBytes(0x49, 0x8B, 0x04, 0xD0) // mov rax, [r8 + rdx*8]
	b.defineLabel(".arr_pop_done")
	b.emitBytes(0xC3)

	// joss_map_len(rcx = mapPtr) -> rax = count of keys in O(1)
	b.defineLabel("fn_joss_map_len")
	b.defineLabel("joss_map_len")
	b.emitBytes(0x31, 0xC0)       // xor eax, eax
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".map_len_done")
	b.emitBytes(0x48, 0x8B, 0x41, 0x08) // mov rax, [rcx + 8] (count)
	b.defineLabel(".map_len_done")
	b.emitBytes(0xC3)

	// fn_microtime(rcx = asFloat) -> rax = float64 bits (seconds)
	b.defineLabel("fn_microtime")
	if b.target.OS == "linux" || b.target.OS == "android" {
		// Linux x86-64: syscall 228 (sys_clock_gettime(CLOCK_MONOTONIC=1, rsp-16))
		b.emitBytes(0x48, 0x83, 0xEC, 0x18)                                     // sub rsp, 24
		b.emitBytes(0xBF, 0x01, 0x00, 0x00, 0x00)                               // mov edi, 1 (CLOCK_MONOTONIC)
		b.emitBytes(0x48, 0x8D, 0x74, 0x24, 0x08)                               // lea rsi, [rsp + 8] (timespec)
		b.emitBytes(0xB8, 0xE4, 0x00, 0x00, 0x00)                               // mov eax, 228 (sys_clock_gettime)
		b.emitBytes(0x0F, 0x05)                                                 // syscall
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 0x08)                               // mov rax, [rsp + 8] (sec)
		b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC0)                               // cvtsi2sd xmm0, rax
		b.emitBytes(0x48, 0x8B, 0x4C, 0x24, 0x10)                               // mov rcx, [rsp + 16] (nsec)
		b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC9)                               // cvtsi2sd xmm1, rcx
		b.emitBytes(0x48, 0xB8, 0x00, 0x00, 0x00, 0x00, 0x65, 0xCD, 0xCD, 0x41) // mov rax, 0x41CDCD6500000000 (1e9)
		b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xD0)                               // movq xmm2, rax
		b.emitBytes(0xF2, 0x0F, 0x5E, 0xCA)                                     // divsd xmm1, xmm2 (nsec / 1e9)
		b.emitBytes(0xF2, 0x0F, 0x58, 0xC1)                                     // addsd xmm0, xmm1 (sec + nsec/1e9)
		b.emitBytes(0x66, 0x48, 0x0F, 0x7E, 0xC0)                               // movq rax, xmm0
		b.emitBytes(0x48, 0x83, 0xC4, 0x18)                                     // add rsp, 24
		b.emitBytes(0xC3)
	} else if b.target.OS == "darwin" {
		// Darwin x86-64: syscall 0x2000074 (sys_gettimeofday(rsp+8, NULL))
		b.emitBytes(0x48, 0x83, 0xEC, 0x18)                                     // sub rsp, 24
		b.emitBytes(0x48, 0x8D, 0x7C, 0x24, 0x08)                               // lea rdi, [rsp + 8] (timeval: tv_sec, tv_usec)
		b.emitBytes(0x31, 0xF6)                                                 // xor esi, esi
		b.emitBytes(0xB8, 0x74, 0x00, 0x00, 0x02)                               // mov eax, 0x2000074 (Darwin sys_gettimeofday = 116)
		b.emitBytes(0x0F, 0x05)                                                 // syscall
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 0x08)                               // mov rax, [rsp + 8] (tv_sec)
		b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC0)                               // cvtsi2sd xmm0, rax
		b.emitBytes(0x48, 0x63, 0x4C, 0x24, 0x10)                               // movsxd rcx, dword ptr [rsp + 16] (tv_usec)
		b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC9)                               // cvtsi2sd xmm1, rcx
		b.emitBytes(0x48, 0xB8, 0x00, 0x00, 0x00, 0x00, 0x80, 0x84, 0x2E, 0x41) // mov rax, 0x412E848000000000 (1e6)
		b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xD0)                               // movq xmm2, rax
		b.emitBytes(0xF2, 0x0F, 0x5E, 0xCA)                                     // divsd xmm1, xmm2
		b.emitBytes(0xF2, 0x0F, 0x58, 0xC1)                                     // addsd xmm0, xmm1
		b.emitBytes(0x66, 0x48, 0x0F, 0x7E, 0xC0)                               // movq rax, xmm0
		b.emitBytes(0x48, 0x83, 0xC4, 0x18)                                     // add rsp, 24
		b.emitBytes(0xC3)
	} else {
		// Windows x86-64: Read 0x7FFE0014 (KUSER_SHARED_DATA SystemTime)
		b.emitBytes(0x48, 0xBA, 0x14, 0x00, 0xFE, 0x7F, 0x00, 0x00, 0x00, 0x00) // mov rdx, 0x7FFE0014
		b.emitBytes(0x48, 0x8B, 0x02)                                           // mov rax, [rdx]
		b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC0)                               // cvtsi2sd xmm0, rax
		b.emitBytes(0x48, 0xBA)                                                 // mov rdx, 1e7 (double)
		b.emitU64(0x416312D000000000)
		b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xCA) // movq xmm1, rdx
		b.emitBytes(0xF2, 0x0F, 0x5E, 0xC1)       // divsd xmm0, xmm1
		b.emitBytes(0x66, 0x48, 0x0F, 0x7E, 0xC0) // movq rax, xmm0
		b.emitBytes(0xC3)
	}
}

func (b *MachineCodeBuilder) emitExtendedRuntimeAndExceptions() {
	// fn_explode(rcx = delimPtr, rdx = strPtr) -> rax = arrPtr of substring pointers
	if b.hasRelocTarget("fn_explode") && !hasProgramFunction(b.prog, "explode") {
		b.defineLabel("fn_explode")
		b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
		b.emitBytes(0x53, 0x56, 0x57)                               // push rbx; push rsi; push rdi
		b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12..r15
		b.emitBytes(0x48, 0x83, 0xEC, 0x28)                         // sub rsp, 40
		b.emitBytes(0x48, 0x89, 0xCE)                               // mov rsi, rcx (delimPtr)
		b.emitBytes(0x48, 0x89, 0xD7)                               // mov rdi, rdx (strPtr)
		b.emitBytes(0x48, 0x81, 0xFE, 0x00, 0x00, 0x40, 0x00)       // cmp rsi, 0x400000
		b.emitJgeLabel(".explode_delim_ok")
		b.emitLeaRCXString("")
		b.emitBytes(0x48, 0x89, 0xCE) // mov rsi, rcx
		b.defineLabel(".explode_delim_ok")
		b.emitBytes(0x48, 0x81, 0xFF, 0x00, 0x00, 0x40, 0x00) // cmp rdi, 0x400000
		b.emitJgeLabel(".explode_str_ok")
		b.emitLeaRCXString("")
		b.emitBytes(0x48, 0x89, 0xCF) // mov rdi, rcx
		b.defineLabel(".explode_str_ok")
		// String literals live in read-only image data on Windows. Split a private
		// copy instead of writing NUL bytes into the caller's string.
		b.emitBytes(0x49, 0x89, 0xF4) // mov r12, rsi (save delimiter)
		b.emitBytes(0x49, 0x89, 0xFD) // mov r13, rdi (save source)
		b.emitBytes(0x4C, 0x89, 0xE9) // mov rcx, r13
		b.emitLeaRDXString("")
		b.emitCallLabel("joss_str_concat")
		b.emitBytes(0x48, 0x89, 0xC7) // mov rdi, rax (mutable copy)
		b.emitBytes(0x4C, 0x89, 0xE6) // mov rsi, r12 (restore delimiter)
		b.emitBytes(0x0F, 0xB6, 0x1E) // movzx ebx, byte ptr [rsi] (delimChar)
		// First pass: count occurrences of delimChar in strPtr to pre-allocate exact capacity
		b.emitBytes(0x48, 0x89, 0xF9)                   // mov rcx, rdi
		b.emitBytes(0x41, 0xB8, 0x01, 0x00, 0x00, 0x00) // mov r8d, 1 (tokenCount = 1)
		b.emitBytes(0x85, 0xDB)                         // test ebx, ebx
		b.emitJeLabel(".explode_count_done")
		b.defineLabel(".explode_count_loop")
		b.emitBytes(0x0F, 0xB6, 0x11) // movzx edx, byte ptr [rcx]
		b.emitBytes(0x85, 0xD2)       // test edx, edx
		b.emitJeLabel(".explode_count_done")
		b.emitBytes(0x39, 0xDA) // cmp edx, ebx
		b.emitJneLabel(".explode_count_next")
		b.emitBytes(0x49, 0xFF, 0xC0) // inc r8
		b.defineLabel(".explode_count_next")
		b.emitBytes(0x48, 0xFF, 0xC1) // inc rcx
		b.emitJmpLabel(".explode_count_loop")
		b.defineLabel(".explode_count_done")
		b.emitBytes(0x4C, 0x89, 0xC1)       // mov rcx, r8 (cap = tokenCount)
		b.emitBytes(0x48, 0x83, 0xF9, 0x08) // cmp rcx, 8
		b.emitJgeLabel(".explode_cap_ok")
		b.emitBytes(0x48, 0xC7, 0xC1, 0x08, 0x00, 0x00, 0x00) // mov rcx, 8
		b.defineLabel(".explode_cap_ok")
		b.emitBytes(0x49, 0x89, 0xCD)             // mov r13, rcx (save cap)
		b.emitBytes(0xB9, 0x18, 0x00, 0x00, 0x00) // mov ecx, 24 (arrHeader)
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x49, 0x89, 0xC4)       // mov r12, rax (arrPtr)
		b.emitBytes(0x4C, 0x89, 0xE9)       // mov rcx, r13
		b.emitBytes(0x48, 0xC1, 0xE1, 0x03) // shl rcx, 3 (cap * 8)
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x4D, 0x89, 0x6C, 0x24, 0x08) // mov [r12 + 8], r13 (arr.cap = cap)
		b.emitBytes(0x49, 0x89, 0x44, 0x24, 0x10) // mov [r12 + 16], rax (arr.dataPtr = dataPtr)
		b.emitBytes(0x49, 0x89, 0xC5)             // mov r13, rax (dataPtr)
		b.emitBytes(0x45, 0x31, 0xF6)             // xor r14d, r14d (outIdx = 0)
		b.emitBytes(0x49, 0x89, 0xFF)             // mov r15, rdi (cursor = strPtr)
		b.defineLabel(".explode_token_loop")
		b.emitBytes(0x4C, 0x89, 0xFA) // mov rdx, r15 (scan = cursor)
		b.defineLabel(".explode_scan_loop")
		b.emitBytes(0x0F, 0xB6, 0x0A) // movzx ecx, byte ptr [rdx]
		b.emitBytes(0x85, 0xC9)       // test ecx, ecx
		b.emitJeLabel(".explode_found_end")
		b.emitBytes(0x85, 0xDB) // test ebx, ebx
		b.emitJeLabel(".explode_scan_next")
		b.emitBytes(0x39, 0xD9) // cmp ecx, ebx
		b.emitJeLabel(".explode_found_end")
		b.defineLabel(".explode_scan_next")
		b.emitBytes(0x48, 0xFF, 0xC2) // inc rdx
		b.emitJmpLabel(".explode_scan_loop")
		b.defineLabel(".explode_found_end")
		b.emitBytes(0x41, 0x89, 0xC8) // mov r8d, ecx (save endByte: 0 or delimChar)
		b.emitBytes(0x48, 0x89, 0xD6) // mov rsi, rdx (endPtr)
		// Strip trailing '\r' when splitting by '\n' (CRLF normalization)
		b.emitBytes(0x83, 0xFB, 0x0A) // cmp ebx, 10 ('\n')
		b.emitJneLabel(".explode_store_tok")
		b.emitBytes(0x4C, 0x39, 0xFA) // cmp rdx, r15 (endPtr > cursor?)
		b.emitJleLabel(".explode_store_tok")
		b.emitBytes(0x80, 0x7A, 0xFF, 0x0D) // cmp byte ptr [rdx - 1], 13 ('\r')
		b.emitJneLabel(".explode_store_tok")
		b.emitBytes(0xC6, 0x42, 0xFF, 0x00) // mov byte ptr [rdx - 1], 0
		b.defineLabel(".explode_store_tok")
		b.emitBytes(0xC6, 0x06, 0x00)             // mov byte ptr [rsi], 0 (null-terminate token in-place)
		b.emitBytes(0x4F, 0x89, 0x7C, 0xF5, 0x00) // mov [r13 + r14*8], r15 (store token pointer)
		b.emitBytes(0x49, 0xFF, 0xC6)             // inc r14
		// Check if endByte was 0 (end of string)
		b.emitBytes(0x45, 0x85, 0xC0) // test r8d, r8d
		b.emitJeLabel(".explode_finish")
		b.emitBytes(0x4C, 0x8D, 0x7E, 0x01) // lea r15, [rsi + 1] (cursor = endPtr + 1)
		b.emitJmpLabel(".explode_token_loop")
		b.defineLabel(".explode_finish")
		b.emitBytes(0x4D, 0x89, 0x34, 0x24)                                           // mov [r12 + 0], r14 (arr.len = outIdx)
		b.emitBytes(0x4C, 0x89, 0xE0)                                                 // mov rax, r12 (return arrPtr)
		b.emitBytes(0x48, 0x83, 0xC4, 0x28)                                           // add rsp, 40
		b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E, 0x5B) // pop r15..r12, rdi, rsi, rbx
		b.emitBytes(0x5D, 0xC3)
	}

	// fn_file_get_contents(rcx = pathPtr) -> rax = strPtr
	if b.usesExtendedStdlib || b.programUsesAny("file_get_contents", "fn_file_get_contents", "__joss_file_get_bytes", "__joss_timezone_data") {
		b.defineLabel("fn_file_get_contents")
		if b.target.OS == "windows" {
			b.emitBytes(0x55, 0x48, 0x89, 0xE5)                   // push rbp; mov rbp, rsp
			b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56) // push rbx; push r12; push r13; push r14
			b.emitBytes(0x48, 0x83, 0xEC, 0x40)                   // sub rsp, 64 (16-byte aligned before call)
			b.emitBytes(0x49, 0x89, 0xCE)                         // mov r14, rcx (save pathPtr)
			b.emitBytes(0x31, 0xC0)                               // clear last-file-size for errors
			b.emitMovDataRAX(dataOffLastFileSize)
			b.emitBytes(0x49, 0x81, 0xFE, 0x00, 0x00, 0x01, 0x00) // cmp r14, 0x10000
			b.emitJlLabel(".fgc_win_fail")

			// Strip leading '/' or '\\' if present so relative paths work properly
			b.emitBytes(0x41, 0x80, 0x3E, 0x2F) // cmp byte ptr [r14], '/'
			b.emitBytes(0x75, 0x03)             // jne +3
			b.emitBytes(0x49, 0xFF, 0xC6)       // inc r14
			b.emitBytes(0x41, 0x80, 0x3E, 0x5C) // cmp byte ptr [r14], '\\'
			b.emitBytes(0x75, 0x03)             // jne +3
			b.emitBytes(0x49, 0xFF, 0xC6)       // inc r14
			b.emitBytes(0x4C, 0x89, 0xF1)       // mov rcx, r14

			// CreateFileA(pathPtr, GENERIC_READ=0x80000000, FILE_SHARE_READ=1, NULL=0, OPEN_EXISTING=3, FILE_ATTRIBUTE_NORMAL=0x80, NULL=0)
			b.emitBytes(0xBA, 0x00, 0x00, 0x00, 0x80)                         // mov edx, 0x80000000
			b.emitBytes(0x41, 0xB8, 0x07, 0x00, 0x00, 0x00)                   // mov r8d, 7 (FILE_SHARE_READ|WRITE|DELETE)
			b.emitBytes(0x45, 0x31, 0xC9)                                     // xor r9d, r9d
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x20, 0x03, 0x00, 0x00, 0x00) // mov qword ptr [rsp+32], 3
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x28, 0x80, 0x00, 0x00, 0x00) // mov qword ptr [rsp+40], 0x80
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x30, 0x00, 0x00, 0x00, 0x00) // mov qword ptr [rsp+48], 0
			b.emitMovRAXData(dataOffCreateFileA)
			b.emitBytes(0xFF, 0xD0)             // call rax
			b.emitBytes(0x48, 0x83, 0xF8, 0xFF) // cmp rax, -1 (INVALID_HANDLE_VALUE)
			b.emitJneLabel(".fgc_win_opened")

			// Fallback: If not found, check if relative path and retry with "../" prefix
			b.emitBytes(0x66, 0x41, 0x81, 0x3E, 0x2E, 0x2E) // cmp word ptr [r14], 0x2E2E ("..")
			b.emitJeLabel(".fgc_win_fail")
			b.emitBytes(0x41, 0x80, 0x7E, 0x01, 0x3A) // cmp byte ptr [r14 + 1], 0x3A (':')
			b.emitJeLabel(".fgc_win_fail")

			b.emitLeaRCXString("../")
			b.emitBytes(0x4C, 0x89, 0xF2) // mov rdx, r14
			b.emitCallLabel("joss_str_concat")
			b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax

			b.emitBytes(0xBA, 0x00, 0x00, 0x00, 0x80)                         // mov edx, 0x80000000
			b.emitBytes(0x41, 0xB8, 0x07, 0x00, 0x00, 0x00)                   // mov r8d, 7 (FILE_SHARE_READ|WRITE|DELETE)
			b.emitBytes(0x45, 0x31, 0xC9)                                     // xor r9d, r9d
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x20, 0x03, 0x00, 0x00, 0x00) // mov qword ptr [rsp+32], 3
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x28, 0x80, 0x00, 0x00, 0x00) // mov qword ptr [rsp+40], 0x80
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x30, 0x00, 0x00, 0x00, 0x00) // mov qword ptr [rsp+48], 0
			b.emitMovRAXData(dataOffCreateFileA)
			b.emitBytes(0xFF, 0xD0)             // call rax
			b.emitBytes(0x48, 0x83, 0xF8, 0xFF) // cmp rax, -1
			b.emitJeLabel(".fgc_win_fail")

			b.defineLabel(".fgc_win_opened")
			b.emitBytes(0x48, 0x89, 0xC3) // mov rbx, rax (hFile)
			// GetFileSize(hFile, NULL)
			b.emitBytes(0x48, 0x89, 0xD9) // mov rcx, rbx
			b.emitBytes(0x31, 0xD2)       // xor edx, edx
			b.emitMovRAXData(dataOffGetFileSize)
			b.emitBytes(0xFF, 0xD0)                   // call rax
			b.emitBytes(0x49, 0x89, 0xC4)             // mov r12, rax (fileSize)
			b.emitMovDataRAX(dataOffLastFileSize)     // save last fileSize for binary media
			b.emitBytes(0x49, 0x8D, 0x4C, 0x24, 0x01) // lea rcx, [r12 + 1]
			b.emitCallLabel("__joss_os_alloc")
			b.emitBytes(0x49, 0x89, 0xC5) // mov r13, rax (bufPtr)
			// ReadFile(hFile, bufPtr, fileSize, &bytesRead, NULL)
			b.emitBytes(0x48, 0x89, 0xD9)                                     // mov rcx, rbx
			b.emitBytes(0x4C, 0x89, 0xEA)                                     // mov rdx, r13
			b.emitBytes(0x4D, 0x89, 0xE0)                                     // mov r8, r12
			b.emitBytes(0x4C, 0x8D, 0x4C, 0x24, 0x38)                         // lea r9, [rsp + 56] (&bytesRead)
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x20, 0x00, 0x00, 0x00, 0x00) // mov qword ptr [rsp+32], 0
			b.emitMovRAXData(dataOffReadFile)
			b.emitBytes(0xFF, 0xD0) // call rax
			// CloseHandle(hFile)
			b.emitBytes(0x48, 0x89, 0xD9) // mov rcx, rbx
			b.emitMovRAXData(dataOffCloseHandle)
			b.emitBytes(0xFF, 0xD0)       // call rax
			b.emitBytes(0x4C, 0x89, 0xEA) // mov rdx, r13 (bufPtr)
			b.emitBytes(0x4C, 0x01, 0xE2) // add rdx, r12 (bufPtr + fileSize)
			b.emitBytes(0xC6, 0x02, 0x00) // mov byte ptr [rdx], 0
			b.emitBytes(0x48, 0x31, 0xC9) // xor rcx, rcx
			b.defineLabel(".fgc_win_scan_nul")
			b.emitBytes(0x4C, 0x39, 0xE1) // cmp rcx, r12
			b.emitJaeLabel(".fgc_win_text")
			b.emitBytes(0x41, 0x80, 0x7C, 0x0D, 0x00, 0x00) // cmp byte [r13+rcx],0
			b.emitJeLabel(".fgc_win_binary")
			b.emitBytes(0x48, 0xFF, 0xC1)
			b.emitJmpLabel(".fgc_win_scan_nul")
			b.defineLabel(".fgc_win_binary")
			b.emitBytes(0xB9, 0x18, 0x00, 0x00, 0x00)
			b.emitCallLabel("__joss_os_alloc")
			b.emitBytes(0x48, 0xB9)
			b.emitU64(0x8192A3B400000008)
			b.emitBytes(0x48, 0x89, 0x08)
			b.emitBytes(0x4C, 0x89, 0x68, 0x08)
			b.emitBytes(0x4C, 0x89, 0x60, 0x10)
			b.emitBytes(0x4C, 0x89, 0xE2)
			b.emitJmpLabel(".fgc_win_exit")
			b.defineLabel(".fgc_win_text")
			b.emitBytes(0x4C, 0x89, 0xE8) // mov rax, r13
			b.emitBytes(0x4C, 0x89, 0xE2) // mov rdx, r12 (byte length)
			b.emitJmpLabel(".fgc_win_exit")
			b.defineLabel(".fgc_win_fail")
			b.emitLeaRAXString("")
			b.emitBytes(0x31, 0xD2) // xor edx, edx (byte length = 0)
			b.defineLabel(".fgc_win_exit")
			b.emitBytes(0x48, 0x83, 0xC4, 0x40)                         // add rsp, 64
			b.emitBytes(0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0x5D) // pop r14, r13, r12, rbx, rbp
			b.emitBytes(0xC3)
		} else {
			// Linux / Darwin x86-64: sys_open, sys_lseek, sys_read, sys_close
			sysOpen := uint32(2)
			sysLseek := uint32(8)
			sysRead := uint32(0)
			sysClose := uint32(3)
			if b.target.OS == "darwin" {
				sysOpen = 0x2000005
				sysLseek = 0x20000C7
				sysRead = 0x2000003
				sysClose = 0x2000006
			}
			b.emitBytes(0x55, 0x48, 0x89, 0xE5)                   // push rbp; mov rbp, rsp
			b.emitBytes(0x53, 0x56, 0x57, 0x41, 0x54, 0x41, 0x55) // push rbx, rsi, rdi, r12, r13
			b.emitBytes(0x48, 0x83, 0xEC, 0x18)                   // sub rsp, 24
			b.emitBytes(0x31, 0xC0)                               // clear last-file-size for errors
			b.emitMovDataRAX(dataOffLastFileSize)
			b.emitBytes(0x48, 0x89, 0xCF) // mov rdi, rcx (pathPtr)
			b.emitBytes(0x31, 0xF6)       // xor esi, esi (O_RDONLY = 0)
			b.emitBytes(0x31, 0xD2)       // xor edx, edx
			b.emitBytes(0xB8)             // mov eax, sysOpen
			b.emitU32(sysOpen)
			b.emitBytes(0x0F, 0x05)       // syscall
			b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
			b.emitJlLabel(".fgc_linux_fail")
			b.emitBytes(0x48, 0x89, 0xC3)             // mov rbx, rax (fd)
			b.emitBytes(0x48, 0x89, 0xDF)             // mov rdi, rbx
			b.emitBytes(0x31, 0xF6)                   // xor esi, esi (offset = 0)
			b.emitBytes(0xBA, 0x02, 0x00, 0x00, 0x00) // mov edx, 2 (SEEK_END)
			b.emitBytes(0xB8)                         // mov eax, sysLseek
			b.emitU32(sysLseek)
			b.emitBytes(0x0F, 0x05)       // syscall
			b.emitBytes(0x49, 0x89, 0xC4) // mov r12, rax (fileSize)
			b.emitBytes(0x4C, 0x89, 0xE0) // mov rax, r12
			b.emitMovDataRAX(dataOffLastFileSize)
			b.emitBytes(0x48, 0x89, 0xDF) // mov rdi, rbx
			b.emitBytes(0x31, 0xF6)       // xor esi, esi
			b.emitBytes(0x31, 0xD2)       // xor edx, edx (SEEK_SET)
			b.emitBytes(0xB8)             // mov eax, sysLseek
			b.emitU32(sysLseek)
			b.emitBytes(0x0F, 0x05)                   // syscall
			b.emitBytes(0x49, 0x8D, 0x4C, 0x24, 0x01) // lea rcx, [r12 + 1]
			b.emitCallLabel("__joss_os_alloc")
			b.emitBytes(0x49, 0x89, 0xC5) // mov r13, rax (bufPtr)
			b.emitBytes(0x48, 0x89, 0xDF) // mov rdi, rbx
			b.emitBytes(0x4C, 0x89, 0xEE) // mov rsi, r13
			b.emitBytes(0x4C, 0x89, 0xE2) // mov rdx, r12
			b.emitBytes(0xB8)             // mov eax, sysRead
			b.emitU32(sysRead)
			b.emitBytes(0x0F, 0x05)       // syscall
			b.emitBytes(0x48, 0x89, 0xDF) // mov rdi, rbx
			b.emitBytes(0xB8)             // mov eax, sysClose
			b.emitU32(sysClose)
			b.emitBytes(0x0F, 0x05)       // syscall
			b.emitBytes(0x4C, 0x89, 0xEA) // mov rdx, r13 (bufPtr)
			b.emitBytes(0x4C, 0x01, 0xE2) // add rdx, r12 (bufPtr + fileSize)
			b.emitBytes(0xC6, 0x02, 0x00) // mov byte ptr [rdx], 0
			b.emitBytes(0x48, 0x31, 0xC9) // xor rcx, rcx
			b.defineLabel(".fgc_linux_scan_nul")
			b.emitBytes(0x4C, 0x39, 0xE1)
			b.emitJaeLabel(".fgc_linux_text")
			b.emitBytes(0x41, 0x80, 0x7C, 0x0D, 0x00, 0x00)
			b.emitJeLabel(".fgc_linux_binary")
			b.emitBytes(0x48, 0xFF, 0xC1)
			b.emitJmpLabel(".fgc_linux_scan_nul")
			b.defineLabel(".fgc_linux_binary")
			b.emitBytes(0xB9, 0x18, 0x00, 0x00, 0x00)
			b.emitCallLabel("__joss_os_alloc")
			b.emitBytes(0x48, 0xB9)
			b.emitU64(0x8192A3B400000008)
			b.emitBytes(0x48, 0x89, 0x08)
			b.emitBytes(0x4C, 0x89, 0x68, 0x08)
			b.emitBytes(0x4C, 0x89, 0x60, 0x10)
			b.emitBytes(0x4C, 0x89, 0xE2)
			b.emitJmpLabel(".fgc_linux_exit")
			b.defineLabel(".fgc_linux_text")
			b.emitBytes(0x4C, 0x89, 0xE8) // mov rax, r13
			b.emitBytes(0x4C, 0x89, 0xE2) // mov rdx, r12 (byte length)
			b.emitJmpLabel(".fgc_linux_exit")
			b.defineLabel(".fgc_linux_fail")
			b.emitLeaRAXString("")
			b.emitBytes(0x31, 0xD2) // xor edx, edx (byte length = 0)
			b.defineLabel(".fgc_linux_exit")
			b.emitBytes(0x48, 0x83, 0xC4, 0x18)                         // add rsp, 24
			b.emitBytes(0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E, 0x5B, 0x5D) // pop r13, r12, rdi, rsi, rbx, rbp
			b.emitBytes(0xC3)
		}
	}

	// __joss_thread_trampoline(rcx = taskBox) -> eax = 0 (Win32 LPTHREAD_START_ROUTINE)
	if b.hasRelocTarget("fn_cancel", "fn_check_cancellation") {
		b.emitFutureCancellation()
	}

	// taskBox layout: closure, result, thread handle, failure, join lock, cancel request.
	if b.hasRelocTarget("fn_async", "fn_await", "__joss_thread_trampoline") {
		cancellableAwait := usesCancellableAwait(b.prog)
		taskBytes := byte(futureCompleted)
		if cancellableAwait {
			taskBytes = futureBytes
			b.emitCancellableAwait()
		}
		b.emitFutureInvoke()
		b.defineLabel("__joss_thread_trampoline")
		b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
		b.emitBytes(0x53)                   // push rbx
		if b.isJITMode {
			b.emitBytes(0x56, 0x57, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // save rsi, rdi, r12..r15
		}
		b.emitBytes(0x48, 0x81, 0xEC)
		b.emitU32(40 + nativeThreadContextBytes)
		if b.target.OS != "windows" {
			b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi (pthread start argument)
		}
		b.emitCallLabel("joss_unbox_value")
		b.emitBytes(0x48, 0x89, 0xC3) // mov rbx, rax (unboxed taskBox)
		b.emitBytes(0x48, 0x85, 0xDB) // test rbx, rbx
		b.emitJeLabel(".thread_done")
		b.emitBytes(0x48, 0x8D, 0x4C, 0x24, 40) // lea rcx, [rsp+40]
		for _, offset := range nativeThreadZeroOffsets {
			b.emitBytes(0x48, 0xC7, 0x81)
			b.emitU32(offset)
			b.emitU32(0)
		}
		b.emitBytes(0x48, 0x89, 0x89) // mov [rcx+offset], rcx (worker stack high bound)
		b.emitU32(dataOffStackBottom)
		b.emitBytes(0x48, 0x89, 0x99) // mov [rcx+offset], rbx (worker future)
		b.emitU32(dataOffGCWorkerFuture)
		b.emitCallLabel("__joss_thread_context_install")
		b.emitBytes(0x85, 0xC0)
		b.emitJeLabel(".thread_context_failed")
		if b.isJITMode {
			b.emitBytes(0x48, 0x89, 0x5C, 0x24, 32) // mov [rsp+32], rbx (taskBox)
			b.emitJITAbortBoundary(".jit_worker_abort")
		}
		b.emitMovX64(1, 3) // rcx = Future
		b.emitCallLabel("__joss_future_invoke")
		b.defineLabel(".thread_cleanup")
		b.emitBytes(0xBA, nativeRequestShared, 0, 0, 0)
		b.emitMovDataRDX(dataOffRequestState)
		b.emitCallLabel("joss_req_arena_release")
		b.emitBytes(0x31, 0xC9)
		b.emitCallLabel("__joss_thread_context_install")
		b.emitJmpLabel(".thread_done")
		b.defineLabel(".thread_context_failed")
		if b.isJITMode {
			const message = nativeThreadContextError + "\n"
			b.emitBytes(0xB9, 1, 0, 0, 0) // stderr
			b.emitLeaRDXString(message)
			b.emitBytes(0x41, 0xB8)
			b.emitU32(uint32(len(message))) // mov r8d, length
			b.emitCallLabel("__joss_os_write")
			b.emitBytes(0x48, 0xC7, 0x43, futureFailureOffset, 1, 0, 0, 0) // taskBox.failed = 1
			b.emitJmpLabel(".thread_done")
			b.defineLabel(".jit_worker_abort")
			b.emitBytes(0x48, 0x8D, 0xA5) // lea rsp, [rbp - 56 - worker locals]
			b.emitU32(^uint32(56 + 40 + nativeThreadContextBytes - 1))
			b.emitBytes(0x48, 0x8B, 0x5C, 0x24, 32)                        // mov rbx, [rsp+32]
			b.emitBytes(0x48, 0xC7, 0x43, futureFailureOffset, 1, 0, 0, 0) // taskBox.failed = 1
			b.emitJmpLabel(".thread_cleanup")
		} else {
			b.emitLeaRCXString(nativeThreadContextError)
			b.emitCallLabel("joss_panic")
		}
		b.defineLabel(".thread_done")
		if cancellableAwait {
			b.emitBytes(0x48, 0x85, 0xDB)
			b.emitJeLabel(".thread_no_future")
			b.emitMovX64(1, 3)
			b.emitCallLabel("__joss_future_complete")
			b.defineLabel(".thread_no_future")
		}
		b.emitLeaRDXData(dataOffGCActiveThreads)
		b.emitBytes(0xF0, 0x48, 0xFF, 0x0A) // lock dec qword ptr [rdx]
		b.emitBytes(0x31, 0xC0)             // xor eax, eax
		b.emitBytes(0x48, 0x81, 0xC4)
		b.emitU32(40 + nativeThreadContextBytes)
		if b.isJITMode {
			b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E) // restore r15..r12, rdi, rsi
		}
		b.emitBytes(0x5B, 0x5D, 0xC3)

		// fn_async(rcx = fnPtr) -> rax = taskBox
		b.defineLabel("fn_async")
		b.emitBytes(0xBA, 1, 0, 0, 0)
		b.emitMovDataRDX(dataOffGCThreadsStarted)
		b.emitBytes(0x55, 0x48, 0x89, 0xE5)                               // push rbp; mov rbp, rsp
		b.emitBytes(0x53, 0x41, 0x54)                                     // push rbx; push r12
		b.emitBytes(0x48, 0x83, 0xEC, 0x40)                               // sub rsp, 64
		b.emitBytes(0x48, 0x89, 0xCB)                                     // mov rbx, rcx (fnPtr)
		b.emitBytes(0xB9, taskBytes, 0, 0, 0)                             // mov ecx, taskBox size
		b.emitCallLabel("__joss_gc_alloc")                                // futures may be awaited after their creating request
		b.emitBytes(0x49, 0x89, 0xC4)                                     // mov r12, rax (taskBox)
		b.emitBytes(0x49, 0x83, 0x4C, 0x24, 0xF8, nativeGCFutureFlag)     // or qword ptr [r12 - 8], Future flag
		b.emitBytes(0x49, 0x89, 0x1C, 0x24)                               // mov [r12 + 0], rbx (fnPtr)
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, 0x10, 0x00, 0x00, 0x00, 0x00) // mov qword ptr [r12 + 16], 0 (hThread)
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, futureFailureOffset, 0, 0, 0, 0)
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, futureJoinLock, 0, 0, 0, 0)
		b.emitMovRAXData(dataOffRequestState)
		b.emitBytes(0x48, 0x83, 0xF8, nativeRequestOpen)
		b.emitJneLabel(".async_request_marked")
		b.emitBytes(0xBA, nativeRequestShared, 0, 0, 0)
		b.emitMovDataRDX(dataOffRequestState)
		b.defineLabel(".async_request_marked")
		b.emitLeaRDXData(dataOffGCActiveThreads)
		b.emitBytes(0xF0, 0x48, 0xFF, 0x02) // lock inc qword ptr [rdx] before starting the worker
		b.emitMovRAXData(dataOffThreadContextKey)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".async_sync_fallback")
		if b.target.OS == "windows" {
			// CreateThread(NULL, 0, __joss_thread_trampoline, taskBox, 0, NULL).
			// The task box is process-owned until await or process shutdown.
			b.emitMovRAXData(dataOffCreateThread)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".async_sync_fallback")
			b.emitBytes(0x31, 0xC9, 0x31, 0xD2) // xor ecx,ecx; xor edx,edx
			b.emitLeaR8Label("__joss_thread_trampoline")
			b.emitBytes(0x4D, 0x89, 0xE1)                         // mov r9,r12
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x20, 0, 0, 0, 0) // flags=0
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x28, 0, 0, 0, 0) // threadId=NULL
			b.emitBytes(0xFF, 0xD0)                               // call CreateThread
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".async_sync_fallback")
			b.emitBytes(0x49, 0x89, 0x44, 0x24, 0x10) // taskBox.hThread=rax
		} else {
			// pthread_create(&taskBox.thread, NULL, trampoline, taskBox).
			b.emitBytes(0x49, 0x8D, 0x7C, 0x24, 0x10) // lea rdi, [r12+16]
			b.emitBytes(0x31, 0xF6)                   // xor esi, esi
			b.emitLeaRDXLabel("__joss_thread_trampoline")
			b.emitBytes(0x4C, 0x89, 0xE1) // mov rcx, r12
			pthreadLib := "libc.so.6"
			if b.target.OS == "darwin" {
				pthreadLib = "/usr/lib/libSystem.B.dylib"
			}
			key := b.registerDynamicImport(pthreadLib, "pthread_create")
			b.emitBytes(0xFF, 0x15)
			patchOff := b.text.Len()
			b.emitU32(0)
			if b.target.OS == "darwin" {
				b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
			} else {
				b.elfRelocs = append(b.elfRelocs, ELFRelocPatch{TextOffset: uint32(patchOff), Symbol: "pthread_create"})
			}
			b.emitBytes(0x85, 0xC0) // test eax, eax
			b.emitJneLabel(".async_sync_fallback")
		}
		b.emitLeaRDXData(dataOffGCThreadHandles)
		b.emitBytes(0xF0, 0x48, 0xFF, 0x02) // lock inc qword ptr [rdx]
		b.emitBytes(0x4C, 0x89, 0xE0)       // mov rax, r12
		b.emitJmpLabel(".async_done")
		b.defineLabel(".async_sync_fallback")
		b.emitLeaRDXData(dataOffGCActiveThreads)
		b.emitBytes(0xF0, 0x48, 0xFF, 0x0A) // undo the reservation when starting the worker failed
		b.emitMovX64(1, 12)                 // rcx = Future
		b.emitCallLabel("__joss_future_invoke")
		if cancellableAwait {
			b.emitMovX64(1, 12)
			b.emitCallLabel("__joss_future_complete")
		}
		b.emitBytes(0x4C, 0x89, 0xE0) // mov rax, r12
		b.defineLabel(".async_done")
		b.emitBytes(0x48, 0x83, 0xC4, 0x40)       // add rsp, 64
		b.emitBytes(0x41, 0x5C, 0x5B, 0x5D, 0xC3) // pop r12, rbx, rbp; ret

		// fn_await(rcx = taskBox) -> rax = result
		b.defineLabel("fn_await")
		b.emitBytes(0x31, 0xC0)       // xor eax, eax
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".await_ret_null")
		b.emitBytes(0x55, 0x48, 0x89, 0xE5) // push rbp; mov rbp, rsp
		b.emitBytes(0x53)                   // push rbx
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
		b.emitCallLabel("joss_unbox_value")
		b.emitBytes(0x48, 0x89, 0xC3) // mov rbx, rax (unboxed taskBox)
		b.emitBytes(0x48, 0x85, 0xDB) // test rbx, rbx
		b.emitJeLabel(".await_ret_zero")
		if cancellableAwait {
			b.emitMovX64(1, 3)
			b.emitCallLabel("__joss_future_await_ready")
		}
		b.emitBytes(0x48, 0x89, 0xD9) // mov rcx, rbx
		b.emitCallLabel("__joss_future_join")
		b.emitBytes(0x48, 0x83, 0x7B, futureFailureOffset, futureThrown)
		b.emitJeLabel(".await_throw")
		if b.isJITMode {
			b.emitBytes(0x48, 0x83, 0x7B, futureFailureOffset, 0) // cmp qword ptr [rbx+24], 0
			b.emitJneLabel("__joss_jit_abort")
		}
		b.emitBytes(0x48, 0x8B, 0x43, 0x08) // mov rax, [rbx + 8] (result)
		b.emitJmpLabel(".await_epilogue")
		b.defineLabel(".await_throw")
		b.emitBytes(0x48, 0x8B, 0x4B, 8) // rcx = original thrown value
		b.emitCallLabel("__joss_rt_throw")
		b.defineLabel(".await_ret_zero")
		b.emitBytes(0x31, 0xC0) // xor eax, eax
		b.defineLabel(".await_epilogue")
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x5B, 0x5D) // add rsp, 40; pop rbx; pop rbp
		b.defineLabel(".await_ret_null")
		b.emitBytes(0xC3)

		// Await and the sweep share ownership of a joinable thread.
		b.defineLabel("__joss_future_join")
		b.emitBytes(0x53, 0x48, 0x83, 0xEC, 0x20)     // push rbx; sub rsp, 32
		b.emitBytes(0x48, 0x89, 0xCB)                 // mov rbx, rcx
		b.emitBytes(0x48, 0x8D, 0x4B, futureJoinLock) // lea rcx, [rbx + join lock]
		b.emitCallLabel("__joss_future_join_lock")
		b.emitBytes(0x48, 0x8B, 0x4B, 0x10) // mov rcx, [rbx + 16]
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".future_join_done")
		b.emitCallLabel("__joss_future_wait_handle")
		b.emitBytes(0x85, 0xC0) // test eax, eax (WAIT_OBJECT_0 or successful pthread_join)
		b.emitJneLabel(".future_join_done")
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x8B, 0x4B, 0x10) // mov rcx, [rbx + 16]
			b.emitMovRAXData(dataOffCloseHandle)
			b.emitBytes(0xFF, 0xD0, 0x85, 0xC0) // call rax; test eax, eax
			b.emitJeLabel(".future_join_done")
		}
		b.emitBytes(0x48, 0xC7, 0x43, 0x10, 0, 0, 0, 0) // mov qword ptr [rbx + 16], 0
		b.emitLeaRDXData(dataOffGCThreadHandles)
		b.emitBytes(0xF0, 0x48, 0xFF, 0x0A) // lock dec qword ptr [rdx]
		b.defineLabel(".future_join_done")
		b.emitBytes(0x48, 0x8D, 0x4B, futureJoinLock)
		b.emitCallLabel("__joss_future_join_unlock")
		b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x5B, 0xC3)

		b.emitFutureJoinLock()
		b.emitNativeWaitSafepoint("__joss_future_wait_handle", "__joss_future_wait_platform")
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // align stack and reserve shadow space
		if b.target.OS == "windows" {
			b.emitBytes(0xBA, 0xFF, 0xFF, 0xFF, 0xFF) // mov edx, INFINITE
			b.emitMovRAXData(dataOffWaitSingleObject)
			b.emitBytes(0xFF, 0xD0)
		} else {
			b.emitBytes(0x57, 0x56, 0x48, 0x89, 0xCF, 0x31, 0xF6) // save rdi, rsi; mov rdi, rcx; xor esi, esi
			b.emitPlatformImportCall("c", "pthread_join")
			b.emitBytes(0x5E, 0x5F)
		}
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3)
	}

}

func (b *MachineCodeBuilder) emitExceptionHelpers() {
	// Exception_constructor(rcx = this, rdx = msg)
	b.defineLabel("fn_Exception_constructor")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
	b.emitBytes(0x49, 0x89, 0xD0) // mov r8, rdx (msg)
	b.emitLeaRDXString("message")
	b.emitCallLabel("joss_obj_set_field_str")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)

	// Exception_getMessage(rcx = this) -> rax = msg
	b.defineLabel("fn_Exception_getMessage")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
	b.emitLeaRDXString("message")
	b.emitCallLabel("joss_obj_get_field_str")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)

	// Exception_getCode(rcx = this) -> rax = code
	b.defineLabel("fn_Exception_getCode")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
	b.emitLeaRDXString("code")
	b.emitCallLabel("joss_obj_get_field_i64")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)
}

func (b *MachineCodeBuilder) emitNativeLocalUTCOffset() {
	b.defineLabel("fn___joss_local_utc_offset")
	if b.target.OS != "windows" {
		b.emitBytes(0x31, 0xC0, 0xC3) // TZif supplies the local offset on POSIX targets.
		return
	}
	b.asmListing.WriteString("; local UTC offset: Windows KUSER_SHARED_DATA TimeZoneBias\n")
	b.emitBytes(0x48, 0xB8)
	b.emitU64(0x7FFE0020)
	b.emitBytes(0x48, 0x8B, 0x00) // signed TimeZoneBias in 100 ns ticks
	b.emitBytes(0x48, 0xF7, 0xD8) // negate bias: UTC -> local offset
	b.emitBytes(0x48, 0x99)       // sign-extend into RDX:RAX
	b.emitBytes(0x48, 0xB9)
	b.emitU64(10_000_000)
	b.emitBytes(0x48, 0xF7, 0xF9, 0xC3) // signed divide; return seconds
}

func (b *MachineCodeBuilder) emitNativeTimezoneData() {
	b.defineLabel("fn___joss_timezone_data")
	if b.target.OS == "windows" {
		b.emitBytes(0x48, 0x83, 0xEC, 0x28)
		b.emitBytes(0x31, 0xC9) // capacity = 0
		b.emitCallLabel("joss_arr_new")
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3)
		return
	}
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x20)
	b.emitLeaRCXString("/etc/localtime")
	b.emitCallLabel("fn___joss_file_get_bytes")
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3)
}

func (b *MachineCodeBuilder) emitNativeStringByteAt() {
	b.defineLabel("fn___joss_string_byte_at")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".string_byte_plain")
	b.emitBytes(0x4C, 0x8B, 0x01) // mov r8, [rcx]
	b.emitBytes(0x49, 0xB9)       // movabs r9, JOSS_TAG_BYTES
	b.emitU64(0x8192A3B400000008)
	b.emitBytes(0x4D, 0x39, 0xC8) // cmp r8, r9
	b.emitJneLabel(".string_byte_plain")
	b.emitBytes(0x48, 0x8B, 0x49, 0x08) // mov rcx, [rcx+8]
	b.defineLabel(".string_byte_plain")
	b.emitBytes(0x48, 0x89, 0xC8, 0x48, 0x01, 0xD0, 0x0F, 0xB6, 0x00, 0xC3) // rcx=str, rdx=index
}

func (b *MachineCodeBuilder) emitNativeByteString() {
	b.defineLabel("fn___joss_byte_string")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5, 0x41, 0x54, 0x48, 0x83, 0xEC, 0x28)
	b.emitBytes(0x41, 0x89, 0xCC)             // r12d = byte argument in ecx
	b.emitBytes(0xB9, 0x02, 0x00, 0x00, 0x00) // rcx = allocation size
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x44, 0x88, 0x20, 0xC6, 0x40, 0x01, 0x00) // [rax]=byte; [rax+1]=NUL
	b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x41, 0x5C, 0x5D, 0xC3)
}

func (b *MachineCodeBuilder) emitNativeBinaryLength() {
	b.defineLabel("fn___joss_binary_length")
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".binary_length_missing")
	b.emitBytes(0x4C, 0x8B, 0x01) // mov r8, [rcx]
	b.emitBytes(0x49, 0xB9)       // movabs r9, JOSS_TAG_BYTES
	b.emitU64(0x8192A3B400000008)
	b.emitBytes(0x4D, 0x39, 0xC8) // cmp r8, r9
	b.emitJneLabel(".binary_length_missing")
	b.emitBytes(0x48, 0x8B, 0x41, 0x10, 0xC3) // mov rax, [rcx+16]; ret
	b.defineLabel(".binary_length_missing")
	b.emitBytes(0x48, 0xC7, 0xC0, 0xFF, 0xFF, 0xFF, 0xFF, 0xC3) // mov rax, -1; ret
}

// emitNativeTime emits the small target clock primitive used by time().
func (b *MachineCodeBuilder) emitNativeTime() {
	// fn_rand(min, max) -> rax in [min, max]
	b.defineLabel("fn_rand")
	b.emitBytes(0x49, 0x89, 0xC8) // mov r8, rcx (min)
	b.emitBytes(0x49, 0x89, 0xD1) // mov r9, rdx (max)
	b.emitBytes(0x4D, 0x39, 0xC1) // cmp r9, r8
	b.emitJgeLabel(".rand_range_ok")
	b.emitBytes(0x49, 0xC7, 0xC0, 0x00, 0x00, 0x00, 0x00) // mov r8, 0
	b.emitBytes(0x49, 0xC7, 0xC1, 0xFF, 0xFF, 0xFF, 0x7F) // mov r9, 0x7FFFFFFF
	b.defineLabel(".rand_range_ok")
	b.emitBytes(0x4D, 0x29, 0xC1) // sub r9, r8
	b.emitBytes(0x49, 0xFF, 0xC1) // inc r9 (span = max - min + 1)
	b.emitBytes(0x0F, 0x31)       // rdtsc (eax = low, edx = high)
	b.emitBytes(0x48, 0xC1, 0xE2, 0x20)
	b.emitBytes(0x48, 0x09, 0xD0) // or rax, rdx
	b.emitBytes(0x48, 0xB9)       // mov rcx, 6364136223846793005
	b.emitU64(6364136223846793005)
	b.emitBytes(0x48, 0x0F, 0xAF, 0xC1) // imul rax, rcx
	b.emitBytes(0x48, 0xC1, 0xE8, 0x10) // shr rax, 16
	b.emitBytes(0x31, 0xD2)             // xor edx, edx
	b.emitBytes(0x49, 0xF7, 0xF1)       // div r9 (rdx = rax % span)
	b.emitBytes(0x4A, 0x8D, 0x04, 0x02) // lea rax, [rdx + r8]
	b.emitBytes(0xC3)                   // ret

	// fn_sleep(seconds) -> 0
	if b.hasRelocTarget("fn_sleep") {
		b.emitTaskTimerEntry("fn_sleep", "__joss_sleep_platform", nanosPerSecond)
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x83, 0xEC, 0x28)                   // sub rsp, 40
			b.emitBytes(0x48, 0x69, 0xC9, 0xE8, 0x03, 0x00, 0x00) // imul rcx, rcx, 1000
			key := b.registerDynamicImport("KERNEL32.dll", "Sleep")
			b.emitBytes(0xFF, 0x15)
			patchOff := b.text.Len()
			b.emitU32(0)
			b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
			b.emitBytes(0x31, 0xC0)             // xor eax, eax
			b.emitBytes(0x48, 0x83, 0xC4, 0x28) // add rsp, 40
			b.emitBytes(0xC3)
		} else {
			b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx (Joss calling convention)
			b.emitJleLabel(".sleep_posix_done")
			b.emitBytes(0x48, 0x83, 0xEC, 0x18)                   // sub rsp, 24
			b.emitBytes(0x48, 0x89, 0x0C, 0x24)                   // mov [rsp], rcx (tv_sec)
			b.emitBytes(0x48, 0xC7, 0x44, 0x24, 0x08, 0, 0, 0, 0) // mov qword ptr [rsp+8], 0 (tv_nsec)
			b.emitBytes(0x48, 0x89, 0xE7)                         // mov rdi, rsp
			b.emitBytes(0x31, 0xF6)                               // xor esi, esi
			if b.target.OS == "darwin" {
				key := b.registerDynamicImport("/usr/lib/libSystem.B.dylib", "nanosleep")
				b.emitBytes(0xFF, 0x15)
				patchOff := b.text.Len()
				b.emitU32(0)
				b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
			} else {
				b.emitBytes(0xB8, 0x23, 0x00, 0x00, 0x00, 0x0F, 0x05) // mov eax, 35 (sys_nanosleep); syscall
			}
			b.emitBytes(0x48, 0x83, 0xC4, 0x18) // add rsp, 24
			b.defineLabel(".sleep_posix_done")
			b.emitBytes(0x31, 0xC0, 0xC3)
		}
	}

	// fn_usleep(micros) -> 0
	if b.hasRelocTarget("fn_usleep") {
		b.emitTaskTimerEntry("fn_usleep", "__joss_usleep_platform", nanosPerMicro)
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x83, 0xEC, 0x28)       // sub rsp, 40
			b.emitBytes(0x48, 0x89, 0xC8)             // mov rax, rcx
			b.emitBytes(0x31, 0xD2)                   // xor edx, edx
			b.emitBytes(0xB9, 0xE8, 0x03, 0x00, 0x00) // mov ecx, 1000
			b.emitBytes(0x48, 0xF7, 0xF1)             // div rcx
			b.emitBytes(0x48, 0x89, 0xC1)             // mov rcx, rax
			key := b.registerDynamicImport("KERNEL32.dll", "Sleep")
			b.emitBytes(0xFF, 0x15)
			patchOff := b.text.Len()
			b.emitU32(0)
			b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
			b.emitBytes(0x31, 0xC0)             // xor eax, eax
			b.emitBytes(0x48, 0x83, 0xC4, 0x28) // add rsp, 40
			b.emitBytes(0xC3)
		} else {
			b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx (Joss calling convention)
			b.emitJleLabel(".usleep_posix_done")
			b.emitBytes(0x48, 0x83, 0xEC, 0x18)                   // sub rsp, 24
			b.emitBytes(0x48, 0x89, 0xC8)                         // mov rax, rcx
			b.emitBytes(0x31, 0xD2)                               // xor edx, edx
			b.emitBytes(0xB9, 0x40, 0x42, 0x0F, 0x00)             // mov ecx, 1000000
			b.emitBytes(0x48, 0xF7, 0xF1)                         // div rcx
			b.emitBytes(0x48, 0x69, 0xD2, 0xE8, 0x03, 0x00, 0x00) // imul rdx, rdx, 1000
			b.emitBytes(0x48, 0x89, 0x04, 0x24)                   // mov [rsp], rax (tv_sec)
			b.emitBytes(0x48, 0x89, 0x54, 0x24, 0x08)             // mov [rsp+8], rdx (tv_nsec)
			b.emitBytes(0x48, 0x89, 0xE7)                         // mov rdi, rsp
			b.emitBytes(0x31, 0xF6)                               // xor esi, esi
			if b.target.OS == "darwin" {
				key := b.registerDynamicImport("/usr/lib/libSystem.B.dylib", "nanosleep")
				b.emitBytes(0xFF, 0x15)
				patchOff := b.text.Len()
				b.emitU32(0)
				b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
			} else {
				b.emitBytes(0xB8, 0x23, 0x00, 0x00, 0x00, 0x0F, 0x05) // mov eax, 35 (sys_nanosleep); syscall
			}
			b.emitBytes(0x48, 0x83, 0xC4, 0x18) // add rsp, 24
			b.defineLabel(".usleep_posix_done")
			b.emitBytes(0x31, 0xC0, 0xC3)
		}
	}

	if usesCancellableTimers(b.prog) {
		b.emitTaskTimer()
	}

	// fn_ceil / fn_floor / fn_round (rcx/rdi = f64 bits -> rax = f64 bits)
	for _, m := range []struct {
		lbl  string
		mode byte
	}{
		{"fn_round", 0x00},
		{"fn_floor", 0x01},
		{"fn_ceil", 0x02},
	} {
		if b.hasRelocTarget(m.lbl) {
			b.defineLabel(m.lbl)
			if b.target.OS != "windows" {
				b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
			}
			b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xC1)         // movq xmm0, rcx
			b.emitBytes(0x66, 0x0F, 0x3A, 0x0B, 0xC0, m.mode) // roundsd xmm0, xmm0, mode
			b.emitBytes(0x66, 0x48, 0x0F, 0x7E, 0xC0)         // movq rax, xmm0
			b.emitBytes(0xC3)
		}
	}

	// fn_chr(code) -> rax = 1-byte null-terminated string
	if b.hasRelocTarget("fn_chr") {
		b.defineLabel("fn_chr")
		b.emitBytes(0x53, 0x48, 0x83, 0xEC, 0x20) // push rbx; sub rsp, 32
		b.emitBytes(0x48, 0x89, 0xCB)             // mov rbx, rcx (code)
		b.emitBytes(0xB9, 0x02, 0x00, 0x00, 0x00) // mov ecx, 2 (byte and terminator)
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x88, 0x18)             // mov [rax], bl
		b.emitBytes(0xC6, 0x40, 0x01, 0x00) // mov byte ptr [rax+1], 0
		b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x5B, 0xC3)
	}

	if b.hasRelocTarget("joss_zip_extract", "fn___joss_zip_extract") {
		b.defineLabel("joss_zip_extract")
		b.defineLabel("fn___joss_zip_extract")
		b.emitBytes(0x31, 0xC0, 0xC3) // xor eax, eax; ret
	}

	// fn_mkdir(path, mode) -> 1/0
	if b.hasRelocTarget("fn_mkdir") {
		b.defineLabel("fn_mkdir")
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
			b.emitBytes(0x31, 0xD2)             // xor edx, edx
			key := b.registerDynamicImport("KERNEL32.dll", "CreateDirectoryA")
			b.emitBytes(0xFF, 0x15)
			patchOff := b.text.Len()
			b.emitU32(0)
			b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
			b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3)
		} else {
			b.emitBytes(0x48, 0x89, 0xCF)             // mov rdi, rcx (path)
			b.emitBytes(0xBE, 0xED, 0x01, 0x00, 0x00) // mov esi, 0755
			if b.target.OS == "darwin" {
				b.emitBytes(0xB8, 0x88, 0x00, 0x00, 0x02, 0x0F, 0x05)
			} else {
				b.emitBytes(0xB8, 0x53, 0x00, 0x00, 0x00, 0x0F, 0x05)
			}
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitBytes(0x0F, 0x94, 0xC0)
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0, 0xC3)
		}
	}

	b.defineLabel("fn_time")
	if b.target.OS == "linux" || b.target.OS == "android" {
		b.asmListing.WriteString("; time(): CLOCK_REALTIME via clock_gettime syscall\n")
		b.emitBytes(0x48, 0x83, 0xEC, 0x18)                   // sub rsp, 24
		b.emitBytes(0x31, 0xFF)                               // xor edi, edi (CLOCK_REALTIME)
		b.emitBytes(0x48, 0x8D, 0x74, 0x24, 0x08)             // lea rsi, [rsp + 8]
		b.emitBytes(0xB8, 0xE4, 0x00, 0x00, 0x00, 0x0F, 0x05) // mov eax, 228; syscall
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 0x08)             // mov rax, [rsp + 8]
		b.emitBytes(0x48, 0x83, 0xC4, 0x18, 0xC3)             // add rsp, 24; ret
		return
	}
	if b.target.OS == "darwin" {
		b.asmListing.WriteString("; time(): gettimeofday syscall\n")
		b.emitBytes(0x48, 0x83, 0xEC, 0x18)                   // sub rsp, 24
		b.emitBytes(0x48, 0x8D, 0x7C, 0x24, 0x08)             // lea rdi, [rsp + 8]
		b.emitBytes(0x31, 0xF6)                               // xor esi, esi
		b.emitBytes(0xB8, 0x74, 0x00, 0x00, 0x02, 0x0F, 0x05) // mov eax, 0x2000074; syscall
		b.emitBytes(0x48, 0x8B, 0x44, 0x24, 0x08)             // mov rax, [rsp + 8]
		b.emitBytes(0x48, 0x83, 0xC4, 0x18, 0xC3)             // add rsp, 24; ret
		return
	}
	b.asmListing.WriteString("; time(): Windows KUSER_SHARED_DATA SystemTime\n")
	// Windows SystemTime is 100 ns ticks since 1601-01-01.
	b.emitBytes(0x48, 0xBA, 0x14, 0x00, 0xFE, 0x7F, 0x00, 0x00, 0x00, 0x00) // mov rdx, 0x7FFE0014
	b.emitBytes(0x48, 0x8B, 0x02)                                           // mov rax, [rdx]
	b.emitBytes(0x48, 0xB9)
	b.emitU64(10_000_000)
	b.emitBytes(0x31, 0xD2, 0x48, 0xF7, 0xF1) // xor edx, edx; div rcx
	b.emitBytes(0x48, 0xB9)
	b.emitU64(11_644_473_600)
	b.emitBytes(0x48, 0x29, 0xC8, 0xC3) // sub rax, rcx; ret
}

// emitNativeFileBytes turns the byte-preserving file reader into Joss's native
// array representation. The OS-specific read itself stays in fn_file_get_contents.
func (b *MachineCodeBuilder) emitNativeFileBytes() {
	b.defineLabel("fn___joss_file_get_bytes")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)                         // push rbp; mov rbp, rsp
	b.emitBytes(0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // push r12-r15
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)                         // shadow space/alignment
	b.emitBytes(0x49, 0x89, 0xCC)                               // r12 = path
	b.emitBytes(0x4C, 0x89, 0xE1)                               // rcx = path
	b.emitCallLabel("fn_file_get_contents")
	b.emitBytes(0x49, 0x89, 0xC5) // r13 = byte buffer
	b.emitBytes(0x49, 0x89, 0xD6) // r14 = byte length returned in rdx
	b.emitBytes(0x4D, 0x85, 0xF6) // test r14, r14
	b.emitJeLabel(".file_bytes_payload_ready")
	b.emitBytes(0x49, 0xB8) // movabs r8, JOSS_TAG_BYTES
	b.emitU64(0x8192A3B400000008)
	b.emitBytes(0x4D, 0x39, 0x45, 0x00) // cmp [r13], r8
	b.emitJneLabel(".file_bytes_payload_ready")
	b.emitBytes(0x4D, 0x8B, 0x6D, 0x08) // mov r13, [r13+8] (payload)
	b.defineLabel(".file_bytes_payload_ready")
	b.emitBytes(0x4C, 0x89, 0xF1) // rcx = capacity
	b.emitCallLabel("joss_arr_new")
	b.emitBytes(0x49, 0x89, 0xC4) // r12 = result array
	b.emitBytes(0x45, 0x31, 0xFF) // r15 = index
	b.defineLabel(".file_bytes_loop")
	b.emitBytes(0x4D, 0x39, 0xF7) // cmp r15, r14
	b.emitJgeLabel(".file_bytes_done")
	b.emitBytes(0x43, 0x0F, 0xB6, 0x54, 0x3D, 0x00) // movzx edx, byte [r13+r15]
	b.emitBytes(0x4C, 0x89, 0xE1)                   // rcx = array
	b.emitCallLabel("joss_arr_push_i64")
	b.emitBytes(0x49, 0xFF, 0xC7) // inc r15
	b.emitJmpLabel(".file_bytes_loop")
	b.defineLabel(".file_bytes_done")
	b.emitBytes(0x4C, 0x89, 0xE0) // rax = array
	b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5D, 0xC3)
}

type fnFrameLayout struct {
	fnLabel           string
	paramOffsets      map[string]int32
	tempOffsets       map[int]int32
	allocaTemps       map[int]bool
	aliasedOffsets    map[int32]bool
	regAlloc          *RegAllocResult
	savedCalleeRegs   []int
	calleeSaveOffsets map[int]int32
	frameSize         uint32
	inTryDepth        int
	tryFrameBase      int32
	tryBlockDepth     map[*ir.BasicBlock]int
	deferredSlowPaths []func()
}

func (b *MachineCodeBuilder) emitIRFunction(fn *ir.Function) error {
	fnLabel := "fn_" + fn.Name
	b.defineLabel(fnLabel)
	if fnLabel != fn.Name {
		b.defineLabel(fn.Name)
	}

	// Compute stack frame layout:
	// - Parameters 0..N-1 are stored in local slots [rbp - 8], [rbp - 16], ...
	// - Temporaries 0..NextTempID-1 are stored at [rbp - (len(Params)+1+id)*8]
	// - Below all local slots, reserve 32 + maxExtraCallArgs*8 bytes for outgoing calls
	paramOffsets := make(map[string]int32, len(fn.Params))
	slotIdx := int32(1)
	for _, p := range fn.Params {
		paramOffsets[cleanName(p.Name)] = -slotIdx * 8
		slotIdx++
	}

	tempOffsets := make(map[int]int32, fn.NextTempID)
	for i := 0; i < fn.NextTempID; i++ {
		tempOffsets[i] = -slotIdx * 8
		slotIdx++
	}

	aliasedOffsets := make(map[int32]bool)
	allocaTemps := make(map[int]bool)

	// SSA Load Offset Forwarding:
	// Si un TempValue es el resultado directo de un Load de un puntero local (alloca),
	// alias su stack offset directamente al puntero para evitar escribir/leer en la pila,
	// excepto si la instrucción inmediatamente siguiente escribe en el mismo puntero
	// o si el resultado del Load es uno de los operandos de una llamada que después escribe en el mismo puntero.
	ptrWriteCount := make(map[int]int)
	tempUseCount := make(map[int]int, fn.NextTempID)
	var countBlockWritesAndUses func(blocks []*ir.BasicBlock)
	countBlockWritesAndUses = func(blocks []*ir.BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				if al, ok := inst.(*ir.AllocaInst); ok && al.Dest != nil {
					allocaTemps[al.Dest.ID] = true
				}
				if store, ok := inst.(*ir.StoreInst); ok {
					if ptrTemp, isTemp := store.Ptr.(*ir.TempValue); isTemp {
						ptrWriteCount[ptrTemp.ID]++
					}
				}
				for _, op := range inst.Operands() {
					if t, ok := op.(*ir.TempValue); ok {
						tempUseCount[t.ID]++
					}
				}
				if tc, ok := inst.(*ir.TryCatchInst); ok {
					if ptrTemp, isTemp := tc.CatchVarPtr.(*ir.TempValue); isTemp {
						ptrWriteCount[ptrTemp.ID]++
						allocaTemps[ptrTemp.ID] = true
					}
					countBlockWritesAndUses(tc.TryBlocks)
					countBlockWritesAndUses(tc.CatchBlocks)
				}
			}
			if blk.Terminator != nil {
				for _, op := range blk.Terminator.Operands() {
					if t, ok := op.(*ir.TempValue); ok {
						tempUseCount[t.ID]++
					}
				}
			}
		}
	}
	countBlockWritesAndUses(fn.Blocks)

	for _, blk := range fn.Blocks {
		for _, inst := range blk.Instructions {
			if load, ok := inst.(*ir.LoadInst); ok {
				if ptrTemp, isTemp := load.Ptr.(*ir.TempValue); isTemp && allocaTemps[ptrTemp.ID] {
					// Solo aliasar punteros alloca que se escriben a lo sumo una vez (inicialización)
					if ptrWriteCount[ptrTemp.ID] <= 1 {
						off := tempOffsets[ptrTemp.ID]
						tempOffsets[load.Dest.ID] = off
						aliasedOffsets[off] = true
					}
				}
			}
		}
	}

	// SSA Store Forwarding:
	// Si un TempValue es usado ÚNICAMENTE por una StoreInst inmediatamente siguiente en el mismo bloque,
	// alias su stack offset directamente al puntero destino para escribir el resultado directamente,
	// siempre que ninguno de los operandos de la instrucción esté ya aliasado al mismo puntero destino.

	for _, blk := range fn.Blocks {
		for idx, inst := range blk.Instructions {
			dest := inst.Result()
			if dest != nil && tempUseCount[dest.ID] == 1 {
				if idx+1 < len(blk.Instructions) {
					if store, ok := blk.Instructions[idx+1].(*ir.StoreInst); ok {
						if vTemp, ok2 := store.Val.(*ir.TempValue); ok2 && vTemp.ID == dest.ID {
							if ptrTemp, ok3 := store.Ptr.(*ir.TempValue); ok3 && allocaTemps[ptrTemp.ID] {
								off := tempOffsets[ptrTemp.ID]
								conflict := false
								for _, op := range inst.Operands() {
									if opTemp, isOpTemp := op.(*ir.TempValue); isOpTemp && tempOffsets[opTemp.ID] == off {
										conflict = true
										break
									}
								}
								if !conflict {
									tempOffsets[dest.ID] = off
									aliasedOffsets[off] = true
								}
							}
						}
					}
				}
			}
		}
	}

	maxCallArgs := 4
	var scanCallArgs func(blocks []*ir.BasicBlock)
	scanCallArgs = func(blocks []*ir.BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *ir.CallInst:
					if len(i.Args) > maxCallArgs {
						maxCallArgs = len(i.Args)
					}
				case *ir.CallIndirectInst:
					if len(i.Args) > maxCallArgs {
						maxCallArgs = len(i.Args)
					}
				case *ir.CallBuiltinInst:
					if len(i.Args) > maxCallArgs {
						maxCallArgs = len(i.Args)
					}
				case *ir.CallPrimitiveMethodInst:
					if len(i.Args) > maxCallArgs {
						maxCallArgs = len(i.Args)
					}
				case *ir.CallHostServiceInst:
					if len(i.Args) > maxCallArgs {
						maxCallArgs = len(i.Args)
					}
				case *ir.CallRuntimeInst:
					if len(i.Args) > maxCallArgs {
						maxCallArgs = len(i.Args)
					}
				case *ir.TryCatchInst:
					scanCallArgs(i.TryBlocks)
					scanCallArgs(i.CatchBlocks)
				}
			}
		}
	}
	scanCallArgs(fn.Blocks)

	callAreaBytes := uint32(32 + (maxCallArgs-4)*8)

	// Linear-Scan Register Allocation (Fase 6) for scalar SSA temps.
	var regAlloc *RegAllocResult
	var savedCalleeRegs []int
	calleeSaveOffsets := make(map[int]int32)
	hasTryCatch := false
	excludedTemps := make(map[int]bool)
	for _, blk := range fn.Blocks {
		for _, inst := range blk.Instructions {
			switch ii := inst.(type) {
			case *ir.TryCatchInst:
				hasTryCatch = true
			case *ir.AllocaInst:
				if ii.Dest != nil {
					excludedTemps[ii.Dest.ID] = true
				}
			case *ir.LoadInst:
				if pt, ok := ii.Ptr.(*ir.TempValue); ok {
					excludedTemps[pt.ID] = true
				}
				if ii.Dest != nil {
					off := tempOffsets[ii.Dest.ID]
					if aliasedOffsets[off] {
						excludedTemps[ii.Dest.ID] = true
					}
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
				off := tempOffsets[res.ID]
				if aliasedOffsets[off] {
					excludedTemps[res.ID] = true
				}
			}
		}
	}
	if !hasTryCatch {
		regAlloc = AllocateRegisters(fn, X86_64CalleeSavedPool)
		usedSet := make(map[int]bool)
		for id, iv := range regAlloc.Intervals {
			if excludedTemps[id] {
				iv.Spilled = true
				iv.Reg = -1
			} else if !iv.Spilled && iv.Reg >= 0 {
				usedSet[iv.Reg] = true
			}
		}
		for _, r := range X86_64CalleeSavedPool {
			if usedSet[r] {
				savedCalleeRegs = append(savedCalleeRegs, r)
				calleeSaveOffsets[r] = -slotIdx * 8
				slotIdx++
			}
		}
	}

	var tryBlockDepth map[*ir.BasicBlock]int
	var maxTryDepth int
	if hasTryCatch {
		tryBlockDepth, maxTryDepth = nativeTryBlockDepth(fn.Blocks)
	}
	localsBytes := uint32(slotIdx-1)*8 + uint32(maxTryDepth*x64TryFrameBytes)
	frameSize := alignUpU32(localsBytes+callAreaBytes, 16)
	if frameSize < 32 {
		frameSize = 32
	}

	layout := &fnFrameLayout{
		fnLabel:           fnLabel,
		paramOffsets:      paramOffsets,
		tempOffsets:       tempOffsets,
		allocaTemps:       allocaTemps,
		aliasedOffsets:    aliasedOffsets,
		regAlloc:          regAlloc,
		savedCalleeRegs:   savedCalleeRegs,
		calleeSaveOffsets: calleeSaveOffsets,
		frameSize:         frameSize,
		tryFrameBase:      -int32(localsBytes),
		tryBlockDepth:     tryBlockDepth,
	}

	// Prologue: push rbp; mov rbp, rsp; sub rsp, frameSize
	b.emitBytes(0x55)             // push rbp
	b.emitBytes(0x48, 0x89, 0xE5) // mov rbp, rsp
	if frameSize <= 127 {
		b.emitBytes(0x48, 0x83, 0xEC, byte(frameSize)) // sub rsp, imm8
	} else {
		b.emitBytes(0x48, 0x81, 0xEC) // sub rsp, imm32
		b.emitU32(frameSize)
	}
	b.emitSaveCalleeRegs(layout)

	if closureEnvironment(fn) {
		b.emitMovX64(11, 0) // preserve the incoming environment before spilling stack arguments
	}
	// Spill incoming register/stack parameters into their frame slots
	for idx, p := range fn.Params {
		off := paramOffsets[cleanName(p.Name)]
		switch idx {
		case 0:
			b.emitStoreRCXToRBP(off)
			b.cachedRCXVal = p
		case 1:
			b.emitStoreRDXToRBP(off)
		case 2:
			b.emitStoreR8ToRBP(off)
		case 3:
			b.emitStoreR9ToRBP(off)
		default:
			callerStackOff := int32(48 + (idx-4)*8)
			b.emitLoadRAXFromRBP(callerStackOff)
			b.emitStoreRAXToRBP(off)
		}
	}

	// Emit basic blocks
	if err := b.emitBlocks(fn, layout, fn.Blocks); err != nil {
		return err
	}

	// Default epilogue fallthrough
	b.emitBytes(0x31, 0xC0) // xor eax, eax
	b.emitRestoreCalleeRegs(layout)
	b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3) // mov rsp, rbp; pop rbp; ret

	// Out-of-line deferred cold/slow paths
	for _, slow := range layout.deferredSlowPaths {
		slow()
	}
	return nil
}

func (b *MachineCodeBuilder) emitBlocks(fn *ir.Function, layout *fnFrameLayout, blocks []*ir.BasicBlock) error {
	for _, blk := range blocks {
		blkLabel := fmt.Sprintf("%s_blk_%s", layout.fnLabel, blk.Label)
		b.defineLabel(blkLabel)

		nInst := len(blk.Instructions)
		fuseBranch := false
		var cmpInst *ir.CompareInst
		var brTerm *ir.BranchTerminator

		if bt, ok := blk.Terminator.(*ir.BranchTerminator); ok && nInst > 0 && layout.inTryDepth == 0 {
			if ci, isCmp := blk.Instructions[nInst-1].(*ir.CompareInst); isCmp && ci.Op != ir.OpSpaceship {
				isFloatCmp := ci.Left.Type().Kind == ir.TypeKindF64 || ci.Right.Type().Kind == ir.TypeKindF64
				if condTemp, isTemp := bt.Cond.(*ir.TempValue); isTemp && condTemp.ID == ci.Dest.ID && !isFloatCmp {
					fuseBranch = true
					cmpInst = ci
					brTerm = bt
				}
			}
		}

		limit := nInst
		if fuseBranch {
			limit = nInst - 1
		}

		for idx := 0; idx < limit; idx++ {
			inst := blk.Instructions[idx]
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

		if fuseBranch {
			if err := b.emitFusedCompareBranch(fn, layout, cmpInst, brTerm); err != nil {
				return err
			}
		} else if blk.Terminator != nil {
			if err := b.emitTerminator(fn, layout, blk.Terminator); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *MachineCodeBuilder) emitFusedCompareBranch(fn *ir.Function, layout *fnFrameLayout, ci *ir.CompareInst, bt *ir.BranchTerminator) error {
	trueLbl := fmt.Sprintf("%s_blk_%s", layout.fnLabel, bt.TrueBlock.Label)
	falseLbl := fmt.Sprintf("%s_blk_%s", layout.fnLabel, bt.FalseBlock.Label)

	_, leftIsNull := ci.Left.(*ir.ConstNull)
	_, rightIsNull := ci.Right.(*ir.ConstNull)
	if !leftIsNull && !rightIsNull && (ci.Left.Type().Kind == ir.TypeKindString || ci.Right.Type().Kind == ir.TypeKindString) && (ci.Op == ir.OpCmpEq || ci.Op == ir.OpCmpNe) {
		b.emitCallWithArgs(layout, "__joss_rt_strcmp", []ir.Value{ci.Left, ci.Right})
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		if ci.Op == ir.OpCmpEq {
			b.emitJeLabel(trueLbl)
		} else {
			b.emitJneLabel(trueLbl)
		}
		b.emitJmpLabel(falseLbl)
		return nil
	}

	b.emitLoadValToRAX(layout, ci.Left)
	if cInt, ok := ci.Right.(*ir.ConstInt); ok && cInt.Val >= -0x80000000 && cInt.Val <= 0x7FFFFFFF {
		val := cInt.Val
		if val == 0 && (ci.Op == ir.OpCmpEq || ci.Op == ir.OpCmpNe) {
			b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		} else if val >= -128 && val <= 127 {
			b.emitBytes(0x48, 0x83, 0xF8, byte(val)) // cmp rax, imm8
		} else {
			b.emitBytes(0x48, 0x3D) // cmp rax, imm32
			b.emitU32(uint32(val))
		}
	} else {
		b.emitLoadValToRCX(layout, ci.Right)
		b.emitBytes(0x48, 0x39, 0xC8) // cmp rax, rcx
	}

	switch ci.Op {
	case ir.OpCmpEq:
		b.emitJeLabel(trueLbl)
	case ir.OpCmpNe:
		b.emitJneLabel(trueLbl)
	case ir.OpCmpLt:
		b.emitJlLabel(trueLbl)
	case ir.OpCmpLe:
		b.emitJleLabel(trueLbl)
	case ir.OpCmpGt:
		b.emitJgLabel(trueLbl)
	case ir.OpCmpGe:
		b.emitJgeLabel(trueLbl)
	default:
		b.emitInstruction(fn, layout, ci)
		b.emitTerminator(fn, layout, bt)
		return nil
	}
	b.emitJmpLabel(falseLbl)
	return nil
}

func (b *MachineCodeBuilder) emitTryCatch(fn *ir.Function, layout *fnFrameLayout, tc *ir.TryCatchInst) error {
	catchEntryLbl := fmt.Sprintf("%s_tc_catch_entry_%d", layout.fnLabel, tc.ID)
	tryEndLbl := fmt.Sprintf("%s_tc_end_%d", layout.fnLabel, tc.ID)

	// Publish the stack-resident handler only after saving its unwind state.
	b.emitBytes(0x4C, 0x8D, 0x85) // lea r8,[rbp+record]
	b.emitU32(uint32(layout.tryFrameBase + int32(layout.inTryDepth*x64TryFrameBytes)))
	b.emitPushTryFrame(catchEntryLbl)

	// 2. Emit TryBlocks with incremented inTryDepth
	layout.inTryDepth++
	if err := b.emitBlocks(fn, layout, tc.TryBlocks); err != nil {
		return err
	}
	layout.inTryDepth--

	// The normal exit drops this handler. The throw path already dropped it.
	b.emitPopTryFrames(1, 0)
	b.emitJmpLabel(tryEndLbl)

	// 4. Catch handler entry: the throw path has already restored registers and removed this handler
	b.defineLabel(catchEntryLbl)
	if tc.CatchVarPtr != nil {
		if temp, ok := tc.CatchVarPtr.(*ir.TempValue); ok {
			b.emitMovRAXData(dataOffExceptionVal)
			b.emitStoreRAXToRBP(layout.tempOffsets[temp.ID])
		}
	}
	if err := b.emitBlocks(fn, layout, tc.CatchBlocks); err != nil {
		return err
	}

	b.defineLabel(tryEndLbl)
	return nil
}

func (b *MachineCodeBuilder) emitInstruction(fn *ir.Function, layout *fnFrameLayout, inst ir.Instruction) error {
	switch i := inst.(type) {
	case *ir.AllocaInst:
		if i.AllocType.Kind == ir.TypeKindString {
			b.emitLeaRAXString("")
		} else {
			b.emitBytes(0x31, 0xC0) // xor eax, eax
		}
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.StoreInst:
		if temp, ok := i.Ptr.(*ir.TempValue); ok && layout.allocaTemps[temp.ID] {
			dstOff := layout.tempOffsets[temp.ID]
			if vTemp, ok2 := i.Val.(*ir.TempValue); ok2 {
				if layout.tempOffsets[vTemp.ID] == dstOff {
					return nil
				}
			}
			b.emitLoadValToRAX(layout, i.Val)
			b.emitStoreRAXToRBP(dstOff)
		} else {
			b.emitLoadValToRCX(layout, i.Ptr)
			b.emitLoadValToRAX(layout, i.Val)
			b.emitBytes(0x48, 0x89, 0x01) // mov [rcx], rax
			b.invalidateRegCache()
		}

	case *ir.LoadInst:
		if temp, ok := i.Ptr.(*ir.TempValue); ok && layout.allocaTemps[temp.ID] {
			srcOff := layout.tempOffsets[temp.ID]
			dstOff := layout.tempOffsets[i.Dest.ID]
			if srcOff != dstOff {
				b.emitLoadRAXFromRBP(srcOff)
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
		} else {
			b.emitLoadValToRCX(layout, i.Ptr)
			b.emitBytes(0x48, 0x8B, 0x01) // mov rax, [rcx]
			b.emitStoreTempFromRAX(layout, i.Dest)
			b.cachedRAXVal = i.Dest
		}

	case *ir.GlobalLoadInst:
		offset, ok := nativeGlobalOffset(b.prog, i.GlobalName)
		if !ok {
			return fmt.Errorf("native backend: global no registrada %q", i.GlobalName)
		}
		b.emitMovRAXData(offset)
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.GlobalStoreInst:
		offset, ok := nativeGlobalOffset(b.prog, i.GlobalName)
		if !ok {
			return fmt.Errorf("native backend: global no registrada %q", i.GlobalName)
		}
		b.emitLoadValToRAX(layout, i.Val)
		b.emitMovDataRAX(offset)

	case *ir.MoveInst:
		b.emitLoadValToRAX(layout, i.Src)
		b.emitStoreTempFromRAX(layout, i.Dest)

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
		b.emitLoadValToRAX(layout, i.Val)
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.BoxValueInst:
		var tag uint32 = 1 // INT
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
		b.emitLoadValToRAX(layout, i.Val)
		b.emitBytes(0x48, 0x89, 0xC2) // mov rdx, rax
		b.emitBytes(0xB9)             // mov ecx, tag
		b.emitU32(tag)
		b.emitCallLabel("joss_box_value")
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.UnboxValueInst:
		b.emitLoadValToRAX(layout, i.Val)
		b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax
		b.emitCallLabel("joss_unbox_value")
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.BinaryInst:
		isFloat := (i.Dest != nil && i.Dest.Type().Kind == ir.TypeKindF64) ||
			i.Left.Type().Kind == ir.TypeKindF64 || i.Right.Type().Kind == ir.TypeKindF64

		if isFloat {
			b.emitLoadValToXMM0(layout, i.Left)
			dispRight, hasDisp := getFloatStackDisp(layout, i.Right)
			if hasDisp {
				switch i.Op {
				case ir.OpAdd:
					b.asmListing.WriteString(fmt.Sprintf("    addsd xmm0, [rbp%+d]\n", dispRight))
					b.emitBytes(0xF2, 0x0F, 0x58, 0x85)
					b.emitU32(uint32(dispRight))
				case ir.OpSub:
					b.asmListing.WriteString(fmt.Sprintf("    subsd xmm0, [rbp%+d]\n", dispRight))
					b.emitBytes(0xF2, 0x0F, 0x5C, 0x85)
					b.emitU32(uint32(dispRight))
				case ir.OpMul:
					b.asmListing.WriteString(fmt.Sprintf("    mulsd xmm0, [rbp%+d]\n", dispRight))
					b.emitBytes(0xF2, 0x0F, 0x59, 0x85)
					b.emitU32(uint32(dispRight))
				case ir.OpDiv:
					b.asmListing.WriteString(fmt.Sprintf("    divsd xmm0, [rbp%+d]\n", dispRight))
					b.emitBytes(0xF2, 0x0F, 0x5E, 0x85)
					b.emitU32(uint32(dispRight))
				}
			} else {
				b.emitLoadValToXMM1(layout, i.Right)
				switch i.Op {
				case ir.OpAdd:
					b.emitBytes(0xF2, 0x0F, 0x58, 0xC1) // addsd xmm0, xmm1
				case ir.OpSub:
					b.emitBytes(0xF2, 0x0F, 0x5C, 0xC1) // subsd xmm0, xmm1
				case ir.OpMul:
					b.emitBytes(0xF2, 0x0F, 0x59, 0xC1) // mulsd xmm0, xmm1
				case ir.OpDiv:
					b.emitBytes(0xF2, 0x0F, 0x5E, 0xC1) // divsd xmm0, xmm1
				}
			}
			b.emitStoreXMM0ToRBP(layout.tempOffsets[i.Dest.ID])
			return nil
		}

		leftAny := i.Left.Type().Kind == ir.TypeKindMixed || i.Left.Type().Kind == ir.TypeKindUnknown
		rightAny := i.Right.Type().Kind == ir.TypeKindMixed || i.Right.Type().Kind == ir.TypeKindUnknown
		emittedOp := false
		operandsReady := false

		if leftAny && rightAny {
			b.emitLoadValToRCX(layout, i.Left)
			b.emitCallLabel("fn_intval")
			b.emitBytes(0x50, 0x48, 0x83, 0xEC, 0x08) // push rax; sub rsp, 8
			b.invalidateRegCache()
			b.emitLoadValToRCX(layout, i.Right)
			b.emitCallLabel("fn_intval")
			b.emitBytes(0x48, 0x89, 0xC1)             // mov rcx, rax
			b.emitBytes(0x48, 0x83, 0xC4, 0x08, 0x58) // add rsp, 8; pop rax
			b.invalidateRegCache()
			operandsReady = true
		} else if !leftAny && rightAny {
			b.emitLoadValToRCX(layout, i.Right)
			b.emitCallLabel("fn_intval")
			b.emitBytes(0x50, 0x48, 0x83, 0xEC, 0x08) // push rax; sub rsp, 8
			b.invalidateRegCache()
			b.emitLoadValToRAX(layout, i.Left)
			b.emitBytes(0x48, 0x83, 0xC4, 0x08, 0x59) // add rsp, 8; pop rcx
			b.invalidateRegCache()
			operandsReady = true
		} else if leftAny {
			b.emitLoadValToRCX(layout, i.Left)
			b.emitCallLabel("fn_intval")
			b.invalidateRegCache()
			if _, isConst := i.Right.(*ir.ConstInt); !isConst {
				b.emitBytes(0x50, 0x48, 0x83, 0xEC, 0x08) // push rax; sub rsp, 8
				b.emitLoadValToRCX(layout, i.Right)
				b.emitBytes(0x48, 0x83, 0xC4, 0x08, 0x58) // add rsp, 8; pop rax
				b.invalidateRegCache()
				operandsReady = true
			}
		} else {
			b.emitLoadValToRAX(layout, i.Left)
		}

		if !operandsReady {
			if cInt, ok := i.Right.(*ir.ConstInt); ok {
				val := cInt.Val
				switch i.Op {
				case ir.OpAdd:
					if val == 1 {
						b.emitBytes(0x48, 0xFF, 0xC0) // inc rax
						emittedOp = true
					} else if val == -1 {
						b.emitBytes(0x48, 0xFF, 0xC8) // dec rax
						emittedOp = true
					} else if val >= -128 && val <= 127 {
						b.emitBytes(0x48, 0x83, 0xC0, byte(val)) // add rax, imm8
						emittedOp = true
					} else if val >= -0x80000000 && val <= 0x7FFFFFFF {
						b.emitBytes(0x48, 0x05) // add rax, imm32
						b.emitU32(uint32(val))
						emittedOp = true
					}
				case ir.OpSub:
					if val == 1 {
						b.emitBytes(0x48, 0xFF, 0xC8) // dec rax
						emittedOp = true
					} else if val == -1 {
						b.emitBytes(0x48, 0xFF, 0xC0) // inc rax
						emittedOp = true
					} else if val >= -128 && val <= 127 {
						b.emitBytes(0x48, 0x83, 0xE8, byte(val)) // sub rax, imm8
						emittedOp = true
					} else if val >= -0x80000000 && val <= 0x7FFFFFFF {
						b.emitBytes(0x48, 0x2D) // sub rax, imm32
						b.emitU32(uint32(val))
						emittedOp = true
					}
				case ir.OpMul:
					if val >= -128 && val <= 127 {
						b.emitBytes(0x48, 0x6B, 0xC0, byte(val)) // imul rax, rax, imm8
						emittedOp = true
					} else if val >= -0x80000000 && val <= 0x7FFFFFFF {
						b.emitBytes(0x48, 0x69, 0xC0) // imul rax, rax, imm32
						b.emitU32(uint32(val))
						emittedOp = true
					}
				case ir.OpAnd:
					if val >= -128 && val <= 127 {
						b.emitBytes(0x48, 0x83, 0xE0, byte(val)) // and rax, imm8
						emittedOp = true
					} else if val >= -0x80000000 && val <= 0x7FFFFFFF {
						b.emitBytes(0x48, 0x25) // and rax, imm32
						b.emitU32(uint32(val))
						emittedOp = true
					}
				}
			}
		}

		if !emittedOp {
			if !operandsReady {
				b.emitLoadValToRCX(layout, i.Right)
			}

			switch i.Op {
			case ir.OpAdd:
				b.emitBytes(0x48, 0x01, 0xC8) // add rax, rcx
			case ir.OpSub:
				b.emitBytes(0x48, 0x29, 0xC8) // sub rax, rcx
			case ir.OpMul:
				b.emitBytes(0x48, 0x0F, 0xAF, 0xC1) // imul rax, rcx
			case ir.OpDiv:
				b.emitBytes(0x48, 0x99)       // cqo
				b.emitBytes(0x48, 0xF7, 0xF9) // idiv rcx
			case ir.OpMod:
				b.emitBytes(0x48, 0x99)       // cqo
				b.emitBytes(0x48, 0xF7, 0xF9) // idiv rcx
				b.emitBytes(0x48, 0x89, 0xD0) // mov rax, rdx
			case ir.OpShl:
				b.emitBytes(0x48, 0xD3, 0xE0) // sal rax, cl
			case ir.OpShr:
				b.emitBytes(0x48, 0xD3, 0xF8) // sar rax, cl
			case ir.OpAnd:
				b.emitBytes(0x48, 0x21, 0xC8) // and rax, rcx
			case ir.OpOr:
				b.emitBytes(0x48, 0x09, 0xC8) // or rax, rcx
			case ir.OpXor:
				b.emitBytes(0x48, 0x31, 0xC8) // xor rax, rcx
			}
		}
		b.emitStoreTempFromRAX(layout, i.Dest)
		b.cachedRAXVal = i.Dest

	case *ir.CompareInst:
		_, leftIsNull := i.Left.(*ir.ConstNull)
		_, rightIsNull := i.Right.(*ir.ConstNull)
		if !leftIsNull && !rightIsNull && (i.Left.Type().Kind == ir.TypeKindString || i.Right.Type().Kind == ir.TypeKindString) && (i.Op == ir.OpCmpEq || i.Op == ir.OpCmpNe) {
			b.emitCallWithArgs(layout, "__joss_rt_strcmp", []ir.Value{i.Left, i.Right})
			b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
			if i.Op == ir.OpCmpEq {
				b.emitBytes(0x0F, 0x94, 0xC0) // sete al
			} else {
				b.emitBytes(0x0F, 0x95, 0xC0) // setne al
			}
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0) // movzx rax, al
			b.emitStoreTempFromRAX(layout, i.Dest)
			return nil
		}

		isFloatCmp := i.Left.Type().Kind == ir.TypeKindF64 || i.Right.Type().Kind == ir.TypeKindF64
		if isFloatCmp {
			b.emitLoadValToXMM0(layout, i.Left)
			dispRight, hasDisp := getFloatStackDisp(layout, i.Right)
			if hasDisp {
				b.asmListing.WriteString(fmt.Sprintf("    ucomisd xmm0, [rbp%+d]\n", dispRight))
				b.emitBytes(0x66, 0x0F, 0x2E, 0x85)
				b.emitU32(uint32(dispRight))
			} else {
				b.emitLoadValToXMM1(layout, i.Right)
				b.emitBytes(0x66, 0x0F, 0x2E, 0xC1) // ucomisd xmm0, xmm1
			}
			switch i.Op {
			case ir.OpCmpEq:
				b.emitBytes(0x0F, 0x94, 0xC0) // sete al
			case ir.OpCmpNe:
				b.emitBytes(0x0F, 0x95, 0xC0) // setne al
			case ir.OpCmpLt:
				b.emitBytes(0x0F, 0x92, 0xC0) // setb al
			case ir.OpCmpLe:
				b.emitBytes(0x0F, 0x96, 0xC0) // setbe al
			case ir.OpCmpGt:
				b.emitBytes(0x0F, 0x97, 0xC0) // seta al
			case ir.OpCmpGe:
				b.emitBytes(0x0F, 0x93, 0xC0) // setae al
			}
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0) // movzx rax, al
			b.emitStoreTempFromRAX(layout, i.Dest)
			return nil
		}

		cmpLeftAny := !leftIsNull && (i.Left.Type().Kind == ir.TypeKindMixed || i.Left.Type().Kind == ir.TypeKindUnknown)
		cmpRightAny := !rightIsNull && (i.Right.Type().Kind == ir.TypeKindMixed || i.Right.Type().Kind == ir.TypeKindUnknown)
		isOrderingCmp := i.Op == ir.OpCmpLt || i.Op == ir.OpCmpLe || i.Op == ir.OpCmpGt || i.Op == ir.OpCmpGe || i.Op == ir.OpSpaceship

		if isOrderingCmp && (cmpLeftAny || cmpRightAny) {
			if cmpLeftAny && cmpRightAny {
				b.emitLoadValToRCX(layout, i.Left)
				b.emitCallLabel("fn_intval")
				b.emitBytes(0x50, 0x48, 0x83, 0xEC, 0x08)
				b.invalidateRegCache()
				b.emitLoadValToRCX(layout, i.Right)
				b.emitCallLabel("fn_intval")
				b.emitBytes(0x48, 0x89, 0xC1)
				b.emitBytes(0x48, 0x83, 0xC4, 0x08, 0x58)
				b.invalidateRegCache()
				b.emitBytes(0x48, 0x39, 0xC8) // cmp rax, rcx
			} else if !cmpLeftAny && cmpRightAny {
				b.emitLoadValToRCX(layout, i.Right)
				b.emitCallLabel("fn_intval")
				b.emitBytes(0x50, 0x48, 0x83, 0xEC, 0x08)
				b.invalidateRegCache()
				b.emitLoadValToRAX(layout, i.Left)
				b.emitBytes(0x48, 0x83, 0xC4, 0x08, 0x59)
				b.invalidateRegCache()
				b.emitBytes(0x48, 0x39, 0xC8) // cmp rax, rcx
			} else {
				b.emitLoadValToRCX(layout, i.Left)
				b.emitCallLabel("fn_intval")
				b.invalidateRegCache()
				if cInt, ok := i.Right.(*ir.ConstInt); ok && cInt.Val >= -0x80000000 && cInt.Val <= 0x7FFFFFFF {
					val := cInt.Val
					if val >= -128 && val <= 127 {
						b.emitBytes(0x48, 0x83, 0xF8, byte(val))
					} else {
						b.emitBytes(0x48, 0x3D)
						b.emitU32(uint32(val))
					}
				} else {
					b.emitBytes(0x50, 0x48, 0x83, 0xEC, 0x08)
					b.emitLoadValToRCX(layout, i.Right)
					b.emitBytes(0x48, 0x83, 0xC4, 0x08, 0x58)
					b.invalidateRegCache()
					b.emitBytes(0x48, 0x39, 0xC8)
				}
			}
		} else {
			b.emitLoadValToRAX(layout, i.Left)
			if cInt, ok := i.Right.(*ir.ConstInt); ok && cInt.Val >= -0x80000000 && cInt.Val <= 0x7FFFFFFF {
				val := cInt.Val
				if val == 0 && (i.Op == ir.OpCmpEq || i.Op == ir.OpCmpNe) {
					b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
				} else if val >= -128 && val <= 127 {
					b.emitBytes(0x48, 0x83, 0xF8, byte(val)) // cmp rax, imm8
				} else {
					b.emitBytes(0x48, 0x3D) // cmp rax, imm32
					b.emitU32(uint32(val))
				}
			} else {
				b.emitLoadValToRCX(layout, i.Right)
				b.emitBytes(0x48, 0x39, 0xC8) // cmp rax, rcx
			}
		}
		switch i.Op {
		case ir.OpCmpEq:
			b.emitBytes(0x0F, 0x94, 0xC0)       // sete al
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0) // movzx rax, al
		case ir.OpCmpNe:
			b.emitBytes(0x0F, 0x95, 0xC0)       // setne al
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0) // movzx rax, al
		case ir.OpCmpLt:
			b.emitBytes(0x0F, 0x9C, 0xC0)       // setl al
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0) // movzx rax, al
		case ir.OpCmpLe:
			b.emitBytes(0x0F, 0x9E, 0xC0)       // setle al
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0) // movzx rax, al
		case ir.OpCmpGt:
			b.emitBytes(0x0F, 0x9F, 0xC0)       // setg al
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0) // movzx rax, al
		case ir.OpCmpGe:
			b.emitBytes(0x0F, 0x9D, 0xC0)       // setge al
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0) // movzx rax, al
		case ir.OpSpaceship:
			b.emitBytes(0x0F, 0x9F, 0xC0)                         // setg al
			b.emitBytes(0x48, 0x0F, 0xB6, 0xC0)                   // movzx rax, al
			b.emitBytes(0x48, 0xC7, 0xC2, 0xFF, 0xFF, 0xFF, 0xFF) // mov rdx, -1
			b.emitBytes(0x48, 0x0F, 0x4C, 0xC2)                   // cmovl rax, rdx
		}
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.UnaryInst:
		b.emitLoadValToRAX(layout, i.Val)
		switch i.Op {
		case ir.OpNeg:
			if i.Val.Type().Kind == ir.TypeKindF64 || (i.Dest != nil && (i.Dest.Type().Kind == ir.TypeKindF64)) {
				b.emitBytes(0x48, 0x0F, 0xBA, 0xF8, 0x3F) // btc rax, 63 (toggle IEEE-754 sign bit)
			} else {
				b.emitBytes(0x48, 0xF7, 0xD8) // neg rax
			}
		case ir.OpNot:
			lblNotZero := fmt.Sprintf(".not_zero_%d", b.text.Len())
			lblNotDone := fmt.Sprintf(".not_done_%d", b.text.Len())
			b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
			b.emitJneLabel(lblNotZero)
			b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00) // mov eax, 1 (null is falsy)
			b.emitJmpLabel(lblNotDone)
			b.defineLabel(lblNotZero)
			// Check if pointer to empty string (falsy)
			b.emitBytes(0x48, 0x81, 0xF8, 0x00, 0x00, 0x01, 0x00) // cmp rax, 0x10000
			b.emitJlLabel(lblNotDone + "_falsy")
			b.emitBytes(0x80, 0x38, 0x00) // cmp byte ptr [rax], 0
			b.emitJneLabel(lblNotDone + "_falsy")
			b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00) // mov eax, 1 (empty string is falsy)
			b.emitJmpLabel(lblNotDone)
			b.defineLabel(lblNotDone + "_falsy")
			b.emitBytes(0x31, 0xC0) // xor eax, eax (truthy -> not is 0)
			b.defineLabel(lblNotDone)
		}
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.CallBuiltinInst:
		if (i.BuiltinID == "__joss_bit_and" || i.BuiltinID == "__joss_bit_or" || i.BuiltinID == "__joss_bit_xor") && len(i.Args) == 2 {
			b.emitLoadValToRCX(layout, i.Args[1])
			b.emitLoadValToRAX(layout, i.Args[0])
			switch i.BuiltinID {
			case "__joss_bit_and":
				b.emitBytes(0x48, 0x21, 0xC8) // and rax, rcx
			case "__joss_bit_or":
				b.emitBytes(0x48, 0x09, 0xC8) // or rax, rcx
			case "__joss_bit_xor":
				b.emitBytes(0x48, 0x31, 0xC8) // xor rax, rcx
			}
			b.invalidateRegCache()
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
				b.cachedRAXVal = i.Dest
			}
			return nil
		}
		if i.BuiltinID == "__joss_syscall" && len(i.Args) >= 1 {
			b.invalidateRegCache()
			// x86_64 syscall ABI: RAX=num, RDI=a1, RSI=a2, RDX=a3, R10=a4, R8=a5, R9=a6
			if len(i.Args) >= 7 {
				b.emitLoadValToRAX(layout, i.Args[6])
				b.emitBytes(0x49, 0x89, 0xC1) // mov r9, rax
			}
			if len(i.Args) >= 6 {
				b.emitLoadValToR8(layout, i.Args[5])
			}
			if len(i.Args) >= 5 {
				b.emitLoadValToRAX(layout, i.Args[4])
				b.emitBytes(0x49, 0x89, 0xC2) // mov r10, rax
			}
			if len(i.Args) >= 4 {
				b.emitLoadValToRDX(layout, i.Args[3])
			}
			if len(i.Args) >= 3 {
				b.emitLoadValToRAX(layout, i.Args[2])
				b.emitBytes(0x48, 0x89, 0xC6) // mov rsi, rax
			}
			if len(i.Args) >= 2 {
				b.emitLoadValToRAX(layout, i.Args[1])
				b.emitBytes(0x48, 0x89, 0xC7) // mov rdi, rax
			}
			b.emitLoadValToRAX(layout, i.Args[0])
			b.emitBytes(0x0F, 0x05) // syscall
			b.invalidateRegCache()
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
				b.cachedRAXVal = i.Dest
			}
			return nil
		}
		fnLabel := "fn_" + i.BuiltinID
		if (i.BuiltinID == "__joss_http_dispatch" || i.BuiltinID == "__joss_get_embedded_asset") && b.prog.Functions[i.BuiltinID] == nil {
			if i.BuiltinID == "__joss_http_dispatch" && len(i.Args) >= 3 && b.prog.Functions["joss_ws_run_loop"] != nil {
				b.emitCallWithArgs(layout, "fn_joss_ws_run_loop", []ir.Value{i.Args[2]})
			} else {
				b.emitLeaRAXString("")
			}
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		if i.BuiltinID == "__joss_zip_extract" {
			fnLabel = "joss_zip_extract"
		} else if i.BuiltinID == "cerr" {
			fnLabel = "fn_Console_error"
		} else if i.BuiltinID == "csrf_field" && hasProgramFunction(b.prog, "__joss_csrf_field") {
			fnLabel = "fn___joss_csrf_field"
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
		} else if i.BuiltinID == "intval" && len(i.Args) > 0 && (i.Args[0].Type().IsInteger() || i.Args[0].Type().Kind == ir.TypeKindBool) {
			b.emitLoadValToRAX(layout, i.Args[0])
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		} else if i.BuiltinID == "intval" && len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64) {
			b.emitLoadValToXMM0(layout, i.Args[0])
			b.emitBytes(0xF2, 0x48, 0x0F, 0x2C, 0xC0) // cvttsd2si rax, xmm0 (truncate toward zero)
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		} else if (i.BuiltinID == "floatval" || i.BuiltinID == "doubleval") && len(i.Args) > 0 {
			argKind := i.Args[0].Type().Kind
			if argKind == ir.TypeKindString {
				fnLabel = "fn_floatval_str"
			} else if argKind == ir.TypeKindF64 {
				b.emitLoadValToRAX(layout, i.Args[0])
				if i.Dest != nil {
					b.emitStoreTempFromRAX(layout, i.Dest)
				}
				return nil
			}
		}
		b.emitCallWithArgs(layout, fnLabel, i.Args)
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
		}
	case *ir.CallPrimitiveMethodInst:
		if isNativePrimitiveMethod(i.TypeKind, i.MethodName) {
			fnLabel := ""
			tk := strings.ToLower(i.TypeKind)
			switch {
			case strings.HasPrefix(tk, "array"):
				switch i.MethodName {
				case "length", "count":
					fnLabel = "joss_arr_len"
				case "push":
					fnLabel = "joss_arr_push_i64"
				case "pop":
					fnLabel = "fn_array_pop"
				}
			case strings.HasPrefix(tk, "string"):
				if i.MethodName == "length" {
					fnLabel = "fn_strlen"
				}
			case strings.HasPrefix(tk, "map"):
				if i.MethodName == "length" || i.MethodName == "count" {
					fnLabel = "joss_map_len"
				}
			}
			if fnLabel != "" {
				b.emitCallWithArgs(layout, fnLabel, i.Args)
				if i.Dest != nil {
					b.emitStoreTempFromRAX(layout, i.Dest)
				}
				return nil
			}
		}
		return fmt.Errorf("%s", analyzer.FormatCapabilityError("primitive method "+i.TypeKind+"::"+i.MethodName))

	case *ir.CallHostServiceInst:
		if i.ClassName == "Server" && i.MethodName == "start" {
			b.emitCallWithArgs(layout, "fn_Server_start", i.Args)
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		if i.ClassName == "Plugin" {
			fnLabel := "fn_" + jossHostServiceFunctionName(b.prog, i.ClassName, i.MethodName)
			b.emitCallWithArgs(layout, fnLabel, i.Args)
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		if b.hostServiceAvailable(i.ClassName, i.MethodName) {
			if b.isJITMode && !b.hasNativeIntrinsic(i.ClassName, i.MethodName) && !hasJossHostServiceImplementation(b.prog, i.ClassName, i.MethodName) {
				b.emitCallHostBridgeWithArgs(layout, i.ClassName+"::"+i.MethodName, i.Args)
				if i.Dest != nil {
					b.emitStoreTempFromRAX(layout, i.Dest)
				}
				return nil
			}
			fnLabel := "fn_" + jossHostServiceFunctionName(b.prog, i.ClassName, i.MethodName)
			if i.ClassName == "View" && i.MethodName == "render" {
				fnLabel = "fn_view"
			}
			b.emitCallWithArgs(layout, fnLabel, i.Args)
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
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
				b.emitCallWithArgs(layout, "fn_joss_ws_run_loop", []ir.Value{i.Args[2]})
			} else {
				b.emitLeaRAXString("")
			}
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		if (i.Callee == "print" || i.Callee == "println" || i.Callee == "echo") && len(i.Args) == 1 {
			arg := i.Args[0]
			rtFn := "joss_print_mixed"
			if arg.Type().Kind == ir.TypeKindString {
				rtFn = "joss_print_string"
			} else if arg.Type().Kind == ir.TypeKindBool {
				rtFn = "joss_print_bool"
			} else if arg.Type().Kind == ir.TypeKindI64 {
				rtFn = "joss_print_i64"
			}
			b.emitCallWithArgs(layout, rtFn, i.Args)
			if i.Dest != nil {
				b.emitBytes(0x31, 0xC0)
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		fnLabel := "fn_" + i.Callee
		if strings.HasPrefix(i.Callee, "fn_") {
			fnLabel = i.Callee
		} else if b.prog.Functions[i.Callee] != nil {
			fnLabel = "fn_" + i.Callee
		} else if strings.HasPrefix(i.Callee, "__joss_rt_") || strings.HasPrefix(i.Callee, "joss_") {
			fnLabel = i.Callee
		}
		if i.Callee == "is_not_null" || i.Callee == "joss_is_not_null" {
			fnLabel = "joss_is_not_null"
		} else if i.Callee == "strtotime" && hasProgramFunction(b.prog, "__joss_strtotime") {
			fnLabel = "fn___joss_strtotime"
		} else if i.Callee == "base64_decode" && hasProgramFunction(b.prog, "__joss_base64url_decode_str") {
			fnLabel = "fn___joss_base64url_decode_str"
		} else if i.Callee == "file_put_contents" && hasProgramFunction(b.prog, "__joss_file_put_contents") {
			fnLabel = "fn___joss_file_put_contents"
		} else if i.Callee == "unlink" && hasProgramFunction(b.prog, "__joss_unlink") {
			fnLabel = "fn___joss_unlink"
		} else if i.Callee == "__joss_host_Plugin_call" && hasProgramFunction(b.prog, "__joss_plugin_dispatch") {
			fnLabel = "fn___joss_plugin_dispatch"
		} else if i.Callee == "csrf_field" && hasProgramFunction(b.prog, "__joss_csrf_field") {
			fnLabel = "fn___joss_csrf_field"
		} else if i.Callee == "md5" && hasProgramFunction(b.prog, "__joss_md5") {
			fnLabel = "fn___joss_md5"
		} else if i.Callee == "gmdate" && hasProgramFunction(b.prog, "__joss_gmdate") {
			fnLabel = "fn___joss_gmdate"
		} else if i.Callee == "rsa_sign_sha256" && hasProgramFunction(b.prog, "__joss_rsa_sign_sha256") {
			fnLabel = "fn___joss_rsa_sign_sha256"
		} else if i.Callee == "to_string" || i.Callee == "strval" {
			if len(i.Args) == 1 && i.Args[0].Type().Kind == ir.TypeKindBool {
				fnLabel = "joss_bool_to_str"
			} else if len(i.Args) == 1 && i.Args[0].Type().IsInteger() {
				fnLabel = "joss_i64_to_str"
			} else if len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64) {
				fnLabel = "joss_f64_to_string"
			} else {
				fnLabel = "joss_to_string"
			}
		} else if i.Callee == "intval" && len(i.Args) > 0 && (i.Args[0].Type().IsInteger() || i.Args[0].Type().Kind == ir.TypeKindBool) {
			b.emitLoadValToRAX(layout, i.Args[0])
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		} else if i.Callee == "intval" && len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64) {
			b.emitLoadValToXMM0(layout, i.Args[0])
			b.emitBytes(0xF2, 0x48, 0x0F, 0x2C, 0xC0) // cvttsd2si rax, xmm0 (truncate toward zero)
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		} else if (i.Callee == "floatval" || i.Callee == "doubleval") && len(i.Args) > 0 {
			argKind := i.Args[0].Type().Kind
			if argKind == ir.TypeKindString {
				fnLabel = "fn_floatval_str"
			} else if argKind == ir.TypeKindF64 {
				b.emitLoadValToRAX(layout, i.Args[0])
				if i.Dest != nil {
					b.emitStoreTempFromRAX(layout, i.Dest)
				}
				return nil
			}
		}
		trackedCall := b.prog != nil && b.prog.Functions[i.Callee] != nil
		if trackedCall {
			b.emitPushNativeStackFrame(fn, fn.SourceLine)
		}
		b.emitCallWithArgs(layout, fnLabel, i.Args)
		if trackedCall {
			b.emitPopNativeStackFrame()
		}
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
		}

	case *ir.CallIndirectInst:
		b.emitCallIndirectWithArgs(layout, i.CalleeVal, i.Args)
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
		}

	case *ir.CallRuntimeInst:
		if i.Func == "joss_closure_env_get" {
			b.emitMovX64(0, 11)
			b.invalidateRegCache()
			b.emitStoreTempFromRAX(layout, i.Dest)
			return nil
		}
		if i.Func == "joss_register_plugin_dispatcher" {
			return nil
		}
		if i.Func == "joss_dev_view_chunk" {
			if b.prog.Functions["__joss_dev_view_chunk"] != nil {
				b.emitCallWithArgs(layout, "fn___joss_dev_view_chunk", i.Args)
			} else {
				b.emitLeaRAXString("")
			}
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		if strings.Contains(i.Func, "__joss_http_dispatch") {
			if b.prog.Functions["__joss_http_dispatch"] != nil {
				b.emitCallWithArgs(layout, "fn___joss_http_dispatch", i.Args)
			} else if len(i.Args) >= 3 && b.prog.Functions["joss_ws_run_loop"] != nil {
				b.emitCallWithArgs(layout, "fn_joss_ws_run_loop", []ir.Value{i.Args[2]})
			} else {
				b.emitLeaRAXString("")
			}
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		if i.Func == "joss_ws_wrap" && len(i.Args) >= 1 {
			b.emitLoadValToRAX(layout, i.Args[0])
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		if i.Func == "is_not_null" || i.Func == "joss_is_not_null" {
			b.emitCallWithArgs(layout, "joss_is_not_null", i.Args)
		} else if i.Func == "to_string" || i.Func == "strval" {
			if len(i.Args) == 1 && i.Args[0].Type().Kind == ir.TypeKindBool {
				b.emitCallWithArgs(layout, "joss_bool_to_str", i.Args)
			} else if len(i.Args) == 1 && i.Args[0].Type().IsInteger() {
				b.emitCallWithArgs(layout, "joss_i64_to_str", i.Args)
			} else if len(i.Args) > 0 && (i.Args[0].Type().Kind == ir.TypeKindF64) {
				b.emitCallWithArgs(layout, "joss_f64_to_string", i.Args)
			} else {
				b.emitCallWithArgs(layout, "joss_to_string", i.Args)
			}
		} else if b.prog.Functions[i.Func] != nil || isNativeBuiltinHelper(i.Func) || isSupportedRuntimeCallee(i.Func) {
			b.emitCallWithArgs(layout, "fn_"+i.Func, i.Args)
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		} else if i.Func == "str_concat" {
			b.emitCallWithArgs(layout, "joss_str_concat", i.Args)
		} else if strings.HasPrefix(i.Func, "joss_") {
			b.emitCallWithArgs(layout, i.Func, i.Args)
		} else {
			b.emitCallWithArgs(layout, "joss_"+i.Func, i.Args)
		}
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
		}

	case *ir.NewObjectInst:
		allocSize := uint32(16)
		if b.prog != nil && b.prog.ClassLayouts != nil {
			if clsLayout := b.prog.ClassLayouts[i.ClassName]; clsLayout != nil && clsLayout.AllocSize > 0 {
				allocSize = clsLayout.AllocSize
			}
		}
		alignedSize := (allocSize + 7) & ^uint32(7)
		if alignedSize < 16 {
			alignedSize = 16
		}
		lblRefill := fmt.Sprintf(".newobj_refill_%d", b.nextInlineLabelID())
		lblDone := fmt.Sprintf(".newobj_done_%d", b.nextInlineLabelID())
		if b.usesAsync {
			b.emitMovRAXData(dataOffGCActiveThreads)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJneLabel(lblRefill)
		}
		b.emitMovRAXData(dataOffArenaCur)
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJeLabel(lblRefill)
		if alignedSize <= 127 {
			b.emitBytes(0x48, 0x8D, 0x50, byte(alignedSize)) // lea rdx, [rax + alignedSize]
		} else {
			b.emitBytes(0x48, 0x8D, 0x90)
			b.emitU32(alignedSize)
		}
		b.emitBytes(0x4C, 0x8B, 0x05) // mov r8, [rip + dataOffArenaEnd]
		patchArenaEnd := b.text.Len()
		b.emitU32(0)
		b.relocs = append(b.relocs, machineReloc{kind: relocData, patchOffset: patchArenaEnd, targetOff: dataOffArenaEnd})
		b.emitBytes(0x4C, 0x39, 0xC2) // cmp rdx, r8
		b.emitJaLabel(lblRefill)
		b.emitMovDataRDX(dataOffArenaCur)
		b.defineLabel(lblDone)
		b.emitLeaRCXString(i.ClassName)
		b.emitBytes(0x48, 0x89, 0x08) // mov [rax], rcx (class name at [rax+0])
		b.emitStoreTempFromRAX(layout, i.Dest)
		b.cachedRAXVal = i.Dest

		layout.deferredSlowPaths = append(layout.deferredSlowPaths, func() {
			b.defineLabel(lblRefill)
			b.emitBytes(0xB9) // mov ecx, alignedSize
			b.emitU32(alignedSize)
			b.emitCallLabel("__joss_os_alloc")
			b.emitJmpLabel(lblDone)
		})

	case *ir.LoadFieldInst:
		var fixedOffset int32 = -1
		if b.prog != nil && b.prog.ClassLayouts != nil && i.Obj.Type().Elem != nil {
			if clsLayout := b.prog.ClassLayouts[i.Obj.Type().Elem.Name]; clsLayout != nil {
				if off, exists := clsLayout.FieldOffsets[i.FieldName]; exists {
					fixedOffset = off
				}
			}
		}

		if fixedOffset >= 0 {
			b.emitLoadValToRCX(layout, i.Obj)
			savedRCX := i.Obj
			if fixedOffset <= 127 {
				b.emitBytes(0x48, 0x8B, 0x41, byte(fixedOffset)) // mov rax, [rcx + fixedOffset]
			} else {
				b.emitBytes(0x48, 0x8B, 0x81)
				b.emitU32(uint32(fixedOffset))
			}
			b.emitStoreTempFromRAX(layout, i.Dest)
			b.cachedRAXVal = i.Dest
			b.cachedRCXVal = savedRCX
		} else {
			b.emitLoadValToRCX(layout, i.Obj)
			b.emitLeaRDXString(i.FieldName)
			if i.Dest.Type().Kind == ir.TypeKindString {
				b.emitCallLabel("joss_obj_get_field_str")
			} else {
				b.emitCallLabel("joss_obj_get_field_i64")
			}
			b.emitStoreTempFromRAX(layout, i.Dest)
		}

	case *ir.StoreFieldInst:
		var fixedOffset int32 = -1
		if b.prog != nil && b.prog.ClassLayouts != nil && i.Obj.Type().Elem != nil {
			if clsLayout := b.prog.ClassLayouts[i.Obj.Type().Elem.Name]; clsLayout != nil {
				if off, exists := clsLayout.FieldOffsets[i.FieldName]; exists {
					fixedOffset = off
				}
			}
		}

		if fixedOffset >= 0 {
			b.emitLoadValToR8(layout, i.Val)
			b.emitLoadValToRCX(layout, i.Obj)
			savedRCX := i.Obj
			if fixedOffset <= 127 {
				b.emitBytes(0x4C, 0x89, 0x41, byte(fixedOffset)) // mov [rcx + fixedOffset], r8
			} else {
				b.emitBytes(0x4C, 0x89, 0x81)
				b.emitU32(uint32(fixedOffset))
			}
			b.cachedRCXVal = savedRCX
		} else {
			b.emitLoadValToR8(layout, i.Val)
			b.emitLoadValToRCX(layout, i.Obj)
			b.emitLeaRDXString(i.FieldName)
			b.emitCallLabel("joss_obj_set_field_i64")
		}

	case *ir.NewArrayInst:
		b.emitBytes(0x48, 0xC7, 0xC1) // mov rcx, len
		b.emitU32(uint32(len(i.Elements)))
		b.emitCallLabel("joss_arr_new")
		b.emitStoreTempFromRAX(layout, i.Dest)
		for _, el := range i.Elements {
			b.emitLoadValToRAX(layout, el)
			b.emitBytes(0x48, 0x89, 0xC2) // mov rdx, rax (val)
			b.emitLoadValToRAX(layout, i.Dest)
			b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax (arr)
			b.emitCallLabel("joss_arr_push_i64")
		}

	case *ir.ArrayGetInst:
		b.emitLoadValToRCX(layout, i.Array)
		b.emitLoadValToRDX(layout, i.Index)
		helperName := b.selectArrayGetHelper(i.Dest.Type())
		b.emitCallLabel(helperName)
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.ArraySetInst:
		b.emitLoadValToR8(layout, i.Val)
		b.emitLoadValToRDX(layout, i.Index)
		b.emitLoadValToRCX(layout, i.Array)
		b.emitCallLabel("joss_arr_set_i64")

	case *ir.NewMapInst:
		b.emitCallLabel("joss_map_new")
		b.emitStoreTempFromRAX(layout, i.Dest)
		for _, pair := range i.Pairs {
			helper := "joss_map_set_i64"
			if pair[1].Type().Kind == ir.TypeKindString {
				helper = "joss_map_set_str"
			}
			b.emitCallWithArgs(layout, helper, []ir.Value{i.Dest, pair[0], pair[1]})
		}

	case *ir.MapGetInst:
		helper := "joss_map_get_i64"
		if i.Dest.Type().Kind == ir.TypeKindString {
			helper = "joss_map_get_str"
		}
		b.emitCallWithArgs(layout, helper, []ir.Value{i.Map, i.Key})
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.MapSetInst:
		helper := "joss_map_set_i64"
		if i.Val.Type().Kind == ir.TypeKindString {
			helper = "joss_map_set_str"
		}
		b.emitCallWithArgs(layout, helper, []ir.Value{i.Map, i.Key, i.Val})
	case *ir.MapDeleteInst:
		b.emitCallWithArgs(layout, "joss_map_delete_i64", []ir.Value{i.Map, i.Key})

	case *ir.AllocBufferInst:
		// Header: 24 bytes [0]=dataPtr, [8]=len(0), [16]=cap(>=16)
		b.emitLoadValToRAX(layout, i.Cap)
		b.emitBytes(0x48, 0x83, 0xF8, 0x10) // cmp rax, 16
		jgeCapLbl := fmt.Sprintf("buf_cap_ok_%p", i)
		b.emitJgeLabel(jgeCapLbl)
		b.emitBytes(0x48, 0xC7, 0xC0, 0x10, 0x00, 0x00, 0x00) // mov rax, 16
		b.defineLabel(jgeCapLbl)
		// Keep RSP 16-byte aligned across both allocator calls. A lone push here
		// violates the Windows x64 call ABI and can make HeapAlloc fail-fast.
		b.emitBytes(0x48, 0x83, 0xEC, 0x20) // sub rsp, 32 (shadow/local storage)
		b.emitBytes(0x48, 0x89, 0x04, 0x24) // mov [rsp], rax (save cap)
		b.emitBytes(0x48, 0x89, 0xC1)       // mov rcx, rax
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x48, 0x89, 0x44, 0x24, 0x08)  // mov [rsp+8], rax (save dataPtr)
		b.emitBytes(0x48, 0xC7, 0xC1, 24, 0, 0, 0) // mov rcx, 24
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x48, 0x8B, 0x54, 0x24, 0x08)       // mov rdx, [rsp+8] (dataPtr)
		b.emitBytes(0x48, 0x8B, 0x0C, 0x24)             // mov rcx, [rsp] (cap)
		b.emitBytes(0x48, 0x83, 0xC4, 0x20)             // add rsp, 32
		b.emitBytes(0x48, 0x89, 0x10)                   // mov [rax], rdx
		b.emitBytes(0x48, 0xC7, 0x40, 0x08, 0, 0, 0, 0) // mov qword ptr [rax+8], 0
		b.emitBytes(0x48, 0x89, 0x48, 0x10)             // mov [rax+16], rcx
		b.invalidateRegCache()
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
			b.cachedRAXVal = i.Dest
		}

	case *ir.FreeBufferInst:
		b.emitLoadValToRAX(layout, i.Buf)
		b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax
		b.emitCallLabel("joss_buf_free")
		b.invalidateRegCache()

	case *ir.BufferLenInst:
		b.emitLoadValToRAX(layout, i.Buf)
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		zLbl := fmt.Sprintf("buflen_zero_%p", i)
		doneLbl := fmt.Sprintf("buflen_done_%p", i)
		b.emitJeLabel(zLbl)
		b.emitBytes(0x48, 0x8B, 0x40, 0x08) // mov rax, [rax+8]
		b.emitJmpLabel(doneLbl)
		b.defineLabel(zLbl)
		b.emitBytes(0x31, 0xC0) // xor eax, eax
		b.defineLabel(doneLbl)
		b.invalidateRegCache()
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
			b.cachedRAXVal = i.Dest
		}

	case *ir.BufferGetInst:
		b.emitLoadValToRDX(layout, i.Index)
		b.emitLoadValToRCX(layout, i.Buf)
		zeroLbl := fmt.Sprintf("bufget_zero_%p", i)
		doneLbl := fmt.Sprintf("bufget_done_%p", i)
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(zeroLbl)
		b.emitBytes(0x48, 0x83, 0xFA, 0x00) // cmp rdx, 0
		b.emitJlLabel(zeroLbl)
		b.emitBytes(0x48, 0x3B, 0x51, 0x08) // cmp rdx, [rcx+8]
		b.emitJgeLabel(zeroLbl)
		b.emitBytes(0x48, 0x8B, 0x09)             // mov rcx, [rcx] (dataPtr)
		b.emitBytes(0x48, 0x0F, 0xB6, 0x04, 0x11) // movzx rax, byte ptr [rcx+rdx]
		b.emitJmpLabel(doneLbl)
		b.defineLabel(zeroLbl)
		b.emitBytes(0x31, 0xC0)
		b.defineLabel(doneLbl)
		b.invalidateRegCache()
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
			b.cachedRAXVal = i.Dest
		}

	case *ir.BufferSetInst:
		b.emitLoadValToRAX(layout, i.Val)
		b.emitLoadValToRDX(layout, i.Index)
		b.emitLoadValToRCX(layout, i.Buf)
		skipLbl := fmt.Sprintf("bufset_skip_%p", i)
		noGrowLbl := fmt.Sprintf("bufset_nogrow_%p", i)
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(skipLbl)
		b.emitBytes(0x48, 0x83, 0xFA, 0x00) // cmp rdx, 0
		b.emitJlLabel(skipLbl)
		b.emitBytes(0x48, 0x3B, 0x51, 0x10) // cmp rdx, [rcx+16] (cap)
		b.emitJgeLabel(skipLbl)
		b.emitBytes(0x4C, 0x8B, 0x01)       // mov r8, [rcx] (dataPtr)
		b.emitBytes(0x41, 0x88, 0x04, 0x10) // mov byte ptr [r8+rdx], al
		b.emitBytes(0x48, 0x83, 0xC2, 0x01) // add rdx, 1
		b.emitBytes(0x48, 0x3B, 0x51, 0x08) // cmp rdx, [rcx+8] (len)
		b.emitJleLabel(noGrowLbl)
		b.emitBytes(0x48, 0x89, 0x51, 0x08) // mov [rcx+8], rdx
		b.defineLabel(noGrowLbl)
		b.defineLabel(skipLbl)
		b.invalidateRegCache()

	case *ir.ExternCallInst:
		b.emitExternCall(layout, i)

	case *ir.ThrowInst:
		b.emitPushNativeStackFrame(fn, i.SourceLine)
		b.emitLoadValToRAX(layout, i.Val)
		b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax
		b.emitCallLabel("__joss_rt_throw")
	}
	return nil
}

func (b *MachineCodeBuilder) emitPushNativeStackFrame(fn *ir.Function, line int) {
	frame := nativeStackFrameText(fn, line)
	if frame == "" {
		return
	}
	countLabel := fmt.Sprintf(".stack_push_count_%d", b.nextInlineLabelID())
	b.emitMovRAXData(dataOffCallStackDepth)
	b.emitBytes(0x48, 0x83, 0xF8, nativeCallStackMaxFrames) // cmp rax, 30
	b.emitJgeLabel(countLabel)
	b.emitLeaRDXData(dataOffCallStackFrames)
	b.emitLeaRCXString(frame)
	b.emitBytes(0x48, 0x89, 0x0C, 0xC2) // mov [rdx + rax*8], rcx
	b.defineLabel(countLabel)
	// Count even omitted frames so the matching pops preserve the outer trace.
	b.emitBytes(0x48, 0xFF, 0xC0) // inc rax
	b.emitMovDataRAX(dataOffCallStackDepth)
}

func (b *MachineCodeBuilder) emitPopNativeStackFrame() {
	doneLabel := fmt.Sprintf(".stack_pop_done_%d", b.nextInlineLabelID())
	b.emitMovRCXData(dataOffCallStackDepth)
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJleLabel(doneLabel)
	b.emitBytes(0x48, 0xFF, 0xC9) // dec rcx
	b.emitMovDataRCX(dataOffCallStackDepth)
	b.defineLabel(doneLabel)
}

func normalizeWindowsDLL(lib string) string {
	trimmed := strings.TrimSpace(lib)
	if trimmed == "" {
		return "KERNEL32.dll"
	}
	if strings.EqualFold(trimmed, "c") || strings.EqualFold(trimmed, "libc") {
		return "ucrtbase.dll"
	}
	if strings.EqualFold(trimmed, "sqlite3") || strings.EqualFold(trimmed, "libsqlite3") {
		return "winsqlite3.dll"
	}
	if !strings.HasSuffix(strings.ToLower(trimmed), ".dll") {
		return trimmed + ".dll"
	}
	return trimmed
}

func (b *MachineCodeBuilder) registerDynamicImport(dll, symbol string) string {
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

func (b *MachineCodeBuilder) emitNativeMemoryHelpers() {
	b.emitNativeFileStreams()
	b.emitNativeProcess()
	if b.programUsesAny("joss_raw_map", "joss_raw_unmap", "joss_raw_zero", "joss_raw_copy") {
		b.emitRawMemoryPrimitives()
	}
	if b.programUsesAny("joss_file_remove") {
		b.emitFileRemove()
	}
	if b.usesExtendedStdlib || b.programUsesAny("joss_buf_free", "joss_buf_append_byte", "joss_buf_append_cstr", "joss_buf_to_cstr") {
		// joss_buf_free(rcx = buf) -> void (clears buffer header [dataPtr, len, cap])
		b.defineLabel("joss_buf_free")
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".buf_free_ret")
		b.emitBytes(0x48, 0xC7, 0x01, 0, 0, 0, 0)       // mov qword ptr [rcx], 0
		b.emitBytes(0x48, 0xC7, 0x41, 0x08, 0, 0, 0, 0) // mov qword ptr [rcx+8], 0
		b.emitBytes(0x48, 0xC7, 0x41, 0x10, 0, 0, 0, 0) // mov qword ptr [rcx+16], 0
		b.defineLabel(".buf_free_ret")
		b.emitBytes(0xC3)

		// joss_buf_append_byte(rcx = buf, rdx = byteVal)
		b.defineLabel("joss_buf_append_byte")
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".buf_ab_ret")
		b.emitBytes(0x53)                   // push rbx
		b.emitBytes(0x41, 0x54)             // push r12
		b.emitBytes(0x41, 0x55)             // push r13
		b.emitBytes(0x48, 0x89, 0xCB)       // mov rbx, rcx (buf)
		b.emitBytes(0x49, 0x89, 0xD4)       // mov r12, rdx (byteVal)
		b.emitBytes(0x48, 0x8B, 0x43, 0x08) // mov rax, [rbx+8] (len)
		b.emitBytes(0x48, 0x3B, 0x43, 0x10) // cmp rax, [rbx+16] (cap)
		b.emitJlLabel(".buf_ab_write")
		b.emitBytes(0x4C, 0x8B, 0x6B, 0x10) // mov r13, [rbx+16] (cap)
		b.emitBytes(0x4D, 0x85, 0xED)       // test r13, r13
		b.emitJgLabel(".buf_ab_double")
		b.emitBytes(0x49, 0xC7, 0xC5, 0x40, 0x00, 0x00, 0x00) // mov r13, 64
		b.emitJmpLabel(".buf_ab_alloc")
		b.defineLabel(".buf_ab_double")
		b.emitBytes(0x49, 0xD1, 0xE5) // shl r13, 1
		b.defineLabel(".buf_ab_alloc")
		b.emitBytes(0x4C, 0x89, 0xE9) // mov rcx, r13
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x45, 0x31, 0xC0)       // xor r8d, r8d
		b.emitBytes(0x4C, 0x8B, 0x0B)       // mov r9, [rbx] (oldPtr)
		b.emitBytes(0x4C, 0x8B, 0x53, 0x08) // mov r10, [rbx+8] (len)
		b.emitBytes(0x4D, 0x85, 0xC9)       // test r9, r9
		b.emitJeLabel(".buf_ab_copy_done")
		b.defineLabel(".buf_ab_copy_loop")
		b.emitBytes(0x4D, 0x39, 0xD0) // cmp r8, r10
		b.emitJgeLabel(".buf_ab_copy_done")
		b.emitBytes(0x43, 0x8A, 0x14, 0x01) // mov dl, [r9+r8]
		b.emitBytes(0x42, 0x88, 0x14, 0x00) // mov [rax+r8], dl
		b.emitBytes(0x49, 0xFF, 0xC0)       // inc r8
		b.emitJmpLabel(".buf_ab_copy_loop")
		b.defineLabel(".buf_ab_copy_done")
		b.emitBytes(0x48, 0x89, 0x03)       // mov [rbx], rax
		b.emitBytes(0x4C, 0x89, 0x6B, 0x10) // mov [rbx+16], r13
		b.defineLabel(".buf_ab_write")
		b.emitBytes(0x48, 0x8B, 0x03)       // mov rax, [rbx]
		b.emitBytes(0x48, 0x8B, 0x4B, 0x08) // mov rcx, [rbx+8]
		b.emitBytes(0x44, 0x88, 0x24, 0x08) // mov [rax+rcx], r12b
		b.emitBytes(0x48, 0xFF, 0xC1)       // inc rcx
		b.emitBytes(0x48, 0x89, 0x4B, 0x08) // mov [rbx+8], rcx
		b.emitBytes(0x41, 0x5D)             // pop r13
		b.emitBytes(0x41, 0x5C)             // pop r12
		b.emitBytes(0x5B)                   // pop rbx
		b.defineLabel(".buf_ab_ret")
		b.emitBytes(0xC3)

		// joss_buf_append_cstr(rcx = buf, rdx = cstr)
		b.defineLabel("joss_buf_append_cstr")
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJeLabel(".buf_ac_ret")
		b.emitBytes(0x48, 0x85, 0xD2) // test rdx, rdx
		b.emitJeLabel(".buf_ac_ret")
		b.emitBytes(0x53)                   // push rbx
		b.emitBytes(0x41, 0x54)             // push r12
		b.emitBytes(0x48, 0x83, 0xEC, 0x08) // sub rsp, 8
		b.emitBytes(0x48, 0x89, 0xCB)       // mov rbx, rcx
		b.emitBytes(0x49, 0x89, 0xD4)       // mov r12, rdx
		b.defineLabel(".buf_ac_loop")
		b.emitBytes(0x41, 0x0F, 0xB6, 0x14, 0x24) // movzx edx, byte ptr [r12]
		b.emitBytes(0x84, 0xD2)                   // test dl, dl
		b.emitJeLabel(".buf_ac_done")
		b.emitBytes(0x48, 0x89, 0xD9) // mov rcx, rbx
		b.emitCallLabel("joss_buf_append_byte")
		b.emitBytes(0x49, 0xFF, 0xC4) // inc r12
		b.emitJmpLabel(".buf_ac_loop")
		b.defineLabel(".buf_ac_done")
		b.emitBytes(0x48, 0x83, 0xC4, 0x08) // add rsp, 8
		b.emitBytes(0x41, 0x5C)             // pop r12
		b.emitBytes(0x5B)                   // pop rbx
		b.defineLabel(".buf_ac_ret")
		b.emitBytes(0xC3)

		// joss_buf_to_cstr(rcx = buf) -> rax = NUL-terminated string
		b.defineLabel("joss_buf_to_cstr")
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		b.emitJneLabel(".buf_tc_nonnull")
		b.emitLeaRAXString("")
		b.emitBytes(0xC3)
		b.defineLabel(".buf_tc_nonnull")
		b.emitBytes(0x53)                   // push rbx
		b.emitBytes(0x48, 0x89, 0xCB)       // mov rbx, rcx
		b.emitBytes(0x48, 0x8B, 0x4B, 0x08) // mov rcx, [rbx+8] (len)
		b.emitBytes(0x48, 0xFF, 0xC1)       // inc rcx
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x45, 0x31, 0xC0)       // xor r8d, r8d
		b.emitBytes(0x4C, 0x8B, 0x0B)       // mov r9, [rbx] (dataPtr)
		b.emitBytes(0x4C, 0x8B, 0x53, 0x08) // mov r10, [rbx+8] (len)
		b.emitBytes(0x4D, 0x85, 0xC9)       // test r9, r9
		b.emitJeLabel(".buf_tc_done")
		b.defineLabel(".buf_tc_loop")
		b.emitBytes(0x4D, 0x39, 0xD0) // cmp r8, r10
		b.emitJgeLabel(".buf_tc_done")
		b.emitBytes(0x43, 0x8A, 0x14, 0x01) // mov dl, [r9+r8]
		b.emitBytes(0x42, 0x88, 0x14, 0x00) // mov [rax+r8], dl
		b.emitBytes(0x49, 0xFF, 0xC0)       // inc r8
		b.emitJmpLabel(".buf_tc_loop")
		b.defineLabel(".buf_tc_done")
		b.emitBytes(0x5B) // pop rbx
		b.emitBytes(0xC3)
	}

	// __joss_arena_sync_out() -> clobbers rax, rcx, rdx
	b.defineLabel("__joss_arena_sync_out")
	b.emitMovRAXData(dataOffActiveArena)
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".sync_out_ret")
	b.emitBytes(0x48, 0x8B, 0x48, 0x08) // mov rcx, [rax + 8] (curChunk)
	b.emitBytes(0x48, 0x85, 0xC9)       // test rcx, rcx
	b.emitJeLabel(".sync_out_ret")
	b.emitMovRAXData(dataOffArenaCur)
	b.emitBytes(0x48, 0x89, 0x41, 0x10) // mov [rcx + 16], rax
	b.defineLabel(".sync_out_ret")
	b.emitBytes(0xC3)

	// __joss_arena_switch_to(rcx = targetArena or 0 for global)
	b.defineLabel("__joss_arena_switch_to")
	b.emitBytes(0x41, 0x54)       // push r12
	b.emitBytes(0x49, 0x89, 0xCC) // mov r12, rcx
	b.emitCallLabel("__joss_arena_sync_out")
	b.emitBytes(0x4C, 0x89, 0xE2) // mov rdx, r12
	b.emitMovDataRDX(dataOffActiveArena)
	b.emitBytes(0x4D, 0x85, 0xE4) // test r12, r12
	b.emitJeLabel(".switch_empty")
	b.emitBytes(0x49, 0x8B, 0x4C, 0x24, 0x08) // mov rcx, [r12 + 8] (curChunk)
	b.emitBytes(0x48, 0x85, 0xC9)             // test rcx, rcx
	b.emitJeLabel(".switch_empty")
	b.emitBytes(0x48, 0x8B, 0x51, 0x10) // mov rdx, [rcx + 16] (curPtr)
	b.emitMovDataRDX(dataOffArenaCur)
	b.emitBytes(0x48, 0x8B, 0x51, 0x08) // mov rdx, [rcx + 8] (endPtr)
	b.emitMovDataRDX(dataOffArenaEnd)
	b.emitBytes(0x41, 0x5C, 0xC3) // pop r12; ret
	b.defineLabel(".switch_empty")
	b.emitBytes(0x31, 0xD2) // xor edx, edx
	b.emitMovDataRDX(dataOffArenaCur)
	b.emitMovDataRDX(dataOffArenaEnd)
	b.emitBytes(0x41, 0x5C, 0xC3) // pop r12; ret

	// joss_memory_arena_used_raw() -> rax = used bytes in active (or request) arena
	if b.usesAsync || b.usesExtendedStdlib || b.programUsesAny("joss_memory_arena_used_raw", "joss_req_arena_begin", "req_arena_begin", "joss_req_arena_reset", "req_arena_reset", "joss_req_arena_release", "req_arena_release", "joss_req_arena_pause", "joss_req_arena_resume", "joss_owned_scope_begin", "joss_owned_scope_end", "joss_owned_scope_destroy") {
		b.defineLabel("joss_memory_arena_used_raw")
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
		b.emitCallLabel("__joss_arena_sync_out")
		b.emitMovRAXData(dataOffActiveArena)
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJneLabel(".arena_used_have")
		b.emitLeaRDXData(dataOffReqArena)
		b.emitBytes(0x48, 0x89, 0xD0) // mov rax, rdx
		b.defineLabel(".arena_used_have")
		b.emitBytes(0x48, 0x89, 0xC2)       // mov rdx, rax (arena)
		b.emitBytes(0x48, 0x8B, 0x42, 0x10) // mov rax, [rdx + 16] (usedOutsideCurrent)
		b.emitBytes(0x48, 0x8B, 0x4A, 0x08) // mov rcx, [rdx + 8] (curChunk)
		b.emitBytes(0x48, 0x85, 0xC9)       // test rcx, rcx
		b.emitJeLabel(".arena_used_ret")
		b.emitBytes(0x4C, 0x8B, 0x41, 0x10) // mov r8, [rcx + 16]
		b.emitBytes(0x49, 0x29, 0xC8)       // sub r8, rcx
		b.emitBytes(0x49, 0x83, 0xE8, 0x20) // sub r8, 32
		b.emitBytes(0x49, 0x83, 0xF8, 0x00) // cmp r8, 0
		b.emitJleLabel(".arena_used_ret")
		b.emitBytes(0x4C, 0x01, 0xC0) // add rax, r8
		b.defineLabel(".arena_used_ret")
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3)

		// joss_req_arena_begin() -> 1
		b.defineLabel("joss_req_arena_begin")
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
		b.emitLeaRDXData(dataOffReqArena)
		b.emitBytes(0x48, 0x89, 0xD1) // mov rcx, rdx
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitBytes(0xBA, 0x01, 0x00, 0x00, 0x00)
		b.emitMovDataRDX(dataOffReqArenaActive)
		if b.sharesRequestArena {
			b.emitMovRAXData(dataOffRequestState)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJneLabel(".req_begin_state_done")
			b.emitMovDataRDX(dataOffRequestState)
			b.defineLabel(".req_begin_state_done")
		}
		b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00)
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3)

		// joss_req_arena_reset() -> 0 (frees extra chunks, zeroes kept chunk)
		b.defineLabel("joss_req_arena_reset")
		b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55) // push rbx; push r12; push r13
		b.emitBytes(0x48, 0x83, 0xEC, 0x30)       // sub rsp, 48 (Win64 shadow + 16-byte align)
		b.emitCallLabel("__joss_arena_sync_out")
		if b.sharesRequestArena {
			b.emitCallLabel("__joss_req_promote_if_shared")
		}
		b.emitLeaRDXData(dataOffReqArena)
		b.emitBytes(0x49, 0x89, 0xD4)       // mov r12, rdx (reqArena)
		b.emitBytes(0x45, 0x31, 0xED)       // xor r13d, r13d (kept = 0)
		b.emitBytes(0x49, 0x8B, 0x1C, 0x24) // mov rbx, [r12 + 0] (headChunk)
		b.defineLabel(".req_reset_loop")
		b.emitBytes(0x48, 0x85, 0xDB) // test rbx, rbx
		b.emitJeLabel(".req_reset_done")
		b.emitBytes(0x48, 0x8B, 0x0B)             // mov rcx, [rbx + 0] (nxt)
		b.emitBytes(0x48, 0x89, 0x4C, 0x24, 0x20) // mov [rsp+32], rcx
		b.emitBytes(0x4D, 0x85, 0xED)             // test r13, r13
		b.emitJneLabel(".req_reset_free")
		b.emitMovRAXData(dataOffPageBytes)
		b.emitBytes(0x48, 0x39, 0x43, 0x18) // cmp [rbx + 24], rax (one page)
		b.emitJneLabel(".req_reset_free")
		b.emitBytes(0x49, 0x89, 0xDD) // mov r13, rbx (keep first single-page chunk)
		b.emitJmpLabel(".req_reset_next")
		b.defineLabel(".req_reset_free")
		b.emitBytes(0x48, 0x8D, 0x4B, 0xE8) // mov rcx, rbx
		b.emitBytes(0x48, 0x8B, 0x53, 0x18) // mov rdx, [rbx + 24]
		b.emitCallLabel("__joss_os_free_pages")
		b.defineLabel(".req_reset_next")
		b.emitBytes(0x48, 0x8B, 0x5C, 0x24, 0x20) // mov rbx, [rsp+32]
		b.emitJmpLabel(".req_reset_loop")
		b.defineLabel(".req_reset_done")
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, 0x10, 0, 0, 0, 0) // arena.usedOutsideCurrent = 0
		b.emitBytes(0x4D, 0x85, 0xED)                         // test r13, r13
		b.emitJeLabel(".req_reset_empty")
		b.emitBytes(0x49, 0x8D, 0x4D, 0x20) // lea rcx, [r13 + 32]
		b.emitBytes(0x49, 0x8B, 0x55, 0x10) // mov rdx, [r13 + 16] (curPtr)
		b.defineLabel(".req_reset_zero_loop")
		b.emitBytes(0x48, 0x39, 0xD1) // cmp rcx, rdx
		b.emitJaeLabel(".req_reset_zero_done")
		b.emitBytes(0x48, 0xC7, 0x01, 0, 0, 0, 0) // mov qword ptr [rcx], 0
		b.emitBytes(0x48, 0x83, 0xC1, 0x08)       // add rcx, 8
		b.emitJmpLabel(".req_reset_zero_loop")
		b.defineLabel(".req_reset_zero_done")
		b.emitBytes(0x49, 0xC7, 0x45, 0x00, 0, 0, 0, 0) // mov qword ptr [r13 + 0], 0
		b.emitBytes(0x49, 0x8D, 0x45, 0x20)             // lea rax, [r13 + 32]
		b.emitBytes(0x49, 0x89, 0x45, 0x10)             // mov [r13 + 16], rax
		b.emitBytes(0x4D, 0x89, 0x2C, 0x24)             // mov [r12 + 0], r13
		b.emitBytes(0x4D, 0x89, 0x6C, 0x24, 0x08)       // mov [r12 + 8], r13
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, 0x18, 1, 0, 0, 0)
		b.emitMovRAXData(dataOffActiveArena)
		b.emitBytes(0x4C, 0x39, 0xE0) // cmp rax, r12
		b.emitJneLabel(".req_reset_ret")
		b.emitBytes(0x49, 0x8D, 0x55, 0x20) // lea rdx, [r13 + 32]
		b.emitMovDataRDX(dataOffArenaCur)
		b.emitBytes(0x49, 0x8B, 0x55, 0x08) // mov rdx, [r13 + 8]
		b.emitMovDataRDX(dataOffArenaEnd)
		b.emitJmpLabel(".req_reset_ret")
		b.defineLabel(".req_reset_empty")
		b.emitBytes(0x49, 0xC7, 0x04, 0x24, 0, 0, 0, 0)
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, 0x08, 0, 0, 0, 0)
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, 0x18, 0, 0, 0, 0)
		b.emitMovRAXData(dataOffActiveArena)
		b.emitBytes(0x4C, 0x39, 0xE0) // cmp rax, r12
		b.emitJneLabel(".req_reset_ret")
		b.emitBytes(0x31, 0xD2)
		b.emitMovDataRDX(dataOffArenaCur)
		b.emitMovDataRDX(dataOffArenaEnd)
		b.defineLabel(".req_reset_ret")
		b.emitBytes(0x31, 0xC9) // xor ecx, ecx (global heap)
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitBytes(0x31, 0xD2) // xor edx, edx
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitBytes(0x31, 0xC0)
		b.emitBytes(0x48, 0x83, 0xC4, 0x30, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0xC3)

		// joss_req_arena_release() -> 0 (frees all request chunks and switches back to global heap)
		b.defineLabel("joss_req_arena_release")
		b.emitBytes(0x53, 0x41, 0x54)       // push rbx; push r12
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
		if b.sharesRequestArena {
			b.emitCallLabel("__joss_req_promote_if_shared")
		}
		b.emitLeaRDXData(dataOffReqArena)
		b.emitBytes(0x49, 0x89, 0xD4) // mov r12, rdx
		b.emitMovRAXData(dataOffActiveArena)
		b.emitBytes(0x4C, 0x39, 0xE0) // cmp rax, r12
		b.emitJneLabel(".req_rel_free_loop_init")
		b.emitBytes(0x31, 0xC9) // xor ecx, ecx
		b.emitCallLabel("__joss_arena_switch_to")
		b.defineLabel(".req_rel_free_loop_init")
		b.emitBytes(0x49, 0x8B, 0x1C, 0x24) // mov rbx, [r12 + 0]
		b.defineLabel(".req_rel_loop")
		b.emitBytes(0x48, 0x85, 0xDB)
		b.emitJeLabel(".req_rel_done")
		b.emitBytes(0x48, 0x8B, 0x0B)
		b.emitBytes(0x48, 0x89, 0x4C, 0x24, 0x18)
		b.emitBytes(0x48, 0x8D, 0x4B, 0xE8)
		b.emitBytes(0x48, 0x8B, 0x53, 0x18)
		b.emitCallLabel("__joss_os_free_pages")
		b.emitBytes(0x48, 0x8B, 0x5C, 0x24, 0x18)
		b.emitJmpLabel(".req_rel_loop")
		b.defineLabel(".req_rel_done")
		b.emitBytes(0x49, 0xC7, 0x04, 0x24, 0, 0, 0, 0)
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, 0x08, 0, 0, 0, 0)
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, 0x10, 0, 0, 0, 0) // arena.usedOutsideCurrent = 0
		b.emitBytes(0x49, 0xC7, 0x44, 0x24, 0x18, 0, 0, 0, 0)
		b.emitBytes(0x31, 0xD2)
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitBytes(0x31, 0xC0)
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x41, 0x5C, 0x5B, 0xC3)

		// joss_req_arena_pause() -> bool (0 or 1)
		b.defineLabel("joss_req_arena_pause")
		b.emitMovRAXData(dataOffReqArenaActive)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".req_pause_ret")
		b.emitBytes(0x50, 0x48, 0x83, 0xEC, 0x20) // push rax; sub rsp, 32
		b.emitBytes(0x31, 0xC9)                   // xor ecx, ecx
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitBytes(0x31, 0xD2)
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x58) // add rsp, 32; pop rax
		b.defineLabel(".req_pause_ret")
		b.emitBytes(0xC3)

		// joss_req_arena_resume(rcx/rdi = previous) -> void
		b.defineLabel("joss_req_arena_resume")
		if b.target.OS != "windows" {
			b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
		}
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".req_resume_ret")
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
		b.emitLeaRDXData(dataOffReqArena)
		b.emitBytes(0x48, 0x89, 0xD1)
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitBytes(0xBA, 0x01, 0x00, 0x00, 0x00)
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitBytes(0x48, 0x83, 0xC4, 0x28)
		b.defineLabel(".req_resume_ret")
		b.emitBytes(0x31, 0xC0, 0xC3)

		// joss_owned_scope_begin() -> rax = scope handle (one page)
		b.defineLabel("joss_owned_scope_begin")
		b.emitBytes(0x53, 0x48, 0x83, 0xEC, 0x20) // push rbx; sub rsp, 32
		b.emitMovRAXData(dataOffPageBytes)
		b.emitBytes(0x48, 0x89, 0xC1) // mov rcx, rax
		b.emitCallLabel("__joss_os_alloc_pages")
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".scope_begin_done")
		b.emitBytes(0x48, 0x89, 0xC3) // mov rbx, rax (scope)
		b.emitMovRDXData(dataOffPageBytes)
		b.emitBytes(0x48, 0x01, 0xDA)       // add rdx, rbx
		b.emitBytes(0x48, 0x89, 0x53, 0x38) // mov [rbx + 56], rdx (endPtr)
		b.emitBytes(0x48, 0x8D, 0x53, 0x50) // lea rdx, [rbx + 80]
		b.emitBytes(0x48, 0x89, 0x53, 0x40) // mov [rbx + 64], rdx (curPtr)
		b.emitBytes(0x48, 0x8D, 0x53, 0x30) // lea rdx, [rbx + 48]
		b.emitBytes(0x48, 0x89, 0x53, 0x08) // mov [rbx + 8], rdx (curChunk)
		b.emitMovRAXData(dataOffActiveArena)
		b.emitBytes(0x48, 0x89, 0x43, 0x20) // mov [rbx + 32], rax (prevActiveArena)
		b.emitMovRAXData(dataOffReqArenaActive)
		b.emitBytes(0x48, 0x89, 0x43, 0x28) // mov [rbx + 40], rax (prevReqArenaActive)
		b.emitBytes(0x48, 0x89, 0xD9)       // mov rcx, rbx
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitBytes(0x31, 0xD2)
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitBytes(0x48, 0x89, 0xD8) // mov rax, rbx
		b.defineLabel(".scope_begin_done")
		b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x5B, 0xC3)

		// joss_owned_scope_end(rcx/rdi = scope) -> void
		b.defineLabel("joss_owned_scope_end")
		if b.target.OS != "windows" {
			b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
		}
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".scope_end_ret")
		b.emitBytes(0x53, 0x48, 0x83, 0xEC, 0x20) // push rbx; sub rsp, 32
		b.emitBytes(0x48, 0x89, 0xCB)             // mov rbx, rcx
		b.emitBytes(0x48, 0x8B, 0x4B, 0x20)       // mov rcx, [rbx + 32]
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitBytes(0x48, 0x8B, 0x53, 0x28) // mov rdx, [rbx + 40]
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x5B)
		b.defineLabel(".scope_end_ret")
		b.emitBytes(0x31, 0xC0, 0xC3)

		// joss_owned_scope_destroy(rcx/rdi = scope) -> void
		b.defineLabel("joss_owned_scope_destroy")
		if b.target.OS != "windows" {
			b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
		}
		b.emitBytes(0x48, 0x85, 0xC9)
		b.emitJeLabel(".scope_destroy_ret")
		b.emitBytes(0x53, 0x41, 0x54)       // push rbx; push r12
		b.emitBytes(0x48, 0x83, 0xEC, 0x28) // sub rsp, 40
		b.emitBytes(0x49, 0x89, 0xCC)       // mov r12, rcx
		b.emitMovRAXData(dataOffActiveArena)
		b.emitBytes(0x4C, 0x39, 0xE0) // cmp rax, r12
		b.emitJneLabel(".scope_destroy_free_chunks")
		b.emitBytes(0x49, 0x8B, 0x4C, 0x24, 0x20) // mov rcx, [r12 + 32]
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitBytes(0x49, 0x8B, 0x54, 0x24, 0x28) // mov rdx, [r12 + 40]
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.defineLabel(".scope_destroy_free_chunks")
		b.emitBytes(0x49, 0x8B, 0x1C, 0x24) // mov rbx, [r12 + 0]
		b.defineLabel(".scope_destroy_loop")
		b.emitBytes(0x48, 0x85, 0xDB)
		b.emitJeLabel(".scope_destroy_self")
		b.emitBytes(0x48, 0x8B, 0x0B)
		b.emitBytes(0x48, 0x89, 0x4C, 0x24, 0x18)
		b.emitBytes(0x48, 0x8D, 0x4B, 0xE8)
		b.emitBytes(0x48, 0x8B, 0x53, 0x18)
		b.emitCallLabel("__joss_os_free_pages")
		b.emitBytes(0x48, 0x8B, 0x5C, 0x24, 0x18)
		b.emitJmpLabel(".scope_destroy_loop")
		b.defineLabel(".scope_destroy_self")
		b.emitBytes(0x4C, 0x89, 0xE1) // mov rcx, r12
		b.emitMovRDXData(dataOffPageBytes)
		b.emitCallLabel("__joss_os_free_pages")
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x41, 0x5C, 0x5B)
		b.defineLabel(".scope_destroy_ret")
		b.emitBytes(0x31, 0xC0, 0xC3)
	}

	// __joss_gc_alloc(rcx = alignedSize) -> rax = zeroed payload ptr (with 24-byte GC header)
	b.defineLabel("__joss_gc_alloc")
	b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55) // push rbx; push r12; push r13
	b.emitBytes(0x48, 0x83, 0xEC, 0x20)       // sub rsp, 32
	b.emitBytes(0x48, 0x89, 0xCB)             // mov rbx, rcx (alignedSize)
	b.emitMovRAXData(dataOffGCThreadsStarted)
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".gc_alloc_locked")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.defineLabel(".gc_alloc_lock_try")
	b.emitBytes(0xB8, 1, 0, 0, 0, 0x87, 0x02) // mov eax, 1; xchg [rdx], eax
	b.emitBytes(0x85, 0xC0)
	b.emitJeLabel(".gc_alloc_locked")
	b.defineLabel(".gc_alloc_lock_wait")
	b.emitBytes(0xF3, 0x90, 0x83, 0x3A, 0) // pause; cmp dword ptr [rdx], 0
	b.emitJneLabel(".gc_alloc_lock_wait")
	b.emitJmpLabel(".gc_alloc_lock_try")
	b.defineLabel(".gc_alloc_locked")
	b.emitBytes(0x48, 0x81, 0xFB, 0x00, 0x10, 0x00, 0x00) // cmp rbx, 4096
	b.emitJgLabel(".gc_alloc_large")
	// Scan freelist (up to 16 nodes) for block with payloadSize >= rbx
	b.emitBytes(0x45, 0x31, 0xE4) // xor r12d, r12d (prev = 0)
	b.emitMovRAXData(dataOffGCFreeList)
	b.emitBytes(0xB9, 0x10, 0x00, 0x00, 0x00) // mov ecx, 16 (max steps)
	b.defineLabel(".gc_free_scan")
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".gc_alloc_slab")
	b.emitBytes(0x48, 0x39, 0x58, 0x08) // cmp [rax + 8], rbx
	b.emitJaeLabel(".gc_free_reuse")
	b.emitBytes(0x49, 0x89, 0xC4) // mov r12, rax
	b.emitBytes(0x48, 0x8B, 0x00) // mov rax, [rax + 0]
	b.emitBytes(0xFF, 0xC9)       // dec ecx
	b.emitJneLabel(".gc_free_scan")
	b.emitJmpLabel(".gc_alloc_slab")
	b.defineLabel(".gc_free_reuse")
	b.emitBytes(0x48, 0x8B, 0x10) // mov rdx, [rax + 0] (nxt)
	b.emitBytes(0x4D, 0x85, 0xE4) // test r12, r12
	b.emitJneLabel(".gc_free_unlink_prev")
	b.emitMovDataRDX(dataOffGCFreeList)
	b.emitJmpLabel(".gc_free_zero")
	b.defineLabel(".gc_free_unlink_prev")
	b.emitBytes(0x49, 0x89, 0x14, 0x24) // mov [r12 + 0], rdx
	b.defineLabel(".gc_free_zero")
	b.emitBytes(0x48, 0xC7, 0x40, 0x10, 0, 0, 0, 0) // mov qword ptr [rax + 16], 0 (new object)
	b.emitBytes(0x48, 0x8D, 0x48, 0x18)             // lea rcx, [rax + 24]
	b.emitMovRDXData(dataOffGCBytesReusable)
	b.emitBytes(0x48, 0x2B, 0x50, 0x08) // sub rdx, [rax + 8]
	b.emitMovDataRDX(dataOffGCBytesReusable)
	b.emitBytes(0x48, 0x8B, 0x50, 0x08) // mov rdx, [rax + 8]
	b.emitBytes(0x48, 0x01, 0xCA)       // add rdx, rcx (end)
	b.defineLabel(".gc_free_zero_loop")
	b.emitBytes(0x48, 0x39, 0xD1)
	b.emitJaeLabel(".gc_alloc_link")
	b.emitBytes(0x48, 0xC7, 0x01, 0, 0, 0, 0)
	b.emitBytes(0x48, 0x83, 0xC1, 0x08)
	b.emitJmpLabel(".gc_free_zero_loop")

	b.defineLabel(".gc_alloc_slab")
	b.emitBytes(0x4C, 0x8D, 0x6B, 0x18) // lea r13, [rbx + 24] (total)
	b.emitMovRAXData(dataOffGCSlabCur)
	b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
	b.emitJeLabel(".gc_slab_refill")
	b.emitBytes(0x4A, 0x8D, 0x14, 0x28) // lea rdx, [rax + r13]
	b.emitBytes(0x4C, 0x8B, 0x05)       // mov r8, [rip + dataOffGCSlabEnd]
	patchGCSlabEnd := b.text.Len()
	b.emitU32(0)
	b.relocs = append(b.relocs, machineReloc{kind: relocData, patchOffset: patchGCSlabEnd, targetOff: dataOffGCSlabEnd})
	b.emitBytes(0x4C, 0x39, 0xC2) // cmp rdx, r8
	b.emitJaLabel(".gc_slab_refill")
	b.emitMovDataRDX(dataOffGCSlabCur)
	b.emitBytes(0x48, 0x89, 0x58, 0x08)             // mov [rax + 8], rbx
	b.emitBytes(0x48, 0xC7, 0x40, 0x10, 0, 0, 0, 0) // mov qword ptr [rax + 16], 0
	b.emitJmpLabel(".gc_alloc_link")

	b.defineLabel(".gc_slab_refill")
	b.emitBytes(0xB9, 0x00, 0x00, 0x04, 0x00) // mov ecx, 0x40000
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitMovRDXData(dataOffGCBytesReserved)
	b.emitBytes(0x48, 0x81, 0xC2, 0x00, 0x00, 0x04, 0x00) // add rdx, 0x40000
	b.emitMovDataRDX(dataOffGCBytesReserved)
	b.emitBytes(0x4A, 0x8D, 0x14, 0x28) // lea rdx, [rax + r13]
	b.emitMovDataRDX(dataOffGCSlabCur)
	b.emitBytes(0x48, 0x8D, 0x90, 0x00, 0x00, 0x04, 0x00) // lea rdx, [rax + 0x40000]
	b.emitMovDataRDX(dataOffGCSlabEnd)
	b.emitBytes(0x48, 0x89, 0x58, 0x08)             // mov [rax + 8], rbx
	b.emitBytes(0x48, 0xC7, 0x40, 0x10, 0, 0, 0, 0) // mov qword ptr [rax + 16], 0
	b.emitJmpLabel(".gc_alloc_link")

	b.defineLabel(".gc_alloc_large")
	b.emitBytes(0x48, 0x8D, 0x4B, 24) // lea rcx, [rbx + 24]
	b.emitRoundUpToNativePage()
	b.emitBytes(0x48, 0x89, 0xCB) // mov rbx, rcx (totalAlloc)
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitMovRDXData(dataOffGCBytesReserved)
	b.emitBytes(0x48, 0x01, 0xDA) // add rdx, rbx
	b.emitMovDataRDX(dataOffGCBytesReserved)
	b.emitBytes(0x48, 0x83, 0xEB, 0x18)             // sub rbx, 24 (payloadSize)
	b.emitBytes(0x48, 0x89, 0x58, 0x08)             // mov [rax + 8], rbx
	b.emitBytes(0x48, 0xC7, 0x40, 0x10, 2, 0, 0, 0) // mov qword ptr [rax + 16], 2 (dedicated OS pages)

	b.defineLabel(".gc_alloc_link")
	b.emitBytes(0x48, 0x89, 0xC2) // mov rdx, rax
	b.emitMovRAXData(dataOffGCHead)
	b.emitBytes(0x48, 0x89, 0x02) // mov [rdx + 0], rax
	b.emitMovDataRDX(dataOffGCHead)
	b.emitBytes(0x49, 0x89, 0xD4) // mov r12, rdx (hdr)
	b.emitMovRAXData(dataOffGCObjectsLive)
	b.emitBytes(0x48, 0xFF, 0xC0)
	b.emitBytes(0x48, 0x89, 0xC2)
	b.emitMovDataRDX(dataOffGCObjectsLive)
	b.emitMovRAXData(dataOffGCBytesLive)
	b.emitBytes(0x49, 0x03, 0x44, 0x24, 0x08) // add rax, [r12 + 8]
	b.emitBytes(0x48, 0x89, 0xC2)
	b.emitMovDataRDX(dataOffGCBytesLive)
	b.emitMovRAXData(dataOffGCBytesAllocated)
	b.emitBytes(0x49, 0x03, 0x44, 0x24, 0x08) // add rax, [r12+8] (payload size)
	b.emitBytes(0x48, 0x89, 0xC2)
	b.emitMovDataRDX(dataOffGCBytesAllocated)
	b.emitMovRAXData(dataOffGCTotalAllocs)
	b.emitBytes(0x48, 0xFF, 0xC0)
	b.emitBytes(0x48, 0x89, 0xC2)
	b.emitMovDataRDX(dataOffGCTotalAllocs)
	b.emitMovRAXData(dataOffGCThreadsStarted)
	b.emitBytes(0x48, 0x85, 0xC0)
	b.emitJeLabel(".gc_alloc_return")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitBytes(0xC7, 0x02, 0, 0, 0, 0) // mov dword ptr [rdx], 0 (release)
	b.defineLabel(".gc_alloc_return")
	b.emitBytes(0x49, 0x8D, 0x44, 0x24, 0x18) // lea rax, [r12 + 24]
	b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x41, 0x5D, 0x41, 0x5C, 0x5B, 0xC3)

	indexedGC := hasProgramFunction(b.prog, "__joss_gc_mark_native")
	if !indexedGC {
		// __joss_gc_mark_ptr(rcx = candidate, rdx = depth)
		b.defineLabel("__joss_gc_mark_ptr")
		b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
		b.emitJlLabel(".gc_mark_ret")
		b.emitBytes(0x48, 0x89, 0xC8)       // mov rax, rcx
		b.emitBytes(0x48, 0xC1, 0xE8, 0x30) // shr rax, 48
		b.emitBytes(0x48, 0x85, 0xC0)       // test rax, rax
		b.emitJneLabel(".gc_mark_ret")
		b.emitMovRAXData(dataOffGCHead)
		b.defineLabel(".gc_mark_find_loop")
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		b.emitJeLabel(".gc_mark_ret")
		b.emitBytes(0x4C, 0x8D, 0x40, 0x18) // lea r8, [rax + 24]
		b.emitBytes(0x4C, 0x39, 0xC1)       // cmp rcx, r8
		b.emitJbLabel(".gc_mark_find_next")
		b.emitBytes(0x4D, 0x89, 0xC1)       // mov r9, r8
		b.emitBytes(0x4C, 0x03, 0x48, 0x08) // add r9, [rax + 8]
		b.emitBytes(0x4C, 0x39, 0xC9)       // cmp rcx, r9
		b.emitJaeLabel(".gc_mark_find_next")
		b.emitBytes(0x48, 0xF7, 0x40, 0x10, 1, 0, 0, 0) // test qword ptr [rax + 16], 1
		b.emitJneLabel(".gc_mark_ret")
		b.emitBytes(0x48, 0x83, 0x48, 0x10, 1) // or qword ptr [rax + 16], 1
		b.emitBytes(0x48, 0xF7, 0x40, 0x10, nativeGCBytesFlag, 0, 0, 0)
		b.emitJneLabel(".gc_mark_ret")
		b.emitBytes(0x48, 0x83, 0xFA, 24) // cmp rdx, 24
		b.emitJaeLabel(".gc_mark_ret")
		b.emitBytes(0x53, 0x41, 0x54, 0x41, 0x55) // push rbx; push r12; push r13
		b.emitBytes(0x48, 0x83, 0xEC, 0x20)       // sub rsp, 32
		b.emitBytes(0x4C, 0x89, 0xC3)             // mov rbx, r8 (cur)
		b.emitBytes(0x4D, 0x89, 0xCC)             // mov r12, r9 (end)
		b.emitBytes(0x4C, 0x8D, 0x6A, 0x01)       // lea r13, [rdx + 1]
		b.defineLabel(".gc_mark_scan_children")
		b.emitBytes(0x48, 0x8D, 0x43, 0x08) // lea rax, [rbx + 8]
		b.emitBytes(0x4C, 0x39, 0xE0)       // cmp rax, r12
		b.emitJaLabel(".gc_mark_scan_done")
		b.emitBytes(0x48, 0x8B, 0x0B) // mov rcx, [rbx]
		b.emitBytes(0x4C, 0x89, 0xEA) // mov rdx, r13
		b.emitCallLabel("__joss_gc_mark_ptr")
		b.emitBytes(0x48, 0x83, 0xC3, 0x08) // add rbx, 8
		b.emitJmpLabel(".gc_mark_scan_children")
		b.defineLabel(".gc_mark_scan_done")
		b.emitBytes(0x48, 0x83, 0xC4, 0x20, 0x41, 0x5D, 0x41, 0x5C, 0x5B)
		b.defineLabel(".gc_mark_ret")
		b.emitBytes(0xC3)
		b.defineLabel(".gc_mark_find_next")
		b.emitBytes(0x48, 0x8B, 0x00) // mov rax, [rax + 0]
		b.emitJmpLabel(".gc_mark_find_loop")
	}

	// joss_memory_gc_collect_raw() -> rax = freed object count
	if b.usesExtendedStdlib || b.programUsesAny("joss_memory_gc_collect_raw", "joss_memory_gc_stat_raw") {
		parkedGC := b.usesAsync && indexedGC
		b.defineLabel("joss_memory_gc_collect_raw")
		if parkedGC {
			b.emitMovRAXData(dataOffGCWorkerFuture) // only the entry thread coordinates
		} else {
			b.emitMovRAXData(dataOffGCActiveThreads)
		}
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJneLabel(".gc_collect_unavailable")
		b.emitMovRAXData(dataOffActiveArena)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJneLabel(".gc_collect_unavailable")
		b.emitMovRAXData(dataOffRequestState)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJneLabel(".gc_collect_unavailable")
		b.emitMovRAXData(dataOffGCCollecting)
		b.emitBytes(0x48, 0x85, 0xC0)
		b.emitJeLabel(".gc_collect_go")
		b.defineLabel(".gc_collect_unavailable")
		b.emitBytes(0x31, 0xC0, 0xC3)
		b.defineLabel(".gc_collect_go")
		if parkedGC {
			b.emitGCParkedLock(".gc_collect_lock")
			b.emitMovRAXData(dataOffGCActiveThreads)
			b.emitLeaRDXData(dataOffGCParkedCount)
			b.emitBytes(0x48, 0x3B, 0x02) // cmp rax, [rdx]
			b.emitJeLabel(".gc_collect_all_parked")
			b.emitGCParkedUnlock()
			b.emitJmpLabel(".gc_collect_unavailable")
			b.defineLabel(".gc_collect_all_parked")
		}
		b.emitBytes(0xBA, 0x01, 0x00, 0x00, 0x00)
		b.emitMovDataRDX(dataOffGCCollecting)
		b.emitBytes(0x53, 0x55, 0x56, 0x57, 0x41, 0x54, 0x41, 0x55, 0x41, 0x56, 0x41, 0x57) // 8 pushes
		b.emitBytes(0x48, 0x83, 0xEC, 0x68)                                                 // shadow space, two arguments, six range bounds, alignment
		if indexedGC {
			b.emitMovRAXData(dataOffGCParkedHead)
			b.emitBytes(0x48, 0x89, 0x44, 0x24, 0x20) // argument 5, parked head
			b.emitMovRAXData(dataOffGCParkedCount)
			b.emitBytes(0x48, 0x89, 0x44, 0x24, 0x28) // argument 6, parked count
			b.emitBytes(0x48, 0x89, 0x64, 0x24, 0x30) // stack low [rsp+48] = rsp
			b.emitMovRAXData(dataOffStackBottom)
			b.emitBytes(0x48, 0x89, 0x44, 0x24, 0x38) // stack high
			b.emitLeaRDXData(nativeGlobalDataStart)
			b.emitBytes(0x48, 0x89, 0x54, 0x24, 0x40)
			b.emitLeaRDXData(dataFixedSize)
			b.emitBytes(0x48, 0x89, 0x54, 0x24, 0x48)
			b.emitLeaRDXData(dataOffGranDBTables)
			b.emitBytes(0x48, 0x89, 0x54, 0x24, 0x50)
			b.emitLeaRDXData(dataOffActiveRequest + 8)
			b.emitBytes(0x48, 0x89, 0x54, 0x24, 0x58)
			b.emitMovRCXData(dataOffGCHead)
			b.emitMovRDXData(dataOffGCObjectsLive)
			b.emitBytes(0x4C, 0x8D, 0x44, 0x24, 0x30) // lea r8, [rsp+48]
			b.emitBytes(0x41, 0xB9, 3, 0, 0, 0)       // mov r9d, 3 root ranges
			b.emitCallLabel("fn___joss_gc_mark_native")
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".gc_collect_abort")
		} else {
			// Scan stack [rsp .. dataOffStackBottom]
			b.emitBytes(0x49, 0x89, 0xE4) // mov r12, rsp
			b.emitMovRAXData(dataOffStackBottom)
			b.emitBytes(0x49, 0x89, 0xC5) // mov r13, rax
			b.defineLabel(".gc_scan_stack_loop")
			b.emitBytes(0x4D, 0x39, 0xEC) // cmp r12, r13
			b.emitJaeLabel(".gc_scan_globals")
			b.emitBytes(0x49, 0x8B, 0x0C, 0x24) // mov rcx, [r12]
			b.emitBytes(0x31, 0xD2)             // xor edx, edx
			b.emitCallLabel("__joss_gc_mark_ptr")
			b.emitBytes(0x49, 0x83, 0xC4, 0x08) // add r12, 8
			b.emitJmpLabel(".gc_scan_stack_loop")
			// Scan global data [nativeGlobalDataStart .. dataFixedSize]
			b.defineLabel(".gc_scan_globals")
			b.emitLeaRDXData(nativeGlobalDataStart)
			b.emitBytes(0x49, 0x89, 0xD4) // mov r12, rdx
			b.emitLeaRDXData(dataFixedSize)
			b.emitBytes(0x49, 0x89, 0xD5) // mov r13, rdx
			b.defineLabel(".gc_scan_global_loop")
			b.emitBytes(0x4D, 0x39, 0xEC)
			b.emitJaeLabel(".gc_scan_rt_roots")
			b.emitBytes(0x49, 0x8B, 0x0C, 0x24)
			b.emitBytes(0x31, 0xD2)
			b.emitCallLabel("__joss_gc_mark_ptr")
			b.emitBytes(0x49, 0x83, 0xC4, 0x08)
			b.emitJmpLabel(".gc_scan_global_loop")
			// Scan runtime roots [dataOffGranDBTables .. dataOffActiveRequest+8] (GranDB, EnvMap, RequestParams, ClosureEnvs, ActiveSession, ActiveRequest)
			b.defineLabel(".gc_scan_rt_roots")
			b.emitLeaRDXData(dataOffGranDBTables)
			b.emitBytes(0x49, 0x89, 0xD4)
			b.emitLeaRDXData(dataOffActiveRequest + 8)
			b.emitBytes(0x49, 0x89, 0xD5)
			b.defineLabel(".gc_scan_rt_loop")
			b.emitBytes(0x4D, 0x39, 0xEC)
			b.emitJaeLabel(".gc_sweep_start")
			b.emitBytes(0x49, 0x8B, 0x0C, 0x24)
			b.emitBytes(0x31, 0xD2)
			b.emitCallLabel("__joss_gc_mark_ptr")
			b.emitBytes(0x49, 0x83, 0xC4, 0x08)
			b.emitJmpLabel(".gc_scan_rt_loop")
		}

		// Sweep phase: r12 = prev, rbx = cur, r13 = freedCount
		b.defineLabel(".gc_sweep_start")
		b.emitMovRAXData(dataOffGCBytesLive)
		b.emitBytes(0x49, 0x89, 0xC6) // r14 = bytes before sweep
		b.emitBytes(0x45, 0x31, 0xE4) // xor r12d, r12d
		b.emitBytes(0x45, 0x31, 0xED) // xor r13d, r13d
		b.emitMovRAXData(dataOffGCHead)
		b.emitBytes(0x48, 0x89, 0xC3) // mov rbx, rax
		b.defineLabel(".gc_sweep_loop")
		b.emitBytes(0x48, 0x85, 0xDB)
		b.emitJeLabel(".gc_sweep_done")
		b.emitBytes(0x48, 0x8B, 0x0B)             // mov rcx, [rbx + 0] (nxt)
		b.emitBytes(0x48, 0x89, 0x4C, 0x24, 0x20) // mov [rsp+32], rcx
		b.emitBytes(0x48, 0xF7, 0x43, 0x10, 1, 0, 0, 0)
		b.emitJeLabel(".gc_sweep_unmarked")
		// Marked: clear bit 0, advance prev
		b.emitBytes(0x48, 0x83, 0x63, 0x10, 0xFE) // and qword ptr [rbx + 16], -2
		b.emitBytes(0x49, 0x89, 0xDC)             // mov r12, rbx
		b.emitJmpLabel(".gc_sweep_next")
		b.defineLabel(".gc_sweep_unmarked")
		b.emitBytes(0x48, 0x89, 0xCA) // mov rdx, rcx (nxt)
		b.emitBytes(0x4D, 0x85, 0xE4) // test r12, r12
		b.emitJneLabel(".gc_sweep_unlink_prev")
		b.emitMovDataRDX(dataOffGCHead)
		b.emitJmpLabel(".gc_sweep_update_stats")
		b.defineLabel(".gc_sweep_unlink_prev")
		b.emitBytes(0x49, 0x89, 0x14, 0x24) // mov [r12 + 0], rdx
		b.defineLabel(".gc_sweep_update_stats")
		if b.hasRelocTarget("fn_async", "fn_await", "__joss_thread_trampoline") {
			b.emitBytes(0x48, 0xF7, 0x43, 0x10, nativeGCFutureFlag, 0, 0, 0)
			b.emitJeLabel(".gc_sweep_update_counters")
			b.emitBytes(0x48, 0x8D, 0x4B, 0x18) // lea rcx, [rbx + 24] (Future payload)
			b.emitCallLabel("__joss_future_join")
			b.defineLabel(".gc_sweep_update_counters")
		}
		b.emitBytes(0x49, 0xFF, 0xC5) // inc r13 (freedCount++)
		b.emitMovRAXData(dataOffGCObjectsLive)
		b.emitBytes(0x48, 0xFF, 0xC8)
		b.emitBytes(0x48, 0x89, 0xC2)
		b.emitMovDataRDX(dataOffGCObjectsLive)
		b.emitMovRAXData(dataOffGCBytesLive)
		b.emitBytes(0x48, 0x2B, 0x43, 0x08) // sub rax, [rbx + 8]
		b.emitBytes(0x48, 0x89, 0xC2)
		b.emitMovDataRDX(dataOffGCBytesLive)
		b.emitMovRAXData(dataOffGCTotalFreed)
		b.emitBytes(0x48, 0x03, 0x43, 0x08) // add rax, [rbx + 8]
		b.emitBytes(0x48, 0x89, 0xC2)
		b.emitMovDataRDX(dataOffGCTotalFreed)
		b.emitBytes(0x48, 0xF7, 0x43, 0x10, 2, 0, 0, 0) // dedicated OS pages?
		b.emitJeLabel(".gc_sweep_to_freelist")
		b.emitBytes(0x48, 0x89, 0xD9)             // mov rcx, rbx
		b.emitBytes(0x48, 0x8B, 0x53, 0x08)       // mov rdx, [rbx + 8]
		b.emitBytes(0x48, 0x83, 0xC2, 0x18)       // add rdx, 24
		b.emitBytes(0x48, 0x89, 0x54, 0x24, 0x50) // mov [rsp + 80], rdx
		b.emitCallLabel("__joss_os_free_pages")
		b.emitBytes(0x85, 0xC0) // test eax, eax
		b.emitJeLabel(".gc_sweep_next")
		b.emitBytes(0x48, 0x8B, 0x4C, 0x24, 0x50) // mov rcx, [rsp + 80]
		b.emitMovRDXData(dataOffGCBytesReserved)
		b.emitBytes(0x48, 0x29, 0xCA) // sub rdx, rcx
		b.emitMovDataRDX(dataOffGCBytesReserved)
		b.emitMovRDXData(dataOffGCBytesReleased)
		b.emitBytes(0x48, 0x01, 0xCA) // add rdx, rcx
		b.emitMovDataRDX(dataOffGCBytesReleased)
		b.emitJmpLabel(".gc_sweep_next")
		b.defineLabel(".gc_sweep_to_freelist")
		b.emitMovRDXData(dataOffGCBytesReusable)
		b.emitBytes(0x48, 0x03, 0x53, 0x08) // add rdx, [rbx + 8]
		b.emitMovDataRDX(dataOffGCBytesReusable)
		b.emitMovRAXData(dataOffGCFreeList)
		b.emitBytes(0x48, 0x89, 0x03) // mov [rbx + 0], rax
		b.emitBytes(0x48, 0x89, 0xDA) // mov rdx, rbx
		b.emitMovDataRDX(dataOffGCFreeList)
		b.defineLabel(".gc_sweep_next")
		b.emitBytes(0x48, 0x8B, 0x5C, 0x24, 0x20) // mov rbx, [rsp+32]
		b.emitJmpLabel(".gc_sweep_loop")

		b.defineLabel(".gc_sweep_done")
		b.emitMovRAXData(dataOffGCCollections)
		b.emitBytes(0x48, 0xFF, 0xC0)
		b.emitBytes(0x48, 0x89, 0xC2)
		b.emitMovDataRDX(dataOffGCCollections)
		b.emitMovRAXData(dataOffGCBytesLive)
		if hasProgramFunction(b.prog, "__joss_gc_next_threshold") {
			b.emitBytes(0x48, 0x89, 0xC1) // rcx = live
			b.emitMovRAXData(dataOffGCThreshold)
			b.emitBytes(0x4C, 0x89, 0xF2, 0x49, 0x89, 0xC0) // rdx = before, r8 = previous goal
			b.emitMovRAXData(dataOffPageBytes)
			b.emitBytes(0x49, 0x89, 0xC1) // mov r9, rax (allocator page size)
			b.emitCallLabel("fn___joss_gc_next_threshold")
		}
		b.emitBytes(0x48, 0x89, 0xC2)
		b.emitMovDataRDX(dataOffGCThreshold)
		b.emitJmpLabel(".gc_collect_exit")
		b.defineLabel(".gc_collect_abort")
		b.emitBytes(0x45, 0x31, 0xED) // no sweep took place
		b.defineLabel(".gc_collect_exit")
		b.emitBytes(0x31, 0xD2)
		b.emitMovDataRDX(dataOffGCCollecting)
		if parkedGC {
			b.emitGCParkedUnlock()
		}
		b.emitBytes(0x4C, 0x89, 0xE8) // mov rax, r13 (freedCount)
		b.emitBytes(0x48, 0x83, 0xC4, 0x68)
		b.emitBytes(0x41, 0x5F, 0x41, 0x5E, 0x41, 0x5D, 0x41, 0x5C, 0x5F, 0x5E, 0x5D, 0x5B, 0xC3)

		// joss_memory_gc_stat_raw(rcx/rdi = idx) -> rax
		b.defineLabel("joss_memory_gc_stat_raw")
		if b.target.OS != "windows" {
			b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
		}
		for idx := range nativeGCStatOffsets {
			b.emitBytes(0x48, 0x83, 0xF9, byte(idx)) // cmp rcx, index
			b.emitJeLabel(fmt.Sprintf(".gc_stat_%d", idx))
		}
		b.emitBytes(0x31, 0xC0, 0xC3)
		for idx, offset := range nativeGCStatOffsets {
			b.defineLabel(fmt.Sprintf(".gc_stat_%d", idx))
			b.emitMovRAXData(offset)
			b.emitBytes(0xC3)
		}
	}

	// joss_memory_rss_raw() -> rax = real process RSS in bytes
	if b.usesExtendedStdlib {
		b.defineLabel("joss_memory_rss_raw")
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x83, 0xEC, 0x68) // sub rsp, 104
			b.emitMovRAXData(dataOffK32GetProcMem)
			b.emitBytes(0x48, 0x85, 0xC0)
			b.emitJeLabel(".rss_win_fallback")
			b.emitBytes(0xC7, 0x44, 0x24, 0x20, 72, 0, 0, 0)      // mov dword ptr [rsp+32], 72
			b.emitBytes(0x48, 0xC7, 0xC1, 0xFF, 0xFF, 0xFF, 0xFF) // mov rcx, -1
			b.emitBytes(0x48, 0x8D, 0x54, 0x24, 0x20)             // lea rdx, [rsp+32]
			b.emitBytes(0x41, 0xB8, 72, 0, 0, 0)                  // mov r8d, 72
			b.emitBytes(0xFF, 0xD0)                               // call rax
			b.emitBytes(0x85, 0xC0)
			b.emitJeLabel(".rss_win_fallback")
			b.emitBytes(0x48, 0x8B, 0x44, 0x24, 0x30) // mov rax, [rsp+32+16] (WorkingSetSize)
			b.emitBytes(0x48, 0x83, 0xC4, 0x68, 0xC3)
			b.defineLabel(".rss_win_fallback")
			b.emitBytes(0x48, 0x83, 0xC4, 0x68)
		} else if b.target.OS == "darwin" && b.hasRelocTarget("joss_memory_rss_raw") {
			emitCall := func(symbol string) {
				key := b.registerDynamicImport("/usr/lib/libSystem.B.dylib", symbol)
				b.emitBytes(0xFF, 0x15)
				offset := b.text.Len()
				b.emitU32(0)
				b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: offset, dynamicIATKey: key})
			}
			b.emitBytes(0x48, 0x83, 0xEC, darwinTaskInfoSize+8) // task info and call alignment
			emitCall("getpid")
			b.emitBytes(0x89, 0xC7) // mov edi, eax
			b.emitBytes(0xBE, darwinTaskInfoFlavor, 0, 0, 0)
			b.emitBytes(0x31, 0xD2)       // arg = 0
			b.emitBytes(0x48, 0x89, 0xE1) // buffer = rsp
			b.emitBytes(0x41, 0xB8, darwinTaskInfoSize, 0, 0, 0)
			emitCall("proc_pidinfo")
			b.emitBytes(0x83, 0xF8, darwinTaskInfoSize)
			b.emitJneLabel(".rss_darwin_unavailable")
			b.emitBytes(0x48, 0x8B, 0x44, 0x24, darwinTaskInfoResidentOffset)
			b.emitJmpLabel(".rss_darwin_done")
			b.defineLabel(".rss_darwin_unavailable")
			b.emitBytes(0x31, 0xC0)
			b.defineLabel(".rss_darwin_done")
			b.emitBytes(0x48, 0x83, 0xC4, darwinTaskInfoSize+8, 0xC3)
		} else if b.target.OS == "linux" || b.target.OS == "android" {
			b.emitBytes(0x53, 0x56, 0x57)               // push rbx; push rsi; push rdi
			b.emitBytes(0x48, 0x81, 0xEC, 136, 0, 0, 0) // sub rsp, 136
			b.emitBytes(0xBF, 0x9C, 0xFF, 0xFF, 0xFF)   // mov edi, -100 (AT_FDCWD)
			b.emitLeaRSIString("/proc/self/statm")
			b.emitBytes(0x31, 0xD2)                   // xor edx, edx
			b.emitBytes(0x45, 0x31, 0xD2)             // xor r10d, r10d
			b.emitBytes(0xB8, 0x01, 0x01, 0x00, 0x00) // mov eax, 257 (SYS_openat)
			b.emitBytes(0x0F, 0x05)
			b.emitBytes(0x48, 0x83, 0xF8, 0x00)
			b.emitJlLabel(".rss_linux_fallback")
			b.emitBytes(0x48, 0x89, 0xC3)   // mov rbx, rax (fd)
			b.emitBytes(0x48, 0x89, 0xDF)   // mov rdi, rbx
			b.emitBytes(0x48, 0x89, 0xE6)   // mov rsi, rsp
			b.emitBytes(0xBA, 127, 0, 0, 0) // mov edx, 127
			b.emitBytes(0x31, 0xC0)         // xor eax, eax (SYS_read)
			b.emitBytes(0x0F, 0x05)
			b.emitBytes(0x48, 0x89, 0xC3)             // mov rbx, rax (bytesRead)
			b.emitBytes(0xB8, 0x03, 0x00, 0x00, 0x00) // mov eax, 3 (SYS_close)
			b.emitBytes(0x0F, 0x05)
			b.emitBytes(0x48, 0x83, 0xFB, 0x00)
			b.emitJleLabel(".rss_linux_fallback")
			b.emitBytes(0xC6, 0x04, 0x1C, 0x00) // mov byte ptr [rsp+rbx], 0
			b.emitBytes(0x48, 0x89, 0xE6)       // mov rsi, rsp
			// Skip first field (size)
			b.defineLabel(".rss_skip_f1")
			b.emitBytes(0x0F, 0xB6, 0x06)
			b.emitBytes(0x3C, 0x20)
			b.emitJleLabel(".rss_skip_ws")
			b.emitBytes(0x48, 0xFF, 0xC6)
			b.emitJmpLabel(".rss_skip_f1")
			b.defineLabel(".rss_skip_ws")
			b.emitBytes(0x0F, 0xB6, 0x06)
			b.emitBytes(0x84, 0xC0)
			b.emitJeLabel(".rss_linux_fallback")
			b.emitBytes(0x3C, 0x20)
			b.emitJaLabel(".rss_parse_f2")
			b.emitBytes(0x48, 0xFF, 0xC6)
			b.emitJmpLabel(".rss_skip_ws")
			b.defineLabel(".rss_parse_f2")
			b.emitBytes(0x31, 0xC0) // xor eax, eax
			b.defineLabel(".rss_f2_loop")
			b.emitBytes(0x0F, 0xB6, 0x16)
			b.emitBytes(0x80, 0xEA, 0x30)
			b.emitBytes(0x80, 0xFA, 0x09)
			b.emitJaLabel(".rss_f2_done")
			b.emitBytes(0x48, 0x6B, 0xC0, 10)
			b.emitBytes(0x48, 0x01, 0xD0)
			b.emitBytes(0x48, 0xFF, 0xC6)
			b.emitJmpLabel(".rss_f2_loop")
			b.defineLabel(".rss_f2_done")
			b.emitMovRDXData(dataOffPageBytes)
			b.emitBytes(0x48, 0x0F, 0xAF, 0xC2) // imul rax, rdx (pages * page bytes)
			b.emitBytes(0x48, 0x81, 0xC4, 136, 0, 0, 0)
			b.emitBytes(0x5F, 0x5E, 0x5B, 0xC3)
			b.defineLabel(".rss_linux_fallback")
			b.emitBytes(0x48, 0x81, 0xC4, 136, 0, 0, 0)
			b.emitBytes(0x5F, 0x5E, 0x5B)
		}
		b.emitBytes(0x48, 0x83, 0xEC, 0x28)
		b.emitCallLabel("joss_memory_arena_used_raw")
		b.emitBytes(0x48, 0x03, 0x05)
		patchGCBytes := b.text.Len()
		b.emitU32(0)
		b.relocs = append(b.relocs, machineReloc{kind: relocData, patchOffset: patchGCBytes, targetOff: dataOffGCBytesLive})
		b.emitBytes(0x48, 0x05)
		b.emitU32(4 * 1024 * 1024)
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3)
	}

	// joss_memory_trim_raw() -> 1 (runs GC sweep)
	if b.usesExtendedStdlib {
		b.defineLabel("joss_memory_trim_raw")
		b.emitBytes(0x48, 0x83, 0xEC, 0x28)
		b.emitCallLabel("joss_memory_gc_collect_raw")
		b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00)
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3)
	}

	// joss_memory_size_of_raw(val) -> 64 if pointer, 8 if scalar
	if b.usesExtendedStdlib {
		b.defineLabel("joss_memory_size_of_raw")
		if b.target.OS != "windows" {
			b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
		}
		b.emitBytes(0x48, 0x85, 0xC9)                         // test rcx, rcx
		b.emitBytes(0x74, 0x0C)                               // jz +12
		b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x01, 0x00) // cmp rcx, 65536
		b.emitBytes(0x72, 0x05)                               // jb +5
		b.emitBytes(0xB8, 0x40, 0x00, 0x00, 0x00, 0xC3)       // mov eax, 64; ret
		b.emitBytes(0xB8, 0x08, 0x00, 0x00, 0x00, 0xC3)       // mov eax, 8; ret
	}

	// joss_csprng_bytes(output, length) -> 0 on success
	if b.usesExtendedStdlib || b.programUsesAny("joss_csprng_bytes") {
		b.defineLabel("joss_csprng_bytes")
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x83, 0xEC, 0x28)             // sub rsp, 40
			b.emitBytes(0x49, 0x89, 0xD0)                   // mov r8, rdx (cbBuffer = length)
			b.emitBytes(0x48, 0x89, 0xCA)                   // mov rdx, rcx (pbBuffer = output)
			b.emitBytes(0x31, 0xC9)                         // xor ecx, ecx (hAlgorithm = NULL)
			b.emitBytes(0x41, 0xB9, 0x02, 0x00, 0x00, 0x00) // mov r9d, 2 (BCRYPT_USE_SYSTEM_PREFERRED_RNG)
			key := b.registerDynamicImport("bcrypt.dll", "BCryptGenRandom")
			b.emitBytes(0xFF, 0x15)
			patchOff := b.text.Len()
			b.emitU32(0)
			b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
			b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3)
		} else if b.target.OS == "linux" || b.target.OS == "android" {
			// sys_getrandom(rdi = buf, rsi = buflen, rdx = flags=0) = 318
			b.emitBytes(0x31, 0xD2)                               // xor edx, edx
			b.emitBytes(0xB8, 0x3E, 0x01, 0x00, 0x00, 0x0F, 0x05) // mov eax, 318; syscall
			b.emitBytes(0x31, 0xC0, 0xC3)
		} else if b.target.OS == "darwin" {
			// Darwin: arc4random_buf(rdi = buf, rsi = buflen) from libSystem
			b.emitBytes(0x48, 0x83, 0xEC, 0x08) // sub rsp, 8 (align stack to 16)
			key := b.registerDynamicImport("/usr/lib/libSystem.B.dylib", "arc4random_buf")
			b.emitBytes(0xFF, 0x15)
			patchOff := b.text.Len()
			b.emitU32(0)
			b.relocs = append(b.relocs, machineReloc{kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key})
			b.emitBytes(0x48, 0x83, 0xC4, 0x08) // add rsp, 8
			b.emitBytes(0x31, 0xC0, 0xC3)
		} else {
			b.emitBytes(0x31, 0xC0, 0xC3)
		}
	}

	// joss_bcrypt_verify_raw(hash, password) -> 0
	if b.usesExtendedStdlib {
		b.defineLabel("joss_bcrypt_verify_raw")
		b.emitBytes(0x31, 0xC0, 0xC3)
	}

	// fn_Mutex_new() -> rax = 16-byte zeroed persistent mutex handle
	if b.usesExtendedStdlib || b.programUsesAny("fn_Mutex_new", "fn_Mutex_lock", "fn_Mutex_unlock", "joss_channel_lock_new") {
		b.defineLabel("fn_Mutex_new")
		b.emitBytes(0x48, 0x83, 0xEC, 0x28)       // sub rsp, 40
		b.emitBytes(0xB9, 0x10, 0x00, 0x00, 0x00) // mov ecx, 16
		if b.target.OS != "windows" {
			b.emitBytes(0xBF, 0x10, 0x00, 0x00, 0x00) // mov edi, 16
		}
		b.emitCallLabel("__joss_gc_alloc")
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0xC3) // add rsp, 40; ret

		// fn_Mutex_lock(ptr)
		b.defineLabel("fn_Mutex_lock")
		if b.target.OS != "windows" {
			b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
		}
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		lockDoneLbl := fmt.Sprintf("mutex_lock_done_%p", b)
		b.emitJeLabel(lockDoneLbl)
		lockSpinLbl := fmt.Sprintf("mutex_lock_spin_%p", b)
		b.defineLabel(lockSpinLbl)
		b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00) // mov eax, 1
		b.emitBytes(0x87, 0x01)                   // xchg [rcx], eax
		b.emitBytes(0x85, 0xC0)                   // test eax, eax
		b.emitJneLabel(lockSpinLbl)
		b.defineLabel(lockDoneLbl)
		b.emitBytes(0xC3)

		// fn_Mutex_unlock(ptr)
		b.defineLabel("fn_Mutex_unlock")
		if b.target.OS != "windows" {
			b.emitBytes(0x48, 0x89, 0xF9) // mov rcx, rdi
		}
		b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
		unlockDoneLbl := fmt.Sprintf("mutex_unlock_done_%p", b)
		b.emitJeLabel(unlockDoneLbl)
		b.emitBytes(0xC7, 0x01, 0x00, 0x00, 0x00, 0x00) // mov dword ptr [rcx], 0
		b.defineLabel(unlockDoneLbl)
		b.emitBytes(0xC3)
	}

	// joss_bytes_new(dataPtr, len) -> rax = 24-byte buffer header [dataPtr, len, cap]
	if b.hasRelocTarget("joss_bytes_new") {
		b.defineLabel("joss_bytes_new")
		b.emitBytes(0x53, 0x41, 0x54, 0x48, 0x83, 0xEC, 0x28) // push rbx; push r12; sub rsp, 40
		b.emitBytes(0x48, 0x89, 0xCB)                         // mov rbx, rcx (dataPtr)
		b.emitBytes(0x49, 0x89, 0xD4)                         // mov r12, rdx (len)
		b.emitBytes(0x48, 0xC7, 0xC1, 24, 0, 0, 0)            // mov rcx, 24
		b.emitCallLabel("__joss_os_alloc")
		b.emitBytes(0x48, 0x89, 0x18)       // [rax] = dataPtr
		b.emitBytes(0x4C, 0x89, 0x60, 0x08) // [rax+8] = len
		b.emitBytes(0x4C, 0x89, 0x60, 0x10) // [rax+16] = cap (len)
		b.emitBytes(0x48, 0x83, 0xC4, 0x28, 0x41, 0x5C, 0x5B, 0xC3)
	}
}

func (b *MachineCodeBuilder) emitExternCall(layout *fnFrameLayout, i *ir.ExternCallInst) {
	b.invalidateRegCache()
	_, isLocalLabel := b.labels[i.Symbol]
	if i.LibraryPath == "" && isLocalLabel {
		// Internal native runtime helper (e.g. joss_memory_*_raw, joss_owned_scope_*).
		if b.target.OS == "windows" {
			b.emitBytes(0x48, 0x83, 0xEC, 0x20) // sub rsp, 32
			if len(i.Args) >= 4 {
				b.emitLoadValToRAX(layout, i.Args[3])
				b.emitBytes(0x49, 0x89, 0xC1) // mov r9, rax
			}
			if len(i.Args) >= 3 {
				b.emitLoadValToR8(layout, i.Args[2])
			}
			if len(i.Args) >= 2 {
				b.emitLoadValToRDX(layout, i.Args[1])
			}
			if len(i.Args) >= 1 {
				b.emitLoadValToRCX(layout, i.Args[0])
			}
			b.emitCallLabel(i.Symbol)
			b.emitBytes(0x48, 0x83, 0xC4, 0x20) // add rsp, 32
		} else {
			if len(i.Args) >= 4 {
				b.emitLoadValToRCX(layout, i.Args[3])
			}
			if len(i.Args) >= 3 {
				b.emitLoadValToRDX(layout, i.Args[2])
			}
			if len(i.Args) >= 2 {
				b.emitLoadValToRAX(layout, i.Args[1])
				b.emitBytes(0x48, 0x89, 0xC6) // mov rsi, rax
			}
			if len(i.Args) >= 1 {
				b.emitLoadValToRAX(layout, i.Args[0])
				b.emitBytes(0x48, 0x89, 0xC7) // mov rdi, rax
			}
			b.emitCallLabel(i.Symbol)
		}
		b.invalidateRegCache()
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
			b.cachedRAXVal = i.Dest
		}
		return
	}
	if b.target.OS != "windows" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(i.LibraryPath)), ".dll") {
		b.emitBytes(0x31, 0xC0) // xor eax, eax
		b.invalidateRegCache()
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
		}
		return
	}
	if b.target.OS == "windows" {
		dll := normalizeWindowsDLL(i.LibraryPath)
		key := b.registerDynamicImport(dll, i.Symbol)

		stackArgs := 0
		if len(i.Args) > 4 {
			stackArgs = len(i.Args) - 4
		}
		allocBytes := uint32(32 + stackArgs*8)
		if allocBytes%16 != 0 {
			allocBytes += 8
		}
		b.emitBytes(0x48, 0x81, 0xEC) // sub rsp, imm32
		b.emitU32(allocBytes)

		for idx := len(i.Args) - 1; idx >= 4; idx-- {
			b.emitLoadValToRAX(layout, i.Args[idx])
			stackOff := uint32(32 + (idx-4)*8)
			b.emitBytes(0x48, 0x89, 0x84, 0x24) // mov [rsp + disp32], rax
			b.emitU32(stackOff)
		}
		if len(i.Args) >= 4 {
			b.emitLoadValToRAX(layout, i.Args[3])
			b.emitBytes(0x49, 0x89, 0xC1) // mov r9, rax
			if i.Args[3].Type().Kind == ir.TypeKindF64 {
				b.emitBytes(0x66, 0x49, 0x0F, 0x6E, 0xD9) // movq xmm3, r9
			}
		} else {
			b.emitBytes(0x45, 0x31, 0xC9) // xor r9d, r9d
		}
		if len(i.Args) >= 3 {
			b.emitLoadValToR8(layout, i.Args[2])
			if i.Args[2].Type().Kind == ir.TypeKindF64 {
				b.emitBytes(0x66, 0x49, 0x0F, 0x6E, 0xD0) // movq xmm2, r8
			}
		} else {
			b.emitBytes(0x45, 0x31, 0xC0) // xor r8d, r8d
		}
		if len(i.Args) >= 2 {
			b.emitLoadValToRDX(layout, i.Args[1])
			if i.Args[1].Type().Kind == ir.TypeKindF64 {
				b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xCA) // movq xmm1, rdx
			}
		} else {
			b.emitBytes(0x31, 0xD2) // xor edx, edx
		}
		if len(i.Args) >= 1 {
			b.emitLoadValToRCX(layout, i.Args[0])
			if i.Args[0].Type().Kind == ir.TypeKindF64 {
				b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xC1) // movq xmm0, rcx
			}
		} else {
			b.emitBytes(0x31, 0xC9) // xor ecx, ecx
		}

		b.emitBytes(0xFF, 0x15) // call qword ptr [rip + disp32]
		patchOff := b.text.Len()
		b.emitU32(0)
		b.relocs = append(b.relocs, machineReloc{
			kind:          relocDynamicIAT,
			patchOffset:   patchOff,
			dynamicIATKey: key,
		})

		b.emitBytes(0x48, 0x81, 0xC4) // add rsp, imm32
		b.emitU32(allocBytes)
	} else {
		// System V AMD64 classifies integer/pointer and floating-point
		// arguments independently. Overflow from either register bank is placed
		// on the stack in source order; RSP remains 16-byte aligned at call.
		type sysVArgLocation struct {
			value      ir.Value
			register   int
			stackIndex int
			isFloat    bool
		}
		locations := make([]sysVArgLocation, 0, len(i.Args))
		integerRegister, floatRegister, stackCount := 0, 0, 0
		for _, arg := range i.Args {
			isFloat := arg.Type().Kind == ir.TypeKindF64
			location := sysVArgLocation{value: arg, register: -1, stackIndex: -1, isFloat: isFloat}
			if isFloat && floatRegister < 8 {
				location.register = floatRegister
				floatRegister++
			} else if !isFloat && integerRegister < 6 {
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
			b.emitBytes(0x48, 0x81, 0xEC) // sub rsp, imm32
			b.emitU32(stackBytes)
			for _, location := range locations {
				if location.stackIndex < 0 {
					continue
				}
				b.emitLoadValToRAX(layout, location.value)
				b.emitBytes(0x48, 0x89, 0x84, 0x24) // mov [rsp + disp32], rax
				b.emitU32(uint32(location.stackIndex * 8))
			}
		}
		for _, location := range locations {
			if location.register < 0 {
				continue
			}
			b.emitLoadValToRAX(layout, location.value)
			if location.isFloat {
				// movq xmmN, rax
				b.emitBytes(0x66, 0x48, 0x0F, 0x6E, byte(0xC0+location.register*8))
				continue
			}
			switch location.register {
			case 0:
				b.emitBytes(0x48, 0x89, 0xC7) // rdi
			case 1:
				b.emitBytes(0x48, 0x89, 0xC6) // rsi
			case 2:
				b.emitBytes(0x48, 0x89, 0xC2) // rdx
			case 3:
				b.emitBytes(0x48, 0x89, 0xC1) // rcx
			case 4:
				b.emitBytes(0x49, 0x89, 0xC0) // r8
			case 5:
				b.emitBytes(0x49, 0x89, 0xC1) // r9
			}
		}
		// SysV variadic calls communicate the number of vector registers in AL;
		// setting it is harmless for fixed-signature callees.
		b.emitBytes(0xB8)
		b.emitU32(uint32(floatRegister))
		if _, ok := b.labels[i.Symbol]; ok {
			b.emitCallLabel(i.Symbol)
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
			b.emitBytes(0xFF, 0x15) // call qword ptr [rip + disp32]
			patchOff := uint32(b.text.Len())
			b.emitU32(0)
			b.elfRelocs = append(b.elfRelocs, ELFRelocPatch{
				TextOffset: patchOff,
				Symbol:     i.Symbol,
				IsARM64:    false,
			})
		} else if b.target.OS == "darwin" && i.Symbol != "" {
			lib := i.LibraryPath
			if lib == "" || lib == "c" || lib == "libc" {
				lib = "/usr/lib/libSystem.B.dylib"
			}
			key := b.registerDynamicImport(lib, i.Symbol)
			b.emitBytes(0xFF, 0x15) // call qword ptr [rip + dyld-bound pointer]
			patchOff := b.text.Len()
			b.emitU32(0)
			b.relocs = append(b.relocs, machineReloc{
				kind: relocDynamicIAT, patchOffset: patchOff, dynamicIATKey: key,
			})
		}
		if stackBytes > 0 {
			b.emitBytes(0x48, 0x81, 0xC4) // add rsp, imm32
			b.emitU32(stackBytes)
		}
	}

	b.invalidateRegCache()
	if i.Dest != nil {
		if i.RetType.Kind == ir.TypeKindF64 {
			b.emitBytes(0x66, 0x48, 0x0F, 0x7E, 0xC0) // movq rax, xmm0
		}
		b.emitStoreTempFromRAX(layout, i.Dest)
		b.cachedRAXVal = i.Dest
	}
}

func (b *MachineCodeBuilder) selectArrayGetHelper(t ir.Type) string {
	if t.Kind == ir.TypeKindString {
		return "joss_arr_get_str"
	}
	return "joss_arr_get_i64"
}

func (b *MachineCodeBuilder) emitTerminator(fn *ir.Function, layout *fnFrameLayout, term ir.Terminator) error {
	switch t := term.(type) {
	case *ir.ReturnTerminator:
		if t.Val != nil {
			b.emitLoadValToRAX(layout, t.Val)
		} else {
			b.emitBytes(0x31, 0xC0) // xor eax, eax
		}
		b.emitPopTryFrames(layout.inTryDepth, 0)
		b.emitRestoreCalleeRegs(layout)
		b.emitBytes(0x48, 0x89, 0xEC, 0x5D, 0xC3) // mov rsp, rbp; pop rbp; ret

	case *ir.JumpTerminator:
		b.emitPopTryFrames(layout.inTryDepth, layout.tryBlockDepth[t.Target])
		b.emitJmpLabel(fmt.Sprintf("%s_blk_%s", layout.fnLabel, t.Target.Label))

	case *ir.BranchTerminator:
		b.emitLoadValToRAX(layout, t.Cond)
		b.emitBytes(0x48, 0x85, 0xC0) // test rax, rax
		trueLabel := fmt.Sprintf("%s_blk_%s", layout.fnLabel, t.TrueBlock.Label)
		falseLabel := fmt.Sprintf("%s_blk_%s", layout.fnLabel, t.FalseBlock.Label)
		if trueDepth := layout.tryBlockDepth[t.TrueBlock]; trueDepth < layout.inTryDepth {
			fallthroughLabel := fmt.Sprintf(".try_branch_false_%d", b.nextInlineLabelID())
			b.emitJeLabel(fallthroughLabel)
			b.emitPopTryFrames(layout.inTryDepth, trueDepth)
			b.emitJmpLabel(trueLabel)
			b.defineLabel(fallthroughLabel)
		} else {
			b.emitJneLabel(trueLabel)
		}
		b.emitPopTryFrames(layout.inTryDepth, layout.tryBlockDepth[t.FalseBlock])
		b.emitJmpLabel(falseLabel)

	case *ir.UnreachableTerminator:
		// No-op at end of block after throw/return
	}
	return nil
}

func (b *MachineCodeBuilder) emitCallWithArgs(layout *fnFrameLayout, targetLabel string, args []ir.Value) {
	// Place arguments 4+ onto the outgoing stack area [rsp + 32 + (idx-4)*8]
	for idx := len(args) - 1; idx >= 4; idx-- {
		b.emitLoadValToRAX(layout, args[idx])
		stackOff := uint32(32 + (idx-4)*8)
		b.emitBytes(0x48, 0x89, 0x84, 0x24) // mov [rsp + disp32], rax
		b.emitU32(stackOff)
	}
	// Load first up to 4 arguments directly into target registers in reverse order.
	// Registers not covered by arguments are cleared to 0 so functions with optional
	// parameters or variadic signatures never read leftover garbage.
	if len(args) >= 4 {
		b.emitLoadValToRAX(layout, args[3])
		b.emitBytes(0x49, 0x89, 0xC1) // mov r9, rax
	} else {
		b.emitBytes(0x45, 0x31, 0xC9) // xor r9d, r9d
	}
	if len(args) >= 3 {
		b.emitLoadValToR8(layout, args[2])
	} else {
		b.emitBytes(0x45, 0x31, 0xC0) // xor r8d, r8d
	}
	if len(args) >= 2 {
		b.emitLoadValToRDX(layout, args[1])
	} else {
		b.emitBytes(0x31, 0xD2) // xor edx, edx
	}
	if len(args) >= 1 {
		b.emitLoadValToRCX(layout, args[0])
	} else {
		b.emitBytes(0x31, 0xC9) // xor ecx, ecx
	}
	b.emitBytes(0x41, 0xBA) // mov r10d, argument count (optional-argument-aware intrinsics)
	b.emitU32(uint32(len(args)))
	b.emitCallLabel(targetLabel)
}

func (b *MachineCodeBuilder) emitCallPreparedClosureNoArgs() {
	b.emitMovX64(11, 0)           // entry
	b.emitMovX64(0, 10)           // hidden environment
	b.emitBytes(0x45, 0x31, 0xD2) // xor r10d, r10d (argument count)
	b.emitBytes(0x41, 0xFF, 0xD3) // call r11
}

func (b *MachineCodeBuilder) emitCallIndirectWithArgs(layout *fnFrameLayout, calleeVal ir.Value, args []ir.Value) {
	// Resolve closure box / restore captured env before clobbering outgoing arg registers.
	// Save ready code pointer in r11 (preserved across emitLoadValTo* calls).
	b.emitLoadValToRCX(layout, calleeVal)
	b.emitCallLabel("joss_closure_prepare_call")
	b.emitBytes(0x49, 0x89, 0xC3) // mov r11, rax
	b.invalidateRegCache()
	// Place arguments 4+ onto the outgoing stack area [rsp + 32 + (idx-4)*8]
	for idx := len(args) - 1; idx >= 4; idx-- {
		b.emitLoadValToRAX(layout, args[idx])
		stackOff := uint32(32 + (idx-4)*8)
		b.emitBytes(0x48, 0x89, 0x84, 0x24) // mov [rsp + disp32], rax
		b.emitU32(stackOff)
	}
	// Load first up to 4 arguments directly into target registers
	if len(args) >= 4 {
		b.emitLoadValToRAX(layout, args[3])
		b.emitBytes(0x49, 0x89, 0xC1) // mov r9, rax
	} else {
		b.emitBytes(0x45, 0x31, 0xC9) // xor r9d, r9d
	}
	if len(args) >= 3 {
		b.emitLoadValToR8(layout, args[2])
	} else {
		b.emitBytes(0x45, 0x31, 0xC0) // xor r8d, r8d
	}
	if len(args) >= 2 {
		b.emitLoadValToRDX(layout, args[1])
	} else {
		b.emitBytes(0x31, 0xD2) // xor edx, edx
	}
	if len(args) >= 1 {
		b.emitLoadValToRCX(layout, args[0])
	} else {
		b.emitBytes(0x31, 0xC9) // xor ecx, ecx
	}
	b.emitMovX64(0, 10)     // hidden environment
	b.emitBytes(0x41, 0xBA) // mov r10d, argument count
	b.emitU32(uint32(len(args)))
	b.asmListing.WriteString("    call r11\n")
	b.emitBytes(0x41, 0xFF, 0xD3) // call r11
	b.invalidateRegCache()
}

func (b *MachineCodeBuilder) isSafeCacheVal(layout *fnFrameLayout, val ir.Value) bool {
	if val == nil || layout == nil {
		return false
	}
	if _, ok := val.(*ir.ParamValue); ok {
		return true
	}
	if tv, ok := val.(*ir.TempValue); ok {
		off := layout.tempOffsets[tv.ID]
		return !layout.aliasedOffsets[off]
	}
	return false
}

func (b *MachineCodeBuilder) emitMovX64(dst, src int) {
	if dst == src {
		return
	}
	rex := byte(0x48)
	if dst >= 8 {
		rex |= 0x01
	}
	if src >= 8 {
		rex |= 0x04
	}
	b.emitBytes(rex, 0x89, 0xC0|byte((src&7)<<3)|byte(dst&7))
}

func (b *MachineCodeBuilder) emitSaveCalleeRegs(layout *fnFrameLayout) {
	if layout == nil {
		return
	}
	for _, r := range layout.savedCalleeRegs {
		off := layout.calleeSaveOffsets[r]
		rex := byte(0x48)
		if r >= 8 {
			rex |= 0x04
		}
		b.emitBytes(rex, 0x89, 0x85|byte((r&7)<<3))
		b.emitU32(uint32(off))
	}
}

func (b *MachineCodeBuilder) emitRestoreCalleeRegs(layout *fnFrameLayout) {
	if layout == nil {
		return
	}
	for i := len(layout.savedCalleeRegs) - 1; i >= 0; i-- {
		r := layout.savedCalleeRegs[i]
		off := layout.calleeSaveOffsets[r]
		rex := byte(0x48)
		if r >= 8 {
			rex |= 0x04
		}
		b.emitBytes(rex, 0x8B, 0x85|byte((r&7)<<3))
		b.emitU32(uint32(off))
	}
}

func (b *MachineCodeBuilder) emitStoreTempFromRAX(layout *fnFrameLayout, dest *ir.TempValue) {
	if dest == nil {
		return
	}
	if reg, ok := layout.regAlloc.AssignedReg(dest.ID); ok {
		b.emitMovX64(reg, 0)
		return
	}
	b.emitStoreRAXToRBP(layout.tempOffsets[dest.ID])
}

func (b *MachineCodeBuilder) emitLoadValToRAX(layout *fnFrameLayout, val ir.Value) {
	if b.cachedRAXVal != nil && b.cachedRAXVal == val && b.isSafeCacheVal(layout, val) {
		return
	}
	defer func() {
		if b.isSafeCacheVal(layout, val) {
			b.cachedRAXVal = val
		}
	}()
	switch v := val.(type) {
	case *ir.TempValue:
		if reg, ok := layout.regAlloc.AssignedReg(v.ID); ok {
			b.emitMovX64(0, reg)
		} else {
			b.emitLoadRAXFromRBP(layout.tempOffsets[v.ID])
		}
	case *ir.ParamValue:
		b.emitLoadRAXFromRBP(layout.paramOffsets[cleanName(v.Name)])
	case *ir.ConstInt:
		if v.Val == 0 {
			b.emitBytes(0x31, 0xC0) // xor eax, eax
		} else if v.Val > 0 && v.Val <= 0x7FFFFFFF {
			b.emitBytes(0xB8) // mov eax, imm32
			b.emitU32(uint32(v.Val))
		} else if v.Val >= -0x80000000 && v.Val < 0 {
			b.emitBytes(0x48, 0xC7, 0xC0) // mov rax, sign-extended imm32
			b.emitU32(uint32(v.Val))
		} else {
			b.emitBytes(0x48, 0xB8) // movabs rax, imm64
			b.emitU64(uint64(v.Val))
		}
	case *ir.ConstFloat:
		bits := math.Float64bits(v.Val)
		if bits == 0 {
			b.emitBytes(0x31, 0xC0) // xor eax, eax
		} else {
			b.emitBytes(0x48, 0xB8) // movabs rax, imm64
			b.emitU64(bits)
		}
	case *ir.ConstBool:
		if v.Val {
			b.emitBytes(0xB8, 0x01, 0x00, 0x00, 0x00) // mov eax, 1
		} else {
			b.emitBytes(0x31, 0xC0) // xor eax, eax
		}
	case *ir.ConstString:
		b.emitLeaRAXString(v.Val)
	case *ir.ConstFnPtr:
		target := v.FnName
		if b.prog != nil && b.prog.Functions[strings.TrimPrefix(target, "fn_")] == nil && !isNativeBuiltinHelper(strings.TrimPrefix(target, "fn_")) && strings.HasPrefix(strings.TrimPrefix(target, "fn_"), "__joss_http_dispatch") {
			b.emitBytes(0x31, 0xC0)
			break
		}
		if !strings.HasPrefix(target, "fn_") {
			target = "fn_" + target
		}
		b.emitLeaRAXLabel(target)
	case *ir.ConstNull:
		b.emitBytes(0x31, 0xC0) // xor eax, eax
	default:
		b.emitBytes(0x31, 0xC0)
	}
}

func (b *MachineCodeBuilder) emitLoadValToRCX(layout *fnFrameLayout, val ir.Value) {
	if b.cachedRCXVal != nil && b.cachedRCXVal == val && b.isSafeCacheVal(layout, val) {
		return
	}
	defer func() {
		if b.isSafeCacheVal(layout, val) {
			b.cachedRCXVal = val
		}
	}()
	switch v := val.(type) {
	case *ir.TempValue:
		if reg, ok := layout.regAlloc.AssignedReg(v.ID); ok {
			b.emitMovX64(1, reg)
		} else {
			b.emitLoadRCXFromRBP(layout.tempOffsets[v.ID])
		}
	case *ir.ParamValue:
		b.emitLoadRCXFromRBP(layout.paramOffsets[cleanName(v.Name)])
	case *ir.ConstInt:
		if v.Val == 0 {
			b.emitBytes(0x31, 0xC9) // xor ecx, ecx
		} else if v.Val > 0 && v.Val <= 0x7FFFFFFF {
			b.emitBytes(0xB9) // mov ecx, imm32
			b.emitU32(uint32(v.Val))
		} else if v.Val >= -0x80000000 && v.Val < 0 {
			b.emitBytes(0x48, 0xC7, 0xC1) // mov rcx, sign-extended imm32
			b.emitU32(uint32(v.Val))
		} else {
			b.emitBytes(0x48, 0xB9) // movabs rcx, imm64
			b.emitU64(uint64(v.Val))
		}
	case *ir.ConstFloat:
		bits := math.Float64bits(v.Val)
		if bits == 0 {
			b.emitBytes(0x31, 0xC9) // xor ecx, ecx
		} else {
			b.emitBytes(0x48, 0xB9) // movabs rcx, imm64
			b.emitU64(bits)
		}
	case *ir.ConstBool:
		if v.Val {
			b.emitBytes(0xB9, 0x01, 0x00, 0x00, 0x00) // mov ecx, 1
		} else {
			b.emitBytes(0x31, 0xC9) // xor ecx, ecx
		}
	case *ir.ConstString:
		b.emitLeaRCXString(v.Val)
	case *ir.ConstFnPtr:
		target := v.FnName
		if !strings.HasPrefix(target, "fn_") {
			target = "fn_" + target
		}
		b.emitLeaRCXLabel(target)
	case *ir.ConstNull:
		b.emitBytes(0x31, 0xC9) // xor ecx, ecx
	default:
		b.emitBytes(0x31, 0xC9)
	}
}

func (b *MachineCodeBuilder) emitLoadValToRDX(layout *fnFrameLayout, val ir.Value) {
	switch v := val.(type) {
	case *ir.TempValue:
		if reg, ok := layout.regAlloc.AssignedReg(v.ID); ok {
			b.emitMovX64(2, reg)
		} else {
			b.emitLoadRDXFromRBP(layout.tempOffsets[v.ID])
		}
	case *ir.ParamValue:
		b.emitLoadRDXFromRBP(layout.paramOffsets[cleanName(v.Name)])
	case *ir.ConstInt:
		if v.Val == 0 {
			b.emitBytes(0x31, 0xD2) // xor edx, edx
		} else if v.Val > 0 && v.Val <= 0x7FFFFFFF {
			b.emitBytes(0xBA) // mov edx, imm32
			b.emitU32(uint32(v.Val))
		} else if v.Val >= -0x80000000 && v.Val < 0 {
			b.emitBytes(0x48, 0xC7, 0xC2) // mov rdx, sign-extended imm32
			b.emitU32(uint32(v.Val))
		} else {
			b.emitBytes(0x48, 0xBA) // movabs rdx, imm64
			b.emitU64(uint64(v.Val))
		}
	case *ir.ConstFloat:
		bits := math.Float64bits(v.Val)
		if bits == 0 {
			b.emitBytes(0x31, 0xD2) // xor edx, edx
		} else {
			b.emitBytes(0x48, 0xBA) // movabs rdx, imm64
			b.emitU64(bits)
		}
	case *ir.ConstBool:
		if v.Val {
			b.emitBytes(0xBA, 0x01, 0x00, 0x00, 0x00) // mov edx, 1
		} else {
			b.emitBytes(0x31, 0xD2) // xor edx, edx
		}
	case *ir.ConstString:
		b.emitLeaRDXString(v.Val)
	case *ir.ConstFnPtr:
		target := v.FnName
		if !strings.HasPrefix(target, "fn_") {
			target = "fn_" + target
		}
		b.emitLeaRDXLabel(target)
	case *ir.ConstNull:
		b.emitBytes(0x31, 0xD2) // xor edx, edx
	default:
		b.emitBytes(0x31, 0xD2)
	}
}

func (b *MachineCodeBuilder) emitLoadValToR8(layout *fnFrameLayout, val ir.Value) {
	switch v := val.(type) {
	case *ir.TempValue:
		if reg, ok := layout.regAlloc.AssignedReg(v.ID); ok {
			b.emitMovX64(8, reg)
		} else {
			b.emitLoadR8FromRBP(layout.tempOffsets[v.ID])
		}
	case *ir.ParamValue:
		b.emitLoadR8FromRBP(layout.paramOffsets[cleanName(v.Name)])
	case *ir.ConstInt:
		if v.Val == 0 {
			b.emitBytes(0x4D, 0x31, 0xC0) // xor r8, r8
		} else if v.Val > 0 && v.Val <= 0x7FFFFFFF {
			b.emitBytes(0x41, 0xB8) // mov r8d, imm32
			b.emitU32(uint32(v.Val))
		} else if v.Val >= -0x80000000 && v.Val < 0 {
			b.emitBytes(0x49, 0xC7, 0xC0) // mov r8, sign-extended imm32
			b.emitU32(uint32(v.Val))
		} else {
			b.emitBytes(0x49, 0xB8) // movabs r8, imm64
			b.emitU64(uint64(v.Val))
		}
	case *ir.ConstFloat:
		bits := math.Float64bits(v.Val)
		if bits == 0 {
			b.emitBytes(0x4D, 0x31, 0xC0) // xor r8, r8
		} else {
			b.emitBytes(0x49, 0xB8) // movabs r8, imm64
			b.emitU64(bits)
		}
	case *ir.ConstBool:
		if v.Val {
			b.emitBytes(0x41, 0xB8, 0x01, 0x00, 0x00, 0x00) // mov r8d, 1
		} else {
			b.emitBytes(0x4D, 0x31, 0xC0) // xor r8, r8
		}
	case *ir.ConstString:
		b.emitLeaR8String(v.Val)
	case *ir.ConstFnPtr:
		target := v.FnName
		if !strings.HasPrefix(target, "fn_") {
			target = "fn_" + target
		}
		b.emitLeaR8Label(target)
	case *ir.ConstNull:
		b.emitBytes(0x4D, 0x31, 0xC0) // xor r8, r8
	default:
		b.emitBytes(0x4D, 0x31, 0xC0)
	}
}

func (b *MachineCodeBuilder) emitLoadRAXFromRBP(disp int32) {
	b.cachedRAXVal = nil
	b.asmListing.WriteString(fmt.Sprintf("    mov rax, [rbp%+d]\n", disp))
	if disp >= -128 && disp <= 127 {
		b.emitBytes(0x48, 0x8B, 0x45, byte(disp))
	} else {
		b.emitBytes(0x48, 0x8B, 0x85)
		b.emitU32(uint32(disp))
	}
}

func (b *MachineCodeBuilder) emitLoadRCXFromRBP(disp int32) {
	b.cachedRCXVal = nil
	b.asmListing.WriteString(fmt.Sprintf("    mov rcx, [rbp%+d]\n", disp))
	if disp >= -128 && disp <= 127 {
		b.emitBytes(0x48, 0x8B, 0x4D, byte(disp))
	} else {
		b.emitBytes(0x48, 0x8B, 0x8D)
		b.emitU32(uint32(disp))
	}
}

func (b *MachineCodeBuilder) emitLoadRDXFromRBP(disp int32) {
	b.asmListing.WriteString(fmt.Sprintf("    mov rdx, [rbp%+d]\n", disp))
	if disp >= -128 && disp <= 127 {
		b.emitBytes(0x48, 0x8B, 0x55, byte(disp))
	} else {
		b.emitBytes(0x48, 0x8B, 0x95)
		b.emitU32(uint32(disp))
	}
}

func (b *MachineCodeBuilder) emitLoadR8FromRBP(disp int32) {
	b.asmListing.WriteString(fmt.Sprintf("    mov r8, [rbp%+d]\n", disp))
	if disp >= -128 && disp <= 127 {
		b.emitBytes(0x4C, 0x8B, 0x45, byte(disp))
	} else {
		b.emitBytes(0x4C, 0x8B, 0x85)
		b.emitU32(uint32(disp))
	}
}

func (b *MachineCodeBuilder) emitStoreRAXToRBP(disp int32) {
	b.cachedRAXVal = nil
	b.cachedRCXVal = nil
	b.asmListing.WriteString(fmt.Sprintf("    mov [rbp%+d], rax\n", disp))
	if disp >= -128 && disp <= 127 {
		b.emitBytes(0x48, 0x89, 0x45, byte(disp))
	} else {
		b.emitBytes(0x48, 0x89, 0x85)
		b.emitU32(uint32(disp))
	}
}

func (b *MachineCodeBuilder) emitStoreRCXToRBP(disp int32) {
	b.cachedRAXVal = nil
	b.cachedRCXVal = nil
	b.asmListing.WriteString(fmt.Sprintf("    mov [rbp%+d], rcx\n", disp))
	if disp >= -128 && disp <= 127 {
		b.emitBytes(0x48, 0x89, 0x4D, byte(disp))
	} else {
		b.emitBytes(0x48, 0x89, 0x8D)
		b.emitU32(uint32(disp))
	}
}

func (b *MachineCodeBuilder) emitStoreRDXToRBP(disp int32) {
	b.cachedRAXVal = nil
	b.cachedRCXVal = nil
	b.asmListing.WriteString(fmt.Sprintf("    mov [rbp%+d], rdx\n", disp))
	if disp >= -128 && disp <= 127 {
		b.emitBytes(0x48, 0x89, 0x55, byte(disp))
	} else {
		b.emitBytes(0x48, 0x89, 0x95)
		b.emitU32(uint32(disp))
	}
}

func (b *MachineCodeBuilder) emitStoreR8ToRBP(disp int32) {
	b.cachedRAXVal = nil
	b.cachedRCXVal = nil
	b.asmListing.WriteString(fmt.Sprintf("    mov [rbp%+d], r8\n", disp))
	if disp >= -128 && disp <= 127 {
		b.emitBytes(0x4C, 0x89, 0x45, byte(disp))
	} else {
		b.emitBytes(0x4C, 0x89, 0x85)
		b.emitU32(uint32(disp))
	}
}

func (b *MachineCodeBuilder) emitStoreR9ToRBP(disp int32) {
	b.cachedRAXVal = nil
	b.cachedRCXVal = nil
	b.asmListing.WriteString(fmt.Sprintf("    mov [rbp%+d], r9\n", disp))
	if disp >= -128 && disp <= 127 {
		b.emitBytes(0x4C, 0x89, 0x4D, byte(disp))
	} else {
		b.emitBytes(0x4C, 0x89, 0x8D)
		b.emitU32(uint32(disp))
	}
}

func getFloatStackDisp(layout *fnFrameLayout, val ir.Value) (int32, bool) {
	switch v := val.(type) {
	case *ir.TempValue:
		if v.Type().Kind == ir.TypeKindF64 {
			off, ok := layout.tempOffsets[v.ID]
			return off, ok
		}
	case *ir.ParamValue:
		if v.Type().Kind == ir.TypeKindF64 {
			off, ok := layout.paramOffsets[cleanName(v.Name)]
			return off, ok
		}
	}
	return 0, false
}

func (b *MachineCodeBuilder) emitStoreXMM0ToRBP(disp int32) {
	b.asmListing.WriteString(fmt.Sprintf("    movsd [rbp%+d], xmm0\n", disp))
	b.emitBytes(0xF2, 0x0F, 0x11, 0x85)
	b.emitU32(uint32(disp))
}

func (b *MachineCodeBuilder) emitLoadValToXMM0(layout *fnFrameLayout, val ir.Value) {
	if b.cachedXMM0Val != nil && b.cachedXMM0Val == val {
		return
	}
	defer func() {
		b.cachedXMM0Val = val
	}()
	switch v := val.(type) {
	case *ir.ConstFloat:
		bits := math.Float64bits(v.Val)
		if bits == 0 {
			b.asmListing.WriteString("    xorpd xmm0, xmm0\n")
			b.emitBytes(0x66, 0x0F, 0x57, 0xC0) // xorpd xmm0, xmm0
		} else {
			b.emitBytes(0x48, 0xB8) // movabs rax, bits
			b.emitU64(bits)
			b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xC0) // movq xmm0, rax
		}
	case *ir.ConstInt:
		b.emitLoadValToRAX(layout, val)
		b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC0) // cvtsi2sd xmm0, rax
	case *ir.TempValue:
		off := layout.tempOffsets[v.ID]
		if v.Type().Kind == ir.TypeKindF64 {
			b.asmListing.WriteString(fmt.Sprintf("    movsd xmm0, [rbp%+d]\n", off))
			b.emitBytes(0xF2, 0x0F, 0x10, 0x85)
			b.emitU32(uint32(off))
		} else {
			b.emitLoadRAXFromRBP(off)
			b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC0) // cvtsi2sd xmm0, rax
		}
	case *ir.ParamValue:
		off := layout.paramOffsets[cleanName(v.Name)]
		if v.Type().Kind == ir.TypeKindF64 {
			b.asmListing.WriteString(fmt.Sprintf("    movsd xmm0, [rbp%+d]\n", off))
			b.emitBytes(0xF2, 0x0F, 0x10, 0x85)
			b.emitU32(uint32(off))
		} else {
			b.emitLoadRAXFromRBP(off)
			b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC0) // cvtsi2sd xmm0, rax
		}
	default:
		b.emitLoadValToRAX(layout, val)
		b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xC0) // movq xmm0, rax
	}
}

func (b *MachineCodeBuilder) emitLoadValToXMM1(layout *fnFrameLayout, val ir.Value) {
	switch v := val.(type) {
	case *ir.ConstFloat:
		bits := math.Float64bits(v.Val)
		if bits == 0 {
			b.asmListing.WriteString("    xorpd xmm1, xmm1\n")
			b.emitBytes(0x66, 0x0F, 0x57, 0xC9) // xorpd xmm1, xmm1
		} else {
			b.emitBytes(0x48, 0xB9) // movabs rcx, bits
			b.emitU64(bits)
			b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xC9) // movq xmm1, rcx
		}
	case *ir.ConstInt:
		b.emitLoadValToRCX(layout, val)
		b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC9) // cvtsi2sd xmm1, rcx
	case *ir.TempValue:
		off := layout.tempOffsets[v.ID]
		if v.Type().Kind == ir.TypeKindF64 {
			b.asmListing.WriteString(fmt.Sprintf("    movsd xmm1, [rbp%+d]\n", off))
			b.emitBytes(0xF2, 0x0F, 0x10, 0x8D)
			b.emitU32(uint32(off))
		} else {
			b.emitLoadRCXFromRBP(off)
			b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC9) // cvtsi2sd xmm1, rcx
		}
	case *ir.ParamValue:
		off := layout.paramOffsets[cleanName(v.Name)]
		if v.Type().Kind == ir.TypeKindF64 {
			b.asmListing.WriteString(fmt.Sprintf("    movsd xmm1, [rbp%+d]\n", off))
			b.emitBytes(0xF2, 0x0F, 0x10, 0x8D)
			b.emitU32(uint32(off))
		} else {
			b.emitLoadRCXFromRBP(off)
			b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xC9) // cvtsi2sd xmm1, rcx
		}
	default:
		b.emitLoadValToRCX(layout, val)
		b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xC9) // movq xmm1, rcx
	}
}

func cleanName(name string) string {
	return strings.TrimPrefix(name, "$")
}

func (b *MachineCodeBuilder) emitToStringStub() {
	b.defineLabel("joss_to_string")
	b.defineLabel("fn_to_string")
	b.defineLabel("fn_strval")
	// Unbox or return string pointer only if 0x400000 <= rcx < (1 << 48)
	b.emitBytes(0x48, 0x81, 0xF9, 0x00, 0x00, 0x40, 0x00) // cmp rcx, 0x400000
	b.emitJlLabel(".tostr_not_ptr")
	b.emitBytes(0x49, 0x89, 0xCB)       // mov r11, rcx
	b.emitBytes(0x49, 0xC1, 0xEB, 0x30) // shr r11, 48
	b.emitJneLabel(".tostr_not_ptr")    // negative / non-canonical / float-bit value -> int conversion fallback
	// Check JossBoxedValue magic header (0x8192A3B4 << 32)
	b.emitBytes(0x4C, 0x8B, 0x11)                         // mov r10, [rcx]
	b.emitBytes(0x4D, 0x89, 0xD3)                         // mov r11, r10
	b.emitBytes(0x49, 0xC1, 0xEB, 0x20)                   // shr r11, 32
	b.emitBytes(0x41, 0x81, 0xFB, 0xB4, 0xA3, 0x92, 0x81) // cmp r11d, 0x8192A3B4
	b.emitJneLabel(".tostr_ret_str_ptr")
	// Unbox based on tag in r10d, payload in [rcx + 8]
	b.emitBytes(0x44, 0x89, 0xD0)       // mov eax, r10d
	b.emitBytes(0x83, 0xF8, 0x08)       // cmp eax, 8 (JOSS_TAG_BYTES)
	b.emitJeLabel(".tostr_ret_str_ptr") // preserve the length-bearing wrapper
	b.emitBytes(0x48, 0x8B, 0x49, 0x08) // mov rcx, [rcx + 8]
	if b.prog != nil && b.prog.Functions["__joss_decimal_format"] != nil {
		b.emitBytes(0x83, 0xF8, nativeDecimalTag) // cmp eax, decimal tag
		b.emitJeLabel("fn___joss_decimal_format")
	}
	b.emitBytes(0x83, 0xF8, 0x00) // cmp eax, 0 (JOSS_TAG_NULL)
	b.emitJeLabel(".tostr_boxed_null")
	b.emitBytes(0x83, 0xF8, 0x01) // cmp eax, 1 (JOSS_TAG_INT)
	b.emitJeLabel(".tostr_not_ptr")
	b.emitBytes(0x83, 0xF8, 0x02) // cmp eax, 2 (JOSS_TAG_FLOAT)
	b.emitJeLabel("joss_f64_to_string")
	b.emitBytes(0x83, 0xF8, 0x03) // cmp eax, 3 (JOSS_TAG_BOOL)
	b.emitJeLabel(".tostr_boxed_bool")
	b.emitBytes(0x83, 0xF8, 0x04) // cmp eax, 4 (JOSS_TAG_STRING)
	b.emitJeLabel(".tostr_boxed_str")
	b.emitJmpLabel(".tostr_not_ptr")
	b.defineLabel(".tostr_boxed_null")
	b.emitLeaRAXString("")
	b.emitBytes(0xC3) // ret
	b.defineLabel(".tostr_boxed_bool")
	b.defineLabel("joss_bool_to_str")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".tostr_bool_false")
	b.emitLeaRAXString("true")
	b.emitBytes(0xC3) // ret
	b.defineLabel(".tostr_bool_false")
	b.emitLeaRAXString("false")
	b.emitBytes(0xC3) // ret
	b.defineLabel(".tostr_boxed_str")
	b.emitBytes(0x48, 0x85, 0xC9) // test rcx, rcx
	b.emitJeLabel(".tostr_boxed_null")
	b.defineLabel(".tostr_ret_str_ptr")
	b.emitBytes(0x48, 0x89, 0xC8, 0xC3) // mov rax, rcx; ret
	b.defineLabel("joss_i64_to_str")
	b.defineLabel("fn_joss_i64_to_str")
	b.defineLabel(".tostr_not_ptr")
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)       // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x57, 0x56)             // push rbx; push rdi; push rsi
	b.emitBytes(0x48, 0x83, 0xEC, 0x38)       // sub rsp, 56
	b.emitBytes(0x48, 0x89, 0xCB)             // mov rbx, rcx (val)
	b.emitBytes(0xB9, 0x20, 0x00, 0x00, 0x00) // mov ecx, 32
	b.emitCallLabel("__joss_os_alloc")
	b.emitBytes(0x48, 0x89, 0xC7) // mov rdi, rax (outBuf)
	b.emitBytes(0x48, 0x89, 0xC6) // mov rsi, rax (origBuf)
	// Check if val == 0
	b.emitBytes(0x48, 0x85, 0xDB) // test rbx, rbx
	b.emitJneLabel(".tostr_nonzero")
	b.emitBytes(0xC6, 0x07, 0x30)       // mov byte ptr [rdi], '0'
	b.emitBytes(0xC6, 0x47, 0x01, 0x00) // mov byte ptr [rdi+1], 0
	b.emitBytes(0x48, 0x89, 0xF0)       // mov rax, rsi
	b.emitJmpLabel(".tostr_exit")
	b.defineLabel(".tostr_nonzero")
	// If rbx < 0: write '-', neg rbx
	b.emitBytes(0x48, 0x85, 0xDB) // test rbx, rbx
	b.emitJnsLabel(".tostr_pos")
	b.emitBytes(0xC6, 0x07, 0x2D) // mov byte ptr [rdi], '-'
	b.emitBytes(0x48, 0xFF, 0xC7) // inc rdi
	b.emitBytes(0x48, 0xF7, 0xDB) // neg rbx
	b.defineLabel(".tostr_pos")
	// Write reversed digits below saved [rbp-8..-24] (rbx/rdi/rsi) and above rsp=[rbp-80]
	b.emitBytes(0x4C, 0x8D, 0x4D, 0xE0) // lea r9, [rbp - 32]
	b.emitBytes(0x48, 0x89, 0xD8)       // mov rax, rbx
	b.defineLabel(".tostr_digits")
	b.emitBytes(0x31, 0xD2)                               // xor edx, edx
	b.emitBytes(0x49, 0xC7, 0xC3, 0x0A, 0x00, 0x00, 0x00) // mov r11, 10
	b.emitBytes(0x49, 0xF7, 0xF3)                         // div r11
	b.emitBytes(0x80, 0xC2, 0x30)                         // add dl, '0'
	b.emitBytes(0x49, 0xFF, 0xC9)                         // dec r9
	b.emitBytes(0x41, 0x88, 0x11)                         // mov [r9], dl
	b.emitBytes(0x48, 0x85, 0xC0)                         // test rax, rax
	b.emitJneLabel(".tostr_digits")
	// Copy digits from r9 to rdi
	b.emitBytes(0x4C, 0x8D, 0x45, 0xE0) // lea r8, [rbp - 32]
	b.defineLabel(".tostr_copy")
	b.emitBytes(0x4D, 0x39, 0xC1) // cmp r9, r8
	b.emitJgeLabel(".tostr_copy_done")
	b.emitBytes(0x41, 0x8A, 0x11) // mov dl, [r9]
	b.emitBytes(0x88, 0x17)       // mov [rdi], dl
	b.emitBytes(0x49, 0xFF, 0xC1) // inc r9
	b.emitBytes(0x48, 0xFF, 0xC7) // inc rdi
	b.emitJmpLabel(".tostr_copy")
	b.defineLabel(".tostr_copy_done")
	b.emitBytes(0xC6, 0x07, 0x00) // mov byte ptr [rdi], 0
	b.emitBytes(0x48, 0x89, 0xF0) // mov rax, rsi (origBuf)
	b.defineLabel(".tostr_exit")
	b.emitBytes(0x48, 0x83, 0xC4, 0x38)       // add rsp, 56
	b.emitBytes(0x5E, 0x5F, 0x5B, 0x5D, 0xC3) // pop rsi; pop rdi; pop rbx; pop rbp; ret
}

func (b *MachineCodeBuilder) emitF64ToStringStub() {
	b.defineLabel("joss_f64_to_string")
	// rcx = float bits
	b.emitBytes(0x55, 0x48, 0x89, 0xE5)       // push rbp; mov rbp, rsp
	b.emitBytes(0x53, 0x57, 0x56)             // push rbx; push rdi; push rsi
	b.emitBytes(0x48, 0x83, 0xEC, 0x38)       // sub rsp, 56
	b.emitBytes(0x48, 0x89, 0x4D, 0xE0)       // mov [rbp - 32], rcx (save float bits)
	b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xC1) // movq xmm0, rcx (val)
	b.emitBytes(0xF2, 0x48, 0x0F, 0x2C, 0xD8) // cvttsd2si rbx, xmm0 (int part)
	b.emitBytes(0x48, 0x89, 0xD9)             // mov rcx, rbx
	b.emitCallLabel("joss_i64_to_str")        // rax = buffer with int part
	b.emitBytes(0x48, 0x89, 0xC6)             // mov rsi, rax (origBuf)
	b.emitBytes(0x48, 0x89, 0xC7)             // mov rdi, rax

	// Find end of int part (null byte)
	b.defineLabel(".f64_find_null")
	b.emitBytes(0x80, 0x3F, 0x00) // cmp byte ptr [rdi], 0
	b.emitJeLabel(".f64_found_null")
	b.emitBytes(0x48, 0xFF, 0xC7) // inc rdi
	b.emitJmpLabel(".f64_find_null")
	b.defineLabel(".f64_found_null")

	// Append '.'
	b.emitBytes(0xC6, 0x07, 0x2E) // mov byte ptr [rdi], '.'
	b.emitBytes(0x48, 0xFF, 0xC7) // inc rdi

	// Restore original float to xmm0
	b.emitBytes(0x48, 0x8B, 0x4D, 0xE0)       // mov rcx, [rbp - 32]
	b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xC1) // movq xmm0, rcx
	// Compute fraction = (val - int(val)) * 10000.0
	b.emitBytes(0xF2, 0x48, 0x0F, 0x2A, 0xCB) // cvtsi2sd xmm1, rbx
	b.emitBytes(0xF2, 0x0F, 0x5C, 0xC1)       // subsd xmm0, xmm1
	// Absolute value of fraction
	b.emitBytes(0x66, 0x0F, 0x57, 0xDB) // xorpd xmm3, xmm3
	b.emitBytes(0x66, 0x0F, 0x2F, 0xC3) // comisd xmm0, xmm3
	b.emitJaeLabel(".f64_frac_pos")
	b.emitBytes(0xF2, 0x0F, 0x5C, 0xD8) // subsd xmm3, xmm0
	b.emitBytes(0x66, 0x0F, 0x28, 0xC3) // movapd xmm0, xmm3
	b.defineLabel(".f64_frac_pos")

	// 10000.0 in IEEE-754: 0x40C3880000000000
	b.emitBytes(0x48, 0xB8) // mov rax, 10000.0 (double)
	b.emitU64(0x40C3880000000000)
	b.emitBytes(0x66, 0x48, 0x0F, 0x6E, 0xD0) // movq xmm2, rax
	b.emitBytes(0xF2, 0x0F, 0x59, 0xC2)       // mulsd xmm0, xmm2
	b.emitBytes(0xF2, 0x48, 0x0F, 0x2C, 0xC0) // cvttsd2si rax, xmm0 (rax = 4-digit int)

	// Write 4 digits
	b.emitBytes(0x49, 0xC7, 0xC0, 0x0A, 0x00, 0x00, 0x00) // mov r8, 10
	b.emitBytes(0x4C, 0x8D, 0x4F, 0x04)                   // lea r9, [rdi + 4]
	b.emitBytes(0x41, 0xC6, 0x01, 0x00)                   // mov byte ptr [r9], 0 (null terminator)
	b.emitBytes(0x49, 0xFF, 0xC9)                         // dec r9
	b.emitBytes(0xB9, 0x04, 0x00, 0x00, 0x00)             // mov ecx, 4

	b.defineLabel(".f64_frac_loop")
	b.emitBytes(0x31, 0xD2)       // xor edx, edx
	b.emitBytes(0x49, 0xF7, 0xF0) // div r8
	b.emitBytes(0x80, 0xC2, 0x30) // add dl, '0'
	b.emitBytes(0x41, 0x88, 0x11) // mov [r9], dl
	b.emitBytes(0x49, 0xFF, 0xC9) // dec r9
	b.emitBytes(0xFF, 0xC9)       // dec ecx
	b.emitJneLabel(".f64_frac_loop")

	b.emitBytes(0x48, 0x89, 0xF0)             // mov rax, rsi (origBuf)
	b.emitBytes(0x48, 0x83, 0xC4, 0x38)       // add rsp, 56
	b.emitBytes(0x5E, 0x5F, 0x5B, 0x5D, 0xC3) // pop rsi; pop rdi; pop rbx; pop rbp; ret
}
