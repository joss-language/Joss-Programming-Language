package main

import (
	"bytes"
	"encoding/gob"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	native "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	nativeleaf "github.com/jossecurity/joss/std/compiler/native"
)

func TestSeedRequestsAvoidApplicationServices(t *testing.T) {
	for _, host := range seedTargets {
		t.Run(host.OS+"_"+host.Arch, func(t *testing.T) {
			target := native.Target{OS: host.OS, Arch: host.Arch}
			request, err := seedRequest(target)
			if err != nil {
				t.Fatal(err)
			}
			if len(request) < 4 || string(request[:4]) != "JNB1" {
				t.Fatal("missing checked compiler request")
			}
			// Negative controls go through the same linker as the real request.
			for _, service := range []string{"joss_channel_event_signal", "joss_channel_event_wait", "__joss_sched_start_worker"} {
				p := ir.NewProgram("contaminated")
				main := ir.NewFunction("main", ir.TypeI64)
				p.AddFunction(main)
				main.EntryBlock.AddInstruction(&ir.CallRuntimeInst{Func: service, Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64)}})
				main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
				if _, err := native.EncodeSeedRequest(p, target); err == nil || !strings.Contains(err.Error(), "JOSS-SEED-004") {
					t.Errorf("compiler accepted %s or rejected it for an unrelated reason: %v", service, err)
				}
			}
		})
	}
}

func TestBackendDriverSourceParses(t *testing.T) {
	driver, err := nativeleaf.BackendDriverSource()
	if err != nil {
		t.Fatal(err)
	}
	p := parser.NewParser(parser.NewLexer(string(driver) + "\n" + string(nativeleaf.CanonicalSource(bootstrapEntry))))
	p.ParseProgram()
	if len(p.Errors()) != 0 {
		t.Fatalf("parse standalone driver: %v", p.Errors())
	}
}

func seedFixture(t *testing.T, host seedTarget, srcSHA string) compiledSeed {
	t.Helper()
	img := &native.JossBackendImageResult{
		Format: "jit", Text: []byte{1, 2, 3, 4}, PageAlign: 4096, RODataRVA: 4096, DataRVA: 8192,
		DataSize: 4096, DataOffsets: make(map[string]uint32),
	}
	for i, name := range []string{"mode", "reqPtr", "reqLen", "outPtr", "outCap", "outLen", "heldPtr", "heldLen"} {
		img.DataOffsets["global::JossBackendMailbox::$"+name] = uint32(i * 8)
	}
	if host.OS == "windows" {
		img.Imports = []native.JossBackendImport{{Library: "KERNEL32.dll", Symbol: "HeapAlloc", DataSlotOffset: 4096}}
		img.DataSize += 8
	}
	compressed, sum, err := encodeJBC1ArtifactBytes(srcSHA, host.OS, host.Arch, img)
	if err != nil {
		t.Fatal(err)
	}
	return compiledSeed{blobSHA: sum, compressed: compressed}
}

func TestBootstrapRequiresExternalReference(t *testing.T) {
	for _, mode := range [][3]bool{{true, false, false}, {false, true, false}, {true, true, false}, {false, false, false}, {false, true, true}} {
		if err := run(mode[0], mode[1], mode[2], ""); err == nil || !strings.Contains(err.Error(), "--compiler") {
			t.Fatalf("accepted missing compiler or ambiguous flags %v: %v", mode, err)
		}
	}
	if err := run(false, false, true, "forbidden"); err == nil {
		t.Fatal("check must never execute a compiler")
	}
	if nativeleaf.BackendImageEmbedded() {
		if err := run(true, false, false, "forbidden"); err == nil || !strings.Contains(err.Error(), "jossbootstrap") {
			t.Fatalf("generator embedded a shipped image: %v", err)
		}
	}
}

