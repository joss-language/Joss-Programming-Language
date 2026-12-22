package native

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/jit"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// JossNativeBackend executes the pure-Joss native backend seed in-process through
// W^X JIT memory pages using a pinned mailbox buffer pair (reqBuf, outBuf).
// Both AOT executables (Compile) and JIT executables (CompileInMemory) originate
// from the same NativeBackendImage returned over versioned JNB1/JBC1 wire buffers.
type JossNativeBackend struct {
	target     Target
	guiMode    bool
	seedTables map[string][]map[string]string
}

// NewJossNativeBackend creates a declarative Joss backend emitter for the requested target.
func NewJossNativeBackend(target Target, guiMode bool) *JossNativeBackend {
	return &JossNativeBackend{
		target:  target,
		guiMode: guiMode,
	}
}

func (b *JossNativeBackend) NeedsHostBridge() bool { return false }

func (b *JossNativeBackend) SetSeedTables(tables map[string][]map[string]string) {
	b.seedTables = tables
}

type jossHostSeedRuntime struct {
	block  *jit.ExecutableBlock
	art    *leaf.BackendSeedArtifact
	outBuf []byte
}

var (
	hostSeedMu      sync.Mutex
	cachedHostSeed  *jossHostSeedRuntime
	cachedHostError error
)

