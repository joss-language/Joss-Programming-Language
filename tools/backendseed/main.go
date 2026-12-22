// Command backendseed compiles the Phase 5.0 pure-Joss native backend seed into
// compressed build-tagged Go files under std/compiler/native/ for all 6 host targets.
package main

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/gob"
	"flag"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"

	"github.com/jossecurity/joss/pkg/analyzer"
	native "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	nativeleaf "github.com/jossecurity/joss/std/compiler/native"
)

var seedTargets = []struct {
	OS        string
	Arch      string
	BuildTag  string
	OutFile   string
	ConstName string
}{
	{"linux", "amd64", "linux && amd64", "std/compiler/native/seed_backend_linux_amd64_generated.go", "seedBackendLinuxAMD64"},
	{"linux", "arm64", "linux && arm64", "std/compiler/native/seed_backend_linux_arm64_generated.go", "seedBackendLinuxARM64"},
	{"windows", "amd64", "windows && amd64", "std/compiler/native/seed_backend_windows_amd64_generated.go", "seedBackendWindowsAMD64"},
	{"windows", "arm64", "windows && arm64", "std/compiler/native/seed_backend_windows_arm64_generated.go", "seedBackendWindowsARM64"},
	{"darwin", "amd64", "darwin && amd64", "std/compiler/native/seed_backend_darwin_amd64_generated.go", "seedBackendDarwinAMD64"},
	{"darwin", "arm64", "darwin && arm64", "std/compiler/native/seed_backend_darwin_arm64_generated.go", "seedBackendDarwinARM64"},
}

