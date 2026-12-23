package nativeleaf

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/gob"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"strings"
)

//go:embed abi/*.joss formats/*.joss host/*.joss isa/*.joss instruction.joss verifier.joss encoder.joss layout.joss relocation.joss image.joss regalloc.joss linker.joss selector.joss backend.joss
var backendSources embed.FS

// BackendSeedImport records an import from the JBC1 image.
type BackendSeedImport struct {
	DLL            string
	Symbol         string
	DataSlotOffset uint32
}

// BackendSeedOffset stores a named section offset in sorted deterministic order.
type BackendSeedOffset struct {
	Name   string
	Offset uint32
}

// BackendSeedJBC1Reloc stores a JBC1 relocation emitted by the pure-Joss native linker.
type BackendSeedJBC1Reloc struct {
	Offset uint32
	Kind   uint32
	Target string
	Addend int64
}

// BackendSeedArtifact carries the verified compiled seed image for a single (GOOS, GOARCH) host.
type BackendSeedArtifact struct {
	SourceSHA      string
	OS             string
	Arch           string
	NativeJBC1     bool
	TextRVA        uint32
	RODataRVA      uint32
	DataRVA        uint32
	PageAlign      uint32
	DataSize       uint32
	Text           []byte
	ROData         []byte
	RODataOffsets  []BackendSeedOffset
	DataOffsets    []BackendSeedOffset
	JBC1Relocs     []BackendSeedJBC1Reloc
	DynamicImports []BackendSeedImport
	ModeOff        int
	ReqPtrOff      int
	ReqLenOff      int
	OutPtrOff      int
	OutCapOff      int
	OutLenOff      int
	HeldPtrOff     int
	HeldLenOff     int
}

// Gob assigns type IDs process-wide on first use. Reserve the seed schema
// before unrelated encoders (e.g. plugin bytecode) can change its wire bytes.
func init() {
	if err := gob.NewEncoder(io.Discard).Encode(&BackendSeedArtifact{}); err != nil {
		panic(err)
	}
}

type embeddedBackendSeedRecord struct {
	OS, Arch      string
	SourceSHA     string
	BlobSHA       string
	CompressedB64 string
}

var registeredBackendSeeds = map[string]embeddedBackendSeedRecord{}

func registerBackendSeed(rec embeddedBackendSeedRecord) {
	registeredBackendSeeds[rec.OS+"/"+rec.Arch] = rec
}

func walkBackendSources(visit func(string, []byte)) error {
	return fs.WalkDir(backendSources, ".", func(path string, d fs.DirEntry, err error) error {
		// Only the separate scalar leaf driver uses NativeLeafForm.
		if err != nil || d.IsDir() || path == "isa/forms.joss" {
			return err
		}
		raw, err := backendSources.ReadFile(path)
		if err != nil {
			return err
		}
		visit(path, CanonicalSource(raw))
		return nil
	})
}

// BackendDriverSource joins the backend and ISA sources in deterministic LF
// order. The bootstrap compiler supplies its own host bridge.
func BackendDriverSource() ([]byte, error) {
	var out bytes.Buffer
	err := walkBackendSources(func(path string, source []byte) {
		if path != "host/bridge.joss" {
			out.Write(source)
			out.WriteByte('\n')
		}
	})
	return out.Bytes(), err
}