func loadOrInitHostSeedRuntime() (*jossHostSeedRuntime, error) {
	if cachedHostSeed != nil {
		return cachedHostSeed, nil
	}
	if cachedHostError != nil {
		return nil, cachedHostError
	}
	art, err := leaf.LoadBackendSeed(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		cachedHostError = err
		return nil, err
	}

	effData := dataFixedSize
	if art.NativeJBC1 && art.DataSize > effData {
		effData = art.DataSize
	}
	rodataRVA, dataRVA, totalSize, err := jitImageLayoutWithData(len(art.Text), len(art.ROData), int(effData), int(iatSlotCount), len(art.DynamicImports))
	if err != nil {
		cachedHostError = err
		return nil, err
	}
	block, err := jit.AllocateJITImage(int(totalSize))
	if err != nil {
		cachedHostError = fmt.Errorf("JOSS-BACKEND-INIT-001: allocate JIT seed image failed: %w", err)
		return nil, err
	}

	iatBaseOff := effData
	var iatRVAs [iatSlotCount]uint32
	for idx := uint32(0); idx < uint32(iatSlotCount); idx++ {
		iatRVAs[idx] = dataRVA + iatBaseOff + idx*8
	}
	dynIATBaseOff := iatBaseOff + uint32(iatSlotCount)*8
	dynIATRVAs := make(map[string]uint32, len(art.DynamicImports))
	for idx, spec := range art.DynamicImports {
		dynIATRVAs[PEImportKey(spec.DLL, spec.Symbol)] = dataRVA + dynIATBaseOff + uint32(idx*8)
	}

	textCopy := append([]byte(nil), art.Text...)
	if art.NativeJBC1 {
		img := &JossBackendImageResult{
			DataSize:      effData,
			RODataOffsets: make(map[string]uint32, len(art.RODataOffsets)),
			DataOffsets:   make(map[string]uint32, len(art.DataOffsets)),
			Relocs:        make([]JossBackendReloc, len(art.JBC1Relocs)),
			Imports:       make([]JossBackendImport, len(art.DynamicImports)),
		}
		for _, ro := range art.RODataOffsets {
			img.RODataOffsets[ro.Name] = ro.Offset
		}
		for _, do := range art.DataOffsets {
			img.DataOffsets[do.Name] = do.Offset
		}
		for i, rel := range art.JBC1Relocs {
			img.Relocs[i] = JossBackendReloc{Offset: rel.Offset, Kind: rel.Kind, Target: rel.Target, Addend: rel.Addend}
		}
		for i, imp := range art.DynamicImports {
			img.Imports[i] = JossBackendImport{Library: imp.DLL, Symbol: imp.Symbol}
		}
		if err := resolveJossJITRelocs(HostTarget(), textCopy, uint64(block.Addr), 0, rodataRVA, dataRVA, effData, img); err != nil {
			_ = block.Free()
			cachedHostError = fmt.Errorf("JOSS-BACKEND-INIT-002: relocate JBC1 JIT seed failed: %w", err)
			return nil, err
		}
	} else {
		pendingRelocs := make([]machineReloc, len(art.PendingRelocs))
		for i, pr := range art.PendingRelocs {
			var plan *leaf.ReferencePlan
			if pr.RefOp != "" {
				plan, err = leaf.Reference(pr.RefOp, uint32(pr.RefVariant))
				if err != nil {
					_ = block.Free()
					cachedHostError = err
					return nil, err
				}
			}
			pendingRelocs[i] = machineReloc{
				reference:     plan,
				kind:          relocKind(pr.Kind),
				patchOffset:   pr.PatchOffset,
				targetLabel:   pr.TargetLabel,
				targetOff:     pr.TargetOff,
				iatSlot:       WinImportSlot(pr.IATSlot),
				dynamicIATKey: pr.DynamicIATKey,
			}
		}

		if err := (imageRelocations{
			text:    0,
			rodata:  rodataRVA,
			data:    dataRVA,
			imports: dynIATRVAs,
			iat:     iatRVAs[:],
			arm64:   runtime.GOARCH == "arm64",
			base:    uint64(block.Addr),
			pie:     runtime.GOOS == "darwin",
		}).apply(textCopy, pendingRelocs); err != nil {
			_ = block.Free()
			cachedHostError = fmt.Errorf("JOSS-BACKEND-INIT-002: relocate JIT seed failed: %w", err)
			return nil, err
		}
	}

	fullImage := make([]byte, totalSize)
	copy(fullImage[0:], textCopy)
	copy(fullImage[rodataRVA:], art.ROData)

	iatPtrs := getPlatformIATPointers()
	for idx, ptrVal := range iatPtrs {
		slotOff := dataRVA + iatBaseOff + uint32(idx*8)
		binary.LittleEndian.PutUint64(fullImage[slotOff:slotOff+8], uint64(ptrVal))
	}
	for idx, spec := range art.DynamicImports {
		addr, err := resolveDynamicImportAddress(spec.DLL, spec.Symbol)
		if err != nil {
			_ = block.Free()
			cachedHostError = fmt.Errorf("JOSS-BACKEND-INIT-003: resolve seed import %s::%s failed: %w", spec.DLL, spec.Symbol, err)
			return nil, err
		}
		slotOff := dataRVA + dynIATBaseOff + uint32(idx*8)
		binary.LittleEndian.PutUint64(fullImage[slotOff:slotOff+8], uint64(addr))
	}

	if err := block.Write(fullImage); err != nil {
		_ = block.Free()
		cachedHostError = fmt.Errorf("JOSS-BACKEND-INIT-004: write JIT seed image failed: %w", err)
		return nil, err
	}
	if err := block.FinalizeImage(len(textCopy), int(dataRVA)); err != nil {
		_ = block.Free()
		cachedHostError = fmt.Errorf("JOSS-BACKEND-INIT-005: W^X seal failed: %w", err)
		return nil, err
	}

	// Ensure section offsets for mailbox static globals use active dataRVA + relative offset from nativeGlobalDataStart baseline.
	// Note: EmitBackendSeedPayload emits DataOffset relative to whatever dataRVA was used (relative offset is identical for every dataRVA!).
	cachedHostSeed = &jossHostSeedRuntime{
		block:  block,
		art:    art,
		outBuf: make([]byte, 4*1024*1024),
	}
	return cachedHostSeed, nil
}