func TestCheckSeeds(t *testing.T) {
	srcSHA, err := nativeleaf.BackendSourceSHA()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("JOSS_TEST_SEED_READER") == "1" {
		if err := checkSeeds(srcSHA); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Chdir(t.TempDir())
	// Exercise an unrelated gob encoder only in the producer process.
	if err := gob.NewEncoder(io.Discard).Encode(struct{ Other string }{"other"}); err != nil {
		t.Fatal(err)
	}
	write := func(path string, content []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if len(seedTargets) != 6 {
		t.Fatalf("expected six hosts, got %d", len(seedTargets))
	}
	m := nativeleaf.NewBackendManifest(srcSHA)
	images := make([][]byte, len(seedTargets))
	for i, host := range seedTargets {
		raw := binding(host)
		if host.OS == "windows" {
			raw = bytes.ReplaceAll(raw, []byte("\n"), []byte("\r\n"))
		}
		write(host.Binding, raw)
		seed := seedFixture(t, host, srcSHA)
		images[i] = seed.compressed
		m.Images[i].SHA256 = seed.blobSHA
	}
	valid, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	write(manifestFile, valid)
	for i, host := range seedTargets {
		if err := checkSeeds(srcSHA); err == nil || !strings.Contains(filepath.ToSlash(err.Error()), host.OutFile) {
			t.Fatalf("expected missing %s: %v", host.OutFile, err)
		}
		write(host.OutFile, images[i])
	}
	if err := publishImages(m, images, false); err != nil {
		t.Fatal(err)
	}
	if err := publishImages(m, images, true); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestCheckSeeds$")
	cmd.Env = append(os.Environ(), "JOSS_TEST_SEED_READER=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("check in new process: %v\n%s", err, out)
	}
	host := seedTargets[5]
	assertRejected := func(t *testing.T, path string, raw []byte) {
		t.Helper()
		previous, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		defer write(path, previous)
		write(path, raw)
		if err := checkSeeds(srcSHA); err == nil || !strings.Contains(filepath.ToSlash(err.Error()), path) {
			t.Fatalf("expected rejection naming %s, got %v", path, err)
		}
	}
	code := string(binding(host))
	for name, invalid := range map[string]string{
		"build constraints": strings.Replace(code, "!jossbootstrap", "jossbootstrap", 1),
		"wrong OS":          strings.Replace(code, "darwin", "windows", 1),
		"wrong arch":        strings.Replace(code, "arm64", "amd64", 1),
		"wrong package":     strings.Replace(code, "package nativeleaf", "package other", 1),
		"extra code":        code + "func init() {}\n",
		"commented binding": "/*\n" + code + "*/\n",
		"foreign embed":     strings.Replace(code, "darwin_arm64", "darwin_amd64", 1),
	} {
		t.Run(name, func(t *testing.T) { assertRejected(t, host.Binding, []byte(invalid)) })
	}
	stale := strings.Repeat("0", 64)
	for name, invalid := range map[string]string{
		"wrong protocol":     strings.Replace(string(valid), "JBC1", "JBC0", 1),
		"unexpected field":   strings.Replace(string(valid), "{", "{\"path\":\"other\",", 1),
		"duplicate field":    strings.Replace(string(valid), "{", "{\"format\":\"JBC1\",", 1),
		"wrong host":         strings.Replace(string(valid), "darwin", "windows", 1),
		"duplicate arch":     strings.Replace(string(valid), "arm64", "amd64", 1),
		"stale with decoy":   strings.Replace(string(valid), srcSHA, stale, 1) + srcSHA,
		"stale source":       strings.Replace(string(valid), srcSHA, stale, 1),
		"malformed checksum": strings.Replace(string(valid), m.Images[0].SHA256, "abc", 1),
	} {
		t.Run(name, func(t *testing.T) { assertRejected(t, manifestFile, []byte(invalid)) })
	}
	t.Run("digest", func(t *testing.T) {
		write(manifestFile, bytes.Replace(valid, []byte(m.Images[5].SHA256), []byte(stale), 1))
		defer write(manifestFile, valid)
		if err := checkSeeds(srcSHA); err == nil || !strings.Contains(err.Error(), "JOSS-SEED-004") {
			t.Fatalf("bad digest: %v", err)
		}
	})
	for name, seed := range map[string]compiledSeed{"foreign": seedFixture(t, seedTargets[0], srcSHA), "stale": seedFixture(t, host, stale)} {
		t.Run(name+" payload", func(t *testing.T) {
			write(manifestFile, bytes.Replace(valid, []byte(m.Images[5].SHA256), []byte(seed.blobSHA), 1))
			defer write(manifestFile, valid)
			assertRejected(t, host.OutFile, seed.compressed)
		})
	}
	t.Run("read-only reproduction", func(t *testing.T) {
		write(host.OutFile, []byte("corrupt"))
		defer write(host.OutFile, images[5])
		if err := publishImages(m, images, true); err == nil || !strings.Contains(err.Error(), host.OutFile) {
			t.Fatalf("failed to detect change: %v", err)
		}
		if got, _ := os.ReadFile(host.OutFile); string(got) != "corrupt" {
			t.Fatal("reproduction overwrote the checked image")
		}
	})
	t.Run("legacy inputs", func(t *testing.T) {
		path := compilerDir + "seed_backend_windows_amd64_generated.go"
		write(path, []byte("package nativeleaf\n"))
		defer os.Remove(path)
		if err := checkSeeds(srcSHA); err == nil {
			t.Fatal("legacy bootstrap accepted")
		}
	})
	t.Run("additional payload", func(t *testing.T) {
		write(imageDir+"other.jbc1.z", images[0])
		if err := checkSeeds(srcSHA); err == nil {
			t.Fatal("unlisted image accepted")
		}
	})
}
