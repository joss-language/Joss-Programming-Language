package native

import (
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"sort"
	"strings"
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
	executableOnly bool
	target         Target
	guiMode        bool
	seedTables     map[string][]map[string]string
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
	block  *jossJITImage
	art    *leaf.BackendSeedArtifact
	outBuf []byte
}

var (
	hostSeedMu      sync.Mutex
	cachedHostSeed  *jossHostSeedRuntime
	cachedHostError error
)

// publishJossImage only maps an already linked, position-independent image.
// The same publisher serves the compiler, JIT applications and bootstrap replay.
func publishJossImage(img *JossBackendImageResult) (published *jossJITImage, err error) {
	if img == nil || img.Format != "jit" || img.TextRVA != 0 || len(img.Text) == 0 ||
		len(img.ExecutableBytes) != 0 || len(img.Relocs) != 0 {
		return nil, fmt.Errorf("JOSS-JIT-IMAGE-001: expected linked JIT image with entry at offset zero")
	}
	page := uint64(img.PageAlign)
	if (page != 4096 && page != 16384 && page != 65536) || page%uint64(os.Getpagesize()) != 0 {
		return nil, fmt.Errorf("JOSS-JIT-IMAGE-002: unsupported alignment %d on this host", page)
	}
	align := func(n int) uint64 { return (uint64(n) + page - 1) &^ (page - 1) }
	ro, data := uint64(img.RODataRVA), uint64(img.DataRVA)
	size := data + uint64(img.DataSize)
	if ro != align(len(img.Text)) || data != ro+align(max(len(img.ROData), 1)) ||
		uint64(img.DataSize) < 4096+uint64(len(img.Imports))*8 || size > math.MaxUint32 || size > math.MaxInt {
		return nil, fmt.Errorf("JOSS-JIT-IMAGE-003: invalid section boundaries")
	}
	importStart := img.DataSize - uint32(len(img.Imports))*8
	for name, off := range img.DataOffsets {
		if name == "" || off%8 != 0 || off > importStart-8 {
			return nil, fmt.Errorf("JOSS-JIT-IMAGE-004: invalid data symbol %q at %d", name, off)
		}
	}
	for name, off := range img.RODataOffsets {
		if name == "" || uint64(off) >= uint64(len(img.ROData)) {
			return nil, fmt.Errorf("JOSS-JIT-IMAGE-005: invalid rodata symbol %q at %d", name, off)
		}
	}
	seen := make(map[[2]string]bool, len(img.Imports))
	for i, imp := range img.Imports {
		key := [2]string{imp.Library, imp.Symbol}
		if imp.Library == "" || imp.Symbol == "" || strings.IndexByte(imp.Library, 0) >= 0 || strings.IndexByte(imp.Symbol, 0) >= 0 ||
			seen[key] || imp.DataSlotOffset%8 != 0 || imp.DataSlotOffset != importStart+uint32(i)*8 {
			return nil, fmt.Errorf("JOSS-JIT-IMAGE-006: invalid import %q at %d", key, imp.DataSlotOffset)
		}
		seen[key] = true
	}
	fullImage := make([]byte, size)
	copy(fullImage, img.Text)
	copy(fullImage[ro:], img.ROData)
	block := new(jossJITImage)
	defer func() {
		if err != nil {
			err = errors.Join(err, block.Free())
		}
	}()
	if err = block.bindImports(fullImage[data:], img.Imports); err != nil {
		return nil, err
	}
	block.ExecutableBlock, err = jit.AllocateJITImage(int(size))
	if err != nil {
		return nil, fmt.Errorf("JOSS-JIT-IMAGE-008: allocate image: %w", err)
	}
	if err = block.Write(fullImage); err == nil {
		err = block.FinalizeImage(len(img.Text), int(data))
	}
	if err != nil {
		return nil, fmt.Errorf("JOSS-JIT-IMAGE-009: publish W^X image: %w", err)
	}
	return block, nil
}

