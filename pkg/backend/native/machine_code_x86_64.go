package native

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strings"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
	leaf "github.com/jossecurity/joss/std/compiler/native"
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
	dataOffPageBytes, dataOffGCLastPauseNS, dataOffGCTotalPauseNS, dataOffGCMaxPauseNS,
	dataOffGCRecentAlloc, dataOffGCRecentMutator, dataOffGCSystemHeadroom,
}

// MachineCodeBuilder compiles a verified *ir.Program directly into native x86_64 machine code
// and links it into a standalone PE32+ (Windows) or ELF64 (Linux) executable without invoking
// any external compiler, assembler, or linker (no Go, no GCC, no Clang, no MSVC).
type MachineCodeBuilder struct {
	nativeImage
	target             Target
	guiMode            bool
	isJITMode          bool
	usesExtendedStdlib bool
	usesAsync          bool
	sharesRequestArena bool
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
		target:      target,
		guiMode:     guiMode,
		nativeImage: newNativeImage(),
	}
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
		elfBytes, err := emitELF64DynamicExecutable(elfLayout, textBytes, rodataBytes, dataFixedSize, elfImports, b.elfRelocs, b.target.Arch)
		if err != nil {
			return nil, "", err
		}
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
	var err error
	prog, err = linkImageLibraries(prog, b.target)
	if err != nil {
		return err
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
	if b.usesAsync || b.programUsesAny("joss_native_worker_capacity") {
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

	if b.usesExtendedStdlib || b.hasRelocTarget("fn_time", "fn_microtime", "fn_sleep", "fn_usleep") {
		b.emitNativeTime()
	}
	// The Joss clock can introduce conversion calls even in a time-only program.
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

	b.emitExtendedRuntimeAndExceptions()
	for _, lib := range []linuxLazyLibrary{linuxSQLite, linuxLibCrypto} {
		if b.hasRelocTarget(lib.resolver) {
			b.emitLinuxLibraryResolver(lib)
		}
	}
	if b.hasRelocTarget("fn___joss_local_utc_offset") {
		b.emitNativeLocalUTCOffset()
	}
	if b.hasRelocTarget("fn___joss_timezone_data") {
		b.emitNativeTimezoneData()
	}

	if b.needsSocketRuntime() {
		b.emitNativeServer()
	}
	if b.usesExtendedStdlib {
		b.emitNativeIntrinsics()
	}
	if b.needsSocketRuntime() {
		if err := ir.EmitSocketLifecycle(prog, b.hasRelocTarget, b.defineLabel, b.emitIRFunction); err != nil {
			return err
		}
	}
	return b.emitManagedOwners(b.target, b.defineLabel, b.emitIRFunction, func() error {
		// Verified Joss owners can also introduce checked pointer operations.
		if b.usesAsync || b.usesExtendedStdlib || b.hasRelocTarget("joss_panic", "__joss_rt_throw", "fn_cancel", "fn_check_cancellation") {
			b.emitPanicHelpers()
		}
		return b.registers.err
	})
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
	ret, err := j.Block.WithEntry(func(entry uintptr) (uintptr, error) { return callNativeEntry(entry, j.inheritProcessEnv) })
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
	if usesLinkedProcessCancellation(b.target, prog) {
		return nil, fmt.Errorf("JOSS-NATIVE-001: cancellable Unix process waits require a linked native executable")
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

	textRVA := uint32(0)
	rodataRVA, dataRVA, totalSize, err := jitImageLayout(len(textBytes), len(rodataBytes), int(iatSlotCount), len(b.dynamicImports))
	if err != nil {
		return nil, err
	}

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
	if err := block.FinalizeImage(len(textBytes), int(dataRVA)); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("jit finalize code failed: %w", err)
	}

	lastSizeAddr := block.Addr + uintptr(dataRVA+dataOffLastFileSize)
	jit.SetLastFileSizeAddress(lastSizeAddr)

	return &JITExecutable{
		Block:             block,
		DataArea:          fullImage[dataRVA:],
		inheritProcessEnv: b.usesProcessEnvironment(),
	}, nil
}

// isSupportedHostService reports host-service calls with a concrete AOT implementation.
func isSupportedHostService(target Target, className, methodName string) bool {
	if className != "Socket" {
		return false
	}
	switch methodName {
	case "tcp", "tls":
		if target.Arch == "amd64" {
			return target.OS == "windows" || target.OS == "linux" || target.OS == "darwin"
		}
		return target.Arch == "arm64" && (target.OS == "windows" || target.OS == "linux" || target.OS == "darwin" || target.OS == "android")
	case "listen", "accept", "close":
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
	case "json_encode", "json_decode",
		"rawurlencode", "rawurldecode", "sha256_base64", "sha1_base64",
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

// isExtendedStdlibCallee reports functions/methods emitted by native intrinsics and server modules.
func isExtendedStdlibCallee(name string) bool {
	switch name {
	case "view", "__joss_get_embedded_asset",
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
					if i.CollectionBuiltin() == nil {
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
							(i.BuiltinID == "rawurlencode" && hasProgramFunction(b.prog, "__joss_builtin_rawurlencode")) ||
							(i.BuiltinID == "rawurldecode" && hasProgramFunction(b.prog, "__joss_builtin_rawurldecode")) ||
							(i.BuiltinID == "sha1_base64" && hasProgramFunction(b.prog, "__joss_builtin_sha1_base64")) ||
							(i.BuiltinID == "sha256_base64" && hasProgramFunction(b.prog, "__joss_builtin_sha256_base64"))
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
					} else if !isNativeBuiltin(i.Callee) {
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
	case "len", "count", "array_push", "append", "to_string", "strval", "is_not_null",
		"intval", "floatval", "boolval", "is_string", "__joss_value_kind", "array_pop", "array_key_exists", "time", "microtime",
		"__joss_local_utc_offset", "__joss_timezone_data", "__joss_string_byte_at", "__joss_byte_string",
		"file_get_contents", "__joss_file_get_bytes", "async", "await",
		"view",
		"joss_map_len", "joss_map_key_at", "joss_map_val_at",
		"__joss_db_get_table", "__joss_db_set_table", "__joss_db_is_connected",
		"__joss_db_query", "__joss_db_execute",
		"__joss_syscall":
		return true
	}
	return false
}

func (b *MachineCodeBuilder) AsmListing() string {
	return b.asmListing.String()
}

func (b *MachineCodeBuilder) defineLabel(name string) {
	b.invalidateRegCache()
	b.nativeImage.defineLabel(name)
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
		b.emitX64Form("Mov", x64R9, x64RAX) // mov r9, rax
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
	if b.registers.err != nil {
		return b.registers.err
	}
	return (imageRelocations{text: textRVA, rodata: rodataRVA, data: dataRVA, labels: b.labels, imports: b.dynamicIATRVAs, iat: iatRVAs}).apply(textBytes, b.relocs)
}

func (b *MachineCodeBuilder) usesProcessEnvironment() bool {
	return b.target.OS != "windows" && b.programUsesAny("joss_process_run", "joss_process_envp")
}

func (b *MachineCodeBuilder) emitEntrypointAndRuntime(hasUserMain bool) {
	// =========================================================================
	// 1. _start (Executable Entrypoint at offset 0 of .text)
	// =========================================================================
	b.defineLabel("_start")
	if b.usesProcessEnvironment() {
		if b.isJITMode {
			b.emitX64Form("Mov", x64RDX, x64RDI) // mov rdx, rdi (JIT envp argument)
		} else if b.target.OS != "darwin" {
			b.emitX64Memory("Load", x64RAX, x64RSP, 0)                     // mov rax, [rsp] (argc)
			b.emitX64Form("AddressIndexed8At", x64RDX, x64RSP, x64RAX, 16) // lea rdx, [rsp+rax*8+16] (envp)
		}
		// Darwin LC_MAIN enters with envp in the third argument.
		b.emitMovDataRDX(dataOffProcessEnv)
	}
	if b.isJITMode {
		// Save callee-saved registers to protect Go's runtime stack and registers
		b.emitX64Register("Push", x64RBP)          // push rbp
		b.emitX64Form("Mov", x64RBP, x64RSP)       // mov rbp, rsp
		b.emitX64Register("Push", x64RBX)          // push rbx
		b.emitX64Register("Push", x64RSI)          // push rsi
		b.emitX64Register("Push", x64RDI)          // push rdi
		b.emitX64Register("Push", x64R12)          // push r12
		b.emitX64Register("Push", x64R13)          // push r13
		b.emitX64Register("Push", x64R14)          // push r14
		b.emitX64Register("Push", x64R15)          // push r15
		b.emitX64Form("And64Imm8", x64RSP, 240)    // and rsp, -16
		b.emitX64Form("SubtractSmall", x64RSP, 32) // sub rsp, 32
		b.emitCallLabel("__joss_os_init")
		b.emitJITAbortBoundary(".jit_entry_return")
		if b.prog != nil && b.prog.Functions["__joss_init_static_globals"] != nil {
			b.emitCallLabel("fn___joss_init_static_globals")
		}
		if hasUserMain {
			b.emitCallLabel("fn_main")
			b.emitX64Form("Mov", x64RCX, x64RAX) // mov rcx, rax
		} else {
			b.emitX64Pair32("Xor32", x64RCX, x64RCX) // xor ecx, ecx
		}
		b.emitCallLabel("__joss_os_exit")
		b.emitX64Form("Mov", x64RAX, x64RCX) // mov rax, rcx (exit code in rax)
		b.defineLabel(".jit_entry_return")
		b.emitX64Memory("Address", x64RSP, x64RBP, -56) // lea rsp, [rbp - 56] (point to saved r15)
		if b.usesAsync {
			b.emitX64Register("Push", x64RAX)
			b.emitX64Form("SubtractSmall", x64RSP, 32) // push rax; sub rsp, 32 (16-byte aligned)
			b.emitCallLabel("__joss_sched_shutdown")
			b.emitX64Form("AddSmall", x64RSP, 32)
			b.emitX64Register("Pop", x64RAX)
		}
		b.emitX64Register("Pop", x64R15) // pop r15
		b.emitX64Register("Pop", x64R14) // pop r14
		b.emitX64Register("Pop", x64R13) // pop r13
		b.emitX64Register("Pop", x64R12) // pop r12
		b.emitX64Register("Pop", x64RDI) // pop rdi
		b.emitX64Register("Pop", x64RSI) // pop rsi
		b.emitX64Register("Pop", x64RBX) // pop rbx
		b.emitX64Register("Pop", x64RBP) // pop rbp
		b.emitX64Form("Return")          // ret
	} else {
		b.emitX64Register("Push", x64RBP)          // push rbp
		b.emitX64Form("Mov", x64RBP, x64RSP)       // mov rbp, rsp
		b.emitX64Form("And64Imm8", x64RSP, 240)    // and rsp, -16
		b.emitX64Form("SubtractSmall", x64RSP, 32) // sub rsp, 32
		b.emitCallLabel("__joss_os_init")
		if b.prog != nil && b.prog.Functions["__joss_init_static_globals"] != nil {
			b.emitCallLabel("fn___joss_init_static_globals")
		}
		if hasUserMain {
			b.emitCallLabel("fn_main")
			b.emitX64Form("Mov", x64RCX, x64RAX) // mov rcx, rax
		} else {
			b.emitX64Pair32("Xor32", x64RCX, x64RCX) // xor ecx, ecx
		}
		b.emitCallLabel("__joss_os_exit")
		b.emitX64Form("Trap") // ud2
	}

	// =========================================================================
	// 2. OS Abstraction Layer (__joss_os_init, __joss_os_write, __joss_os_alloc, __joss_os_exit)
	// =========================================================================
	b.defineLabel("__joss_os_init")
	b.emitNativePageSize()
	if b.usesAsync {
		b.emitThreadContextInit()
	}
	b.emitX64Form("Mov", x64RDX, x64RSP) // mov rdx, rsp
	b.emitMovDataRDX(dataOffStackBottom)
	b.emitX64MoveInt(x64RDX, 0x100000) // mov edx, 1048576 (1 MiB)
	b.emitMovDataRDX(dataOffGCThreshold)
	if b.target.OS == "windows" {
		b.emitX64Register("Push", x64RBP)          // push rbp
		b.emitX64Form("Mov", x64RBP, x64RSP)       // mov rbp, rsp
		b.emitX64Form("SubtractSmall", x64RSP, 32) // sub rsp, 32
		// GetStdHandle(-11) -> stdout
		b.emitX64MoveInt(x64RCX, 0xfffffff5) // mov ecx, -11
		b.emitCallIAT(IATGetStdHandle)
		b.emitMovDataRAX(dataOffStdout)
		// GetStdHandle(-12) -> stderr
		b.emitX64MoveInt(x64RCX, 0xfffffff4) // mov ecx, -12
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
			b.emitX64Form("Test", x64RAX, x64RAX)
			b.emitJeLabel(".os_init_ws2_done")

			b.emitMovRCXData(dataOffWs2_32)
			b.emitLeaRDXString("WSAStartup")
			b.emitCallIAT(IATGetProcAddress)
			b.emitMovDataRAX(dataOffWSAStartup)
			b.emitX64Form("Test", x64RAX, x64RAX)
			b.emitJeLabel(".os_init_ws2_done")

			b.emitX64MoveInt(x64RCX, 512) // mov ecx, 512
			b.emitCallLabel("__joss_os_alloc")
			b.emitX64Form("Mov", x64RDX, x64RAX) // mov rdx, rax (wsaData)
			b.emitX64MoveInt(x64RCX, 514)        // mov ecx, 0x0202
			b.emitMovRAXData(dataOffWSAStartup)
			b.emitX64Register("Call", x64RAX) // call WSAStartup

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

		b.emitX64Form("Mov", x64RSP, x64RBP)
		b.emitX64Register("Pop", x64RBP)
		b.emitX64Form("Return") // mov rsp, rbp; pop rbp; ret
	} else {
		b.emitX64Form("Return") // ret
	}

	// __joss_os_write(rcx = fd (1=stdout, 2=stderr), rdx = bufPtr, r8 = length)
	b.defineLabel("__joss_os_write")
	if b.target.OS == "windows" {
		b.emitX64Register("Push", x64RBP)          // push rbp
		b.emitX64Form("Mov", x64RBP, x64RSP)       // mov rbp, rsp
		b.emitX64Form("SubtractSmall", x64RSP, 48) // sub rsp, 48
		b.emitX64Form("Compare64Imm8", x64RCX, 2)
		b.emitJeLabel(".os_write_stderr")
		b.emitMovRCXData(dataOffStdout)
		b.emitJmpLabel(".os_write_do")
		b.defineLabel(".os_write_stderr")
		b.emitMovRCXData(dataOffStderr)
		b.defineLabel(".os_write_do")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Memory("Store", x64RAX, x64RBP, -8)
		b.emitX64Memory("Address", x64R9, x64RBP, -8) // lea r9, [rbp - 8] (&bytesWritten)
		b.emitX64Form("Write64MemoryStackOffset8", x64RSP, 32)
		b.emitX64Form("Word32", 0) // mov qword ptr [rsp + 32], 0
		b.emitCallIAT(IATWriteFile)
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJeLabel(".os_write_done")
		b.emitX64Memory("Load", x64RAX, x64RBP, -8)
		b.defineLabel(".os_write_done")
		b.emitX64Form("Mov", x64RSP, x64RBP)
		b.emitX64Register("Pop", x64RBP)
		b.emitX64Form("Return") // mov rsp, rbp; pop rbp; ret
	} else {
		// Linux / Darwin x86_64: sys_write(fd = rcx, buf = rdx, count = r8)
		b.emitX64Register("Push", x64RSI, x64RDI) // push rsi; push rdi
		b.emitX64Form("Mov", x64RDI, x64RCX)
		b.emitX64Form("Mov", x64RSI, x64RDX) // mov rsi, rdx
		b.emitX64Form("Mov", x64RDX, x64R8)  // mov rdx, r8
		if b.target.OS == "darwin" {
			b.emitX64MoveInt(x64RAX, 0x2000004) // mov eax, 0x2000004 (Darwin sys_write)
		} else {
			b.emitX64MoveInt(x64RAX, 1) // mov eax, 1 (Linux sys_write)
		}
		b.emitX64Form("Syscall") // syscall
		if b.target.OS == "darwin" {
			b.emitJaeLabel(".os_write_done")
			b.emitX64Pair32("Xor32", x64RAX, x64RAX)
			b.defineLabel(".os_write_done")
		}
		b.emitX64Register("Pop", x64RDI, x64RSI)
		b.emitX64Form("Return") // pop rdi; pop rsi; ret
	}

	// __joss_os_alloc_pages(rcx = size) -> rax = zeroed page-aligned pointer
	b.defineLabel("__joss_os_alloc_pages")
	if b.target.OS == "windows" {
		b.emitX64Register("Push", x64RBP)
		b.emitX64Form("Mov", x64RBP, x64RSP)
		b.emitX64Form("SubtractSmall", x64RSP, 32) // push rbp; mov rbp, rsp; sub rsp, 32
		b.emitX64Form("Mov", x64R8, x64RCX)        // mov r8, rcx (dwBytes)
		b.emitX64MoveInt(x64RDX, 8)                // mov edx, 8 (HEAP_ZERO_MEMORY)
		b.emitMovRCXData(dataOffHeap)
		b.emitCallIAT(IATHeapAlloc)
		b.emitX64Form("Mov", x64RSP, x64RBP)
		b.emitX64Register("Pop", x64RBP)
		b.emitX64Form("Return") // mov rsp, rbp; pop rbp; ret
	} else {
		b.emitX64Register("Push", x64RSI, x64RDI) // push rsi; push rdi
		b.emitX64Form("Mov", x64RSI, x64RCX)      // mov rsi, rcx (len)
		b.emitX64Pair32("Xor32", x64RDI, x64RDI)  // xor edi, edi (addr = NULL)
		b.emitX64MoveInt(x64RDX, 3)               // mov edx, 3 (PROT_READ|PROT_WRITE)
		if b.target.OS == "darwin" {
			b.emitX64MoveInt(x64R10, 0x1002)          // mov r10d, 0x1002
			b.emitX64Form("Set64", x64R8, 0xffffffff) // mov r8, -1
			b.emitX64Pair32("Xor32", x64R9, x64R9)    // xor r9d, r9d
			b.emitX64MoveInt(x64RAX, 0x20000c5)       // mov eax, 0x20000C5
		} else {
			b.emitX64MoveInt(x64R10, 34)              // mov r10d, 0x22
			b.emitX64Form("Set64", x64R8, 0xffffffff) // mov r8, -1
			b.emitX64Pair32("Xor32", x64R9, x64R9)    // xor r9d, r9d
			b.emitX64MoveInt(x64RAX, 9)               // mov eax, 9 (sys_mmap)
		}
		b.emitX64Form("Syscall") // syscall
		if b.target.OS == "darwin" {
			b.emitJaeLabel(".os_alloc_pages_done") // Darwin reports errors in carry
		} else {
			b.emitX64Form("Test", x64RAX, x64RAX)  // test rax, rax
			b.emitJgeLabel(".os_alloc_pages_done") // Linux returns a negative errno
		}
		b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
		b.defineLabel(".os_alloc_pages_done")
		b.emitX64Register("Pop", x64RDI, x64RSI)
		b.emitX64Form("Return") // pop rdi; pop rsi; ret
	}

	// __joss_os_free_pages(rcx = ptr, rdx = size) -> rax = success
	b.defineLabel("__joss_os_free_pages")
	b.emitX64Form("Test", x64RCX, x64RCX) // test rcx, rcx
	b.emitJeLabel(".os_free_pages_invalid")
	if b.target.OS == "windows" {
		b.emitX64Register("Push", x64RBP)
		b.emitX64Form("Mov", x64RBP, x64RSP)
		b.emitX64Form("SubtractSmall", x64RSP, 32) // push rbp; mov rbp, rsp; sub rsp, 32
		b.emitX64Form("Mov", x64R8, x64RCX)        // mov r8, rcx (lpMem)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)   // xor edx, edx (dwFlags = 0)
		b.emitMovRCXData(dataOffHeap)
		b.emitMovRAXData(dataOffHeapFree)
		b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
		b.emitJeLabel(".os_free_win_done")
		b.emitX64Register("Call", x64RAX) // call rax
		b.defineLabel(".os_free_win_done")
		b.emitX64Form("Mov", x64RSP, x64RBP)
		b.emitX64Register("Pop", x64RBP)
		b.emitX64Form("Return")
	} else {
		b.emitX64Form("Test", x64RDX, x64RDX) // test rdx, rdx
		b.emitJeLabel(".os_free_pages_invalid")
		b.emitX64Register("Push", x64RSI, x64RDI) // push rsi; push rdi
		b.emitX64Form("Mov", x64RDI, x64RCX)      // mov rdi, rcx
		b.emitX64Form("Mov", x64RSI, x64RDX)      // mov rsi, rdx
		if b.target.OS == "darwin" {
			b.emitX64MoveInt(x64RAX, 0x2000049) // mov eax, 0x2000049 (sys_munmap)
		} else {
			b.emitX64MoveInt(x64RAX, 11) // mov eax, 11 (sys_munmap)
		}
		b.emitX64Form("Syscall") // syscall
		if b.target.OS == "darwin" {
			b.emitX64Form("SetNoCarry32", x64RAX) // setnc al
		} else {
			b.emitX64Form("Test", x64RAX, x64RAX)
			b.emitX64Form("SetEqual32", x64RAX) // test rax, rax; setz al
		}
		b.emitX64Form("ZeroExtendByte32Pair", x64RAX, x64RAX) // movzx eax, al
		b.emitX64Register("Pop", x64RDI, x64RSI)              // pop rdi; pop rsi
	}
	b.emitX64Form("Return")
	b.defineLabel(".os_free_pages_invalid")
	b.emitX64Pair32("Xor32", x64RAX, x64RAX)
	b.emitX64Form("Return") // xor eax, eax; ret

	// __joss_os_alloc(rcx = size) -> rax = zeroed memory pointer
	b.defineLabel("__joss_managed_alloc")
	b.defineLabel("joss_socket_storage")
	b.defineLabel("__joss_os_alloc")
	b.emitX64Form("Compare64Imm8", x64RCX, 16) // cmp rcx, 16
	b.emitJgeLabel(".os_alloc_align")
	b.emitX64Form("Set64", x64RCX, 16) // mov rcx, 16
	b.defineLabel(".os_alloc_align")
	b.emitX64Form("AddSmall", x64RCX, 7)    // add rcx, 7
	b.emitX64Form("And64Imm8", x64RCX, 248) // and rcx, -8
	// Fast bump-pointer arena path for allocations <= 65536 bytes
	b.emitX64Form("Compare64Imm32", x64RCX, 0x10000) // cmp rcx, 65536
	b.emitJgLabel(".os_alloc_direct")
	if b.usesAsync {
		b.emitThreadDataAddress(8, dataOffArenaCur)
		b.emitX64Memory("Load", x64RAX, x64R8, 0) // mov rax,[r8]
	} else {
		b.emitMovRAXData(dataOffArenaCur)
	}
	b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
	b.emitJeLabel(".os_alloc_refill")
	b.emitX64Form("AddressIndexed1", x64RDX, x64RAX, x64RCX) // lea rdx, [rax + rcx]
	if b.usesAsync {
		b.emitX64Form("CompareWithMemory64Offset8", x64RDX, x64R8, uint32(byte(dataOffArenaEnd-dataOffArenaCur))) // cmp rdx,[r8+arenaEnd]
		b.emitJaLabel(".os_alloc_refill")
		b.emitX64Memory("Store", x64RDX, x64R8, 0) // mov [r8],rdx
	} else {
		b.ripReference("load", x64R8, machineReloc{kind: relocData, targetOff: dataOffArenaEnd})
		b.emitX64Form("Compare", x64RDX, x64R8) // cmp rdx, r8
		b.emitJaLabel(".os_alloc_refill")
		b.emitMovDataRDX(dataOffArenaCur)
	}
	b.emitX64Form("Return") // ret (fast path)

	b.defineLabel(".os_alloc_refill")
	b.emitX64Register("Push", x64RBX, x64R12, x64R13) // push rbx; push r12; push r13
	b.emitX64Form("SubtractSmall", x64RSP, 32)        // sub rsp, 32
	b.emitX64Form("Mov", x64RBX, x64RCX)              // mov rbx, rcx (save aligned size)
	b.emitMovRAXData(dataOffActiveArena)
	b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
	b.emitJneLabel(".refill_have_arena")
	b.emitX64Form("Mov", x64RCX, x64RBX) // mov rcx, rbx
	b.emitCallLabel("__joss_gc_alloc")
	b.emitX64Form("AddSmall", x64RSP, 32)
	b.emitX64Register("Pop", x64R13, x64R12, x64RBX)
	b.emitX64Form("Return")
	b.defineLabel(".refill_have_arena")
	b.emitX64Form("Mov", x64R12, x64RAX)       // mov r12, rax (arena)
	b.emitX64Memory("Load", x64RCX, x64R12, 8) // mov rcx, [r12 + 8] (curChunk)
	b.emitX64Form("Test", x64RCX, x64RCX)      // test rcx, rcx
	b.emitJeLabel(".refill_no_prev")
	b.emitMovRAXData(dataOffArenaCur)
	b.emitX64Memory("Store", x64RAX, x64RCX, 16) // mov [rcx + 16], rax
	b.emitX64Form("Subtract", x64RAX, x64RCX)
	b.emitX64Form("SubtractSmall", x64RAX, 32)                     // used = cur - chunk - header
	b.emitX64Form("AddRegister64StackOffset8", x64RAX, x64R12, 16) // arena.usedOutsideCurrent += used
	b.defineLabel(".refill_no_prev")
	// Start with one page and grow to fit the allocation. Larger requests
	// already take the dedicated-chunk path.
	b.emitX64Memory("Address", x64RCX, x64RBX, int32(nativeArenaChunkHeaderBytes+nativeGCHeaderBytes)) // lea rcx, [rbx + headers]
	b.emitRoundUpToNativePage()
	b.emitX64Form("Mov", x64R13, x64RCX)       // mov r13, rcx
	b.emitX64Memory("Load", x64RAX, x64R12, 8) // rax = previous bump chunk
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".refill_size_ready")
	b.emitX64Memory("Load", x64RAX, x64RAX, 24)
	b.emitX64Form("Add", x64RAX, x64RAX) // candidate = previous size * 2
	b.emitX64MoveInt(x64RDX, 0x10000)    // maximum growth on the small allocation path
	b.emitX64Form("Compare", x64RAX, x64RDX)
	b.emitX64Form("MoveAbove64", x64RAX, x64RDX) // min(candidate, 65536)
	b.emitX64Form("Compare", x64R13, x64RAX)
	b.emitX64Form("MoveBelow64", x64R13, x64RAX) // max(required, candidate)
	b.defineLabel(".refill_size_ready")
	b.emitX64Form("Mov", x64RCX, x64R13) // rcx = mapping size
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitX64Form("Add64Imm8", x64RAX, uint32(nativeGCHeaderBytes)) // skip the managed header
	b.emitX64Memory("Load", x64RCX, x64R12, 0)                      // mov rcx, [r12 + 0] (headChunk)
	b.emitX64Memory("Store", x64RCX, x64RAX, 0)                     // mov [rax + 0], rcx
	b.emitX64Form("AddressIndexed1At", x64RDX, x64RAX, x64R13, 232) // lea rdx, [rax+r13-24]
	b.emitX64Memory("Store", x64RDX, x64RAX, 8)                     // mov [rax + 8], rdx
	b.emitX64Memory("Store", x64R13, x64RAX, 24)                    // mov [rax + 24], r13
	b.emitX64Form("AddressIndexed1At", x64R13, x64RAX, x64RBX, 32)  // lea r13, [rax + rbx + 32]
	b.emitX64Memory("Store", x64R13, x64RAX, 16)                    // mov [rax + 16], r13
	b.emitX64Memory("Store", x64RAX, x64R12, 0)                     // mov [r12 + 0], rax
	b.emitX64Memory("Store", x64RAX, x64R12, 8)                     // mov [r12 + 8], rax
	b.emitX64Form("IncrementMemory64StackOffset8", x64R12, 24)      // inc qword ptr [r12 + 24]
	b.emitX64Form("Mov", x64RDX, x64R13)                            // mov rdx, r13
	b.emitMovDataRDX(dataOffArenaCur)
	b.emitX64Memory("Load", x64RDX, x64RAX, 8) // mov rdx, [rax + 8] (end)
	b.emitMovDataRDX(dataOffArenaEnd)
	b.emitX64Form("AddSmall", x64RAX, 32) // add rax, 32
	b.emitX64Form("AddSmall", x64RSP, 32)
	b.emitX64Register("Pop", x64R13, x64R12, x64RBX)
	b.emitX64Form("Return")

	b.defineLabel(".os_alloc_direct")
	b.emitX64Register("Push", x64RBX, x64R12)  // push rbx; push r12
	b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
	b.emitX64Form("Mov", x64RBX, x64RCX)       // mov rbx, rcx
	b.emitMovRAXData(dataOffActiveArena)
	b.emitX64Form("Mov", x64R12, x64RAX)  // mov r12, rax
	b.emitX64Form("Test", x64R12, x64R12) // test r12, r12
	b.emitJeLabel(".os_alloc_direct_global")
	b.emitX64Memory("Address", x64RCX, x64RBX, int32(nativeArenaChunkHeaderBytes+nativeGCHeaderBytes)) // lea rcx, [rbx + headers]
	b.emitRoundUpToNativePage()
	b.emitX64Form("Mov", x64RBX, x64RCX) // mov rbx, rcx (totalAlloc)
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitX64Form("Add64Imm8", x64RAX, uint32(nativeGCHeaderBytes)) // skip the managed header
	b.emitX64Memory("Load", x64RCX, x64R12, 0)                      // mov rcx, [r12 + 0]
	b.emitX64Memory("Store", x64RCX, x64RAX, 0)                     // mov [rax + 0], rcx
	b.emitX64Form("AddressIndexed1At", x64RDX, x64RAX, x64RBX, 232) // lea rdx, [rax+rbx-24]
	b.emitX64Memory("Store", x64RDX, x64RAX, 8)                     // mov [rax + 8], rdx
	b.emitX64Memory("Store", x64RDX, x64RAX, 16)                    // mov [rax + 16], rdx
	b.emitX64Memory("Store", x64RBX, x64RAX, 24)                    // mov [rax + 24], rbx
	b.emitX64Memory("Store", x64RAX, x64R12, 0)                     // mov [r12 + 0], rax
	b.emitX64Form("IncrementMemory64StackOffset8", x64R12, 24)      // inc qword ptr [r12 + 24]
	b.emitX64Memory("Address", x64RDX, x64RBX, -56)                 // lea rdx, [rbx - 56] (dedicated payload capacity)
	b.emitX64Form("AddRegister64StackOffset8", x64RDX, x64R12, 16)  // arena.usedOutsideCurrent += capacity
	b.emitX64Form("AddSmall", x64RAX, 32)                           // add rax, 32
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.emitX64Form("Return")
	b.defineLabel(".os_alloc_direct_global")
	b.emitX64Form("Mov", x64RCX, x64RBX) // mov rcx, rbx
	b.emitCallLabel("__joss_gc_alloc")
	b.emitX64Form("AddSmall", x64RSP, 40)
	b.emitX64Register("Pop", x64R12, x64RBX)
	b.emitX64Form("Return")

	// __joss_os_exit(rcx = exitCode)
	b.defineLabel("__joss_os_exit")
	if b.isJITMode {
		b.emitX64Form("Mov", x64RAX, x64RCX) // mov rax, rcx (return exitCode in rax)
		b.emitX64Form("Return")              // ret
	} else if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
		b.emitCallIAT(IATExitProcess)
		b.emitX64Form("Trap")
	} else {
		b.emitX64Form("Mov", x64RDI, x64RCX) // mov rdi, rcx
		if b.target.OS == "darwin" {
			b.emitX64MoveInt(x64RAX, 0x2000001) // mov eax, 0x2000001 (Darwin sys_exit)
		} else {
			b.emitX64MoveInt(x64RAX, 231) // mov eax, 231 (Linux exit_group)
		}
		b.emitX64Form("Syscall") // syscall
		b.emitX64Form("Trap")
	}

	b.emitNativeMemoryHelpers()
}

func (b *MachineCodeBuilder) emitPanicHelpers() {
	// joss_panic(rcx = msg)
	b.defineLabel("joss_panic")
	b.emitX64Register("Push", x64RBP)
	b.emitX64Form("Mov", x64RBP, x64RSP)
	b.emitX64Register("Push", x64RBX)
	b.emitX64Form("SubtractSmall", x64RSP, 40)
	b.emitX64Form("Mov", x64RBX, x64RCX) // mov rbx, rcx
	b.emitX64MoveInt(x64RCX, 2)          // stderr = 2
	b.emitLeaRDXString("Panic: ")
	b.emitX64Form("Set64", x64R8, 7) // len = 7
	b.emitCallLabel("__joss_os_write")
	b.emitX64Form("Mov", x64RCX, x64RBX) // mov rcx, rbx
	b.emitCallLabel("__joss_rt_strlen")
	b.emitX64Form("Mov", x64R8, x64RAX)  // mov r8, rax
	b.emitX64Form("Mov", x64RDX, x64RBX) // mov rdx, rbx
	b.emitX64MoveInt(x64RCX, 2)          // stderr = 2
	b.emitCallLabel("__joss_os_write")
	b.emitX64MoveInt(x64RCX, 2) // stderr = 2
	b.emitLeaRDXString("\n")
	b.emitX64Form("Set64", x64R8, 1) // len = 1
	b.emitCallLabel("__joss_os_write")
	b.emitX64MoveInt(x64RCX, 2) // stderr = 2
	b.emitLeaRDXString("Stack trace:\n")
	b.emitX64Form("Set64", x64R8, 13) // len = 13
	b.emitCallLabel("__joss_os_write")
	b.emitMovRAXData(dataOffCallStackDepth)
	b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
	b.emitJleLabel(".panic_trace_done")
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(nativeCallStackMaxFrames)) // cmp rax, frame capacity
	b.emitJleLabel(".panic_trace_count_ready")
	b.emitX64MoveInt(x64RAX, uint32(nativeCallStackMaxFrames)) // mov eax, frame capacity
	b.defineLabel(".panic_trace_count_ready")
	b.emitX64Form("Mov", x64R12, x64RAX) // mov r12, rax
	b.emitX64Form("Decrement", x64R12)   // dec r12
	b.defineLabel(".panic_trace_loop")
	b.emitX64Form("Test", x64R12, x64R12) // test r12, r12
	b.emitJlLabel(".panic_trace_done")
	b.emitLeaRDXData(dataOffCallStackFrames)
	b.emitX64Form("LoadIndexed8", x64RCX, x64RDX, x64R12) // mov rcx, [rdx + r12*8]
	b.emitX64Form("Mov", x64RBX, x64RCX)                  // mov rbx, rcx
	b.emitCallLabel("__joss_rt_strlen")
	b.emitX64Form("Mov", x64R8, x64RAX)  // mov r8, rax
	b.emitX64Form("Mov", x64RDX, x64RBX) // mov rdx, rbx
	b.emitX64MoveInt(x64RCX, 2)          // stderr = 2
	b.emitCallLabel("__joss_os_write")
	b.emitX64Form("Decrement", x64R12) // dec r12
	b.emitJmpLabel(".panic_trace_loop")
	b.defineLabel(".panic_trace_done")
	if b.isJITMode {
		b.defineLabel("__joss_jit_abort")
		b.emitMovRAXData(dataOffJITAbortFP)
		b.emitMovRCXData(dataOffJITAbortPC)
		b.emitX64Form("Mov", x64RBP, x64RAX) // mov rbp, rax
		b.emitX64MoveInt(x64RAX, 1)          // mov eax, 1
		b.emitX64Register("Jump", x64RCX)    // jmp rcx
	} else {
		b.emitX64MoveInt(x64RCX, 1) // exit(1)
		b.emitCallLabel("__joss_os_exit")
	}

	// __joss_rt_throw(rcx = exceptionVal)
	b.defineLabel("__joss_rt_throw")
	b.emitMovRAXData(dataOffTryFrame)
	b.emitX64Form("Test", x64RAX, x64RAX)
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
	b.emitX64Register("Jump", x64R11) // jmp r11
}

func (b *MachineCodeBuilder) emitExtendedRuntimeAndExceptions() {
	// __joss_thread_trampoline(rcx = taskBox) -> eax = 0 (Win32 LPTHREAD_START_ROUTINE)
	if b.hasRelocTarget("fn_cancel", "fn_check_cancellation") {
		b.emitFutureCancellation()
	}

	// taskBox layout: closure, result, thread handle, failure, join lock, cancel request.
	if b.hasRelocTarget("fn_async", "fn_await", "__joss_thread_trampoline") {
		publishCompletion := usesFutureCompletion(b.prog)
		taskBytes := byte(futureCompleted)
		if publishCompletion {
			taskBytes = futureBytes
			b.emitFutureAwait(b.programUsesAny("fn_cancel"))
		}
		if usesFutureIOCancellation(b.target, b.prog) {
			taskBytes = futureIOBytes
		}
		b.emitFutureInvoke()
		b.emitSchedulerPrimitives()

		// fn_async(rcx = fnPtr) -> rax = taskBox
		b.defineLabel("fn_async")
		b.emitX64MoveInt(x64RDX, 1)
		b.emitMovDataRDX(dataOffGCThreadsStarted)
		b.emitX64Register("Push", x64RBP)
		b.emitX64Form("Mov", x64RBP, x64RSP)                                       // push rbp; mov rbp, rsp
		b.emitX64Register("Push", x64RBX, x64R12)                                  // push rbx; push r12
		b.emitX64Form("SubtractSmall", x64RSP, 64)                                 // sub rsp, 64
		b.emitX64Form("Mov", x64RBX, x64RCX)                                       // mov rbx, rcx (fnPtr)
		b.emitX64MoveInt(x64RCX, uint32(taskBytes))                                // mov ecx, taskBox size
		b.emitCallLabel("__joss_gc_alloc")                                         // futures may be awaited after their creating request
		b.emitX64Form("Mov", x64R12, x64RAX)                                       // mov r12, rax (taskBox)
		b.emitX64Form("Or64StackOffset8", x64R12, 248, uint32(nativeGCFutureFlag)) // or qword ptr [r12 - 8], Future flag
		b.emitX64Memory("Store", x64RBX, x64R12, 0)                                // mov [r12 + 0], rbx (fnPtr)
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, 16)
		b.emitX64Form("Word32", 0) // mov qword ptr [r12 + 16], 0 (hThread)
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, uint32(futureFailureOffset))
		b.emitX64Form("Word32", 0)
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, uint32(futureJoinLock))
		b.emitX64Form("Word32", 0)
		if taskBytes == futureIOBytes {
			b.emitX64Form("Write64MemoryStackOffset8", x64R12, uint32(futureIOEvent))
			b.emitX64Form("Word32", 0)
		}
		b.emitLeaRDXData(dataOffGCActiveThreads)
		b.emitX64Form("AtomicIncrement64", x64RDX) // lock inc qword ptr [rdx] before starting the worker
		b.emitMovRAXData(dataOffThreadContextKey)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".async_start_failed")
		b.emitMovX64(1, 12) // rcx = taskBox
		b.emitCallLabel("__joss_sched_spawn")
		b.emitX64Pair32("Test32", x64RAX, x64RAX)
		b.emitJeLabel(".async_start_failed")
		b.emitMovRAXData(dataOffRequestState)
		b.emitX64Form("Compare64Imm8", x64RAX, uint32(nativeRequestOpen))
		b.emitJneLabel(".async_request_marked")
		b.emitX64MoveInt(x64RDX, uint32(nativeRequestShared))
		b.emitMovDataRDX(dataOffRequestState)
		b.defineLabel(".async_request_marked")
		b.emitX64Form("Mov", x64RAX, x64R12)  // mov rax, r12
		b.emitX64Form("AddSmall", x64RSP, 64) // add rsp, 64
		b.emitX64Register("Pop", x64R12, x64RBX, x64RBP)
		b.emitX64Form("Return") // pop r12, rbx, rbp; ret
		b.defineLabel(".async_start_failed")
		b.emitLeaRDXData(dataOffGCActiveThreads)
		b.emitX64Form("AtomicDecrement64", x64RDX) // undo the reservation
		b.emitLeaRCXString(nativeThreadStartError)
		b.emitCallLabel("__joss_rt_throw")

		// fn_await(rcx = taskBox) -> rax = result
		b.defineLabel("fn_await")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
		b.emitX64Form("Test", x64RCX, x64RCX)    // test rcx, rcx
		b.emitJeLabel(".await_ret_null")
		b.emitX64Register("Push", x64RBP)
		b.emitX64Form("Mov", x64RBP, x64RSP)       // push rbp; mov rbp, rsp
		b.emitX64Register("Push", x64RBX)          // push rbx
		b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
		b.emitCallLabel("joss_unbox_value")
		b.emitX64Form("Mov", x64RBX, x64RAX)  // mov rbx, rax (unboxed taskBox)
		b.emitX64Form("Test", x64RBX, x64RBX) // test rbx, rbx
		b.emitJeLabel(".await_ret_zero")
		if publishCompletion {
			b.emitMovX64(1, 3)
			b.emitCallLabel("__joss_future_await_ready")
		}
		b.emitX64Form("Mov", x64RCX, x64RBX) // mov rcx, rbx
		b.emitCallLabel("__joss_future_join")
		b.emitX64Form("Compare64MemoryOffset8", x64RBX, uint32(futureFailureOffset), uint32(futureThrown))
		b.emitJeLabel(".await_throw")
		if b.isJITMode {
			b.emitX64Form("Compare64MemoryOffset8", x64RBX, uint32(futureFailureOffset), 0) // cmp qword ptr [rbx+24], 0
			b.emitJneLabel("__joss_jit_abort")
		}
		b.emitX64Memory("Load", x64RAX, x64RBX, 8) // mov rax, [rbx + 8] (result)
		b.emitJmpLabel(".await_epilogue")
		b.defineLabel(".await_throw")
		b.emitX64Memory("Load", x64RCX, x64RBX, 8) // rcx = original thrown value
		b.emitCallLabel("__joss_rt_throw")
		b.defineLabel(".await_ret_zero")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
		b.defineLabel(".await_epilogue")
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Register("Pop", x64RBX, x64RBP) // add rsp, 40; pop rbx; pop rbp
		b.defineLabel(".await_ret_null")
		b.emitX64Form("Return")

		// Await and the sweep share ownership of a joinable thread.
		b.defineLabel("__joss_future_join")
		b.emitX64Register("Push", x64RBX)
		b.emitX64Form("SubtractSmall", x64RSP, 32)                        // push rbx; sub rsp, 32
		b.emitX64Form("Mov", x64RBX, x64RCX)                              // mov rbx, rcx
		b.emitX64Memory("Address", x64RCX, x64RBX, int32(futureJoinLock)) // lea rcx, [rbx + join lock]
		b.emitCallLabel("__joss_future_join_lock")
		b.emitX64Memory("Load", x64RCX, x64RBX, 16) // mov rcx, [rbx + 16]
		b.emitX64Form("Test", x64RCX, x64RCX)
		b.emitJeLabel(".future_join_done")
		b.emitCallLabel("__joss_future_wait_handle")
		b.emitX64Pair32("Test32", x64RAX, x64RAX) // test eax, eax (WAIT_OBJECT_0 or successful pthread_join)
		b.emitJneLabel(".future_join_done")
		if b.target.OS == "windows" {
			b.emitX64Memory("Load", x64RCX, x64RBX, 16) // mov rcx, [rbx + 16]
			b.emitMovRAXData(dataOffCloseHandle)
			b.emitX64Register("Call", x64RAX)
			b.emitX64Pair32("Test32", x64RAX, x64RAX) // call rax; test eax, eax
			b.emitJeLabel(".future_join_done")
		}
		b.emitX64Form("Write64At", x64RBX, 16, 0) // mov qword ptr [rbx + 16], 0
		b.emitLeaRDXData(dataOffGCThreadHandles)
		b.emitX64Form("AtomicDecrement64", x64RDX) // lock dec qword ptr [rdx]
		b.defineLabel(".future_join_done")
		b.emitX64Memory("Address", x64RCX, x64RBX, int32(futureJoinLock))
		b.emitCallLabel("__joss_future_join_unlock")
		b.emitX64Form("AddSmall", x64RSP, 32)
		b.emitX64Register("Pop", x64RBX)
		b.emitX64Form("Return")

		b.emitFutureJoinLock()
		b.emitNativeWaitSafepoint("__joss_future_wait_handle", "__joss_future_wait_platform")
		b.emitX64Form("SubtractSmall", x64RSP, 40) // align stack and reserve shadow space
		if b.target.OS == "windows" {
			b.emitX64MoveInt(x64RDX, 0xffffffff) // mov edx, INFINITE
			b.emitMovRAXData(dataOffWaitSingleObject)
			b.emitX64Register("Call", x64RAX)
		} else {
			b.emitX64Register("Push", x64RDI, x64RSI)
			b.emitX64Form("Mov", x64RDI, x64RCX)
			b.emitX64Pair32("Xor32", x64RSI, x64RSI) // save rdi, rsi; mov rdi, rcx; xor esi, esi
			b.emitPlatformImportCall("c", "pthread_join")
			b.emitX64Register("Pop", x64RSI, x64RDI)
		}
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Form("Return")
	}

}