func compileSeedProgramForTarget(osName, archName string) (*ir.Program, error) {
	const entrySource = `public func main(): int {
    return __joss_backend_mailbox_run()
}
`
	p := parser.NewParser(parser.NewLexer(entrySource))
	progAST := p.ParseProgram()
	if len(p.Errors()) > 0 {
		return nil, fmt.Errorf("seed parser errors: %v", p.Errors())
	}
	units := []analyzer.SourceUnit{{Path: "backend_seed_entry.joss", Program: progAST}}
	res := core.AnalyzeSourceUnitsForTarget(units, osName, archName)
	if res.Prepared.HasErrors() {
		return nil, fmt.Errorf("seed semantic analysis errors (%s/%s): %v", osName, archName, res.Prepared.Diagnostics)
	}
	graph := analyzer.BuildReachabilityGraph(res.Prepared, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
	irProg, err := ir.LowerAndVerify(res.Prepared, "joss_backend_seed", graph)
	if err != nil {
		return nil, fmt.Errorf("seed lowering/verify failed (%s/%s): %w", osName, archName, err)
	}
	native.StripMailboxStaticInit(irProg)
	if err := ir.NewVerifier().Verify(irProg); err != nil {
		return nil, fmt.Errorf("seed post-strip verify failed (%s/%s): %w", osName, archName, err)
	}
	return irProg, nil
}

func encodeArtifactBytes(srcSHA string, p *native.BackendSeedPayload) ([]byte, string, error) {
	art := nativeleaf.BackendSeedArtifact{
		SourceSHA:  srcSHA,
		OS:         p.OS,
		Arch:       p.Arch,
		Text:       p.Text,
		ROData:     p.ROData,
		ModeOff:    p.ModeOff,
		ReqPtrOff:  p.ReqPtrOff,
		ReqLenOff:  p.ReqLenOff,
		OutPtrOff:  p.OutPtrOff,
		OutCapOff:  p.OutCapOff,
		OutLenOff:  p.OutLenOff,
		HeldPtrOff: p.HeldPtrOff,
		HeldLenOff: p.HeldLenOff,
	}
	art.PendingRelocs = make([]nativeleaf.BackendSeedReloc, len(p.PendingRelocs))
	for i, r := range p.PendingRelocs {
		art.PendingRelocs[i] = nativeleaf.BackendSeedReloc{
			RefOp:         r.RefOp,
			RefVariant:    r.RefVariant,
			Kind:          r.Kind,
			PatchOffset:   r.PatchOffset,
			TargetLabel:   r.TargetLabel,
			TargetOff:     r.TargetOff,
			IATSlot:       r.IATSlot,
			DynamicIATKey: r.DynamicIATKey,
		}
	}
	art.DynamicImports = make([]nativeleaf.BackendSeedImport, len(p.DynamicImports))
	for i, im := range p.DynamicImports {
		art.DynamicImports[i] = nativeleaf.BackendSeedImport{DLL: im.DLL, Symbol: im.Symbol}
	}

	var gobBuf bytes.Buffer
	if err := gob.NewEncoder(&gobBuf).Encode(&art); err != nil {
		return nil, "", err
	}
	var zBuf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&zBuf, zlib.BestCompression)
	if err != nil {
		return nil, "", err
	}
	if _, err := zw.Write(gobBuf.Bytes()); err != nil {
		_ = zw.Close()
		return nil, "", err
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	comp := zBuf.Bytes()
	sum := fmt.Sprintf("%x", sha256.Sum256(comp))
	return comp, sum, nil
}

func sortedOffsets(m map[string]uint32) []nativeleaf.BackendSeedOffset {
	out := make([]nativeleaf.BackendSeedOffset, 0, len(m))
	for k, v := range m {
		out = append(out, nativeleaf.BackendSeedOffset{Name: k, Offset: v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func encodeJBC1ArtifactBytes(srcSHA, osName, archName string, img *native.JossBackendImageResult) ([]byte, string, error) {
	mailbox := func(name string) (int, error) {
		key := "global::JossBackendMailbox::$" + name
		off, ok := img.DataOffsets[key]
		if !ok {
			return 0, fmt.Errorf("missing mailbox offset %s in JBC1 seed (%s/%s)", key, osName, archName)
		}
		return int(off), nil
	}
	modeOff, err := mailbox("mode")
	if err != nil {
		return nil, "", err
	}
	reqPtrOff, err := mailbox("reqPtr")
	if err != nil {
		return nil, "", err
	}
	reqLenOff, err := mailbox("reqLen")
	if err != nil {
		return nil, "", err
	}
	outPtrOff, err := mailbox("outPtr")
	if err != nil {
		return nil, "", err
	}
	outCapOff, err := mailbox("outCap")
	if err != nil {
		return nil, "", err
	}
	outLenOff, err := mailbox("outLen")
	if err != nil {
		return nil, "", err
	}
	heldPtrOff, err := mailbox("heldPtr")
	if err != nil {
		return nil, "", err
	}
	heldLenOff, err := mailbox("heldLen")
	if err != nil {
		return nil, "", err
	}

	art := nativeleaf.BackendSeedArtifact{
		SourceSHA:     srcSHA,
		OS:            osName,
		Arch:          archName,
		NativeJBC1:    true,
		DataSize:      img.DataSize,
		Text:          img.Text,
		ROData:        img.ROData,
		RODataOffsets: sortedOffsets(img.RODataOffsets),
		DataOffsets:   sortedOffsets(img.DataOffsets),
		ModeOff:       modeOff,
		ReqPtrOff:     reqPtrOff,
		ReqLenOff:     reqLenOff,
		OutPtrOff:     outPtrOff,
		OutCapOff:     outCapOff,
		OutLenOff:     outLenOff,
		HeldPtrOff:    heldPtrOff,
		HeldLenOff:    heldLenOff,
	}
	art.JBC1Relocs = make([]nativeleaf.BackendSeedJBC1Reloc, len(img.Relocs))
	for i, r := range img.Relocs {
		art.JBC1Relocs[i] = nativeleaf.BackendSeedJBC1Reloc{
			Offset: r.Offset,
			Kind:   r.Kind,
			Target: r.Target,
			Addend: r.Addend,
		}
	}
	art.DynamicImports = make([]nativeleaf.BackendSeedImport, len(img.Imports))
	for i, im := range img.Imports {
		art.DynamicImports[i] = nativeleaf.BackendSeedImport{DLL: im.Library, Symbol: im.Symbol}
	}

	var gobBuf bytes.Buffer
	if err := gob.NewEncoder(&gobBuf).Encode(&art); err != nil {
		return nil, "", err
	}
	var zBuf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&zBuf, zlib.BestCompression)
	if err != nil {
		return nil, "", err
	}
	if _, err := zw.Write(gobBuf.Bytes()); err != nil {
		_ = zw.Close()
		return nil, "", err
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	comp := zBuf.Bytes()
	sum := fmt.Sprintf("%x", sha256.Sum256(comp))
	return comp, sum, nil
}

func run(generate bool, check bool, self bool) error {
	if !generate && !check {
		return fmt.Errorf("usage: backendseed [--generate | --check] [--self]")
	}
	srcSHA, err := nativeleaf.BackendSourceSHA()
	if err != nil {
		return err
	}

	if check && !generate {
		for _, tgt := range seedTargets {
			raw, err := os.ReadFile(tgt.OutFile)
			if err != nil {
				return fmt.Errorf("missing generated backend seed %s: %w", tgt.OutFile, err)
			}
			if !bytes.Contains(raw, []byte(srcSHA)) {
				return fmt.Errorf("stale backend seed %s (expected SourceSHA %s); run go run ./tools/backendseed --generate", tgt.OutFile, srcSHA)
			}
		}
		return nil
	}

	for _, tgt := range seedTargets {
		tProg, err := compileSeedProgramForTarget(tgt.OS, tgt.Arch)
		if err != nil {
			return err
		}
		var comp []byte
		var blobSHA string
		if self {
			joss := native.NewJossNativeBackend(native.Target{OS: tgt.OS, Arch: tgt.Arch}, false)
			img, err := joss.CompileJITWireImage(tProg)
			if err != nil {
				return fmt.Errorf("self-compile backend seed %s/%s: %w", tgt.OS, tgt.Arch, err)
			}
			comp, blobSHA, err = encodeJBC1ArtifactBytes(srcSHA, tgt.OS, tgt.Arch, img)
			if err != nil {
				return err
			}
		} else {
			payload, err := native.EmitBackendSeedPayload(tProg, native.Target{OS: tgt.OS, Arch: tgt.Arch})
			if err != nil {
				return fmt.Errorf("emit backend seed %s/%s: %w", tgt.OS, tgt.Arch, err)
			}
			comp, blobSHA, err = encodeArtifactBytes(srcSHA, payload)
			if err != nil {
				return err
			}
		}
		b64 := base64.StdEncoding.EncodeToString(comp)
		code := fmt.Sprintf(`//go:build %s

// Code generated by go run ./tools/backendseed --generate. DO NOT EDIT.
package nativeleaf

func init() {
	registerBackendSeed(embeddedBackendSeedRecord{
		OS:            %q,
		Arch:          %q,
		SourceSHA:     %q,
		BlobSHA:       %q,
		CompressedB64: %q,
	})
}
`, tgt.BuildTag, tgt.OS, tgt.Arch, srcSHA, blobSHA, b64)
		formatted, err := format.Source([]byte(code))
		if err != nil {
			return fmt.Errorf("format %s: %w", tgt.OutFile, err)
		}
		if err := os.MkdirAll(filepath.Dir(tgt.OutFile), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(tgt.OutFile, formatted, 0644); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	gen := flag.Bool("generate", false, "compile and regenerate compressed seed artifacts for all 6 host targets")
	chk := flag.Bool("check", false, "verify all 6 checked-in backend seed files match current backend sources")
	self := flag.Bool("self", false, "compile backend seeds through JossNativeBackend (pure-Joss JBC1 format)")
	flag.Parse()
	if err := run(*gen, *chk, *self); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
