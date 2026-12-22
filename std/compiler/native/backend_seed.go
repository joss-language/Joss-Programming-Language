package nativeleaf

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/gob"
	"fmt"
	"io"
	"io/fs"
)

//go:embed abi/*.joss formats/*.joss host/*.joss isa/x86_64.joss isa/aarch64.joss instruction.joss verifier.joss encoder.joss layout.joss relocation.joss image.joss regalloc.joss linker.joss selector.joss backend.joss
var backendSources embed.FS

// BackendSeedReloc mirrors native.BackendSeedReloc inside generated per-target seeds.
type BackendSeedReloc struct {
	RefOp         string
	RefVariant    int
	Kind          uint32
	PatchOffset   int
	TargetLabel   string
	TargetOff     uint32
	IATSlot       int
	DynamicIATKey string
}

// BackendSeedImport mirrors native.BackendSeedImport inside generated per-target seeds.
type BackendSeedImport struct {
	DLL    string
	Symbol string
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
	DataSize       uint32
	Text           []byte
	ROData         []byte
	RODataOffsets  []BackendSeedOffset
	DataOffsets    []BackendSeedOffset
	JBC1Relocs     []BackendSeedJBC1Reloc
	PendingRelocs  []BackendSeedReloc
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

// BackendSourceSHA returns the SHA-256 digest across all canonical Phase 5.0 backend .joss sources.
func BackendSourceSHA() (string, error) {
	h := sha256.New()
	err := fs.WalkDir(backendSources, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := backendSources.ReadFile(path)
		if err != nil {
			return err
		}
		_, _ = h.Write([]byte(path))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(CanonicalSource(raw))
		_, _ = h.Write([]byte{0})
		return nil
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
	compressed, err := base64.StdEncoding.DecodeString(rec.CompressedB64)
	if err != nil {
		return nil, fmt.Errorf("JOSS-SEED-003: invalid seed base64 for %s: %w", key, err)
	}
	if digest(compressed) != rec.BlobSHA {
		return nil, fmt.Errorf("JOSS-SEED-004: corrupted seed checksum for %s", key)
	}
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, fmt.Errorf("JOSS-SEED-005: zlib reader failed: %w", err)
	}
	defer zr.Close()
	rawGob, err := io.ReadAll(zr)
	if err != nil {
		return nil, fmt.Errorf("JOSS-SEED-006: seed decompress failed: %w", err)
	}
	var art BackendSeedArtifact
	if err := gob.NewDecoder(bytes.NewReader(rawGob)).Decode(&art); err != nil {
		return nil, fmt.Errorf("JOSS-SEED-007: seed decode failed: %w", err)
	}
	return &art, nil
}