func (b *MachineCodeBuilder) emitNativeLocalUTCOffset() {
	b.defineLabel("fn___joss_local_utc_offset")
	if b.target.OS != "windows" {
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return") // TZif supplies the local offset on POSIX targets.
		return
	}
	b.asmListing.WriteString("; local UTC offset: Windows KUSER_SHARED_DATA TimeZoneBias\n")
	b.emitWideConstant(x64RAX, 0x7FFE0020)
	b.emitX64Memory("Load", x64RAX, x64RAX, 0) // signed TimeZoneBias in 100 ns ticks
	b.emitX64Form("Negate", x64RAX)            // negate bias: UTC -> local offset
	b.emitX64Form("ExtendDividend")            // sign-extend into RDX:RAX
	b.emitWideConstant(x64RCX, 10_000_000)
	b.emitX64Form("DivideSigned", x64RCX)
	b.emitX64Form("Return") // signed divide; return seconds
}

func (b *MachineCodeBuilder) emitNativeTimezoneData() {
	b.defineLabel("fn___joss_timezone_data")
	if b.target.OS == "windows" {
		b.emitX64Form("SubtractSmall", x64RSP, 40)
		b.emitX64Pair32("Xor32", x64RCX, x64RCX) // capacity = 0
		b.emitCallLabel("joss_arr_new")
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Form("Return")
		return
	}
	b.emitX64Register("Push", x64RBP)
	b.emitX64Form("Mov", x64RBP, x64RSP)
	b.emitX64Form("SubtractSmall", x64RSP, 32)
	b.emitLeaRCXString("/etc/localtime")
	b.emitCallLabel("fn___joss_file_get_bytes")
	b.emitX64Form("Mov", x64RSP, x64RBP)
	b.emitX64Register("Pop", x64RBP)
	b.emitX64Form("Return")
}