// CompileWireRaw sends a raw wire byte slice (for positive and negative contract testing)
// into the in-process Joss seed image and returns the raw response bytes.
func (b *JossNativeBackend) CompileWireRaw(req []byte) ([]byte, error) {
	if len(req) == 0 {
		return nil, fmt.Errorf("JOSS-WIRE-001: empty request")
	}
	hostSeedMu.Lock()
	defer hostSeedMu.Unlock()

	rt, err := loadOrInitHostSeedRuntime()
	if err != nil {
		return nil, err
	}

	// Find actual .data offset of the published JIT seed image (it differs from dataRVA when page size != 4096 or aligned past rodata).
	roSpan := len(rt.art.ROData)
	effData := dataFixedSize
	if rt.art.NativeJBC1 && rt.art.DataSize > effData {
		effData = rt.art.DataSize
	}
	_, dataRVA, _, err := jitImageLayoutWithData(len(rt.art.Text), roSpan, int(effData), int(iatSlotCount), len(rt.art.DynamicImports))
	if err != nil {
		return nil, err
	}
	offDelta := int(dataRVA)
	writeMailbox := func(relOff int, val uint64) error {
		return rt.block.WriteDataUint64(offDelta+relOff, val)
	}
	readMailbox := func(relOff int) (uint64, error) {
		return rt.block.ReadDataUint64(offDelta + relOff)
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()
	pinner.Pin(&req[0])
	pinner.Pin(&rt.outBuf[0])

	if err := writeMailbox(rt.art.ModeOff, 0); err != nil {
		return nil, err
	}
	if err := writeMailbox(rt.art.ReqPtrOff, uint64(uintptr(unsafe.Pointer(&req[0])))); err != nil {
		return nil, err
	}
	if err := writeMailbox(rt.art.ReqLenOff, uint64(len(req))); err != nil {
		return nil, err
	}
	if err := writeMailbox(rt.art.OutPtrOff, uint64(uintptr(unsafe.Pointer(&rt.outBuf[0])))); err != nil {
		return nil, err
	}
	if err := writeMailbox(rt.art.OutCapOff, uint64(len(rt.outBuf))); err != nil {
		return nil, err
	}
	if err := writeMailbox(rt.art.OutLenOff, 0); err != nil {
		return nil, err
	}

	rc, err := rt.block.WithEntry(jit.CallFunc0)
	if err != nil {
		return nil, fmt.Errorf("JOSS-BACKEND-EXEC-001: seed execution failed: %w", err)
	}
	if rc == 2 {
		return nil, fmt.Errorf("JOSS-BACKEND-EXEC-002: mailbox internal error")
	}
	outLen, err := readMailbox(rt.art.OutLenOff)
	if err != nil {
		return nil, err
	}
	if rc == 3 {
		// Response exceeded initial outBuf; grow outBuf and flush held buffer from Joss.
		if outLen == 0 || outLen > 256*1024*1024 {
			return nil, fmt.Errorf("JOSS-BACKEND-EXEC-003: unreasonable response length %d", outLen)
		}
		rt.outBuf = make([]byte, outLen)
		pinner.Pin(&rt.outBuf[0])
		if err := writeMailbox(rt.art.ModeOff, 1); err != nil {
			return nil, err
		}
		if err := writeMailbox(rt.art.OutPtrOff, uint64(uintptr(unsafe.Pointer(&rt.outBuf[0])))); err != nil {
			return nil, err
		}
		if err := writeMailbox(rt.art.OutCapOff, uint64(len(rt.outBuf))); err != nil {
			return nil, err
		}
		rc, err = rt.block.WithEntry(jit.CallFunc0)
		if err != nil {
			return nil, fmt.Errorf("JOSS-BACKEND-EXEC-004: seed flush failed: %w", err)
		}
		if rc != 0 {
			return nil, fmt.Errorf("JOSS-BACKEND-EXEC-005: seed flush returned status %d", rc)
		}
	}
	if outLen > uint64(len(rt.outBuf)) {
		return nil, fmt.Errorf("JOSS-BACKEND-EXEC-006: mailbox outLen %d exceeds buffer %d", outLen, len(rt.outBuf))
	}
	return append([]byte(nil), rt.outBuf[:outLen]...), nil
}

func (b *JossNativeBackend) compileViaWire(prog *ir.Program, sinkMode string) (*JossBackendImageResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("JOSS-BACKEND-001: nil IR program")
	}
	if err := ir.NewVerifier().Verify(prog); err != nil {
		return nil, fmt.Errorf("backend nativo Joss: IR no verificado: %w", err)
	}
	req, err := EncodeJossBackendRequest(prog, b.target, sinkMode, b.guiMode)
	if err != nil {
		return nil, err
	}
	rawResp, err := b.CompileWireRaw(req)
	if err != nil {
		return nil, err
	}
	return DecodeJossBackendResponse(rawResp)
}

// CompileJITWireImage compiles verified IR via the Joss wire contract in JIT mode and returns
// the decoded section image before host memory allocation (used by backend verification tests).
func (b *JossNativeBackend) CompileJITWireImage(prog *ir.Program) (*JossBackendImageResult, error) {
	return b.compileViaWire(prog, "jit")
}

