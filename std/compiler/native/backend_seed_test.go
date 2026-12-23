package nativeleaf

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/gob"
	"fmt"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Capture the expected inputs at build time. A concurrent edit must not
// compare a running test binary to a newer version of the source tree.
//
//go:embed abi/*.joss formats/*.joss host/bridge.joss isa/*.joss backend.joss encoder.joss image.joss instruction.joss layout.joss linker.joss regalloc.joss relocation.joss selector.joss verifier.joss
var driverInputs embed.FS

func TestBackendDriverSource(t *testing.T) {
	src, err := BackendDriverSource()
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(src, []byte("\r\n")) {
		t.Fatal("noncanonical line endings")
	}
	isa, err := fs.Glob(driverInputs, "isa/*.joss")
	if err != nil || len(isa) == 0 {
		t.Fatalf("ISA files: %v, %v", isa, err)
	}
	for _, path := range append(isa, "host/bridge.joss") {
		raw, err := driverInputs.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := 1
		if path == "isa/forms.joss" || path == "host/bridge.joss" {
			want = 0
		}
		if n := bytes.Count(src, CanonicalSource(raw)); n != want {
			t.Errorf("%s occurs %d times, want %d", path, n, want)
		}
	}
	var want bytes.Buffer
	hash := sha256.New()
	err = fs.WalkDir(driverInputs, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path == "isa/forms.joss" {
			return err
		}
		raw, err := driverInputs.ReadFile(path)
		if err != nil {
			return err
		}
		b := CanonicalSource(raw)
		fmt.Fprintf(hash, "%s\x00%s\x00", path, b)
		if path != "host/bridge.joss" {
			want.Write(b)
			want.WriteByte('\n')
		}
		return nil
	})
	if err != nil || !bytes.Equal(src, want.Bytes()) {
		t.Fatalf("backend source order or separators: %v", err)
	}
	got, err := BackendSourceSHA()
	if err != nil || got != fmt.Sprintf("%x", hash.Sum(nil)) {
		t.Fatalf("backend source digest %s, %v", got, err)
	}
}

func testBackendArtifact() BackendSeedArtifact {
	a := BackendSeedArtifact{
		OS: "windows", Arch: "amd64", SourceSHA: digest([]byte("driver")), NativeJBC1: true,
		PageAlign: 4096, RODataRVA: 4096, DataRVA: 8192, DataSize: 4112,
		Text: []byte{1, 2, 3, 4}, ROData: []byte("hello\x00"),
		RODataOffsets:  []BackendSeedOffset{{"hello", 0}},
		DynamicImports: []BackendSeedImport{{"KERNEL32.dll", "GetProcessHeap", 4096}, {"KERNEL32.dll", "HeapAlloc", 4104}},
		ModeOff:        0, ReqPtrOff: 8, ReqLenOff: 16, OutPtrOff: 24,
		OutCapOff: 32, OutLenOff: 40, HeldPtrOff: 48, HeldLenOff: 56,
	}
	for i, name := range []string{"mode", "reqPtr", "reqLen", "outPtr", "outCap", "outLen", "heldPtr", "heldLen"} {
		a.DataOffsets = append(a.DataOffsets, BackendSeedOffset{"global::JossBackendMailbox::$" + name, uint32(i) * 8})
	}
	sort.Slice(a.DataOffsets, func(i, j int) bool { return a.DataOffsets[i].Name < a.DataOffsets[j].Name })
	return a
}