func newHostSeedRuntime(art *leaf.BackendSeedArtifact) (*jossHostSeedRuntime, error) {
	if art == nil || !art.NativeJBC1 || art.OS != runtime.GOOS || art.Arch != runtime.GOARCH || len(art.JBC1Relocs) != 0 {
		return nil, fmt.Errorf("JOSS-BACKEND-INIT-001: incompatible host seed")
	}
	img := &JossBackendImageResult{
		Format: "jit", Text: art.Text, ROData: art.ROData, DataSize: art.DataSize,
		TextRVA: art.TextRVA, RODataRVA: art.RODataRVA, DataRVA: art.DataRVA, PageAlign: art.PageAlign,
		DataOffsets:   make(map[string]uint32, len(art.DataOffsets)),
		RODataOffsets: make(map[string]uint32, len(art.RODataOffsets)),
		Imports:       make([]JossBackendImport, len(art.DynamicImports)),
	}
	for _, s := range art.RODataOffsets {
		img.RODataOffsets[s.Name] = s.Offset
	}
	for _, s := range art.DataOffsets {
		img.DataOffsets[s.Name] = s.Offset
	}
	for i, imp := range art.DynamicImports {
		img.Imports[i] = JossBackendImport{Library: imp.DLL, Symbol: imp.Symbol, DataSlotOffset: imp.DataSlotOffset}
	}
	block, err := publishJossImage(img)
	if err != nil {
		return nil, err
	}
	return &jossHostSeedRuntime{block: block, art: art, outBuf: make([]byte, 4<<20)}, nil
}

func loadOrInitHostSeedRuntime() (*jossHostSeedRuntime, error) {
	if cachedHostSeed == nil && cachedHostError == nil {
		art, err := leaf.LoadBackendSeed(runtime.GOOS, runtime.GOARCH)
		if err != nil {
			cachedHostError = err
		} else {
			cachedHostSeed, cachedHostError = newHostSeedRuntime(art)
		}
	}
	return cachedHostSeed, cachedHostError
}

// CompileBootstrapRequest is used only by the seed generator. It never looks
// at the installed seed. The verified temporary runtime cannot replace it.
func CompileBootstrapRequest(req []byte, blobSHA string, compressed []byte) (response []byte, err error) {
	srcSHA, err := leaf.BackendSourceSHA()
	if err != nil {
		return nil, err
	}
	art, err := leaf.DecodeBackendSeed(runtime.GOOS, runtime.GOARCH, srcSHA, blobSHA, compressed)
	if err != nil {
		return nil, err
	}
	rt, err := newHostSeedRuntime(art)
	if err != nil {
		return nil, err
	}
	defer func() {
		err = errors.Join(err, rt.block.Free())
	}()
	return rt.compile(req)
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

	return rt.compile(req)
}

