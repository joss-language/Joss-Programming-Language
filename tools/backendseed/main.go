// Command backendseed reproduces the six JBC1 host images with the Joss backend.
package main

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/gob"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/jossecurity/joss/std"

	"github.com/jossecurity/joss/pkg/analyzer"
	native "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	nativeleaf "github.com/jossecurity/joss/std/compiler/native"
)

const compilerDir = "std/compiler/native/"
const imageDir = compilerDir + "images/"
const manifestFile = imageDir + "manifest.json"

type seedTarget struct {
	OS, Arch, OutFile, Binding string
}

var seedTargets = func() []seedTarget {
	var targets []seedTarget
	for _, record := range nativeleaf.NewBackendManifest("").Images {
		stem := record.OS + "_" + record.Arch
		targets = append(targets, seedTarget{record.OS, record.Arch, imageDir + stem + ".jbc1.z", compilerDir + "image_" + stem + ".go"})
	}
	return targets
}()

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
	// Keep unrelated application methods out of the compiler's reachability graph.
	for _, unit := range std.GetStdlibUnitsForTarget(osName, archName) {
		switch unit.Path {
		case "<std/sys/file_overlapped.windows.joss>":
			// Stream adapters are linked by the runtime. The compiler has no
			// worker tasks and does not own asynchronous file operations.
			continue
		case "<std/mem/byte_view.joss>", "<std/mem/buffer.joss>", "<std/mem/views.joss>", "<std/mem/managed_string.joss>",
			"<std/auth/crypto_host.joss>", "<std/strings/strings.joss>", "<std/strings/web_builtins.joss>", "<std/strings/utf8.joss>",
			"<std/mem/raw.joss>", "<std/mem/managed_array.joss>", "<std/mem/managed_map.joss>", "<std/sys/os.joss>", "<std/sys/win32.joss>", "<std/sys/directory.posix.joss>":
		default:
			if !strings.HasPrefix(unit.Path, "<std/compiler/native/") && !strings.HasPrefix(unit.Path, "<std/sys/environment.") && !strings.HasPrefix(unit.Path, "<std/sys/file_") {
				continue
			}
		}
		units = append(units, unit)
	}
	prepared := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		return nil, fmt.Errorf("seed semantic analysis errors (%s/%s): %v", osName, archName, prepared.Diagnostics)
	}
	graph := analyzer.BuildReachabilityGraph(prepared, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
	irProg, err := ir.LowerAndVerify(prepared, "joss_backend_seed", graph)
	if err != nil {
		return nil, fmt.Errorf("seed lowering/verify failed (%s/%s): %w", osName, archName, err)
	}
	native.StripMailboxStaticInit(irProg)
	if err := ir.NewVerifier().Verify(irProg); err != nil {
		return nil, fmt.Errorf("seed post-strip verify failed (%s/%s): %w", osName, archName, err)
	}
	return irProg, nil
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
		TextRVA:       img.TextRVA,
		RODataRVA:     img.RODataRVA,
		DataRVA:       img.DataRVA,
		PageAlign:     img.PageAlign,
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
		art.DynamicImports[i] = nativeleaf.BackendSeedImport{DLL: im.Library, Symbol: im.Symbol, DataSlotOffset: im.DataSlotOffset}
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

type compiledSeed struct {
	blobSHA    string
	compressed []byte
}

func seedRequest(target native.Target) ([]byte, error) {
	prog, err := compileSeedProgramForTarget(target.OS, target.Arch)
	if err != nil {
		return nil, err
	}
	return native.EncodeSeedRequest(prog, target)
}

func seedFromResponse(srcSHA string, target native.Target, raw []byte) (compiledSeed, error) {
	img, err := native.DecodeJossBackendResponse(raw)
	if err != nil {
		return compiledSeed{}, err
	}
	if img.Format != "jit" || len(img.ExecutableBytes) != 0 {
		return compiledSeed{}, fmt.Errorf("expected JBC1 JIT seed, got %q", img.Format)
	}
	compressed, digest, err := encodeJBC1ArtifactBytes(srcSHA, target.OS, target.Arch, img)
	if err != nil {
		return compiledSeed{}, err
	}
	out := compiledSeed{blobSHA: digest, compressed: compressed}
	_, err = nativeleaf.DecodeBackendSeed(target.OS, target.Arch, srcSHA, out.blobSHA, out.compressed)
	return out, err
}

func (seed compiledSeed) compile(req []byte) ([]byte, error) {
	if seed.blobSHA == "" {
		return nil, fmt.Errorf("missing input seed")
	}
	return native.CompileBootstrapRequest(req, seed.blobSHA, seed.compressed)
}

// The externally compiled driver may produce only the temporary host seed.
// All shipped images come from its self-compiled successor. Replaying the
// same host request checks for a fixed point before publishing any files.
func selfHostedSeed(compiler, srcSHA string) (compiledSeed, error) {
	host := native.HostTarget()
	request, err := seedRequest(host)
	if err != nil {
		return compiledSeed{}, err
	}
	if compiler == "" {
		return compiledSeed{}, fmt.Errorf("a pinned --compiler is required for bootstrap")
	}
	response, err := externalBootstrap(compiler, request)
	if err != nil {
		return compiledSeed{}, err
	}
	initial, err := seedFromResponse(srcSHA, host, response)
	if err != nil {
		return compiledSeed{}, fmt.Errorf("reference driver output: %w", err)
	}
	fmt.Fprintf(os.Stderr, "bootstrap host %s: %s\n", host, initial.blobSHA)
	response, err = initial.compile(request)
	if err != nil {
		return compiledSeed{}, err
	}
	first, err := seedFromResponse(srcSHA, host, response)
	if err != nil {
		return compiledSeed{}, fmt.Errorf("self-compilation: %w", err)
	}
	fmt.Fprintf(os.Stderr, "self-compiled host %s: %s\n", host, first.blobSHA)
	replay, err := first.compile(request)
	if err != nil {
		return compiledSeed{}, err
	}
	second, err := seedFromResponse(srcSHA, host, replay)
	if err != nil {
		return compiledSeed{}, fmt.Errorf("replay: %w", err)
	}
	if first.blobSHA != second.blobSHA || !bytes.Equal(first.compressed, second.compressed) {
		return compiledSeed{}, fmt.Errorf("non-reproducible JBC1 host seed: %s != %s", first.blobSHA, second.blobSHA)
	}
	fmt.Fprintln(os.Stderr, "fixed point verified")
	return second, nil
}

func run(generate, reproduce, check bool, compiler string) error {
	if (generate && reproduce) || ((generate || reproduce) == check) || check != (compiler == "") {
		return fmt.Errorf("usage: backendseed --check | go run -tags jossbootstrap ./tools/backendseed (--generate | --reproduce) --compiler <pinned-reference>")
	}
	srcSHA, err := nativeleaf.BackendSourceSHA()
	if err != nil {
		return err
	}
	if check {
		return checkSeeds(srcSHA)
	}
	if nativeleaf.BackendImageEmbedded() {
		return fmt.Errorf("rebuild with -tags jossbootstrap to exclude all packaged images")
	}
	if err := checkBindings(); err != nil {
		return err
	}
	hostSeed, err := selfHostedSeed(compiler, srcSHA)
	if err != nil {
		return err
	}
	manifest := nativeleaf.NewBackendManifest(srcSHA)
	files := make([][]byte, len(seedTargets))
	for i, tgt := range seedTargets {
		target := native.Target{OS: tgt.OS, Arch: tgt.Arch}
		result := hostSeed
		if target != native.HostTarget() {
			req, err := seedRequest(target)
			if err != nil {
				return err
			}
			raw, err := hostSeed.compile(req)
			if err != nil {
				return fmt.Errorf("self-compile %s: %w", target, err)
			}
			result, err = seedFromResponse(srcSHA, target, raw)
			if err != nil {
				return fmt.Errorf("seed %s: %w", target, err)
			}
		}
		fmt.Fprintf(os.Stderr, "%s: %s\n", target, result.blobSHA)
		manifest.Images[i].SHA256 = result.blobSHA
		files[i] = result.compressed
	}
	return publishImages(manifest, files, reproduce)
}

func main() {
	gen := flag.Bool("generate", false, "publish all six self-hosted JBC1 images")
	replay := flag.Bool("reproduce", false, "regenerate in memory and compare all shipped bytes without writing")
	chk := flag.Bool("check", false, "verify the complete set of checked-in JBC1 images")
	compiler := flag.String("compiler", "", "one-time bootstrap from a pinned external Joss executable")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*gen, *replay, *chk, *compiler); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