func seedGob(t *testing.T, value any) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := gob.NewEncoder(&b).Encode(value); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func compressSeed(t *testing.T, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func decodeTestSeed(t *testing.T, a BackendSeedArtifact) (*BackendSeedArtifact, error) {
	t.Helper()
	compressed := compressSeed(t, seedGob(t, &a))
	return DecodeBackendSeed(a.OS, a.Arch, a.SourceSHA, digest(compressed), base64.StdEncoding.EncodeToString(compressed))
}

func TestDecodeBackendSeedPIC(t *testing.T) {
	for _, page := range []uint32{4096, 16384, 65536} {
		a := testBackendArtifact()
		a.PageAlign, a.RODataRVA, a.DataRVA = page, page*2, page*3
		a.Text = make([]byte, page+4)
		if page != 4096 {
			a.Arch, a.OS = "arm64", "linux"
			a.ROData, a.RODataOffsets = nil, nil
			a.DynamicImports, a.DataSize = nil, 4096
		}
		got, err := decodeTestSeed(t, a)
		if err != nil || !reflect.DeepEqual(got, &a) {
			t.Fatalf("page %d: seed did not round trip: %v", page, err)
		}
	}
}

func TestDecodeBackendSeedRejectsInvalidImage(t *testing.T) {
	for name, mutate := range map[string]func(*BackendSeedArtifact){
		"legacy":                  func(a *BackendSeedArtifact) { a.NativeJBC1 = false },
		"pending relocation":      func(a *BackendSeedArtifact) { a.JBC1Relocs = []BackendSeedJBC1Reloc{{Kind: 3}} },
		"empty text":              func(a *BackendSeedArtifact) { a.Text = nil },
		"partial instruction":     func(a *BackendSeedArtifact) { a.Arch = "arm64"; a.Text = a.Text[:3] },
		"page":                    func(a *BackendSeedArtifact) { a.PageAlign = 8192 },
		"text RVA":                func(a *BackendSeedArtifact) { a.TextRVA++ },
		"rodata RVA":              func(a *BackendSeedArtifact) { a.RODataRVA++ },
		"data RVA":                func(a *BackendSeedArtifact) { a.DataRVA += 4096 },
		"image overflow":          func(a *BackendSeedArtifact) { a.DataSize = ^uint32(7) },
		"short data before slots": func(a *BackendSeedArtifact) { a.DataSize = 4104 },
		"slot underflow":          func(a *BackendSeedArtifact) { a.DataSize = 8 },
		"missing mailbox":         func(a *BackendSeedArtifact) { a.DataOffsets = a.DataOffsets[1:] },
		"negative mailbox":        func(a *BackendSeedArtifact) { a.ReqPtrOff = -8 },
		"aliased mailbox":         func(a *BackendSeedArtifact) { a.ModeOff = a.OutPtrOff },
		"unaligned mailbox":       func(a *BackendSeedArtifact) { a.HeldLenOff = 3; a.DataOffsets[0].Offset = 3 },
		"overlapping mailbox":     func(a *BackendSeedArtifact) { a.HeldLenOff = 48; a.DataOffsets[0].Offset = 48 },
		"mailbox in IAT":          func(a *BackendSeedArtifact) { a.HeldLenOff = 4096; a.DataOffsets[0].Offset = 4096 },
		"duplicate name":          func(a *BackendSeedArtifact) { a.DataOffsets[1].Name = a.DataOffsets[0].Name },
		"unsorted symbols":        func(a *BackendSeedArtifact) { a.DataOffsets[0], a.DataOffsets[1] = a.DataOffsets[1], a.DataOffsets[0] },
		"rodata bounds":           func(a *BackendSeedArtifact) { a.RODataOffsets[0].Offset = uint32(len(a.ROData)) },
		"duplicate import":        func(a *BackendSeedArtifact) { a.DynamicImports[1].Symbol = a.DynamicImports[0].Symbol },
		"empty DLL":               func(a *BackendSeedArtifact) { a.DynamicImports[0].DLL = "" },
		"NUL symbol":              func(a *BackendSeedArtifact) { a.DynamicImports[0].Symbol += "\x00" },
		"missing slot":            func(a *BackendSeedArtifact) { a.DynamicImports[0].DataSlotOffset = 0 },
		"slot order": func(a *BackendSeedArtifact) {
			a.DynamicImports[0], a.DynamicImports[1] = a.DynamicImports[1], a.DynamicImports[0]
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := testBackendArtifact()
			mutate(&a)
			if got, err := decodeTestSeed(t, a); got != nil || err == nil || !strings.Contains(err.Error(), "JOSS-SEED-009") {
				t.Fatalf("expected image rejection, got %v", err)
			}
		})
	}
}