// Compile compiles verified IR into a standalone AOT executable produced completely by Joss.
func (b *JossNativeBackend) Compile(prog *ir.Program) ([]byte, string, error) {
	if !SupportsNativeTarget(b.target) {
		return nil, "", fmt.Errorf("ERROR: native target not available (%s/%s)", b.target.OS, b.target.Arch)
	}
	linked, err := linkImageLibraries(prog, b.target)
	if err != nil {
		return nil, "", err
	}
	if err := validateSharedBackendCapabilities(linked, b.target, false); err != nil {
		return nil, "", err
	}
	img, err := b.compileViaWire(linked, "aot")
	if err != nil {
		return nil, "", err
	}
	if len(img.ExecutableBytes) == 0 {
		return nil, "", fmt.Errorf("JOSS-BACKEND-002: empty AOT executable generated for %s", b.target)
	}
	return img.ExecutableBytes, fmt.Sprintf("; Compiled by Joss Native Backend (%s/%s, format=%s)\n", b.target.OS, b.target.Arch, img.Format), nil
}

// CompileInMemory compiles verified IR using the exact same Joss pipeline in "jit" sink mode,
// relocates sections against host executable W^X memory, and seals .text (RX) / .rodata (R) / .data (RW).
func (b *JossNativeBackend) CompileInMemory(prog *ir.Program) (InMemoryExecutable, error) {
	host := HostTarget()
	if b.target.OS == "" && b.target.Arch == "" {
		b.target = host
	}
	if b.target != host {
		return nil, fmt.Errorf("in-memory JIT requires host target %s (requested %s)", host, b.target)
	}
	linked, err := linkImageLibraries(prog, b.target)
	if err != nil {
		return nil, err
	}
	if err := validateSharedBackendCapabilities(linked, b.target, true); err != nil {
		return nil, err
	}
	img, err := b.compileViaWire(linked, "jit")
	if err != nil {
		return nil, err
	}

	effData := uint32(img.DataSize)
	if effData < dataFixedSize {
		effData = dataFixedSize
	}
	rodataRVA, dataRVA, totalSize, err := jitImageLayoutWithData(len(img.Text), len(img.ROData), int(effData), int(iatSlotCount), len(img.Imports))
	if err != nil {
		return nil, err
	}
	block, err := jit.AllocateJITImage(int(totalSize))
	if err != nil {
		return nil, fmt.Errorf("JIT executable allocation failed: %w", err)
	}

	textBytes := append([]byte(nil), img.Text...)
	// Resolve remaining position-independent section relocations (ROData / Data / IAT) against real host block.Addr
	if err := resolveJossJITRelocs(b.target, textBytes, uint64(block.Addr), 0, rodataRVA, dataRVA, effData, img); err != nil {
		_ = block.Free()
		return nil, err
	}

	fullImage := make([]byte, totalSize)
	copy(fullImage[0:], textBytes)
	copy(fullImage[rodataRVA:], img.ROData)

	iatPtrs := getPlatformIATPointers()
	for idx, ptrVal := range iatPtrs {
		slotOff := dataRVA + effData + uint32(idx*8)
		binary.LittleEndian.PutUint64(fullImage[slotOff:slotOff+8], uint64(ptrVal))
	}
	dynBase := dataRVA + effData + uint32(iatSlotCount)*8
	for idx, imp := range img.Imports {
		addr, err := resolveDynamicImportAddress(imp.Library, imp.Symbol)
		if err != nil {
			_ = block.Free()
			return nil, err
		}
		slotOff := dynBase + uint32(idx*8)
		binary.LittleEndian.PutUint64(fullImage[slotOff:slotOff+8], uint64(addr))
	}

	if err := block.Write(fullImage); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("JIT memory write failed: %w", err)
	}
	if err := block.FinalizeImage(len(textBytes), int(dataRVA)); err != nil {
		_ = block.Free()
		return nil, fmt.Errorf("JIT memory W^X publish failed: %w", err)
	}

	return &jossJITExecutable{block: block}, nil
}

type jossJITExecutable struct {
	block *jit.ExecutableBlock
}

func (e *jossJITExecutable) Execute() (int, error) {
	if e == nil || e.block == nil {
		return 0, fmt.Errorf("JIT executable is nil or freed")
	}
	rc, err := e.block.WithEntry(jit.CallFunc0)
	if err != nil {
		return 0, err
	}
	return int(rc), nil
}