// BackendSourceSHA fingerprints the complete backend, including its host bridge.
func BackendSourceSHA() (string, error) {
	h := sha256.New()
	err := walkBackendSources(func(path string, source []byte) {
		_, _ = h.Write([]byte(path))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(source)
		_, _ = h.Write([]byte{0})
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// LoadBackendSeed verifies the source digest and decompresses the compiled JIT seed for (osName, archName).
func LoadBackendSeed(osName, archName string) (*BackendSeedArtifact, error) {
	key := osName + "/" + archName
	rec, ok := registeredBackendSeeds[key]
	if !ok {
		return nil, fmt.Errorf("JOSS-SEED-001: backend seed not compiled for host %s", key)
	}
	srcSHA, err := BackendSourceSHA()
	if err != nil {
		return nil, err
	}
	if srcSHA != rec.SourceSHA {
		return nil, fmt.Errorf("JOSS-SEED-002: backend Joss sources changed (%s != %s); run go run ./tools/backendseed --generate", srcSHA, rec.SourceSHA)
	}
	return DecodeBackendSeed(osName, archName, srcSHA, rec.BlobSHA, rec.CompressedB64)
}

// DecodeBackendSeed checks a single embedded or external seed against the
// expected host and source fingerprint before it can be published as JIT code.
func DecodeBackendSeed(osName, archName, srcSHA, blobSHA, compressedB64 string) (*BackendSeedArtifact, error) {
	key := osName + "/" + archName
	if (osName != "linux" && osName != "windows" && osName != "darwin") || (archName != "amd64" && archName != "arm64") {
		return nil, fmt.Errorf("JOSS-SEED-001: unsupported backend seed host %s", key)
	}
	if len(srcSHA) != sha256.Size*2 || strings.ToLower(srcSHA) != srcSHA {
		return nil, fmt.Errorf("JOSS-SEED-002: invalid source fingerprint for %s", key)
	}
	if _, err := hex.DecodeString(srcSHA); err != nil {
		return nil, fmt.Errorf("JOSS-SEED-002: invalid source fingerprint for %s: %w", key, err)
	}
	const maxSeedBytes = 64 << 20
	if len(compressedB64) > base64.StdEncoding.EncodedLen(maxSeedBytes) || strings.ContainsAny(compressedB64, "\r\n") {
		return nil, fmt.Errorf("JOSS-SEED-003: oversized or noncanonical seed base64 for %s", key)
	}
	compressed, err := base64.StdEncoding.Strict().DecodeString(compressedB64)
	if err != nil {
		return nil, fmt.Errorf("JOSS-SEED-003: invalid seed base64 for %s: %w", key, err)
	}
	if digest(compressed) != blobSHA {
		return nil, fmt.Errorf("JOSS-SEED-004: corrupted seed checksum for %s", key)
	}
	stream := bytes.NewReader(compressed)
	zr, err := zlib.NewReader(stream)
	if err != nil {
		return nil, fmt.Errorf("JOSS-SEED-005: zlib reader failed: %w", err)
	}
	defer zr.Close()
	rawGob, err := io.ReadAll(io.LimitReader(zr, maxSeedBytes+1))
	if err != nil {
		return nil, fmt.Errorf("JOSS-SEED-006: seed decompress failed: %w", err)
	}
	if len(rawGob) > maxSeedBytes || stream.Len() != 0 {
		return nil, fmt.Errorf("JOSS-SEED-006: oversized seed or trailing compressed data for %s", key)
	}
	var art BackendSeedArtifact
	if err := gob.NewDecoder(bytes.NewReader(rawGob)).Decode(&art); err != nil {
		return nil, fmt.Errorf("JOSS-SEED-007: seed decode failed: %w", err)
	}
	// Gob normally ignores unknown fields, including legacy PendingRelocs.
	// Require exactly one canonical artifact with the current schema.
	var canonical bytes.Buffer
	if err := gob.NewEncoder(&canonical).Encode(&art); err != nil {
		return nil, fmt.Errorf("JOSS-SEED-007: seed re-encode failed: %w", err)
	}
	if !bytes.Equal(canonical.Bytes(), rawGob) {
		return nil, fmt.Errorf("JOSS-SEED-007: noncanonical or legacy seed gob for %s", key)
	}
	if art.OS != osName || art.Arch != archName || art.SourceSHA != srcSHA {
		return nil, fmt.Errorf("JOSS-SEED-008: seed host or source mismatch for %s", key)
	}
	if err := art.validateJBC1(); err != nil {
		return nil, fmt.Errorf("JOSS-SEED-009: invalid JBC1 seed for %s: %w", key, err)
	}
	return &art, nil
}

func (a *BackendSeedArtifact) validateJBC1() error {
	if !a.NativeJBC1 || len(a.JBC1Relocs) != 0 {
		return fmt.Errorf("expected a fully linked NativeJBC1 image without pending relocations")
	}
	if len(a.Text) == 0 || (a.Arch == "arm64" && len(a.Text)%4 != 0) {
		return fmt.Errorf("invalid text size %d", len(a.Text))
	}
	page := uint64(a.PageAlign)
	if page != 4096 && page != 16384 && page != 65536 {
		return fmt.Errorf("invalid page alignment %d", page)
	}
	align := func(n int) uint64 { return (uint64(n) + page - 1) &^ (page - 1) }
	rodataRVA := align(len(a.Text))
	dataRVA := rodataRVA + align(max(len(a.ROData), 1))
	if a.TextRVA != 0 || uint64(a.RODataRVA) != rodataRVA || uint64(a.DataRVA) != dataRVA || dataRVA+uint64(a.DataSize) > 1<<32-1 {
		return fmt.Errorf("invalid PIC section layout")
	}
	importBytes := uint64(len(a.DynamicImports)) * 8
	if uint64(a.DataSize) < 4096+importBytes || a.DataSize%8 != 0 {
		return fmt.Errorf("invalid data size %d for %d imports", a.DataSize, len(a.DynamicImports))
	}
	importBase := a.DataSize - uint32(importBytes)
	if _, err := seedOffsets("rodata", a.RODataOffsets, uint32(len(a.ROData)), 1); err != nil {
		return err
	}
	data, err := seedOffsets("data", a.DataOffsets, importBase, 8)
	if err != nil {
		return err
	}
	for _, field := range []struct {
		name string
		off  int
	}{
		{"mode", a.ModeOff}, {"reqPtr", a.ReqPtrOff}, {"reqLen", a.ReqLenOff},
		{"outPtr", a.OutPtrOff}, {"outCap", a.OutCapOff}, {"outLen", a.OutLenOff},
		{"heldPtr", a.HeldPtrOff}, {"heldLen", a.HeldLenOff},
	} {
		off, ok := data["global::JossBackendMailbox::$"+field.name]
		if !ok || int(off) != field.off {
			return fmt.Errorf("missing or inconsistent mailbox offset for %s", field.name)
		}
	}

	imports := make(map[string]bool, len(a.DynamicImports))
	for i, imp := range a.DynamicImports {
		key := imp.DLL + "::" + imp.Symbol
		if imp.DLL == "" || imp.Symbol == "" || strings.IndexByte(key, 0) >= 0 || imports[key] {
			return fmt.Errorf("invalid or duplicate import %q", key)
		}
		imports[key] = true
		if imp.DataSlotOffset != importBase+uint32(i)*8 {
			return fmt.Errorf("invalid import slot %d for %q", imp.DataSlotOffset, key)
		}
	}
	return nil
}

func seedOffsets(section string, entries []BackendSeedOffset, size, alignment uint32) (map[string]uint32, error) {
	offsets := make(map[string]uint32, len(entries))
	used := make(map[uint32]bool, len(entries))
	var previous string
	for _, e := range entries {
		if e.Name <= previous || strings.IndexByte(e.Name, 0) >= 0 || e.Offset >= size || e.Offset%alignment != 0 || used[e.Offset] {
			return nil, fmt.Errorf("invalid or duplicate %s symbol %q at %d", section, e.Name, e.Offset)
		}
		previous = e.Name
		offsets[e.Name] = e.Offset
		used[e.Offset] = true
	}
	return offsets, nil
}