// emitNativeTime emits the small target clock primitive used by time().
func (b *MachineCodeBuilder) emitNativeTime() {
	if b.hasRelocTarget("fn_sleep", "fn_usleep") {
		b.emitTaskTimerEntry()
		if b.target.OS == "windows" {
			b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
			b.emitX64Form("Mov", x64RCX, x64R9)
			key := b.registerDynamicImport("KERNEL32.dll", "Sleep")
			b.ripReference("import", 0, machineReloc{kind: relocDynamicIAT, dynamicIATKey: key})
			b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
			b.emitX64Form("AddSmall", x64RSP, 40)    // add rsp, 40
			b.emitX64Form("Return")
		} else {
			b.emitX64Form("SubtractSmall", x64RSP, 24)
			b.emitX64Memory("Store", x64RDX, x64RSP, 0)
			b.emitX64Memory("Store", x64R8, x64RSP, 8)
			b.emitX64Form("Mov", x64RDI, x64RSP)     // mov rdi, rsp
			b.emitX64Pair32("Xor32", x64RSI, x64RSI) // xor esi, esi
			if b.target.OS == "darwin" {
				key := b.registerDynamicImport("/usr/lib/libSystem.B.dylib", "nanosleep")
				b.ripReference("import", 0, machineReloc{kind: relocDynamicIAT, dynamicIATKey: key})
			} else {
				b.emitX64MoveInt(x64RAX, 35)
				b.emitX64Form("Syscall") // mov eax, 35 (sys_nanosleep); syscall
			}
			b.emitX64Form("AddSmall", x64RSP, 24) // add rsp, 24
			b.emitX64Form("Return")
		}

	}

	if b.target.OS == "windows" {
		if b.hasRelocTarget("fn_time", "fn_microtime") {
			b.asmListing.WriteString("; time(): Windows KUSER_SHARED_DATA SystemTime\n")
			b.defineLabel("joss_windows_clock_ticks")
			b.emitWideConstant(x64RDX, 0x000000007ffe0014)
			b.emitX64Memory("Load", x64RAX, x64RDX, 0)
			b.emitX64Form("Return")
		}
		return
	}
	if !b.hasRelocTarget("fn_time", "fn_microtime") {
		return
	}
	b.defineLabel("joss_posix_clock")
	b.emitX64Form("SubtractSmall", x64RSP, 24)
	// Save the System V output pointer before the syscall clobbers registers.
	b.emitX64Memory("Store", x64RDI, x64RSP, 0)
	if b.target.OS == "darwin" {
		b.asmListing.WriteString("; time(): gettimeofday syscall\n")
		b.emitX64Memory("Address", x64RDI, x64RSP, 8)
		b.emitX64Pair32("Xor32", x64RSI, x64RSI)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitX64MoveInt(x64RAX, 0x2000074)
		b.emitX64Form("Syscall")
		b.emitJbLabel(".time_posix_done")
		b.emitX64Form("SignExtend64StackOffset8", x64RCX, x64RSP, 16)
	} else {
		b.asmListing.WriteString("; time(): CLOCK_REALTIME via clock_gettime syscall\n")
		b.emitX64Pair32("Xor32", x64RDI, x64RDI)
		b.emitX64Memory("Address", x64RSI, x64RSP, 8)
		b.emitX64MoveInt(x64RAX, 228)
		b.emitX64Form("Syscall")
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJneLabel(".time_posix_done")
		b.emitX64Memory("Load", x64RCX, x64RSP, 16)
	}
	b.emitX64Memory("Load", x64RDX, x64RSP, 0)
	b.emitX64Memory("Store", x64RCX, x64RDX, 0)
	b.emitX64Memory("Load", x64RAX, x64RSP, 8)
	b.defineLabel(".time_posix_done")
	b.emitX64Form("AddSmall", x64RSP, 24)
	b.emitX64Form("Return")
}

type fnFrameLayout struct {
	stack          leaf.StackABI
	fnLabel        string
	paramOffsets   map[string]int32
	tempOffsets    map[int]int32
	allocaTemps    map[int]bool
	tempUses       map[int]int
	aliasedOffsets map[int32]bool
	regAlloc       *RegAllocResult

	frameSize     uint32
	inTryDepth    int
	tryFrameBase  int32
	tryBlockDepth map[*ir.BasicBlock]int
}