func (rt *jossHostSeedRuntime) compile(req []byte) (resp []byte, err error) {
	if len(req) == 0 {
		return nil, fmt.Errorf("JOSS-WIRE-001: empty request")
	}
	offDelta := int(rt.art.DataRVA)
	writeMailbox := func(relOff int, val uint64) error {
		return rt.block.WriteDataUint64(offDelta+relOff, val)
	}
	readMailbox := func(relOff int) (uint64, error) {
		return rt.block.ReadDataUint64(offDelta + relOff)
	}

	var pinner runtime.Pinner
	defer pinner.Unpin()
	// Revoke the host buffers before either object becomes movable again.
	defer func() {
		for _, off := range []int{rt.art.ReqPtrOff, rt.art.ReqLenOff, rt.art.OutPtrOff, rt.art.OutCapOff, rt.art.OutLenOff, rt.art.ModeOff} {
			if clearErr := writeMailbox(off, 0); clearErr != nil && err == nil {
				err = clearErr
			}
		}
	}()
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
	if rc != 0 && rc != 1 && rc != 3 {
		return nil, fmt.Errorf("JOSS-BACKEND-EXEC-002: mailbox status %d", rc)
	}
	outLen, err := readMailbox(rt.art.OutLenOff)
	if err != nil {
		return nil, err
	}
	if rc == 3 {
		// Response exceeded initial outBuf; grow outBuf dynamically to whatever the OS allows.
		if outLen <= uint64(len(rt.outBuf)) || outLen > math.MaxInt {
			return nil, fmt.Errorf("JOSS-BACKEND-EXEC-003: invalid growth request %d", outLen)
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
	if outLen == 0 || outLen > uint64(len(rt.outBuf)) {
		return nil, fmt.Errorf("JOSS-BACKEND-EXEC-006: mailbox outLen %d exceeds buffer %d", outLen, len(rt.outBuf))
	}
	return append([]byte(nil), rt.outBuf[:outLen]...), nil
}

func (b *JossNativeBackend) compileViaWire(prog *ir.Program, sinkMode string) (*JossBackendImageResult, error) {
	if prog == nil {
		return nil, fmt.Errorf("JOSS-BACKEND-001: nil IR program")
	}
	if !prog.Verified {
		if err := ir.NewVerifier().Verify(prog); err != nil {
			return nil, fmt.Errorf("backend nativo Joss: IR no verificado: %w", err)
		}
		prog.Verified = true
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
	linked, err := linkImageLibraries(prog, b.target, b.seedTables)
	if err != nil {
		return nil, err
	}
	return b.compileViaWire(linked, "jit")
}

// Compile compiles verified IR into a standalone AOT executable produced completely by Joss.
func (b *JossNativeBackend) Compile(prog *ir.Program) ([]byte, string, error) {
	if !SupportsNativeTarget(b.target) {
		return nil, "", fmt.Errorf("ERROR: native target not available (%s/%s)", b.target.OS, b.target.Arch)
	}
	linked, err := linkImageLibraries(prog, b.target, b.seedTables)
	if err != nil {
		return nil, "", err
	}
	if err := validateSharedBackendCapabilities(linked, b.target, false); err != nil {
		return nil, "", err
	}
	mode := "aot"
	if b.executableOnly {
		mode = "aot-bin"
	}
	img, err := b.compileViaWire(linked, mode)
	if err != nil {
		return nil, "", err
	}
	if len(img.ExecutableBytes) == 0 {
		return nil, "", fmt.Errorf("JOSS-BACKEND-002: empty AOT executable generated for %s", b.target)
	}
	if b.executableOnly {
		return img.ExecutableBytes, "", nil
	}
	var listing strings.Builder
	fmt.Fprintf(&listing, "; Compiled by Joss Native Backend (%s/%s, format=%s)\n", b.target.OS, b.target.Arch, img.Format)
	fmt.Fprintf(&listing, "; Target: %s/%s\n", b.target.OS, b.target.Arch)
	names := make([]string, 0, len(img.TextSymbols))
	for name := range img.TextSymbols {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		// Local block labels are qualified with "::" in the relocation
		// table. A colon in the listing terminates a symbol definition.
		display := name
		if owner, block, local := strings.Cut(name, "::"); local {
			display = ".L" + owner + "." + strings.ReplaceAll(block, "::", ".")
		}
		fmt.Fprintf(&listing, "%s: ; .text+0x%x\n", display, img.TextSymbols[name])
	}
	return img.ExecutableBytes, listing.String(), nil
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
	linked, err := linkImageLibraries(prog, b.target, b.seedTables)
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

	block, err := publishJossImage(img)
	if err != nil {
		return nil, err
	}
	return &jossJITExecutable{block: block, inheritProcessEnv: b.target.OS == "linux" && linked.Functions["__joss_process_clone"] != nil}, nil
}

type jossJITExecutable struct {
	block             *jossJITImage
	inheritProcessEnv bool
}

func (e *jossJITExecutable) Execute() (int, error) {
	if e == nil || e.block == nil {
		return 0, fmt.Errorf("JIT executable is nil or freed")
	}
	call := jit.CallFunc0
	if e.inheritProcessEnv {
		call = func(entry uintptr) (uintptr, error) { return callNativeEntry(entry, true) }
	}
	rc, err := e.block.WithEntry(call)
	if err != nil {
		return 0, err
	}
	return int(rc), nil
}

func (e *jossJITExecutable) Free() error {
	if e == nil || e.block == nil {
		return nil
	}
	return e.block.Free()
}