func (e *jossJITExecutable) Free() error {
	if e == nil || e.block == nil {
		return nil
	}
	err := e.block.Free()
	e.block = nil
	return err
}

func resolveJossJITRelocs(target Target, text []byte, baseAddr uint64, textRVA, rodataRVA, dataRVA, effData uint32, img *JossBackendImageResult) error {
	importSlots := make(map[string]uint32, len(img.Imports))
	dynBase := dataRVA + effData + uint32(iatSlotCount)*8
	for idx, imp := range img.Imports {
		importSlots[imp.Library+"::"+imp.Symbol] = dynBase + uint32(idx*8)
	}
	for _, rel := range img.Relocs {
		var targetVA uint64
		switch rel.Kind {
		case 2, 7: // rip_rodata / arm64_adrp_rodata
			rOff, ok := img.RODataOffsets[rel.Target]
			if !ok {
				return fmt.Errorf("JOSS-JIT-REL-001: unresolved rodata symbol %q", rel.Target)
			}
			targetVA = baseAddr + uint64(rodataRVA) + uint64(rOff) + uint64(rel.Addend)
		case 3, 8: // rip_data / arm64_adrp_data
			dOff, ok := img.DataOffsets[rel.Target]
			if !ok {
				return fmt.Errorf("JOSS-JIT-REL-002: unresolved data symbol %q", rel.Target)
			}
			targetVA = baseAddr + uint64(dataRVA) + uint64(dOff) + uint64(rel.Addend)
		case 4, 9: // rip_iat / arm64_adrp_iat
			sOff, ok := importSlots[rel.Target]
			if !ok {
				return fmt.Errorf("JOSS-JIT-REL-003: unresolved IAT symbol %q", rel.Target)
			}
			targetVA = baseAddr + uint64(sOff) + uint64(rel.Addend)
		default:
			return fmt.Errorf("JOSS-JIT-REL-004: unexpected JIT reloc kind %d for %q", rel.Kind, rel.Target)
		}

		off := int(rel.Offset)
		if rel.Kind <= 4 {
			if off < 0 || off+4 > len(text) {
				return fmt.Errorf("JOSS-JIT-REL-005: rel32 offset %d out of range", off)
			}
			nextIP := baseAddr + uint64(textRVA) + uint64(rel.Offset) + 4
			disp := int64(targetVA) - int64(nextIP)
			if disp < -1<<31 || disp > 1<<31-1 {
				return fmt.Errorf("JOSS-JIT-REL-006: rel32 displacement out of range for %q", rel.Target)
			}
			binary.LittleEndian.PutUint32(text[off:off+4], uint32(int32(disp)))
		} else {
			if off < 0 || off+8 > len(text) {
				return fmt.Errorf("JOSS-JIT-REL-007: ADRP pair offset %d out of range", off)
			}
			pcVA := baseAddr + uint64(textRVA) + uint64(rel.Offset)
			pageDelta := int64(targetVA>>12) - int64(pcVA>>12)
			if pageDelta < -1048576 || pageDelta > 1048575 {
				return fmt.Errorf("JOSS-JIT-REL-008: ADRP page delta out of range for %q", rel.Target)
			}
			imm21 := uint32(pageDelta) & 0x1FFFFF
			immLo := imm21 & 3
			immHi := (imm21 >> 2) & 0x7FFFF
			adrpWord := binary.LittleEndian.Uint32(text[off : off+4])
			adrpWord &^= (3 << 29) | (0x7FFFF << 5)
			adrpWord |= (immLo << 29) | (immHi << 5)
			binary.LittleEndian.PutUint32(text[off:off+4], adrpWord)

			pageOff := uint32(targetVA & 0xFFF)
			pairWord := binary.LittleEndian.Uint32(text[off+4 : off+8])
			imm12 := pageOff
			if (pairWord>>24)&0xFF == 0xF9 {
				if pageOff%8 != 0 {
					return fmt.Errorf("JOSS-JIT-REL-009: unaligned 64-bit LDR/STR page offset %d", pageOff)
				}
				imm12 = pageOff >> 3
			}
			pairWord &^= 0xFFF << 10
			pairWord |= (imm12 & 0xFFF) << 10
			binary.LittleEndian.PutUint32(text[off+4:off+8], pairWord)
		}
	}
	return nil
}