func (b *MachineCodeBuilder) emitIRFunction(fn *ir.Function) error {
	fnLabel := "fn_" + fn.Name
	b.defineLabel(fnLabel)
	if fnLabel != fn.Name {
		b.defineLabel(fn.Name)
	}
	if selected, err := emitSeedLeaf(b.target, fn, &b.text, &b.asmListing); selected || err != nil {
		return err
	}

	abi, err := leaf.Stack("amd64")
	if err != nil {
		return err
	}
	if _, err := abi.LocalBytes(len(fn.Params) + fn.NextTempID); err != nil {
		return err
	}
	paramOffsets := make(map[string]int32, len(fn.Params))
	slots := len(fn.Params)
	tempOffsets := make(map[int]int32, fn.NextTempID)
	for i := 0; i < fn.NextTempID; i++ {
		off, err := abi.Local(slots)
		if err != nil {
			return err
		}
		tempOffsets[i] = off
		slots++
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
				countTempOperands(tempUseCount, inst.Operands())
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
				countTempOperands(tempUseCount, blk.Terminator.Operands())
			}
		}
	}
	countBlockWritesAndUses(fn.Blocks)
	localOnly := ir.LocalOnlySlots(fn)

	for _, blk := range fn.Blocks {
		for _, inst := range blk.Instructions {
			if load, ok := inst.(*ir.LoadInst); ok {
				if ptrTemp, isTemp := load.Ptr.(*ir.TempValue); isTemp && allocaTemps[ptrTemp.ID] {
					// Solo aliasar punteros alloca que se escriben a lo sumo una vez (inicialización)
					if localOnly[ptrTemp.ID] && ptrWriteCount[ptrTemp.ID] <= 1 {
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
			if dest != nil && !allocaTemps[dest.ID] && tempUseCount[dest.ID] == 1 {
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

	maxCallArgs := abi.RegisterCount()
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

	callAreaBytes, err := abi.CallBytes(maxCallArgs)
	if err != nil {
		return err
	}

	// Linear-Scan Register Allocation (Fase 6) for scalar SSA temps.
	var regAlloc *RegAllocResult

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
		regAlloc = allocateFrameRegisters(fn, abi, excludedTemps, slots)
		slots += len(regAlloc.UsedCalleeSaved)
	}

	var tryBlockDepth map[*ir.BasicBlock]int
	var maxTryDepth int
	if hasTryCatch {
		tryBlockDepth, maxTryDepth = nativeTryBlockDepth(fn.Blocks)
	}
	localSize, err := abi.LocalBytes(slots)
	if err != nil {
		return err
	}
	localsBytes := int64(localSize) + int64(maxTryDepth)*x64TryFrameBytes
	b.invalidateRegCache()
	frameSize := b.registers.frame(&b.text, &b.asmListing, "amd64", b.target.OS, localsBytes+int64(callAreaBytes), false)
	if b.registers.err != nil {
		return b.registers.err
	}

	layout := &fnFrameLayout{
		stack:          abi,
		fnLabel:        fnLabel,
		paramOffsets:   paramOffsets,
		tempOffsets:    tempOffsets,
		allocaTemps:    allocaTemps,
		tempUses:       tempUseCount,
		aliasedOffsets: aliasedOffsets,
		regAlloc:       regAlloc,

		frameSize:     frameSize,
		tryFrameBase:  -int32(localsBytes),
		tryBlockDepth: tryBlockDepth,
	}

	b.invalidateRegCache()
	b.registers.saved(&b.text, layout.stack, layout.regAlloc, false)

	if closureEnvironment(fn) {
		b.emitMovX64(11, 0) // preserve the incoming environment before spilling stack arguments
	}
	if err := b.registers.parameters(&b.text, abi, frameSize, fn, paramOffsets); err != nil {
		return err
	}
	if len(fn.Params) > 0 && abi.Register(0) == x64RCX {
		b.cachedRCXVal = fn.Params[0]
	}

	// Emit basic blocks
	if err := b.emitBlocks(fn, layout, fn.Blocks); err != nil {
		return err
	}

	// Default epilogue fallthrough
	b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
	b.invalidateRegCache()
	b.registers.saved(&b.text, layout.stack, layout.regAlloc, true)
	b.invalidateRegCache()
	b.registers.frame(&b.text, &b.asmListing, "amd64", b.target.OS, int64(layout.frameSize), true)

	return nil
}

func (b *MachineCodeBuilder) emitBlocks(fn *ir.Function, layout *fnFrameLayout, blocks []*ir.BasicBlock) error {
	for _, blk := range blocks {
		blkLabel := fmt.Sprintf("%s_blk_%s", layout.fnLabel, blk.Label)
		b.defineLabel(blkLabel)

		cmpInst, brTerm := fusedComparison(blk, layout.inTryDepth, layout.tempUses)
		limit := len(blk.Instructions)
		if cmpInst != nil {
			limit--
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

		if cmpInst != nil {
			b.emitIntegerComparison(layout, cmpInst)
			b.branch(string(cmpInst.Op), 0, fmt.Sprintf("%s_blk_%s", layout.fnLabel, brTerm.TrueBlock.Label))
			b.emitJmpLabel(fmt.Sprintf("%s_blk_%s", layout.fnLabel, brTerm.FalseBlock.Label))
		} else if blk.Terminator != nil {
			if err := b.emitTerminator(fn, layout, blk.Terminator); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *MachineCodeBuilder) emitIntegerComparison(layout *fnFrameLayout, ci *ir.CompareInst) {
	if compareStrings(ci) {
		b.emitCallWithArgs(layout, "__joss_rt_strcmp", []ir.Value{ci.Left, ci.Right})
		b.emitX64Form("Test", x64RAX, x64RAX)
		return
	}
	b.emitLoadValToRAX(layout, ci.Left)
	if cInt, ok := ci.Right.(*ir.ConstInt); ok && cInt.Val >= -0x80000000 && cInt.Val <= 0x7FFFFFFF {
		val := cInt.Val
		if val == 0 && (ci.Op == ir.OpCmpEq || ci.Op == ir.OpCmpNe) {
			b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
		} else if val >= -128 && val <= 127 {
			b.emitX64Form("Compare64Imm8", x64RAX, uint32(byte(val))) // cmp rax, imm8
		} else {
			b.emitX64Form("CompareAccumulator64", uint32(val)) // cmp rax, imm32
		}
	} else {
		b.emitLoadValToRCX(layout, ci.Right)
		b.emitX64Form("Compare", x64RAX, x64RCX) // cmp rax, rcx
	}
}

func (b *MachineCodeBuilder) emitTryCatch(fn *ir.Function, layout *fnFrameLayout, tc *ir.TryCatchInst) error {
	catchEntryLbl := fmt.Sprintf("%s_tc_catch_entry_%d", layout.fnLabel, tc.ID)
	tryEndLbl := fmt.Sprintf("%s_tc_end_%d", layout.fnLabel, tc.ID)

	// Publish the stack-resident handler only after saving its unwind state.
	b.emitFrameAddress(8, layout.tryFrameBase+int32(layout.inTryDepth*x64TryFrameBytes))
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
	inst, err := selectWordInstruction(selectObjectAllocation(b.prog, ir.CheckedDivisionInstruction(fn, inst)))
	if err != nil {
		return err
	}
	switch i := inst.(type) {
	case *ir.AllocaInst:
		if i.AllocType.Kind == ir.TypeKindString {
			b.emitLeaRAXString("")
		} else {
			b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
		}
		disp, err := layout.operands().addressSlot(i.Dest)
		if err != nil {
			return err
		}
		b.emitStoreRAXToRBP(disp)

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
			b.emitX64Memory("Store", x64RAX, x64RCX, 0) // mov [rcx], rax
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
			b.emitX64Memory("Load", x64RAX, x64RCX, 0) // mov rax, [rcx]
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

	case *ir.BinaryInst:
		isFloat := (i.Dest != nil && i.Dest.Type().Kind == ir.TypeKindF64) ||
			i.Left.Type().Kind == ir.TypeKindF64 || i.Right.Type().Kind == ir.TypeKindF64

		if isFloat {
			b.emitLoadValToXMM0(layout, i.Left)
			dispRight, hasDisp := getFloatStackDisp(layout, i.Right)
			if hasDisp {
				b.registers.arithmetic(&b.text, "amd64.stack."+string(i.Op), int64(dispRight))
			} else {
				b.emitLoadValToXMM1(layout, i.Right)
				b.registers.arithmetic(&b.text, "amd64.float."+string(i.Op), 0)
			}
			b.invalidateRegCache()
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
			b.emitX64Register("Push", x64RAX)
			b.emitX64Form("SubtractSmall", x64RSP, 8) // push rax; sub rsp, 8
			b.invalidateRegCache()
			b.emitLoadValToRCX(layout, i.Right)
			b.emitCallLabel("fn_intval")
			b.emitX64Form("Mov", x64RCX, x64RAX) // mov rcx, rax
			b.emitX64Form("AddSmall", x64RSP, 8)
			b.emitX64Register("Pop", x64RAX) // add rsp, 8; pop rax
			b.invalidateRegCache()
			operandsReady = true
		} else if !leftAny && rightAny {
			b.emitLoadValToRCX(layout, i.Right)
			b.emitCallLabel("fn_intval")
			b.emitX64Register("Push", x64RAX)
			b.emitX64Form("SubtractSmall", x64RSP, 8) // push rax; sub rsp, 8
			b.invalidateRegCache()
			b.emitLoadValToRAX(layout, i.Left)
			b.emitX64Form("AddSmall", x64RSP, 8)
			b.emitX64Register("Pop", x64RCX) // add rsp, 8; pop rcx
			b.invalidateRegCache()
			operandsReady = true
		} else if leftAny {
			b.emitLoadValToRCX(layout, i.Left)
			b.emitCallLabel("fn_intval")
			b.invalidateRegCache()
			if _, isConst := i.Right.(*ir.ConstInt); !isConst {
				b.emitX64Register("Push", x64RAX)
				b.emitX64Form("SubtractSmall", x64RSP, 8) // push rax; sub rsp, 8
				b.emitLoadValToRCX(layout, i.Right)
				b.emitX64Form("AddSmall", x64RSP, 8)
				b.emitX64Register("Pop", x64RAX) // add rsp, 8; pop rax
				b.invalidateRegCache()
				operandsReady = true
			}
		} else {
			b.emitLoadValToRAX(layout, i.Left)
		}

		if !operandsReady {
			if c, ok := i.Right.(*ir.ConstInt); ok {
				emittedOp = b.registers.tryImmediate(&b.text, string(i.Op), c.Val)
			}
			if !emittedOp {
				b.emitLoadValToRCX(layout, i.Right)
			}
		}
		if !emittedOp {
			b.registers.arithmetic(&b.text, "amd64.integer."+string(i.Op), 0)
		}
		b.cachedRCXVal = nil
		b.cachedRAXVal = nil
		b.emitStoreTempFromRAX(layout, i.Dest)
		b.cachedRAXVal = i.Dest

	case *ir.CompareInst:
		_, leftIsNull := i.Left.(*ir.ConstNull)
		_, rightIsNull := i.Right.(*ir.ConstNull)
		if compareStrings(i) {
			b.emitIntegerComparison(layout, i)
			b.invalidateRegCache()
			b.registers.block(&b.text, "amd64.integer."+string(i.Op))
			b.emitStoreTempFromRAX(layout, i.Dest)
			return nil
		}

		isFloatCmp := i.Left.Type().Kind == ir.TypeKindF64 || i.Right.Type().Kind == ir.TypeKindF64
		if isFloatCmp {
			b.emitLoadValToXMM0(layout, i.Left)
			dispRight, hasDisp := getFloatStackDisp(layout, i.Right)
			if hasDisp {
				b.asmListing.WriteString(fmt.Sprintf("    ucomisd xmm0, [rbp%+d]\n", dispRight))
				b.emitX64Form("CompareDoubleOffset32", x64XMM0, x64RBP, uint32(uint32(dispRight)))
			} else {
				b.emitLoadValToXMM1(layout, i.Right)
				b.emitX64Form("UnorderedCompare", x64XMM0, x64XMM1) // ucomisd xmm0, xmm1
			}
			b.invalidateRegCache()
			b.registers.block(&b.text, "amd64.float."+string(i.Op))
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
				b.emitX64Register("Push", x64RAX)
				b.emitX64Form("SubtractSmall", x64RSP, 8)
				b.invalidateRegCache()
				b.emitLoadValToRCX(layout, i.Right)
				b.emitCallLabel("fn_intval")
				b.emitX64Form("Mov", x64RCX, x64RAX)
				b.emitX64Form("AddSmall", x64RSP, 8)
				b.emitX64Register("Pop", x64RAX)
				b.invalidateRegCache()
				b.emitX64Form("Compare", x64RAX, x64RCX) // cmp rax, rcx
			} else if !cmpLeftAny && cmpRightAny {
				b.emitLoadValToRCX(layout, i.Right)
				b.emitCallLabel("fn_intval")
				b.emitX64Register("Push", x64RAX)
				b.emitX64Form("SubtractSmall", x64RSP, 8)
				b.invalidateRegCache()
				b.emitLoadValToRAX(layout, i.Left)
				b.emitX64Form("AddSmall", x64RSP, 8)
				b.emitX64Register("Pop", x64RCX)
				b.invalidateRegCache()
				b.emitX64Form("Compare", x64RAX, x64RCX) // cmp rax, rcx
			} else {
				b.emitLoadValToRCX(layout, i.Left)
				b.emitCallLabel("fn_intval")
				b.invalidateRegCache()
				if cInt, ok := i.Right.(*ir.ConstInt); ok && cInt.Val >= -0x80000000 && cInt.Val <= 0x7FFFFFFF {
					val := cInt.Val
					if val >= -128 && val <= 127 {
						b.emitX64Form("Compare64Imm8", x64RAX, uint32(byte(val)))
					} else {
						b.emitX64Form("CompareAccumulator64", uint32(val))
					}
				} else {
					b.emitX64Register("Push", x64RAX)
					b.emitX64Form("SubtractSmall", x64RSP, 8)
					b.emitLoadValToRCX(layout, i.Right)
					b.emitX64Form("AddSmall", x64RSP, 8)
					b.emitX64Register("Pop", x64RAX)
					b.invalidateRegCache()
					b.emitX64Form("Compare", x64RAX, x64RCX)
				}
			}
		} else {
			b.emitIntegerComparison(layout, i)
		}
		b.invalidateRegCache()
		b.registers.block(&b.text, "amd64.integer."+string(i.Op))
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.UnaryInst:
		b.emitLoadValToRAX(layout, i.Val)
		switch i.Op {
		case ir.OpNeg:
			domain := "amd64.integer.neg"
			if i.Val.Type().Kind == ir.TypeKindF64 || i.Dest.Type().Kind == ir.TypeKindF64 {
				domain = "amd64.float.neg"
			}
			b.registers.arithmetic(&b.text, domain, 0)
			b.cachedRCXVal = nil
			b.cachedRAXVal = nil
		case ir.OpNot:
			b.registers.arithmetic(&b.text, "amd64.integer.not", 0)
			b.invalidateRegCache()
		}
		b.emitStoreTempFromRAX(layout, i.Dest)

	case *ir.CallBuiltinInst:
		if i.BuiltinID == "__joss_syscall" && len(i.Args) >= 1 {
			b.invalidateRegCache()
			// x86_64 syscall ABI: RAX=num, RDI=a1, RSI=a2, RDX=a3, R10=a4, R8=a5, R9=a6
			if len(i.Args) >= 7 {
				b.emitLoadValToRAX(layout, i.Args[6])
				b.emitX64Form("Mov", x64R9, x64RAX) // mov r9, rax
			}
			if len(i.Args) >= 6 {
				b.emitLoadValToR8(layout, i.Args[5])
			}
			if len(i.Args) >= 5 {
				b.emitLoadValToRAX(layout, i.Args[4])
				b.emitX64Form("Mov", x64R10, x64RAX) // mov r10, rax
			}
			if len(i.Args) >= 4 {
				b.emitLoadValToRDX(layout, i.Args[3])
			}
			if len(i.Args) >= 3 {
				b.emitLoadValToRAX(layout, i.Args[2])
				b.emitX64Form("Mov", x64RSI, x64RAX) // mov rsi, rax
			}
			if len(i.Args) >= 2 {
				b.emitLoadValToRAX(layout, i.Args[1])
				b.emitX64Form("Mov", x64RDI, x64RAX) // mov rdi, rax
			}
			b.emitLoadValToRAX(layout, i.Args[0])
			b.emitX64Form("Syscall") // syscall
			b.invalidateRegCache()
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
				b.cachedRAXVal = i.Dest
			}
			return nil
		}
		if i.BuiltinID == "__joss_get_embedded_asset" && b.prog.Functions[i.BuiltinID] == nil {
			b.emitLeaRAXString("")
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		fnLabel, err := b.callTarget("builtin", i.BuiltinID, i.Args)
		if err != nil {
			return err
		}
		if fnLabel.Inline != "" {
			b.emitInlineScalar(layout, fnLabel.Inline, i.Args[0], i.Dest)
			return nil
		}
		b.emitCallWithArgs(layout, fnLabel.Label, i.Args)
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
		}
	case *ir.CallPrimitiveMethodInst:
		if builtin := i.CollectionBuiltin(); builtin != nil {
			return b.emitInstruction(fn, layout, builtin)
		}
		return fmt.Errorf("%s", analyzer.FormatCapabilityError("primitive method "+i.TypeKind+"::"+i.MethodName))

	case *ir.CallHostServiceInst:
		args := hostServiceArguments(i)
		if i.ClassName == "Plugin" {
			fnLabel := "fn_" + jossHostServiceFunctionName(b.prog, i.ClassName, i.MethodName)
			b.emitCallWithArgs(layout, fnLabel, args)
			if i.Dest != nil {
				b.emitStoreTempFromRAX(layout, i.Dest)
			}
			return nil
		}
		if b.hostServiceAvailable(i.ClassName, i.MethodName) {
			if b.isJITMode && !b.hasNativeIntrinsic(i.ClassName, i.MethodName) && !hasJossHostServiceImplementation(b.prog, i.ClassName, i.MethodName) {
				b.emitCallHostBridgeWithArgs(layout, i.ClassName+"::"+i.MethodName, args)
				if i.Dest != nil {
					b.emitStoreTempFromRAX(layout, i.Dest)
				}
				return nil
			}
			fnLabel := "fn_" + jossHostServiceFunctionName(b.prog, i.ClassName, i.MethodName)
			if i.ClassName == "View" && i.MethodName == "render" {
				fnLabel = "fn_view"
			}
			b.emitCallWithArgs(layout, fnLabel, args)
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
		fnLabel, err := b.callTarget("direct", i.Callee, i.Args)
		if err != nil {
			return err
		}
		if fnLabel.Inline != "" {
			b.emitInlineScalar(layout, fnLabel.Inline, i.Args[0], i.Dest)
			return nil
		}
		trackedCall := b.prog != nil && b.prog.Functions[i.Callee] != nil && fn.Attributes["autodp_wrapper"] == ""
		if trackedCall {
			b.emitPushNativeStackFrame(fn, fn.SourceLine)
		}
		b.emitCallWithArgs(layout, fnLabel.Label, i.Args)
		if trackedCall {
			b.emitPopNativeStackFrame()
		}
		if i.Dest != nil {
			// A direct console call has a void result.
			if strings.HasPrefix(fnLabel.Label, "joss_print_") {
				b.emitX64Pair32("Xor32", x64RAX, x64RAX)
			}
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
		label, err := b.callTarget("runtime", i.Func, i.Args)
		if err != nil {
			return err
		}
		b.emitCallWithArgs(layout, label.Label, i.Args)
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
		}

	case *ir.LoadFieldInst:
		fixedOffset, call := selectField(b.prog, i.Obj, i.FieldName, i.Dest, nil)
		if call != nil {
			return b.emitInstruction(fn, layout, call)
		}

		b.emitLoadValToRCX(layout, i.Obj)
		savedRCX := i.Obj
		if fixedOffset <= 127 {
			b.emitX64Form("LoadOffset8", x64RAX, x64RCX, uint32(byte(fixedOffset))) // mov rax, [rcx + fixedOffset]
		} else {
			b.emitX64Form("LoadOffset32", x64RAX, x64RCX, uint32(fixedOffset))
		}
		b.emitStoreTempFromRAX(layout, i.Dest)
		b.cachedRAXVal = i.Dest
		b.cachedRCXVal = savedRCX

	case *ir.StoreFieldInst:
		fixedOffset, call := selectField(b.prog, i.Obj, i.FieldName, nil, i.Val)
		if call != nil {
			return b.emitInstruction(fn, layout, call)
		}

		b.emitLoadValToR8(layout, i.Val)
		b.emitLoadValToRCX(layout, i.Obj)
		savedRCX := i.Obj
		if fixedOffset <= 127 {
			b.emitX64Form("StoreOffset8", x64R8, x64RCX, uint32(byte(fixedOffset))) // mov [rcx + fixedOffset], r8
		} else {
			b.emitX64Form("StoreOffset32", x64R8, x64RCX, uint32(fixedOffset))
		}
		b.cachedRCXVal = savedRCX

	case *ir.NewArrayInst, *ir.NewMapInst, *ir.ArrayGetInst, *ir.ArraySetInst, *ir.MapGetInst, *ir.MapSetInst, *ir.MapDeleteInst:
		return emitCollectionCalls(inst, func(call ir.Instruction) error { return b.emitInstruction(fn, layout, call) })

	case *ir.ExternCallInst:
		b.emitExternCall(layout, i)

	case *ir.ThrowInst:
		b.emitPushNativeStackFrame(fn, i.SourceLine)
		b.emitLoadValToRAX(layout, i.Val)
		b.emitX64Form("Mov", x64RCX, x64RAX) // mov rcx, rax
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
	b.emitX64Form("Compare64Imm8", x64RAX, uint32(nativeCallStackMaxFrames)) // cmp rax, 30
	b.emitJgeLabel(countLabel)
	b.emitLeaRDXData(dataOffCallStackFrames)
	b.emitLeaRCXString(frame)
	b.emitX64Form("StoreIndexed8", x64RCX, x64RDX, x64RAX) // mov [rdx + rax*8], rcx
	b.defineLabel(countLabel)
	// Count even omitted frames so the matching pops preserve the outer trace.
	b.emitX64Form("Increment", x64RAX) // inc rax
	b.emitMovDataRAX(dataOffCallStackDepth)
}

func (b *MachineCodeBuilder) emitPopNativeStackFrame() {
	doneLabel := fmt.Sprintf(".stack_pop_done_%d", b.nextInlineLabelID())
	b.emitMovRCXData(dataOffCallStackDepth)
	b.emitX64Form("Test", x64RCX, x64RCX) // test rcx, rcx
	b.emitJleLabel(doneLabel)
	b.emitX64Form("Decrement", x64RCX) // dec rcx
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

func (b *MachineCodeBuilder) emitNativeMemoryHelpers() {
	if b.programUsesAny("joss_storage_size", "joss_storage_base") {
		b.defineLabel("joss_storage_size")
		if b.target.OS != "windows" {
			b.emitX64Form("Mov", x64RCX, x64RDI)
		} // internal length ABI takes rcx
		b.emitJmpLabel("__joss_rt_strlen")
	}
	b.defineLabel("joss_storage_base")
	if b.target.OS == "windows" {
		b.emitX64Form("Mov", x64RAX, x64RCX)
	} else {
		b.emitX64Form("Mov", x64RAX, x64RDI)
	}
	b.emitX64Form("Return")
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
	// __joss_arena_sync_out() -> clobbers rax, rcx, rdx
	b.defineLabel("__joss_arena_sync_out")
	b.emitMovRAXData(dataOffActiveArena)
	b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
	b.emitJeLabel(".sync_out_ret")
	b.emitX64Memory("Load", x64RCX, x64RAX, 8) // mov rcx, [rax + 8] (curChunk)
	b.emitX64Form("Test", x64RCX, x64RCX)      // test rcx, rcx
	b.emitJeLabel(".sync_out_ret")
	b.emitMovRAXData(dataOffArenaCur)
	b.emitX64Memory("Store", x64RAX, x64RCX, 16) // mov [rcx + 16], rax
	b.defineLabel(".sync_out_ret")
	b.emitX64Form("Return")

	// __joss_arena_switch_to(rcx = targetArena or 0 for global)
	b.defineLabel("__joss_arena_switch_to")
	b.emitX64Register("Push", x64R12)    // push r12
	b.emitX64Form("Mov", x64R12, x64RCX) // mov r12, rcx
	b.emitCallLabel("__joss_arena_sync_out")
	b.emitX64Form("Mov", x64RDX, x64R12) // mov rdx, r12
	b.emitMovDataRDX(dataOffActiveArena)
	b.emitX64Form("Test", x64R12, x64R12) // test r12, r12
	b.emitJeLabel(".switch_empty")
	b.emitX64Memory("Load", x64RCX, x64R12, 8) // mov rcx, [r12 + 8] (curChunk)
	b.emitX64Form("Test", x64RCX, x64RCX)      // test rcx, rcx
	b.emitJeLabel(".switch_empty")
	b.emitX64Memory("Load", x64RDX, x64RCX, 16) // mov rdx, [rcx + 16] (curPtr)
	b.emitMovDataRDX(dataOffArenaCur)
	b.emitX64Memory("Load", x64RDX, x64RCX, 8) // mov rdx, [rcx + 8] (endPtr)
	b.emitMovDataRDX(dataOffArenaEnd)
	b.emitX64Register("Pop", x64R12)
	b.emitX64Form("Return") // pop r12; ret
	b.defineLabel(".switch_empty")
	b.emitX64Pair32("Xor32", x64RDX, x64RDX) // xor edx, edx
	b.emitMovDataRDX(dataOffArenaCur)
	b.emitMovDataRDX(dataOffArenaEnd)
	b.emitX64Register("Pop", x64R12)
	b.emitX64Form("Return") // pop r12; ret

	// joss_memory_arena_used_raw() -> rax = used bytes in active (or request) arena
	if b.usesAsync || b.usesExtendedStdlib || b.programUsesAny("joss_memory_arena_used_raw", "joss_req_arena_begin", "req_arena_begin", "joss_req_arena_reset", "req_arena_reset", "joss_req_arena_release", "req_arena_release", "joss_req_arena_pause", "joss_req_arena_resume", "joss_owned_scope_begin", "joss_owned_scope_end", "joss_owned_scope_destroy") {
		b.defineLabel("joss_memory_arena_used_raw")
		b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
		b.emitCallLabel("__joss_arena_sync_out")
		b.emitMovRAXData(dataOffActiveArena)
		b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
		b.emitJneLabel(".arena_used_have")
		b.emitLeaRDXData(dataOffReqArena)
		b.emitX64Form("Mov", x64RAX, x64RDX) // mov rax, rdx
		b.defineLabel(".arena_used_have")
		b.emitX64Form("Mov", x64RDX, x64RAX)        // mov rdx, rax (arena)
		b.emitX64Memory("Load", x64RAX, x64RDX, 16) // mov rax, [rdx + 16] (usedOutsideCurrent)
		b.emitX64Memory("Load", x64RCX, x64RDX, 8)  // mov rcx, [rdx + 8] (curChunk)
		b.emitX64Form("Test", x64RCX, x64RCX)       // test rcx, rcx
		b.emitJeLabel(".arena_used_ret")
		b.emitX64Memory("Load", x64R8, x64RCX, 16) // mov r8, [rcx + 16]
		b.emitX64Form("Subtract", x64R8, x64RCX)   // sub r8, rcx
		b.emitX64Form("SubtractSmall", x64R8, 32)  // sub r8, 32
		b.emitX64Form("Compare64Imm8", x64R8, 0)   // cmp r8, 0
		b.emitJleLabel(".arena_used_ret")
		b.emitX64Form("Add", x64RAX, x64R8) // add rax, r8
		b.defineLabel(".arena_used_ret")
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Form("Return")

		// joss_req_arena_begin() -> 1
		b.defineLabel("joss_req_arena_begin")
		b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
		b.emitLeaRDXData(dataOffReqArena)
		b.emitX64Form("Mov", x64RCX, x64RDX) // mov rcx, rdx
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitX64MoveInt(x64RDX, 1)
		b.emitMovDataRDX(dataOffReqArenaActive)
		if b.sharesRequestArena {
			b.emitMovRAXData(dataOffRequestState)
			b.emitX64Form("Test", x64RAX, x64RAX)
			b.emitJneLabel(".req_begin_state_done")
			b.emitMovDataRDX(dataOffRequestState)
			b.defineLabel(".req_begin_state_done")
		}
		b.emitX64MoveInt(x64RAX, 1)
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Form("Return")

		// joss_req_arena_reset() -> 0 (frees extra chunks, zeroes kept chunk)
		b.defineLabel("joss_req_arena_reset")
		b.emitX64Register("Push", x64RBX, x64R12, x64R13) // push rbx; push r12; push r13
		b.emitX64Form("SubtractSmall", x64RSP, 48)        // sub rsp, 48 (Win64 shadow + 16-byte align)
		b.emitCallLabel("__joss_arena_sync_out")
		if b.sharesRequestArena {
			b.emitCallLabel("__joss_req_promote_if_shared")
		}
		b.emitLeaRDXData(dataOffReqArena)
		b.emitX64Form("Mov", x64R12, x64RDX)       // mov r12, rdx (reqArena)
		b.emitX64Pair32("Xor32", x64R13, x64R13)   // xor r13d, r13d (kept = 0)
		b.emitX64Memory("Load", x64RBX, x64R12, 0) // mov rbx, [r12 + 0] (headChunk)
		b.defineLabel(".req_reset_loop")
		b.emitX64Form("Test", x64RBX, x64RBX) // test rbx, rbx
		b.emitJeLabel(".req_reset_done")
		b.emitX64Memory("Load", x64RCX, x64RBX, 0)   // mov rcx, [rbx + 0] (nxt)
		b.emitX64Memory("Store", x64RCX, x64RSP, 32) // mov [rsp+32], rcx
		b.emitX64Form("Test", x64R13, x64R13)        // test r13, r13
		b.emitJneLabel(".req_reset_free")
		b.emitMovRAXData(dataOffPageBytes)
		b.emitX64Form("CompareWithRegister64Offset8", x64RAX, x64RBX, 24) // cmp [rbx + 24], rax (one page)
		b.emitJneLabel(".req_reset_free")
		b.emitX64Form("Mov", x64R13, x64RBX) // mov r13, rbx (keep first single-page chunk)
		b.emitJmpLabel(".req_reset_next")
		b.defineLabel(".req_reset_free")
		b.emitX64Memory("Address", x64RCX, x64RBX, -24) // mov rcx, rbx
		b.emitX64Memory("Load", x64RDX, x64RBX, 24)     // mov rdx, [rbx + 24]
		b.emitCallLabel("__joss_os_free_pages")
		b.defineLabel(".req_reset_next")
		b.emitX64Memory("Load", x64RBX, x64RSP, 32) // mov rbx, [rsp+32]
		b.emitJmpLabel(".req_reset_loop")
		b.defineLabel(".req_reset_done")
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, 16)
		b.emitX64Form("Word32", 0)            // arena.usedOutsideCurrent = 0
		b.emitX64Form("Test", x64R13, x64R13) // test r13, r13
		b.emitJeLabel(".req_reset_empty")
		b.emitX64Memory("Address", x64RCX, x64R13, 32) // lea rcx, [r13 + 32]
		b.emitX64Memory("Load", x64RDX, x64R13, 16)    // mov rdx, [r13 + 16] (curPtr)
		b.defineLabel(".req_reset_zero_loop")
		b.emitX64Form("Compare", x64RCX, x64RDX) // cmp rcx, rdx
		b.emitJaeLabel(".req_reset_zero_done")
		b.emitX64Form("Write64", x64RCX, 0)  // mov qword ptr [rcx], 0
		b.emitX64Form("AddSmall", x64RCX, 8) // add rcx, 8
		b.emitJmpLabel(".req_reset_zero_loop")
		b.defineLabel(".req_reset_zero_done")
		b.emitX64Form("Write64At", x64R13, 0, 0)       // mov qword ptr [r13 + 0], 0
		b.emitX64Memory("Address", x64RAX, x64R13, 32) // lea rax, [r13 + 32]
		b.emitX64Memory("Store", x64RAX, x64R13, 16)   // mov [r13 + 16], rax
		b.emitX64Memory("Store", x64R13, x64R12, 0)    // mov [r12 + 0], r13
		b.emitX64Memory("Store", x64R13, x64R12, 8)    // mov [r12 + 8], r13
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, 24)
		b.emitX64Form("Word32", 1)
		b.emitMovRAXData(dataOffActiveArena)
		b.emitX64Form("Compare", x64RAX, x64R12) // cmp rax, r12
		b.emitJneLabel(".req_reset_ret")
		b.emitX64Memory("Address", x64RDX, x64R13, 32) // lea rdx, [r13 + 32]
		b.emitMovDataRDX(dataOffArenaCur)
		b.emitX64Memory("Load", x64RDX, x64R13, 8) // mov rdx, [r13 + 8]
		b.emitMovDataRDX(dataOffArenaEnd)
		b.emitJmpLabel(".req_reset_ret")
		b.defineLabel(".req_reset_empty")
		b.emitX64Form("Write64MemoryStack", x64R12, 0)
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, 8)
		b.emitX64Form("Word32", 0)
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, 24)
		b.emitX64Form("Word32", 0)
		b.emitMovRAXData(dataOffActiveArena)
		b.emitX64Form("Compare", x64RAX, x64R12) // cmp rax, r12
		b.emitJneLabel(".req_reset_ret")
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitMovDataRDX(dataOffArenaCur)
		b.emitMovDataRDX(dataOffArenaEnd)
		b.defineLabel(".req_reset_ret")
		b.emitX64Pair32("Xor32", x64RCX, x64RCX) // xor ecx, ecx (global heap)
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitX64Pair32("Xor32", x64RDX, x64RDX) // xor edx, edx
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("AddSmall", x64RSP, 48)
		b.emitX64Register("Pop", x64R13, x64R12, x64RBX)
		b.emitX64Form("Return")

		// joss_req_arena_release() -> 0 (frees all request chunks and switches back to global heap)
		b.defineLabel("joss_req_arena_release")
		b.emitX64Register("Push", x64RBX, x64R12)  // push rbx; push r12
		b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
		if b.sharesRequestArena {
			b.emitCallLabel("__joss_req_promote_if_shared")
		}
		b.emitLeaRDXData(dataOffReqArena)
		b.emitX64Form("Mov", x64R12, x64RDX) // mov r12, rdx
		b.emitMovRAXData(dataOffActiveArena)
		b.emitX64Form("Compare", x64RAX, x64R12) // cmp rax, r12
		b.emitJneLabel(".req_rel_free_loop_init")
		b.emitX64Pair32("Xor32", x64RCX, x64RCX) // xor ecx, ecx
		b.emitCallLabel("__joss_arena_switch_to")
		b.defineLabel(".req_rel_free_loop_init")
		b.emitX64Memory("Load", x64RBX, x64R12, 0) // mov rbx, [r12 + 0]
		b.defineLabel(".req_rel_loop")
		b.emitX64Form("Test", x64RBX, x64RBX)
		b.emitJeLabel(".req_rel_done")
		b.emitX64Memory("Load", x64RCX, x64RBX, 0)
		b.emitX64Memory("Store", x64RCX, x64RSP, 24)
		b.emitX64Memory("Address", x64RCX, x64RBX, -24)
		b.emitX64Memory("Load", x64RDX, x64RBX, 24)
		b.emitCallLabel("__joss_os_free_pages")
		b.emitX64Memory("Load", x64RBX, x64RSP, 24)
		b.emitJmpLabel(".req_rel_loop")
		b.defineLabel(".req_rel_done")
		b.emitX64Form("Write64MemoryStack", x64R12, 0)
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, 8)
		b.emitX64Form("Word32", 0)
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, 16)
		b.emitX64Form("Word32", 0) // arena.usedOutsideCurrent = 0
		b.emitX64Form("Write64MemoryStackOffset8", x64R12, 24)
		b.emitX64Form("Word32", 0)
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Register("Pop", x64R12, x64RBX)
		b.emitX64Form("Return")

		// joss_req_arena_pause() -> bool (0 or 1)
		b.defineLabel("joss_req_arena_pause")
		b.emitMovRAXData(dataOffReqArenaActive)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".req_pause_ret")
		b.emitX64Register("Push", x64RAX)
		b.emitX64Form("SubtractSmall", x64RSP, 32) // push rax; sub rsp, 32
		b.emitX64Pair32("Xor32", x64RCX, x64RCX)   // xor ecx, ecx
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitX64Form("AddSmall", x64RSP, 32)
		b.emitX64Register("Pop", x64RAX) // add rsp, 32; pop rax
		b.defineLabel(".req_pause_ret")
		b.emitX64Form("Return")

		// joss_req_arena_resume(rcx/rdi = previous) -> void
		b.defineLabel("joss_req_arena_resume")
		if b.target.OS != "windows" {
			b.emitX64Form("Mov", x64RCX, x64RDI) // mov rcx, rdi
		}
		b.emitX64Form("Test", x64RCX, x64RCX)
		b.emitJeLabel(".req_resume_ret")
		b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
		b.emitLeaRDXData(dataOffReqArena)
		b.emitX64Form("Mov", x64RCX, x64RDX)
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitX64MoveInt(x64RDX, 1)
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.defineLabel(".req_resume_ret")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return")

		// joss_owned_scope_begin() -> rax = scope handle (one page)
		b.defineLabel("joss_owned_scope_begin")
		b.emitX64Register("Push", x64RBX)
		b.emitX64Form("SubtractSmall", x64RSP, 32) // push rbx; sub rsp, 32
		b.emitMovRAXData(dataOffPageBytes)
		b.emitX64Form("Mov", x64RCX, x64RAX) // mov rcx, rax
		b.emitCallLabel("__joss_os_alloc_pages")
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".scope_begin_done")
		b.emitX64Form("Mov", x64RBX, x64RAX) // mov rbx, rax (scope)
		b.emitMovRDXData(dataOffPageBytes)
		b.emitX64Form("Add", x64RDX, x64RBX)           // add rdx, rbx
		b.emitX64Memory("Store", x64RDX, x64RBX, 56)   // mov [rbx + 56], rdx (endPtr)
		b.emitX64Memory("Address", x64RDX, x64RBX, 80) // lea rdx, [rbx + 80]
		b.emitX64Memory("Store", x64RDX, x64RBX, 64)   // mov [rbx + 64], rdx (curPtr)
		b.emitX64Memory("Address", x64RDX, x64RBX, 48) // lea rdx, [rbx + 48]
		b.emitX64Memory("Store", x64RDX, x64RBX, 8)    // mov [rbx + 8], rdx (curChunk)
		b.emitMovRAXData(dataOffActiveArena)
		b.emitX64Memory("Store", x64RAX, x64RBX, 32) // mov [rbx + 32], rax (prevActiveArena)
		b.emitMovRAXData(dataOffReqArenaActive)
		b.emitX64Memory("Store", x64RAX, x64RBX, 40) // mov [rbx + 40], rax (prevReqArenaActive)
		b.emitX64Form("Mov", x64RCX, x64RBX)         // mov rcx, rbx
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitX64Form("Mov", x64RAX, x64RBX) // mov rax, rbx
		b.defineLabel(".scope_begin_done")
		b.emitX64Form("AddSmall", x64RSP, 32)
		b.emitX64Register("Pop", x64RBX)
		b.emitX64Form("Return")

		// joss_owned_scope_end(rcx/rdi = scope) -> void
		b.defineLabel("joss_owned_scope_end")
		if b.target.OS != "windows" {
			b.emitX64Form("Mov", x64RCX, x64RDI) // mov rcx, rdi
		}
		b.emitX64Form("Test", x64RCX, x64RCX)
		b.emitJeLabel(".scope_end_ret")
		b.emitX64Register("Push", x64RBX)
		b.emitX64Form("SubtractSmall", x64RSP, 32)  // push rbx; sub rsp, 32
		b.emitX64Form("Mov", x64RBX, x64RCX)        // mov rbx, rcx
		b.emitX64Memory("Load", x64RCX, x64RBX, 32) // mov rcx, [rbx + 32]
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitX64Memory("Load", x64RDX, x64RBX, 40) // mov rdx, [rbx + 40]
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.emitX64Form("AddSmall", x64RSP, 32)
		b.emitX64Register("Pop", x64RBX)
		b.defineLabel(".scope_end_ret")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return")

		// joss_owned_scope_destroy(rcx/rdi = scope) -> void
		b.defineLabel("joss_owned_scope_destroy")
		if b.target.OS != "windows" {
			b.emitX64Form("Mov", x64RCX, x64RDI) // mov rcx, rdi
		}
		b.emitX64Form("Test", x64RCX, x64RCX)
		b.emitJeLabel(".scope_destroy_ret")
		b.emitX64Register("Push", x64RBX, x64R12)  // push rbx; push r12
		b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
		b.emitX64Form("Mov", x64R12, x64RCX)       // mov r12, rcx
		b.emitMovRAXData(dataOffActiveArena)
		b.emitX64Form("Compare", x64RAX, x64R12) // cmp rax, r12
		b.emitJneLabel(".scope_destroy_free_chunks")
		b.emitX64Memory("Load", x64RCX, x64R12, 32) // mov rcx, [r12 + 32]
		b.emitCallLabel("__joss_arena_switch_to")
		b.emitX64Memory("Load", x64RDX, x64R12, 40) // mov rdx, [r12 + 40]
		b.emitMovDataRDX(dataOffReqArenaActive)
		b.defineLabel(".scope_destroy_free_chunks")
		b.emitX64Memory("Load", x64RBX, x64R12, 0) // mov rbx, [r12 + 0]
		b.defineLabel(".scope_destroy_loop")
		b.emitX64Form("Test", x64RBX, x64RBX)
		b.emitJeLabel(".scope_destroy_self")
		b.emitX64Memory("Load", x64RCX, x64RBX, 0)
		b.emitX64Memory("Store", x64RCX, x64RSP, 24)
		b.emitX64Memory("Address", x64RCX, x64RBX, -24)
		b.emitX64Memory("Load", x64RDX, x64RBX, 24)
		b.emitCallLabel("__joss_os_free_pages")
		b.emitX64Memory("Load", x64RBX, x64RSP, 24)
		b.emitJmpLabel(".scope_destroy_loop")
		b.defineLabel(".scope_destroy_self")
		b.emitX64Form("Mov", x64RCX, x64R12) // mov rcx, r12
		b.emitMovRDXData(dataOffPageBytes)
		b.emitCallLabel("__joss_os_free_pages")
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Register("Pop", x64R12, x64RBX)
		b.defineLabel(".scope_destroy_ret")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return")
	}

	// __joss_gc_alloc(rcx = alignedSize) -> rax = zeroed payload ptr (with 24-byte GC header)
	b.defineLabel("__joss_gc_alloc")
	b.emitX64Register("Push", x64RBX, x64R12, x64R13) // push rbx; push r12; push r13
	b.emitX64Form("SubtractSmall", x64RSP, 32)        // sub rsp, 32
	b.emitX64Form("Mov", x64RBX, x64RCX)              // mov rbx, rcx (alignedSize)
	b.emitMovRAXData(dataOffGCThreadsStarted)
	b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
	b.emitJeLabel(".gc_alloc_locked")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.defineLabel(".gc_alloc_lock_try")
	b.emitX64MoveInt(x64RAX, 1)
	b.emitX64Form("Exchange32", x64RAX, x64RDX) // mov eax, 1; xchg [rdx], eax
	b.emitX64Pair32("Test32", x64RAX, x64RAX)
	b.emitJeLabel(".gc_alloc_locked")
	b.defineLabel(".gc_alloc_lock_wait")
	b.emitX64Form("Pause")
	b.emitX64Form("CompareMemory", x64RDX, 0) // pause; cmp dword ptr [rdx], 0
	b.emitJneLabel(".gc_alloc_lock_wait")
	b.emitJmpLabel(".gc_alloc_lock_try")
	b.defineLabel(".gc_alloc_locked")
	b.emitX64Form("Compare64Imm32", x64RBX, 0x1000) // cmp rbx, 4096
	b.emitJgLabel(".gc_alloc_large")
	// Scan freelist (up to 16 nodes) for block with payloadSize >= rbx
	b.emitX64Pair32("Xor32", x64R12, x64R12) // xor r12d, r12d (prev = 0)
	b.emitMovRAXData(dataOffGCFreeList)
	b.emitX64MoveInt(x64RCX, 16) // mov ecx, 16 (max steps)
	b.defineLabel(".gc_free_scan")
	b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
	b.emitJeLabel(".gc_alloc_slab")
	b.emitX64Form("CompareWithRegister64Offset8", x64RBX, x64RAX, 8) // cmp [rax + 8], rbx
	b.emitJaeLabel(".gc_free_reuse")
	b.emitX64Form("Mov", x64R12, x64RAX)       // mov r12, rax
	b.emitX64Memory("Load", x64RAX, x64RAX, 0) // mov rax, [rax + 0]
	b.emitX64Form("Decrement32", x64RCX)       // dec ecx
	b.emitJneLabel(".gc_free_scan")
	b.emitJmpLabel(".gc_alloc_slab")
	b.defineLabel(".gc_free_reuse")
	b.emitX64Memory("Load", x64RDX, x64RAX, 0) // mov rdx, [rax + 0] (nxt)
	b.emitX64Form("Test", x64R12, x64R12)      // test r12, r12
	b.emitJneLabel(".gc_free_unlink_prev")
	b.emitMovDataRDX(dataOffGCFreeList)
	b.emitJmpLabel(".gc_free_zero")
	b.defineLabel(".gc_free_unlink_prev")
	b.emitX64Memory("Store", x64RDX, x64R12, 0) // mov [r12 + 0], rdx
	b.defineLabel(".gc_free_zero")
	b.emitX64Form("Write64At", x64RAX, 16, 0)      // mov qword ptr [rax + 16], 0 (new object)
	b.emitX64Memory("Address", x64RCX, x64RAX, 24) // lea rcx, [rax + 24]
	b.emitMovRDXData(dataOffGCBytesReusable)
	b.emitX64Form("SubtractFromMemory", x64RDX, x64RAX, 8) // sub rdx, [rax + 8]
	b.emitMovDataRDX(dataOffGCBytesReusable)
	b.emitX64Memory("Load", x64RDX, x64RAX, 8) // mov rdx, [rax + 8]
	b.emitX64Form("Add", x64RDX, x64RCX)       // add rdx, rcx (end)
	b.defineLabel(".gc_free_zero_loop")
	b.emitX64Form("Compare", x64RCX, x64RDX)
	b.emitJaeLabel(".gc_alloc_link")
	b.emitX64Form("Write64", x64RCX, 0)
	b.emitX64Form("AddSmall", x64RCX, 8)
	b.emitJmpLabel(".gc_free_zero_loop")

	b.defineLabel(".gc_alloc_slab")
	b.emitX64Memory("Address", x64R13, x64RBX, 24) // lea r13, [rbx + 24] (total)
	b.emitMovRAXData(dataOffGCSlabCur)
	b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
	b.emitJeLabel(".gc_slab_refill")
	b.emitX64Form("AddressIndexed1", x64RDX, x64RAX, x64R13) // lea rdx, [rax + r13]
	b.ripReference("load", x64R8, machineReloc{kind: relocData, targetOff: dataOffGCSlabEnd})
	b.emitX64Form("Compare", x64RDX, x64R8) // cmp rdx, r8
	b.emitJaLabel(".gc_slab_refill")
	b.emitMovDataRDX(dataOffGCSlabCur)
	b.emitX64Memory("Store", x64RBX, x64RAX, 8) // mov [rax + 8], rbx
	b.emitX64Form("Write64At", x64RAX, 16, 0)   // mov qword ptr [rax + 16], 0
	b.emitJmpLabel(".gc_alloc_link")

	b.defineLabel(".gc_slab_refill")
	b.emitX64MoveInt(x64RCX, 0x40000) // mov ecx, 0x40000
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitMovRDXData(dataOffGCBytesReserved)
	b.emitX64Form("Add64Imm32", x64RDX, 0x40000) // add rdx, 0x40000
	b.emitMovDataRDX(dataOffGCBytesReserved)
	b.emitX64Form("AddressIndexed1", x64RDX, x64RAX, x64R13) // lea rdx, [rax + r13]
	b.emitMovDataRDX(dataOffGCSlabCur)
	b.emitX64Memory("Address", x64RDX, x64RAX, 262144) // lea rdx, [rax + 0x40000]
	b.emitMovDataRDX(dataOffGCSlabEnd)
	b.emitX64Memory("Store", x64RBX, x64RAX, 8) // mov [rax + 8], rbx
	b.emitX64Form("Write64At", x64RAX, 16, 0)   // mov qword ptr [rax + 16], 0
	b.emitJmpLabel(".gc_alloc_link")

	b.defineLabel(".gc_alloc_large")
	b.emitX64Memory("Address", x64RCX, x64RBX, 24) // lea rcx, [rbx + 24]
	b.emitRoundUpToNativePage()
	b.emitX64Form("Mov", x64RBX, x64RCX) // mov rbx, rcx (totalAlloc)
	b.emitCallLabel("__joss_os_alloc_pages")
	b.emitMovRDXData(dataOffGCBytesReserved)
	b.emitX64Form("Add", x64RDX, x64RBX) // add rdx, rbx
	b.emitMovDataRDX(dataOffGCBytesReserved)
	b.emitX64Form("SubtractSmall", x64RBX, 24)  // sub rbx, 24 (payloadSize)
	b.emitX64Memory("Store", x64RBX, x64RAX, 8) // mov [rax + 8], rbx
	b.emitX64Form("Write64At", x64RAX, 16, 2)   // mov qword ptr [rax + 16], 2 (dedicated OS pages)

	b.defineLabel(".gc_alloc_link")
	b.emitX64Form("Mov", x64RDX, x64RAX) // mov rdx, rax
	b.emitMovRAXData(dataOffGCHead)
	b.emitX64Memory("Store", x64RAX, x64RDX, 0) // mov [rdx + 0], rax
	b.emitMovDataRDX(dataOffGCHead)
	b.emitX64Form("Mov", x64R12, x64RDX) // mov r12, rdx (hdr)
	b.emitMovRAXData(dataOffGCObjectsLive)
	b.emitX64Form("Increment", x64RAX)
	b.emitX64Form("Mov", x64RDX, x64RAX)
	b.emitMovDataRDX(dataOffGCObjectsLive)
	b.emitMovRAXData(dataOffGCBytesLive)
	b.emitX64Form("AddMemory64StackOffset8", x64RAX, x64R12, 8) // add rax, [r12 + 8]
	b.emitX64Form("Mov", x64RDX, x64RAX)
	b.emitMovDataRDX(dataOffGCBytesLive)
	b.emitMovRAXData(dataOffGCBytesAllocated)
	b.emitX64Form("AddMemory64StackOffset8", x64RAX, x64R12, 8) // add rax, [r12+8] (payload size)
	b.emitX64Form("Mov", x64RDX, x64RAX)
	b.emitMovDataRDX(dataOffGCBytesAllocated)
	b.emitMovRAXData(dataOffGCTotalAllocs)
	b.emitX64Form("Increment", x64RAX)
	b.emitX64Form("Mov", x64RDX, x64RAX)
	b.emitMovDataRDX(dataOffGCTotalAllocs)
	b.emitMovRAXData(dataOffGCThreadsStarted)
	b.emitX64Form("Test", x64RAX, x64RAX)
	b.emitJeLabel(".gc_alloc_return")
	b.emitLeaRDXData(dataOffGCAllocLock)
	b.emitX64Form("Write32", x64RDX, 0) // mov dword ptr [rdx], 0 (release)
	b.defineLabel(".gc_alloc_return")
	b.emitX64Memory("Address", x64RAX, x64R12, 24) // lea rax, [r12 + 24]
	b.emitX64Form("AddSmall", x64RSP, 32)
	b.emitX64Register("Pop", x64R13, x64R12, x64RBX)
	b.emitX64Form("Return")

	indexedGC := hasProgramFunction(b.prog, "__joss_gc_mark_native")
	if !indexedGC {
		// __joss_gc_mark_ptr(rcx = candidate, rdx = depth)
		b.defineLabel("__joss_gc_mark_ptr")
		b.emitX64Form("Compare64Imm32", x64RCX, 0x400000) // cmp rcx, 0x400000
		b.emitJlLabel(".gc_mark_ret")
		b.emitX64Form("Mov", x64RAX, x64RCX)    // mov rax, rcx
		b.emitX64Form("ShiftRight", x64RAX, 48) // shr rax, 48
		b.emitX64Form("Test", x64RAX, x64RAX)   // test rax, rax
		b.emitJneLabel(".gc_mark_ret")
		b.emitMovRAXData(dataOffGCHead)
		b.defineLabel(".gc_mark_find_loop")
		b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
		b.emitJeLabel(".gc_mark_ret")
		b.emitX64Memory("Address", x64R8, x64RAX, 24) // lea r8, [rax + 24]
		b.emitX64Form("Compare", x64RCX, x64R8)       // cmp rcx, r8
		b.emitJbLabel(".gc_mark_find_next")
		b.emitX64Form("Mov", x64R9, x64R8)                    // mov r9, r8
		b.emitX64Form("AddMemory64Offset8", x64R9, x64RAX, 8) // add r9, [rax + 8]
		b.emitX64Form("Compare", x64RCX, x64R9)               // cmp rcx, r9
		b.emitJaeLabel(".gc_mark_find_next")
		b.emitX64Form("Test64Offset8", x64RAX, 16, 1) // test qword ptr [rax + 16], 1
		b.emitJneLabel(".gc_mark_ret")
		b.emitX64Form("Or64MemoryOffset8", x64RAX, 16, 1) // or qword ptr [rax + 16], 1
		b.emitX64Form("Test64Offset8", x64RAX, 16, uint32(nativeGCBytesFlag))
		b.emitJneLabel(".gc_mark_ret")
		b.emitX64Form("Compare64Imm8", x64RDX, 24) // cmp rdx, 24
		b.emitJaeLabel(".gc_mark_ret")
		b.emitX64Register("Push", x64RBX, x64R12, x64R13) // push rbx; push r12; push r13
		b.emitX64Form("SubtractSmall", x64RSP, 32)        // sub rsp, 32
		b.emitX64Form("Mov", x64RBX, x64R8)               // mov rbx, r8 (cur)
		b.emitX64Form("Mov", x64R12, x64R9)               // mov r12, r9 (end)
		b.emitX64Memory("Address", x64R13, x64RDX, 1)     // lea r13, [rdx + 1]
		b.defineLabel(".gc_mark_scan_children")
		b.emitX64Memory("Address", x64RAX, x64RBX, 8) // lea rax, [rbx + 8]
		b.emitX64Form("Compare", x64RAX, x64R12)      // cmp rax, r12
		b.emitJaLabel(".gc_mark_scan_done")
		b.emitX64Memory("Load", x64RCX, x64RBX, 0) // mov rcx, [rbx]
		b.emitX64Form("Mov", x64RDX, x64R13)       // mov rdx, r13
		b.emitCallLabel("__joss_gc_mark_ptr")
		b.emitX64Form("AddSmall", x64RBX, 8) // add rbx, 8
		b.emitJmpLabel(".gc_mark_scan_children")
		b.defineLabel(".gc_mark_scan_done")
		b.emitX64Form("AddSmall", x64RSP, 32)
		b.emitX64Register("Pop", x64R13, x64R12, x64RBX)
		b.defineLabel(".gc_mark_ret")
		b.emitX64Form("Return")
		b.defineLabel(".gc_mark_find_next")
		b.emitX64Memory("Load", x64RAX, x64RAX, 0) // mov rax, [rax + 0]
		b.emitJmpLabel(".gc_mark_find_loop")
	}

	// joss_memory_gc_collect_raw() -> rax = freed object count
	if b.usesExtendedStdlib || b.programUsesAny("joss_memory_gc_collect_raw", "joss_memory_gc_stat_raw") {
		const gcRootFrame = 0x78 // shadow space, two arguments, four root ranges, alignment
		parkedGC := b.usesAsync && indexedGC
		pacingGC := hasProgramFunction(b.prog, "__joss_gc_pace_native")
		b.defineLabel("joss_memory_gc_collect_raw")
		if parkedGC {
			b.emitMovRAXData(dataOffGCWorkerFuture) // only the entry thread coordinates
		} else {
			b.emitMovRAXData(dataOffGCActiveThreads)
		}
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJneLabel(".gc_collect_unavailable")
		b.emitMovRAXData(dataOffActiveArena)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJneLabel(".gc_collect_unavailable")
		b.emitMovRAXData(dataOffRequestState)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJneLabel(".gc_collect_unavailable")
		b.emitMovRAXData(dataOffGCCollecting)
		b.emitX64Form("Test", x64RAX, x64RAX)
		b.emitJeLabel(".gc_collect_go")
		b.defineLabel(".gc_collect_unavailable")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return")
		b.defineLabel(".gc_collect_go")
		if parkedGC {
			b.emitGCParkedLock(".gc_collect_lock")
			b.emitMovRAXData(dataOffGCActiveThreads)
			b.emitLeaRDXData(dataOffGCParkedCount)
			b.emitX64Form("CompareWithMemory64", x64RAX, x64RDX) // cmp rax, [rdx]
			b.emitJeLabel(".gc_collect_all_parked")
			b.emitGCParkedUnlock()
			b.emitJmpLabel(".gc_collect_unavailable")
			b.defineLabel(".gc_collect_all_parked")
		}
		b.emitX64MoveInt(x64RDX, 1)
		b.emitMovDataRDX(dataOffGCCollecting)
		b.emitX64Register("Push", x64RBX, x64RBP, x64RSI, x64RDI, x64R12, x64R13, x64R14, x64R15) // 8 pushes
		b.emitX64Form("Subtract64Imm8", x64RSP, uint32(gcRootFrame))
		if pacingGC {
			b.emitCallLabel(gcClockLabel)
			b.emitMovDataRAX(dataOffGCStartedNS)
		}
		if indexedGC {
			b.emitMovRAXData(dataOffGCParkedHead)
			b.emitX64Memory("Store", x64RAX, x64RSP, 32) // argument 5, parked head
			b.emitMovRAXData(dataOffGCParkedCount)
			b.emitX64Memory("Store", x64RAX, x64RSP, 40) // argument 6, parked count
			b.emitX64Memory("Store", x64RSP, x64RSP, 48) // stack low [rsp+48] = rsp
			b.emitMovRAXData(dataOffStackBottom)
			b.emitX64Memory("Store", x64RAX, x64RSP, 56) // stack high
			b.emitLeaRDXData(nativeGlobalDataStart)
			b.emitX64Memory("Store", x64RDX, x64RSP, 64)
			b.emitLeaRDXData(dataFixedSize)
			b.emitX64Memory("Store", x64RDX, x64RSP, 72)
			b.emitLeaRDXData(dataOffGranDBTables)
			b.emitX64Memory("Store", x64RDX, x64RSP, 80)
			b.emitLeaRDXData(dataOffGCThreadsStarted)
			b.emitX64Memory("Store", x64RDX, x64RSP, 88)
			b.emitLeaRDXData(dataOffTaskRoots)
			b.emitX64Memory("Store", x64RDX, x64RSP, 96)
			b.emitLeaRDXData(dataOffTaskRootsEnd)
			b.emitX64Memory("Store", x64RDX, x64RSP, 104)
			b.emitMovRCXData(dataOffGCHead)
			b.emitMovRDXData(dataOffGCObjectsLive)
			b.emitX64Memory("Address", x64R8, x64RSP, 48) // lea r8, [rsp+48]
			b.emitX64MoveInt(x64R9, 4)                    // mov r9d, 4 root ranges
			b.emitCallLabel("fn___joss_gc_mark_native")
			b.emitX64Form("Test", x64RAX, x64RAX)
			b.emitJeLabel(".gc_collect_abort")
		} else {
			// Scan stack [rsp .. dataOffStackBottom]
			b.emitX64Form("Mov", x64R12, x64RSP) // mov r12, rsp
			b.emitMovRAXData(dataOffStackBottom)
			b.emitX64Form("Mov", x64R13, x64RAX) // mov r13, rax
			b.defineLabel(".gc_scan_stack_loop")
			b.emitX64Form("Compare", x64R12, x64R13) // cmp r12, r13
			b.emitJaeLabel(".gc_scan_globals")
			b.emitX64Memory("Load", x64RCX, x64R12, 0) // mov rcx, [r12]
			b.emitX64Pair32("Xor32", x64RDX, x64RDX)   // xor edx, edx
			b.emitCallLabel("__joss_gc_mark_ptr")
			b.emitX64Form("AddSmall", x64R12, 8) // add r12, 8
			b.emitJmpLabel(".gc_scan_stack_loop")
			// Scan global data [nativeGlobalDataStart .. dataFixedSize]
			b.defineLabel(".gc_scan_globals")
			b.emitLeaRDXData(nativeGlobalDataStart)
			b.emitX64Form("Mov", x64R12, x64RDX) // mov r12, rdx
			b.emitLeaRDXData(dataFixedSize)
			b.emitX64Form("Mov", x64R13, x64RDX) // mov r13, rdx
			b.defineLabel(".gc_scan_global_loop")
			b.emitX64Form("Compare", x64R12, x64R13)
			b.emitJaeLabel(".gc_scan_rt_roots")
			b.emitX64Memory("Load", x64RCX, x64R12, 0)
			b.emitX64Pair32("Xor32", x64RDX, x64RDX)
			b.emitCallLabel("__joss_gc_mark_ptr")
			b.emitX64Form("AddSmall", x64R12, 8)
			b.emitJmpLabel(".gc_scan_global_loop")
			b.defineLabel(".gc_scan_rt_roots")
			for offset := dataOffTaskRoots; offset < dataOffTaskRootsEnd; offset += 8 {
				b.emitMovRCXData(offset)
				b.emitX64Pair32("Xor32", x64RDX, x64RDX)
				b.emitCallLabel("__joss_gc_mark_ptr")
			}
			b.emitLeaRDXData(dataOffGranDBTables)
			b.emitX64Form("Mov", x64R12, x64RDX)
			b.emitLeaRDXData(dataOffGCThreadsStarted)
			b.emitX64Form("Mov", x64R13, x64RDX)
			b.defineLabel(".gc_scan_rt_loop")
			b.emitX64Form("Compare", x64R12, x64R13)
			b.emitJaeLabel(".gc_sweep_start")
			b.emitX64Memory("Load", x64RCX, x64R12, 0)
			b.emitX64Pair32("Xor32", x64RDX, x64RDX)
			b.emitCallLabel("__joss_gc_mark_ptr")
			b.emitX64Form("AddSmall", x64R12, 8)
			b.emitJmpLabel(".gc_scan_rt_loop")
		}

		// Sweep phase: r12 = prev, rbx = cur, r13 = freedCount
		b.defineLabel(".gc_sweep_start")
		b.emitMovRAXData(dataOffGCBytesLive)
		b.emitX64Form("Mov", x64R14, x64RAX)     // r14 = bytes before sweep
		b.emitX64Pair32("Xor32", x64R12, x64R12) // xor r12d, r12d
		b.emitX64Pair32("Xor32", x64R13, x64R13) // xor r13d, r13d
		b.emitMovRAXData(dataOffGCHead)
		b.emitX64Form("Mov", x64RBX, x64RAX) // mov rbx, rax
		b.defineLabel(".gc_sweep_loop")
		b.emitX64Form("Test", x64RBX, x64RBX)
		b.emitJeLabel(".gc_sweep_done")
		b.emitX64Memory("Load", x64RCX, x64RBX, 0)   // mov rcx, [rbx + 0] (nxt)
		b.emitX64Memory("Store", x64RCX, x64RSP, 32) // mov [rsp+32], rcx
		b.emitX64Form("Test64Offset8", x64RBX, 16, 1)
		b.emitJeLabel(".gc_sweep_unmarked")
		// Marked: clear bit 0, advance prev
		b.emitX64Form("And64MemoryOffset8", x64RBX, 16, 254) // and qword ptr [rbx + 16], -2
		b.emitX64Form("Mov", x64R12, x64RBX)                 // mov r12, rbx
		b.emitJmpLabel(".gc_sweep_next")
		b.defineLabel(".gc_sweep_unmarked")
		b.emitX64Form("Mov", x64RDX, x64RCX)  // mov rdx, rcx (nxt)
		b.emitX64Form("Test", x64R12, x64R12) // test r12, r12
		b.emitJneLabel(".gc_sweep_unlink_prev")
		b.emitMovDataRDX(dataOffGCHead)
		b.emitJmpLabel(".gc_sweep_update_stats")
		b.defineLabel(".gc_sweep_unlink_prev")
		b.emitX64Memory("Store", x64RDX, x64R12, 0) // mov [r12 + 0], rdx
		b.defineLabel(".gc_sweep_update_stats")
		if b.hasRelocTarget("fn_async", "fn_await", "__joss_thread_trampoline") {
			b.emitX64Form("Test64Offset8", x64RBX, 16, uint32(nativeGCFutureFlag))
			b.emitJeLabel(".gc_sweep_update_counters")
			b.emitX64Memory("Address", x64RCX, x64RBX, 24) // lea rcx, [rbx + 24] (Future payload)
			b.emitCallLabel("__joss_future_join")
			b.defineLabel(".gc_sweep_update_counters")
		}
		b.emitX64Form("Increment", x64R13) // inc r13 (freedCount++)
		b.emitMovRAXData(dataOffGCObjectsLive)
		b.emitX64Form("Decrement", x64RAX)
		b.emitX64Form("Mov", x64RDX, x64RAX)
		b.emitMovDataRDX(dataOffGCObjectsLive)
		b.emitMovRAXData(dataOffGCBytesLive)
		b.emitX64Form("SubtractFromMemory", x64RAX, x64RBX, 8) // sub rax, [rbx + 8]
		b.emitX64Form("Mov", x64RDX, x64RAX)
		b.emitMovDataRDX(dataOffGCBytesLive)
		b.emitMovRAXData(dataOffGCTotalFreed)
		b.emitX64Form("AddMemory64Offset8", x64RAX, x64RBX, 8) // add rax, [rbx + 8]
		b.emitX64Form("Mov", x64RDX, x64RAX)
		b.emitMovDataRDX(dataOffGCTotalFreed)
		b.emitX64Form("Test64Offset8", x64RBX, 16, 2) // dedicated OS pages?
		b.emitJeLabel(".gc_sweep_to_freelist")
		b.emitX64Form("Mov", x64RCX, x64RBX)         // mov rcx, rbx
		b.emitX64Memory("Load", x64RDX, x64RBX, 8)   // mov rdx, [rbx + 8]
		b.emitX64Form("AddSmall", x64RDX, 24)        // add rdx, 24
		b.emitX64Memory("Store", x64RDX, x64RSP, 80) // mov [rsp + 80], rdx
		b.emitCallLabel("__joss_os_free_pages")
		b.emitX64Pair32("Test32", x64RAX, x64RAX) // test eax, eax
		b.emitJeLabel(".gc_sweep_next")
		b.emitX64Memory("Load", x64RCX, x64RSP, 80) // mov rcx, [rsp + 80]
		b.emitMovRDXData(dataOffGCBytesReserved)
		b.emitX64Form("Subtract", x64RDX, x64RCX) // sub rdx, rcx
		b.emitMovDataRDX(dataOffGCBytesReserved)
		b.emitMovRDXData(dataOffGCBytesReleased)
		b.emitX64Form("Add", x64RDX, x64RCX) // add rdx, rcx
		b.emitMovDataRDX(dataOffGCBytesReleased)
		b.emitJmpLabel(".gc_sweep_next")
		b.defineLabel(".gc_sweep_to_freelist")
		b.emitMovRDXData(dataOffGCBytesReusable)
		b.emitX64Form("AddMemory64Offset8", x64RDX, x64RBX, 8) // add rdx, [rbx + 8]
		b.emitMovDataRDX(dataOffGCBytesReusable)
		b.emitMovRAXData(dataOffGCFreeList)
		b.emitX64Memory("Store", x64RAX, x64RBX, 0) // mov [rbx + 0], rax
		b.emitX64Form("Mov", x64RDX, x64RBX)        // mov rdx, rbx
		b.emitMovDataRDX(dataOffGCFreeList)
		b.defineLabel(".gc_sweep_next")
		b.emitX64Memory("Load", x64RBX, x64RSP, 32) // mov rbx, [rsp+32]
		b.emitJmpLabel(".gc_sweep_loop")

		b.defineLabel(".gc_sweep_done")
		b.emitMovRAXData(dataOffGCCollections)
		b.emitX64Form("Increment", x64RAX)
		b.emitX64Form("Mov", x64RDX, x64RAX)
		b.emitMovDataRDX(dataOffGCCollections)
		if pacingGC {
			b.emitCallLabel(gcHeadroomLabel)
			b.emitMovDataRAX(dataOffGCSystemHeadroom)
			b.emitMovRAXData(dataOffGCBytesAllocated)
			b.emitMovDataRAX(dataOffGCSampledAlloc)
			b.emitGCPauseCounters()
		}
		b.emitMovRAXData(dataOffGCBytesLive)
		if pacingGC {
			b.emitLeaRDXData(dataOffGCStartedNS)
			b.emitX64Memory("Store", x64RDX, x64RSP, 32) // fifth argument = pacing sample
			b.emitX64Form("Mov", x64RCX, x64RAX)         // rcx = live
			b.emitMovRAXData(dataOffGCThreshold)
			b.emitX64Form("Mov", x64RDX, x64R14)
			b.emitX64Form("Mov", x64R8, x64RAX) // rdx = before, r8 = previous goal
			b.emitMovRAXData(dataOffPageBytes)
			b.emitX64Form("Mov", x64R9, x64RAX) // mov r9, rax (allocator page size)
			b.emitCallLabel("fn___joss_gc_pace_native")
		}
		b.emitX64Form("Mov", x64RDX, x64RAX)
		b.emitMovDataRDX(dataOffGCThreshold)
		b.emitJmpLabel(".gc_collect_exit")
		b.defineLabel(".gc_collect_abort")
		b.emitX64Pair32("Xor32", x64R13, x64R13) // no sweep took place
		b.defineLabel(".gc_collect_exit")
		b.emitX64Pair32("Xor32", x64RDX, x64RDX)
		b.emitMovDataRDX(dataOffGCCollecting)
		if parkedGC {
			b.emitGCParkedUnlock()
		}
		b.emitX64Form("Mov", x64RAX, x64R13) // mov rax, r13 (freedCount)
		b.emitX64Form("Add64Imm8", x64RSP, uint32(gcRootFrame))
		b.emitX64Register("Pop", x64R15, x64R14, x64R13, x64R12, x64RDI, x64RSI, x64RBP, x64RBX)
		b.emitX64Form("Return")

		// joss_memory_gc_stat_raw(rcx/rdi = idx) -> rax
		b.defineLabel("joss_memory_gc_stat_raw")
		if b.target.OS != "windows" {
			b.emitX64Form("Mov", x64RCX, x64RDI) // mov rcx, rdi
		}
		for idx := range nativeGCStatOffsets {
			b.emitX64Form("Compare64Imm8", x64RCX, uint32(byte(idx))) // cmp rcx, index
			b.emitJeLabel(fmt.Sprintf(".gc_stat_%d", idx))
		}
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return")
		for idx, offset := range nativeGCStatOffsets {
			b.defineLabel(fmt.Sprintf(".gc_stat_%d", idx))
			b.emitMovRAXData(offset)
			b.emitX64Form("Return")
		}
		if pacingGC {
			if b.target.OS == "darwin" {
				b.emitDarwinGCClock()
			} else {
				b.emitX64MonotonicClock(gcClockLabel)
			}
			b.emitGCSystemHeadroom()
		}
	}

	// joss_memory_rss_raw() -> rax = real process RSS in bytes
	if b.usesExtendedStdlib || b.programUsesAny("joss_memory_rss_raw") {
		b.defineLabel("joss_memory_rss_raw")
		if b.target.OS == "windows" {
			b.emitX64Form("SubtractSmall", x64RSP, 104) // sub rsp, 104
			b.emitMovRAXData(dataOffK32GetProcMem)
			b.emitX64Form("Test", x64RAX, x64RAX)
			b.emitJeLabel(".rss_win_fallback")
			b.emitX64Form("Write32MemoryStackOffset8", x64RSP, 32, 72) // mov dword ptr [rsp+32], 72
			b.emitX64Form("Set64", x64RCX, 0xffffffff)                 // mov rcx, -1
			b.emitX64Memory("Address", x64RDX, x64RSP, 32)             // lea rdx, [rsp+32]
			b.emitX64MoveInt(x64R8, 72)                                // mov r8d, 72
			b.emitX64Register("Call", x64RAX)                          // call rax
			b.emitX64Pair32("Test32", x64RAX, x64RAX)
			b.emitJeLabel(".rss_win_fallback")
			b.emitX64Memory("Load", x64RAX, x64RSP, 48) // mov rax, [rsp+32+16] (WorkingSetSize)
			b.emitX64Form("AddSmall", x64RSP, 104)
			b.emitX64Form("Return")
			b.defineLabel(".rss_win_fallback")
			b.emitX64Form("AddSmall", x64RSP, 104)
		} else if b.target.OS == "darwin" && b.programUsesAny("joss_memory_rss_raw") {
			b.emitDarwinResidentMemory()
		} else if b.target.OS == "linux" || b.target.OS == "android" {
			b.emitX64Register("Push", x64RBX, x64RSI, x64RDI) // push rbx; push rsi; push rdi
			b.emitX64Form("Subtract64Imm32", x64RSP, 136)     // sub rsp, 136
			b.emitX64MoveInt(x64RDI, 0xffffff9c)              // mov edi, -100 (AT_FDCWD)
			b.emitLeaRSIString("/proc/self/statm")
			b.emitX64Pair32("Xor32", x64RDX, x64RDX) // xor edx, edx
			b.emitX64Pair32("Xor32", x64R10, x64R10) // xor r10d, r10d
			b.emitX64MoveInt(x64RAX, 257)            // mov eax, 257 (SYS_openat)
			b.emitX64Form("Syscall")
			b.emitX64Form("Compare64Imm8", x64RAX, 0)
			b.emitJlLabel(".rss_linux_fallback")
			b.emitX64Form("Mov", x64RBX, x64RAX)     // mov rbx, rax (fd)
			b.emitX64Form("Mov", x64RDI, x64RBX)     // mov rdi, rbx
			b.emitX64Form("Mov", x64RSI, x64RSP)     // mov rsi, rsp
			b.emitX64MoveInt(x64RDX, 127)            // mov edx, 127
			b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax (SYS_read)
			b.emitX64Form("Syscall")
			b.emitX64Form("Mov", x64RBX, x64RAX) // mov rbx, rax (bytesRead)
			b.emitX64MoveInt(x64RAX, 3)          // mov eax, 3 (SYS_close)
			b.emitX64Form("Syscall")
			b.emitX64Form("Compare64Imm8", x64RBX, 0)
			b.emitJleLabel(".rss_linux_fallback")
			b.emitX64Form("StoreOctetIndexed", x64RSP, x64RBX, 0) // mov byte ptr [rsp+rbx], 0
			b.emitX64Form("Mov", x64RSI, x64RSP)                  // mov rsi, rsp
			// Skip first field (size)
			b.defineLabel(".rss_skip_f1")
			b.emitX64Form("ZeroExtendByte32", x64RAX, x64RSI)
			b.emitX64Form("CompareAL", 32)
			b.emitJleLabel(".rss_skip_ws")
			b.emitX64Form("Increment", x64RSI)
			b.emitJmpLabel(".rss_skip_f1")
			b.defineLabel(".rss_skip_ws")
			b.emitX64Form("ZeroExtendByte32", x64RAX, x64RSI)
			b.emitX64Form("TestByte32Pair", x64RAX, x64RAX)
			b.emitJeLabel(".rss_linux_fallback")
			b.emitX64Form("CompareAL", 32)
			b.emitJaLabel(".rss_parse_f2")
			b.emitX64Form("Increment", x64RSI)
			b.emitJmpLabel(".rss_skip_ws")
			b.defineLabel(".rss_parse_f2")
			b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
			b.defineLabel(".rss_f2_loop")
			b.emitX64Form("ZeroExtendByte32", x64RDX, x64RSI)
			b.emitX64Form("SubtractOctet32Register", x64RDX, 48)
			b.emitX64Form("CompareByte", x64RDX, 9)
			b.emitJaLabel(".rss_f2_done")
			b.emitX64Form("MultiplySmall", x64RAX, x64RAX, 10)
			b.emitX64Form("Add", x64RAX, x64RDX)
			b.emitX64Form("Increment", x64RSI)
			b.emitJmpLabel(".rss_f2_loop")
			b.defineLabel(".rss_f2_done")
			b.emitMovRDXData(dataOffPageBytes)
			b.emitX64Form("Multiply", x64RAX, x64RDX) // imul rax, rdx (pages * page bytes)
			b.emitX64Form("Add64Imm32", x64RSP, 136)
			b.emitX64Register("Pop", x64RDI, x64RSI, x64RBX)
			b.emitX64Form("Return")
			b.defineLabel(".rss_linux_fallback")
			b.emitX64Form("Add64Imm32", x64RSP, 136)
			b.emitX64Register("Pop", x64RDI, x64RSI, x64RBX)
		}
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return") // RSS unavailable
	}

	// joss_csprng_bytes(output, length) -> 0 on success
	if b.usesExtendedStdlib || b.programUsesAny("joss_csprng_bytes") {
		b.defineLabel("joss_csprng_bytes")
		if b.target.OS == "windows" {
			b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
			b.emitX64Form("Mov", x64R8, x64RDX)        // mov r8, rdx (cbBuffer = length)
			b.emitX64Form("Mov", x64RDX, x64RCX)       // mov rdx, rcx (pbBuffer = output)
			b.emitX64Pair32("Xor32", x64RCX, x64RCX)   // xor ecx, ecx (hAlgorithm = NULL)
			b.emitX64MoveInt(x64R9, 2)                 // mov r9d, 2 (BCRYPT_USE_SYSTEM_PREFERRED_RNG)
			key := b.registerDynamicImport("bcrypt.dll", "BCryptGenRandom")
			b.ripReference("import", 0, machineReloc{kind: relocDynamicIAT, dynamicIATKey: key})
			b.emitX64Form("AddSmall", x64RSP, 40)
			b.emitX64Form("Return")
		} else if b.target.OS == "linux" || b.target.OS == "android" {
			// sys_getrandom(rdi = buf, rsi = buflen, rdx = flags=0) = 318
			b.emitX64Pair32("Xor32", x64RDX, x64RDX) // xor edx, edx
			b.emitX64MoveInt(x64RAX, 318)
			b.emitX64Form("Syscall")                 // mov eax, 318; syscall
			b.emitX64Form("Compare", x64RAX, x64RSI) // cmp rax, rsi
			b.emitX64Form("SetNotEqual32", x64RAX)   // setne al
			b.emitX64Form("ZeroExtendByte32Pair", x64RAX, x64RAX)
			b.emitX64Form("Return") // movzx eax, al; ret
		} else if b.target.OS == "darwin" {
			// Darwin: arc4random_buf(rdi = buf, rsi = buflen) from libSystem
			b.emitX64Form("SubtractSmall", x64RSP, 8) // sub rsp, 8 (align stack to 16)
			key := b.registerDynamicImport("/usr/lib/libSystem.B.dylib", "arc4random_buf")
			b.ripReference("import", 0, machineReloc{kind: relocDynamicIAT, dynamicIATKey: key})
			b.emitX64Form("AddSmall", x64RSP, 8) // add rsp, 8
			b.emitX64Pair32("Xor32", x64RAX, x64RAX)
			b.emitX64Form("Return")
		} else {
			b.emitX64MoveInt(x64RAX, 1)
			b.emitX64Form("Return") // mov eax, 1; ret
		}
	}

	// joss_bcrypt_verify_raw(hash, password) -> 0
	if b.usesExtendedStdlib {
		b.defineLabel("joss_bcrypt_verify_raw")
		b.emitX64Pair32("Xor32", x64RAX, x64RAX)
		b.emitX64Form("Return")
	}

	// fn_Mutex_new() -> rax = 16-byte zeroed persistent mutex handle
	if b.usesExtendedStdlib || b.programUsesAny("fn_Mutex_new", "fn_Mutex_lock", "fn_Mutex_unlock", "joss_channel_lock_new") {
		b.defineLabel("fn_Mutex_new")
		b.emitX64Form("SubtractSmall", x64RSP, 40) // sub rsp, 40
		b.emitX64MoveInt(x64RCX, 16)               // mov ecx, 16
		if b.target.OS != "windows" {
			b.emitX64MoveInt(x64RDI, 16) // mov edi, 16
		}
		b.emitCallLabel("__joss_gc_alloc")
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Form("Return") // add rsp, 40; ret

		abi := "windows"
		if b.target.OS != "windows" {
			abi = "sysv"
		}
		b.invalidateRegCache()
		b.defineLabel("fn_Mutex_lock")
		b.registers.block(&b.text, "amd64."+abi+".lock")
		b.defineLabel("fn_Mutex_unlock")
		b.registers.block(&b.text, "amd64."+abi+".unlock")
	}

	// joss_bytes_new(dataPtr, len) -> rax = 24-byte buffer header [dataPtr, len, cap]
	if b.hasRelocTarget("joss_bytes_new") {
		b.defineLabel("joss_bytes_new")
		b.emitX64Register("Push", x64RBX, x64R12)
		b.emitX64Form("SubtractSmall", x64RSP, 40) // push rbx; push r12; sub rsp, 40
		b.emitX64Form("Mov", x64RBX, x64RCX)       // mov rbx, rcx (dataPtr)
		b.emitX64Form("Mov", x64R12, x64RDX)       // mov r12, rdx (len)
		b.emitX64Form("Set64", x64RCX, 24)         // mov rcx, 24
		b.emitCallLabel("__joss_os_alloc")
		b.emitX64Memory("Store", x64RBX, x64RAX, 0)  // [rax] = dataPtr
		b.emitX64Memory("Store", x64R12, x64RAX, 8)  // [rax+8] = len
		b.emitX64Memory("Store", x64R12, x64RAX, 16) // [rax+16] = cap (len)
		b.emitX64Form("AddSmall", x64RSP, 40)
		b.emitX64Register("Pop", x64R12, x64RBX)
		b.emitX64Form("Return")
	}
}