func TestDecodeBackendSeedEnvelope(t *testing.T) {
	a := testBackendArtifact()
	raw := seedGob(t, &a)
	compressed := compressSeed(t, raw)
	b64 := base64.StdEncoding.EncodeToString
	reject := func(osName, arch, source, blob, encoded, code string) {
		t.Helper()
		if got, err := DecodeBackendSeed(osName, arch, source, blob, encoded); got != nil || err == nil || !strings.Contains(err.Error(), code) {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
	sum := digest(compressed)
	reject("android", a.Arch, a.SourceSHA, sum, b64(compressed), "JOSS-SEED-001")
	reject(a.OS, a.Arch, "bad", sum, b64(compressed), "JOSS-SEED-002")
	reject(a.OS, a.Arch, a.SourceSHA, sum, b64(compressed)+"\n", "JOSS-SEED-003")
	reject(a.OS, a.Arch, a.SourceSHA, sum, "!", "JOSS-SEED-003")
	reject(a.OS, a.Arch, a.SourceSHA, digest(raw), b64(compressed), "JOSS-SEED-004")
	reject("linux", a.Arch, a.SourceSHA, sum, b64(compressed), "JOSS-SEED-008")
	reject(a.OS, "arm64", a.SourceSHA, sum, b64(compressed), "JOSS-SEED-008")
	reject(a.OS, a.Arch, digest(nil), sum, b64(compressed), "JOSS-SEED-008")
	legacy := struct {
		NativeJBC1    bool
		PendingRelocs []int
	}{true, []int{1}}
	for _, tc := range []struct {
		data []byte
		code string
	}{
		{raw, "JOSS-SEED-005"},
		{compressed[:len(compressed)-1], "JOSS-SEED-006"},
		{append(bytes.Clone(compressed), 0), "JOSS-SEED-006"},
		{compressSeed(t, raw[:len(raw)-1]), "JOSS-SEED-007"},
		{compressSeed(t, append(bytes.Clone(raw), 0)), "JOSS-SEED-007"},
		{compressSeed(t, seedGob(t, legacy)), "JOSS-SEED-007"},
	} {
		reject(a.OS, a.Arch, a.SourceSHA, digest(tc.data), b64(tc.data), tc.code)
	}
}

func TestLoadBackendSeedValidatesEmbeddedRecord(t *testing.T) {
	a := testBackendArtifact()
	var err error
	a.SourceSHA, err = BackendSourceSHA()
	if err != nil {
		t.Fatal(err)
	}
	key := a.OS + "/" + a.Arch
	old, exists := registeredBackendSeeds[key]
	t.Cleanup(func() {
		if exists {
			registeredBackendSeeds[key] = old
		} else {
			delete(registeredBackendSeeds, key)
		}
	})
	compressed := compressSeed(t, seedGob(t, &a))
	rec := embeddedBackendSeedRecord{a.OS, a.Arch, a.SourceSHA, digest(compressed), base64.StdEncoding.EncodeToString(compressed)}
	registerBackendSeed(rec)
	if got, err := LoadBackendSeed(a.OS, a.Arch); err != nil || !reflect.DeepEqual(got, &a) {
		t.Fatalf("load valid record: %v", err)
	}
	rec.SourceSHA = digest(nil)
	registerBackendSeed(rec)
	if _, err := LoadBackendSeed(a.OS, a.Arch); err == nil {
		t.Fatal("accepted stale source")
	}
	rec.SourceSHA, rec.BlobSHA = a.SourceSHA, digest(nil)
	registerBackendSeed(rec)
	if _, err := LoadBackendSeed(a.OS, a.Arch); err == nil {
		t.Fatal("accepted corrupt blob")
	}
}