func (b *MachineCodeBuilder) emitExternCall(layout *fnFrameLayout, i *ir.ExternCallInst) {
	if i.LibraryPath == "" && i.Symbol == "__joss_active_arena" {
		if len(i.Args) != 0 || i.Dest == nil || !i.Dest.Type().Equal(ir.TypeI64) {
			b.registers.fail(fmt.Errorf("invalid active arena ABI"))
			return
		}
		b.invalidateRegCache()
		b.emitMovRAXData(dataOffActiveArena)
		b.emitStoreTempFromRAX(layout, i.Dest)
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

	b.invalidateRegCache()
	// The existing managed allocator uses the internal Joss convention
	// on every target, including System V hosts.
	if i.LibraryPath == "" && (i.Symbol == "__joss_gc_alloc" || i.Symbol == "__joss_os_alloc" || i.Symbol == "__joss_managed_alloc" || i.Symbol == "fn___joss_decimal_truthy" || internalRuntimeSymbol(i.Symbol)) {
		b.emitCallWithArgs(layout, i.Symbol, i.Args)
		if i.Dest != nil {
			b.emitStoreTempFromRAX(layout, i.Dest)
		}
		return
	}
	_, isLocalLabel := b.labels[i.Symbol]
	if i.LibraryPath == "" && isLocalLabel {
		// Internal native runtime helper (e.g. joss_memory_*_raw, joss_owned_scope_*).
		if b.target.OS == "windows" {
			b.emitX64Form("SubtractSmall", x64RSP, 32) // sub rsp, 32
			if len(i.Args) >= 4 {
				b.emitLoadValToRAX(layout, i.Args[3])
				b.emitX64Form("Mov", x64R9, x64RAX) // mov r9, rax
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
			b.emitX64Form("AddSmall", x64RSP, 32) // add rsp, 32
		} else {
			if len(i.Args) >= 4 {
				b.emitLoadValToRCX(layout, i.Args[3])
			}
			if len(i.Args) >= 3 {
				b.emitLoadValToRDX(layout, i.Args[2])
			}
			if len(i.Args) >= 2 {
				b.emitLoadValToRAX(layout, i.Args[1])
				b.emitX64Form("Mov", x64RSI, x64RAX) // mov rsi, rax
			}
			if len(i.Args) >= 1 {
				b.emitLoadValToRAX(layout, i.Args[0])
				b.emitX64Form("Mov", x64RDI, x64RAX) // mov rdi, rax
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
	if (b.target.OS != "windows" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(i.LibraryPath)), ".dll")) || (b.target.OS != "linux" && i.LibraryPath == linuxLibCrypto.library) {
		b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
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
		b.emitX64Form("Subtract64Imm32", x64RSP, allocBytes) // sub rsp, imm32

		for idx := len(i.Args) - 1; idx >= 4; idx-- {
			b.emitLoadValToRAX(layout, i.Args[idx])
			stackOff := uint32(32 + (idx-4)*8)
			b.emitX64Form("StoreStackOffset32", x64RAX, x64RSP, stackOff) // mov [rsp + disp32], rax
		}
		if len(i.Args) >= 4 {
			b.emitLoadValToRAX(layout, i.Args[3])
			b.emitX64Form("Mov", x64R9, x64RAX) // mov r9, rax
			if i.Args[3].Type().Kind == ir.TypeKindF64 {
				b.emitX64Form("ToVectorExtended", x64XMM3, x64R9) // movq xmm3, r9
			}
		} else {
			b.emitX64Pair32("Xor32", x64R9, x64R9) // xor r9d, r9d
		}
		if len(i.Args) >= 3 {
			b.emitLoadValToR8(layout, i.Args[2])
			if i.Args[2].Type().Kind == ir.TypeKindF64 {
				b.emitX64Form("ToVectorExtended", x64XMM2, x64R8) // movq xmm2, r8
			}
		} else {
			b.emitX64Pair32("Xor32", x64R8, x64R8) // xor r8d, r8d
		}
		if len(i.Args) >= 2 {
			b.emitLoadValToRDX(layout, i.Args[1])
			if i.Args[1].Type().Kind == ir.TypeKindF64 {
				b.emitX64Form("ToVectorExtended", x64XMM1, x64RDX) // movq xmm1, rdx
			}
		} else {
			b.emitX64Pair32("Xor32", x64RDX, x64RDX) // xor edx, edx
		}
		if len(i.Args) >= 1 {
			b.emitLoadValToRCX(layout, i.Args[0])
			if i.Args[0].Type().Kind == ir.TypeKindF64 {
				b.emitX64Form("ToVectorExtended", x64XMM0, x64RCX) // movq xmm0, rcx
			}
		} else {
			b.emitX64Pair32("Xor32", x64RCX, x64RCX) // xor ecx, ecx
		}

		b.ripReference("import", 0, machineReloc{
			kind: relocDynamicIAT,

			dynamicIATKey: key})

		b.emitX64Form("Add64Imm32", x64RSP, allocBytes) // add rsp, imm32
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

		lazyResolver := linuxLibraryResolver(b.target, i.LibraryPath)
		if lazyResolver != "" {
			b.emitLeaRCXString(i.Symbol)
			b.emitCallLabel(lazyResolver)
			b.emitX64Form("Mov", x64R11, x64RAX) // r11 = resolved target
		}
		stackBytes := uint32(stackCount * 8)
		if stackBytes%16 != 0 {
			stackBytes += 8
		}
		if stackBytes > 0 {
			b.emitX64Form("Subtract64Imm32", x64RSP, stackBytes) // sub rsp, imm32
			for _, location := range locations {
				if location.stackIndex < 0 {
					continue
				}
				b.emitLoadValToRAX(layout, location.value)
				b.emitX64Form("StoreStackOffset32", x64RAX, x64RSP, uint32(location.stackIndex*8)) // mov [rsp + disp32], rax
			}
		}
		for _, location := range locations {
			if location.register < 0 {
				continue
			}
			b.emitLoadValToRAX(layout, location.value)
			if location.isFloat {
				// movq xmmN, rax
				if location.register > int(x64XMM7) {
					if b.registers.err == nil {
						b.registers.err = fmt.Errorf("invalid SysV floating-point argument register %d", location.register)
					}
					return
				}
				b.emitX64Form("ToVectorExtended", x64XMM0+uint32(location.register), x64RAX)
				continue
			}
			switch location.register {
			case 0:
				b.emitX64Form("Mov", x64RDI, x64RAX) // rdi
			case 1:
				b.emitX64Form("Mov", x64RSI, x64RAX) // rsi
			case 2:
				b.emitX64Form("Mov", x64RDX, x64RAX) // rdx
			case 3:
				b.emitX64Form("Mov", x64RCX, x64RAX) // rcx
			case 4:
				b.emitX64Form("Mov", x64R8, x64RAX) // r8
			case 5:
				b.emitX64Form("Mov", x64R9, x64RAX) // r9
			}
		}
		// SysV variadic calls communicate the number of vector registers in AL;
		// setting it is harmless for fixed-signature callees.
		b.emitX64MoveInt(x64RAX, uint32(floatRegister))
		if lazyResolver != "" {
			b.emitX64Register("Call", x64R11) // call r11
		} else if _, ok := b.labels[i.Symbol]; ok {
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
			b.elfImport(i.Symbol)
		} else if b.target.OS == "darwin" && i.Symbol != "" {
			lib := i.LibraryPath
			if lib == "" || lib == "c" || lib == "libc" {
				lib = "/usr/lib/libSystem.B.dylib"
			}
			key := b.registerDynamicImport(lib, i.Symbol)
			b.ripReference("import", 0, machineReloc{
				kind: relocDynamicIAT, dynamicIATKey: key})
		}
		if stackBytes > 0 {
			b.emitX64Form("Add64Imm32", x64RSP, stackBytes) // add rsp, imm32
		}
	}

	b.invalidateRegCache()
	if i.Dest != nil {
		if i.RetType.Kind == ir.TypeKindF64 {
			b.emitX64Form("FromVectorExtended", x64XMM0, x64RAX) // movq rax, xmm0
		}
		b.emitStoreTempFromRAX(layout, i.Dest)
		b.cachedRAXVal = i.Dest
	}
}

func (b *MachineCodeBuilder) emitTerminator(fn *ir.Function, layout *fnFrameLayout, term ir.Terminator) error {
	switch t := term.(type) {
	case *ir.ReturnTerminator:
		if t.Val != nil {
			b.emitLoadValToRAX(layout, t.Val)
		} else {
			b.emitX64Pair32("Xor32", x64RAX, x64RAX) // xor eax, eax
		}
		b.emitPopTryFrames(layout.inTryDepth, 0)
		b.invalidateRegCache()
		b.registers.saved(&b.text, layout.stack, layout.regAlloc, true)
		b.invalidateRegCache()
		b.registers.frame(&b.text, &b.asmListing, "amd64", b.target.OS, int64(layout.frameSize), true)

	case *ir.JumpTerminator:
		b.emitPopTryFrames(layout.inTryDepth, layout.tryBlockDepth[t.Target])
		b.emitJmpLabel(fmt.Sprintf("%s_blk_%s", layout.fnLabel, t.Target.Label))

	case *ir.BranchTerminator:
		b.emitLoadValToRAX(layout, t.Cond)
		b.emitX64Form("Test", x64RAX, x64RAX) // test rax, rax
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

// The plan emits all spills before filling the outgoing argument registers.
func (b *MachineCodeBuilder) prepareInternalCall(layout *fnFrameLayout, args []ir.Value, indirect bool) {
	b.registers.prepareInternalCall(&b.text, &layout.stack, "amd64", b.target.OS, args, indirect, func(reg uint32, val ir.Value) {
		switch reg {
		case x64RAX:
			b.emitLoadValToRAX(layout, val)
		case x64RCX:
			b.emitLoadValToRCX(layout, val)
		default:
			b.loadScalar(layout, reg, val)
		}
	})
}

func (b *MachineCodeBuilder) emitCallWithArgs(layout *fnFrameLayout, targetLabel string, args []ir.Value) {
	b.prepareInternalCall(layout, args, false)
	b.emitCallLabel(targetLabel)
}

func (b *MachineCodeBuilder) emitCallIndirectWithArgs(layout *fnFrameLayout, calleeVal ir.Value, args []ir.Value) {
	// Resolve closure box / restore captured env before clobbering outgoing arg registers.
	// Save ready code pointer in r11 (preserved across emitLoadValTo* calls).
	b.emitLoadValToRCX(layout, calleeVal)
	b.registers.prepareClosure(&b.text, &layout.stack, b.emitCallLabel)
	b.invalidateRegCache()
	b.prepareInternalCall(layout, args, true)
	b.asmListing.WriteString("    call r11\n")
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
	b.invalidateRegCache()
	b.registers.write(&b.text, "amd64.Mov", uint32(dst), uint32(src))
}

func (b *MachineCodeBuilder) emitStoreTempFromRAX(layout *fnFrameLayout, dest *ir.TempValue) {
	if dest == nil {
		return
	}
	op, err := layout.operands().destination(dest)
	if err != nil {
		b.registers.fail(err)
		return
	}
	if op.kind == operandRegister {
		b.emitMovX64(op.reg, 0)
		return
	}
	b.emitStoreRAXToRBP(op.slot)
}

// Alloca operands used as values denote addresses. Only direct LoadInst
// and StoreInst may substitute the contents of a frame slot.
func (b *MachineCodeBuilder) emitFrameAddress(dst int, disp int32) {
	b.emitFrameOperand("AddressOffset32", dst, disp)
}

// Validate the allocator's int before narrowing it to a form operand.
func (b *MachineCodeBuilder) emitFrameOperand(form string, reg int, disp int32) {
	if reg < 0 || reg > int(x64R15) {
		if b.registers.err == nil {
			b.registers.err = fmt.Errorf("invalid AMD64 frame register %d", reg)
		}
		return
	}
	b.emitX64Form(form, uint32(reg), x64RBP, uint32(disp))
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
	b.loadScalar(layout, x64RAX, val)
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
	b.loadScalar(layout, x64RCX, val)
}

func (b *MachineCodeBuilder) emitLoadValToRDX(layout *fnFrameLayout, val ir.Value) {
	b.loadScalar(layout, x64RDX, val)
}

func (b *MachineCodeBuilder) emitLoadValToR8(layout *fnFrameLayout, val ir.Value) {
	b.loadScalar(layout, x64R8, val)
}

func (b *MachineCodeBuilder) loadScalar(layout *fnFrameLayout, dst uint32, val ir.Value) {
	op, err := layout.operands().resolve(val)
	if err != nil {
		b.registers.fail(err)
		return
	}
	b.materializeScalar(dst, op)
}

func (b *MachineCodeBuilder) materializeScalar(dst uint32, op nativeOperand) {
	switch op.kind {
	case operandAddress:
		b.emitFrameAddress(int(dst), op.slot)
	case operandRegister:
		b.emitMovX64(int(dst), op.reg)
	case operandLoad:
		if dst == x64RAX {
			b.cachedRAXVal = nil
		}
		if dst == x64RCX {
			b.cachedRCXVal = nil
		}
		b.emitX64Memory("Load", dst, x64RBP, op.slot)
	case operandImmediate:
		b.emitConstant(dst, op.bits, op.mode)
	case operandString:
		b.ripReference("address", dst, machineReloc{kind: relocROData, targetOff: b.internString(op.name)})
	case operandCode:
		b.ripReference("address", dst, machineReloc{kind: relocTextLabel, targetLabel: op.name})
	default:
		b.registers.fail(fmt.Errorf("unknown AMD64 operand %d", op.kind))
	}
}

func (b *MachineCodeBuilder) emitLoadRAXFromRBP(disp int32) {
	b.cachedRAXVal = nil
	b.asmListing.WriteString(fmt.Sprintf("    mov rax, [rbp%+d]\n", disp))
	b.emitX64Memory("Load", x64RAX, x64RBP, disp)
}

func (b *MachineCodeBuilder) emitStoreRAXToRBP(disp int32) {
	b.cachedRAXVal = nil
	b.cachedRCXVal = nil
	b.asmListing.WriteString(fmt.Sprintf("    mov [rbp%+d], rax\n", disp))
	b.emitX64Memory("Store", x64RAX, x64RBP, disp)
}

func getFloatStackDisp(layout *fnFrameLayout, val ir.Value) (int32, bool) {
	if val == nil || val.Type().Kind != ir.TypeKindF64 {
		return 0, false
	}
	op, err := layout.operands().resolve(val)
	return op.slot, err == nil && op.kind == operandLoad
}

func (b *MachineCodeBuilder) emitStoreXMM0ToRBP(disp int32) {
	b.asmListing.WriteString(fmt.Sprintf("    movsd [rbp%+d], xmm0\n", disp))
	b.emitX64Form("WriteFloat32Offset32", x64XMM0, x64RBP, uint32(uint32(disp)))
}

func (b *MachineCodeBuilder) emitLoadValToXMM0(layout *fnFrameLayout, val ir.Value) {
	if b.cachedXMM0Val != nil && b.cachedXMM0Val == val {
		return
	}
	defer func() {
		b.cachedXMM0Val = val
	}()
	b.loadFloatOperand(layout, val, x64XMM0, x64RAX)
}

func (b *MachineCodeBuilder) emitLoadValToXMM1(layout *fnFrameLayout, val ir.Value) {
	b.loadFloatOperand(layout, val, x64XMM1, x64RCX)
}

// Avoid assuming every numeric temporary is spilled. A register allocation
// takes priority over the frame slot reserved for that same temporary.
func (b *MachineCodeBuilder) loadFloatOperand(layout *fnFrameLayout, val ir.Value, dst, scratch uint32) {
	op, err := layout.operands().resolve(val)
	if err != nil {
		b.registers.fail(err)
		return
	}
	if op.kind == operandImmediate && op.mode == leaf.FloatBits && op.bits == 0 {
		b.emitX64Form("ClearVectorBits", dst, dst)
		return
	}
	if op.kind == operandLoad && val.Type().Kind == ir.TypeKindF64 {
		b.emitX64Form("ReadFloat32Offset32", dst, x64RBP, uint32(op.slot))
		return
	}
	b.materializeScalar(scratch, op)
	switch val.(type) {
	case *ir.ConstInt, *ir.TempValue, *ir.ParamValue:
		if val.Type().Kind != ir.TypeKindF64 {
			b.emitX64Form("ToDoubleExtended", dst, scratch)
			return
		}
	}
	b.emitX64Form("ToVectorExtended", dst, scratch)
}

func cleanName(name string) string {
	return strings.TrimPrefix(name, "$")
}
