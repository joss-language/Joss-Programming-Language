package native_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func lowerPhase50Source(t *testing.T, source, targetOS, targetArch string) *ir.Program {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(source))
	progAST := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parser errors: %v", p.Errors())
	}
	units := []analyzer.SourceUnit{{Path: "phase50_probe.joss", Program: progAST}}
	env := core.BuildAnalysisEnvironment()
	prep := analyzer.PrepareProgram(units, env)
	if prep.HasErrors() {
		t.Fatalf("semantic errors: %v", prep.Diagnostics)
	}
	graph := analyzer.BuildReachabilityGraph(prep, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
	mod, err := ir.LowerAndVerify(prep, "phase50_probe", graph)
	if err != nil {
		t.Fatalf("LowerAndVerify failed: %v", err)
	}
	return mod
}

func runBinaryWithStatus(t *testing.T, exePath string, useQEMU bool) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if useQEMU {
		cmd = exec.CommandContext(ctx, "qemu-aarch64", exePath)
	} else {
		cmd = exec.CommandContext(ctx, exePath)
	}
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	err := cmd.Run()
	if err == nil {
		return 0, outBuf.String()
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), outBuf.String()
	}
	t.Fatalf("execution of %s failed: %v (output=%q)", exePath, err, outBuf.String())
	return -1, ""
}

func TestPhase50_DeclarativeISAEncodingVectors(t *testing.T) {
	p := ir.NewProgram("vec")
	f := ir.NewFunction("main", ir.TypeI64)
	p.AddFunction(f)
	f.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(42, ir.TypeI64)})
	wide := ir.NewFunction("wide", ir.TypeI64)
	p.AddFunction(wide)
	wide.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(1<<32|42, ir.TypeI64)})
	if err := ir.NewVerifier().Verify(p); err != nil {
		t.Fatal(err)
	}

	// 1. x86-64 declarative JIT vectors
	b64 := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "amd64"}, false)
	img64, err := b64.CompileJITWireImage(p)
	if err != nil {
		t.Fatalf("CompileJITWireImage amd64: %v", err)
	}
	wantPrologueX64 := []byte{0x55, 0x48, 0x89, 0xE5, 0x48, 0x83, 0xEC, 0x60}
	if !bytes.HasPrefix(img64.Text, wantPrologueX64) {
		t.Fatalf("amd64 _start prologue mismatch: got %x, want prefix %x", img64.Text[:min(16, len(img64.Text))], wantPrologueX64)
	}
	// A write to EAX zero-extends into RAX. The second literal requires
	// MOVABS. Verify the entire encoding and epilogue in both cases.
	wantRet42X64 := []byte{0xB8, 0x2A, 0x00, 0x00, 0x00, 0x48, 0x89, 0xEC, 0x5D, 0xC3}
	if !bytes.Contains(img64.Text, wantRet42X64) {
		t.Fatalf("amd64 text missing mov eax,42 + epilogue vector %x in %x", wantRet42X64, img64.Text)
	}
	wantRetWide := []byte{0x48, 0xB8, 0x2A, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x48, 0x89, 0xEC, 0x5D, 0xC3}
	if !bytes.Contains(img64.Text, wantRetWide) {
		t.Fatalf("amd64 text missing movabs rax,0x10000002a + epilogue vector %x in %x", wantRetWide, img64.Text)
	}

	// 2. AArch64 declarative JIT vectors
	bArm := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "arm64"}, false)
	imgArm, err := bArm.CompileJITWireImage(p)
	if err != nil {
		t.Fatalf("CompileJITWireImage arm64: %v", err)
	}
	wantPrologueARM := []byte{0xFD, 0x7B, 0xBF, 0xA9, 0xFD, 0x03, 0x00, 0x91}
	if !bytes.HasPrefix(imgArm.Text, wantPrologueARM) {
		t.Fatalf("arm64 _start prologue mismatch: got %x, want prefix %x", imgArm.Text[:min(16, len(imgArm.Text))], wantPrologueARM)
	}
	wantRet42ARM := []byte{0x40, 0x05, 0x80, 0xD2, 0xBF, 0x03, 0x00, 0x91, 0xFD, 0x7B, 0xC1, 0xA8, 0xC0, 0x03, 0x5F, 0xD6}
	if !bytes.Contains(imgArm.Text, wantRet42ARM) {
		t.Fatalf("arm64 text missing movz x0,#42 + epilogue vector %x in %x", wantRet42ARM, imgArm.Text)
	}
}

// Real templates and assets can occupy hundreds of KiB. Recomputing the
// length for every byte makes even a single such literal stall compilation.
func TestPhase52LargeLiteralBytes(t *testing.T) {
	large := strings.Repeat("vista-ñ-東京/", 16384)
	p := ir.NewProgram("assets")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	p.AddFunction(main)
	literals := map[string]string{"template": large, "asset": "left\x00right\xff", "other": "left\x00different"}
	for name, literal := range literals {
		fn := ir.NewFunction(name, ir.TypeString)
		fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstString(literal)})
		p.AddFunction(fn)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		b := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: arch}, false)
		img, err := b.CompileJITWireImage(p)
		if err != nil {
			t.Fatal(err)
		}
		for name, literal := range literals {
			if !bytes.Contains(img.ROData, []byte(literal+"\x00")) {
				t.Errorf("%s: truncated or aliased %s (%d bytes)", arch, name, len(literal))
			}
		}
	}
}

func TestNativeWireReaderTruncatedStrings(t *testing.T) {
	b := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "amd64"}, false)
	for _, suffix := range []string{"", "\x01", "\x01\x00\x00", "\xff\xff\xff\xff", "\x04\x00\x00\x00a\x00b"} {
		raw, err := b.CompileWireRaw([]byte("JNB1\x01\x00\x00\x00" + suffix))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := backend.DecodeJossBackendResponse(raw); err == nil || !strings.Contains(err.Error(), "JOSS-WIRE-002") {
			t.Fatalf("truncated length or payload %x: %v", suffix, err)
		}
	}
}

func TestPhase50_NegativeVerifierAndWireValidation(t *testing.T) {
	b := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "amd64"}, false)

	// 1. Invalid wire version v99
	var badVer bytes.Buffer
	badVer.WriteString("JNB1")
	_ = binary.Write(&badVer, binary.LittleEndian, uint32(99))
	_ = binary.Write(&badVer, binary.LittleEndian, uint32(5))
	badVer.WriteString("linux")
	rawResp, err := b.CompileWireRaw(badVer.Bytes())
	if err != nil {
		t.Fatalf("unexpected mailbox failure on v99 check: %v", err)
	}
	if _, err := backend.DecodeJossBackendResponse(rawResp); err == nil || !strings.Contains(err.Error(), "JOSS-WIRE-001") {
		t.Fatalf("expected JOSS-WIRE-001 for v99 packet, got %v", err)
	}

	// 2. Invalid wire magic
	rawResp2, err := b.CompileWireRaw([]byte("BAD!00001111"))
	if err != nil {
		t.Fatalf("unexpected mailbox failure on magic check: %v", err)
	}
	if _, err := backend.DecodeJossBackendResponse(rawResp2); err == nil || !strings.Contains(err.Error(), "JOSS-WIRE-001") {
		t.Fatalf("expected JOSS-WIRE-001 for BAD! packet, got %v", err)
	}

	// 3. Unsupported target explicitly rejected
	bUnsupported := backend.NewJossNativeBackend(backend.Target{OS: "plan9", Arch: "amd64"}, false)
	validProg := ir.NewProgram("tiny")
	mainFn := ir.NewFunction("main", ir.TypeI64)
	mainFn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(1, ir.TypeI64)})
	validProg.AddFunction(mainFn)
	if _, _, err := bUnsupported.Compile(validProg); err == nil {
		t.Fatal("expected unsupported target plan9/amd64 to fail explicitly")
	}

	// 4. Unsupported IR opcode fails loudly with JOSS-SEL-001 (never silent stub)
	unsupProg := ir.NewProgram("unsup")
	uFn := ir.NewFunction("main", ir.TypeI64)
	unsupProg.AddFunction(uFn)
	rtTmp := uFn.NewTemp(ir.TypeI64, "res")
	uFn.EntryBlock.AddInstruction(&ir.CallRuntimeInst{Dest: rtTmp, Func: "unsupported_phase50_rt", Args: nil})
	uFn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: rtTmp})
	if err := ir.NewVerifier().Verify(unsupProg); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Compile(unsupProg); err == nil || !strings.Contains(err.Error(), "JOSS-SEL-001") {
		t.Fatalf("expected JOSS-SEL-001 for unsupported runtime op, got %v", err)
	}
}

func TestPhase50_RealExecution_LinuxAMD64_JIT_And_AOT_And_ARM64_QEMU(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("host execution probe targets Linux amd64")
	}

	cases := []struct {
		name       string
		source     string
		wantExit   int
		wantStdout string
	}{
		{
			name: "ArithmeticBitwiseModUnary",
			source: `
public func calcMix(int $a, int $b): int {
    ($b == 0) ? {
        return 0
    }
    int $r = $a % $b
    int $neg = -3
    int $mix = __joss_bit_or(__joss_bit_and(255, 28), 3)
    int $x = __joss_bit_xor($mix, 1)
    int $sh = ($x << 1) >> 2
    int $ans = ($r * 5) + $sh + $neg - 1
    return $ans
}

public func main(): int {
    return calcMix(100, 7)
}`,
			wantExit:   21,
			wantStdout: "",
		},
		{
			name: "LoopConditionalsAndStdout",
			source: `
public func main(): int {
    int $sum100 = 0
    int $i = 1
    while ($i <= 100) {
        $sum100 = $sum100 + $i
        $i = $i + 1
    }
    echo $sum100
    int $sum10 = 0
    int $j = 1
    while ($j <= 10) {
        (($j % 2) == 0) ? {
            $sum10 = $sum10 + $j
        } : {
            $sum10 = $sum10 + $j
        }
        $j = $j + 1
    }
    return $sum10
}`,
			wantExit:   55,
			wantStdout: "5050\n",
		},
		{
			name: "RecursiveFibAndFact",
			source: `
public func fib(int $n): int {
    ($n <= 1) ? {
        return $n
    }
    return fib($n - 1) + fib($n - 2)
}

public func fact(int $n): int {
    ($n <= 1) ? {
        return 1
    }
    return $n * fact($n - 1)
}

public func main(): int {
    int $f = fib(12)
    int $k = fact(6)
    echo $f
    echo $k
    return $f
}`,
			wantExit:   144,
			wantStdout: "144\n720\n",
		},
		{
			name: "GlobalsLocalsStringsAndBools",
			source: `
public class P50Counter {
    public static int $base = 5
}

public func main(): int {
    int $local = 2
    P50Counter::$base = P50Counter::$base + $local
    echo "phase50-ok"
    echo true
    echo false
    return P50Counter::$base
}`,
			wantExit:   7,
			wantStdout: "phase50-ok\ntrue\nfalse\n",
		},
	}

	tmpDir := t.TempDir()
	hasQEMU := false
	if _, err := exec.LookPath("qemu-aarch64"); err == nil {
		hasQEMU = true
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			irAMD := lowerPhase50Source(t, tc.source, "linux", "amd64")

			// 1. Linux amd64 JIT in-process execution
			jitBackend := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "amd64"}, false)
			jitExe, err := jitBackend.CompileInMemory(irAMD)
			if err != nil {
				t.Fatalf("JIT CompileInMemory failed: %v", err)
			}
			codeJIT, err := jitExe.Execute()
			_ = jitExe.Free()
			if err != nil {
				t.Fatalf("JIT Execute failed: %v", err)
			}
			if codeJIT != tc.wantExit {
				t.Fatalf("JIT exit=%d, want %d", codeJIT, tc.wantExit)
			}

			// 2. Linux amd64 AOT ELF real execution
			aotBackend := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "amd64"}, false)
			elf64, _, err := aotBackend.Compile(irAMD)
			if err != nil {
				t.Fatalf("AOT Compile amd64 failed: %v", err)
			}
			amdBin := filepath.Join(tmpDir, tc.name+"_amd64")
			if err := os.WriteFile(amdBin, elf64, 0755); err != nil {
				t.Fatal(err)
			}
			codeAOT, outAOT := runBinaryWithStatus(t, amdBin, false)
			if codeAOT != tc.wantExit || outAOT != tc.wantStdout {
				t.Fatalf("amd64 AOT got exit=%d stdout=%q; want exit=%d stdout=%q", codeAOT, outAOT, tc.wantExit, tc.wantStdout)
			}

			// 3. Linux arm64 AOT ELF real execution via qemu-aarch64
			if !hasQEMU {
				t.Skip("qemu-aarch64 not installed")
			}
			irARM := lowerPhase50Source(t, tc.source, "linux", "arm64")
			armBackend := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "arm64"}, false)
			elfARM, _, err := armBackend.Compile(irARM)
			if err != nil {
				t.Fatalf("AOT Compile arm64 failed: %v", err)
			}
			armBin := filepath.Join(tmpDir, tc.name+"_arm64")
			if err := os.WriteFile(armBin, elfARM, 0755); err != nil {
				t.Fatal(err)
			}
			codeARM, outARM := runBinaryWithStatus(t, armBin, true)
			if codeARM != tc.wantExit || outARM != tc.wantStdout {
				t.Fatalf("arm64 qemu AOT got exit=%d stdout=%q; want exit=%d stdout=%q", codeARM, outARM, tc.wantExit, tc.wantStdout)
			}
		})
	}
}

func buildPhase50IntegerDivModIRProgram(t *testing.T) *ir.Program {
	t.Helper()
	p := ir.NewProgram("p50_divmod")

	evalDivMod := ir.NewFunction("evalDivMod", ir.TypeI64)
	px := evalDivMod.AddParam("x", ir.TypeI64)
	py := evalDivMod.AddParam("y", ir.TypeI64)
	q := evalDivMod.NewTemp(ir.TypeI64, "q")
	r := evalDivMod.NewTemp(ir.TypeI64, "r")
	s := evalDivMod.NewTemp(ir.TypeI64, "sum")
	evalDivMod.EntryBlock.AddInstruction(&ir.BinaryInst{Op: ir.OpDiv, Dest: q, Left: px, Right: py})
	evalDivMod.EntryBlock.AddInstruction(&ir.BinaryInst{Op: ir.OpMod, Dest: r, Left: px, Right: py})
	evalDivMod.EntryBlock.AddInstruction(&ir.BinaryInst{Op: ir.OpAdd, Dest: s, Left: q, Right: r})
	evalDivMod.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: s})
	p.AddFunction(evalDivMod)

	evalDivNeg := ir.NewFunction("evalDivNeg", ir.TypeI64)
	nx := evalDivNeg.AddParam("x", ir.TypeI64)
	ny := evalDivNeg.AddParam("y", ir.TypeI64)
	nq := evalDivNeg.NewTemp(ir.TypeI64, "nq")
	evalDivNeg.EntryBlock.AddInstruction(&ir.BinaryInst{Op: ir.OpDiv, Dest: nq, Left: nx, Right: ny})
	evalDivNeg.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: nq})
	p.AddFunction(evalDivNeg)

	mainFn := ir.NewFunction("main", ir.TypeI64)
	pos := mainFn.NewTemp(ir.TypeI64, "pos")
	neg := mainFn.NewTemp(ir.TypeI64, "neg")
	comb := mainFn.NewTemp(ir.TypeI64, "comb")
	ans := mainFn.NewTemp(ir.TypeI64, "ans")
	mainFn.EntryBlock.AddInstruction(&ir.CallInst{
		Dest:   pos,
		Callee: "evalDivMod",
		Args:   []ir.Value{ir.NewConstInt(100, ir.TypeI64), ir.NewConstInt(7, ir.TypeI64)},
	})
	mainFn.EntryBlock.AddInstruction(&ir.CallInst{
		Dest:   neg,
		Callee: "evalDivNeg",
		Args:   []ir.Value{ir.NewConstInt(-100, ir.TypeI64), ir.NewConstInt(7, ir.TypeI64)},
	})
	mainFn.EntryBlock.AddInstruction(&ir.BinaryInst{Op: ir.OpAdd, Dest: comb, Left: pos, Right: neg})
	mainFn.EntryBlock.AddInstruction(&ir.BinaryInst{Op: ir.OpAdd, Dest: ans, Left: comb, Right: ir.NewConstInt(20, ir.TypeI64)})
	mainFn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ans})
	p.AddFunction(mainFn)

	if err := ir.NewVerifier().Verify(p); err != nil {
		t.Fatalf("Verify OpDiv/OpMod IR failed: %v", err)
	}
	return p
}

func TestPhase50_IntegerDivAndModIR_JIT_And_AOT_And_ARM64_QEMU(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("host execution probe targets Linux amd64")
	}

	const wantExit = 22 // (100/7 + 100%7) + (-100/7) + 20 = (14 + 2) + (-14) + 20 = 22
	tmpDir := t.TempDir()

	// 1. Linux amd64 JIT
	progAMD := buildPhase50IntegerDivModIRProgram(t)
	jitExe, err := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "amd64"}, false).CompileInMemory(progAMD)
	if err != nil {
		t.Fatalf("OpDiv/OpMod JIT CompileInMemory failed: %v", err)
	}
	codeJIT, err := jitExe.Execute()
	_ = jitExe.Free()
	if err != nil {
		t.Fatalf("OpDiv/OpMod JIT Execute failed: %v", err)
	}
	if codeJIT != wantExit {
		t.Fatalf("OpDiv/OpMod JIT exit=%d, want %d", codeJIT, wantExit)
	}

	// 2. Linux amd64 AOT ELF
	elfAMD, _, err := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "amd64"}, false).Compile(progAMD)
	if err != nil {
		t.Fatalf("OpDiv/OpMod AOT amd64 failed: %v", err)
	}
	amdBin := filepath.Join(tmpDir, "divmod_amd64")
	if err := os.WriteFile(amdBin, elfAMD, 0755); err != nil {
		t.Fatal(err)
	}
	if codeAOT, outAOT := runBinaryWithStatus(t, amdBin, false); codeAOT != wantExit || outAOT != "" {
		t.Fatalf("OpDiv/OpMod amd64 AOT exit=%d stdout=%q, want exit=%d", codeAOT, outAOT, wantExit)
	}

	// 3. Linux arm64 AOT ELF via qemu-aarch64
	if _, err := exec.LookPath("qemu-aarch64"); err != nil {
		t.Skip("qemu-aarch64 not installed")
	}
	progARM := buildPhase50IntegerDivModIRProgram(t)
	elfARM, _, err := backend.NewJossNativeBackend(backend.Target{OS: "linux", Arch: "arm64"}, false).Compile(progARM)
	if err != nil {
		t.Fatalf("OpDiv/OpMod AOT arm64 failed: %v", err)
	}
	armBin := filepath.Join(tmpDir, "divmod_arm64")
	if err := os.WriteFile(armBin, elfARM, 0755); err != nil {
		t.Fatal(err)
	}
	if codeARM, outARM := runBinaryWithStatus(t, armBin, true); codeARM != wantExit || outARM != "" {
		t.Fatalf("OpDiv/OpMod arm64 QEMU AOT exit=%d stdout=%q, want exit=%d", codeARM, outARM, wantExit)
	}
}

func verifyMachOAdHocSignature(t *testing.T, bin []byte, f *macho.File) {
	t.Helper()
	var sigOff, sigSize uint32
	for _, ld := range f.Loads {
		raw := ld.Raw()
		if len(raw) >= 16 && binary.LittleEndian.Uint32(raw[0:4]) == 0x1D {
			sigOff = binary.LittleEndian.Uint32(raw[8:12])
			sigSize = binary.LittleEndian.Uint32(raw[12:16])
			break
		}
	}
	if sigOff == 0 || sigSize == 0 || int(sigOff+sigSize) > len(bin) {
		t.Fatalf("missing or invalid LC_CODE_SIGNATURE (off=%d size=%d len=%d)", sigOff, sigSize, len(bin))
	}
	sig := bin[sigOff : sigOff+sigSize]
	if binary.BigEndian.Uint32(sig[0:4]) != 0xFADE0CC0 {
		t.Fatalf("invalid SuperBlob magic: %x", sig[0:4])
	}
	cdOff := binary.BigEndian.Uint32(sig[16:20])
	cd := sig[cdOff:]
	if binary.BigEndian.Uint32(cd[0:4]) != 0xFADE0C02 {
		t.Fatalf("invalid CodeDirectory magic: %x", cd[0:4])
	}
	hashOffset := binary.BigEndian.Uint32(cd[16:20])
	identOffset := binary.BigEndian.Uint32(cd[20:24])
	codeSlots := binary.BigEndian.Uint32(cd[28:32])
	codeLimit := binary.BigEndian.Uint32(cd[32:36])
	if !bytes.HasPrefix(cd[identOffset:], []byte("joss.native\x00")) {
		t.Fatalf("unexpected CodeDirectory identifier: %q", cd[identOffset:identOffset+12])
	}
	for slot := uint32(0); slot < codeSlots; slot++ {
		start := slot * 4096
		end := start + 4096
		if end > codeLimit {
			end = codeLimit
		}
		want := sha256.Sum256(bin[start:end])
		got := cd[hashOffset+slot*32 : hashOffset+(slot+1)*32]
		if !bytes.Equal(got, want[:]) {
			t.Fatalf("Mach-O code signature SHA-256 mismatch at page %d", slot)
		}
	}
}

func TestPhase50_MultiFormatGenerators_PE_MachO_AndroidELF(t *testing.T) {
	src := `
public func main(): int {
    echo "hello-phase50"
    return 42
}`
	// 1. Windows AMD64 PE32+
	for _, tc := range []struct {
		arch        string
		wantMachine uint16
	}{
		{"amd64", pe.IMAGE_FILE_MACHINE_AMD64},
		{"arm64", pe.IMAGE_FILE_MACHINE_ARM64},
	} {
		prog := lowerPhase50Source(t, src, "windows", tc.arch)
		exe, _, err := backend.NewJossNativeBackend(backend.Target{OS: "windows", Arch: tc.arch}, false).Compile(prog)
		if err != nil {
			t.Fatalf("windows/%s Compile failed: %v", tc.arch, err)
		}
		pf, err := pe.NewFile(bytes.NewReader(exe))
		if err != nil {
			t.Fatalf("pe.NewFile windows/%s failed: %v", tc.arch, err)
		}
		if pf.Machine != tc.wantMachine {
			t.Fatalf("windows/%s Machine=%#x, want %#x", tc.arch, pf.Machine, tc.wantMachine)
		}
		opt, ok := pf.OptionalHeader.(*pe.OptionalHeader64)
		if !ok || opt.Magic != 0x20B {
			t.Fatalf("windows/%s missing PE32+ OptionalHeader64", tc.arch)
		}
		if pf.Section(".text") == nil || pf.Section(".rdata") == nil || pf.Section(".data") == nil {
			t.Fatalf("windows/%s missing required sections", tc.arch)
		}
		syms, err := pf.ImportedSymbols()
		if err != nil {
			t.Fatalf("windows/%s ImportedSymbols failed: %v", tc.arch, err)
		}
		joined := strings.Join(syms, ",")
		for _, req := range []string{"ExitProcess", "GetStdHandle", "WriteFile"} {
			if !strings.Contains(joined, req) {
				t.Fatalf("windows/%s missing KERNEL32 import %s in %v", tc.arch, req, syms)
			}
		}
		_ = pf.Close()
	}

	// 2. macOS AMD64 & ARM64 Mach-O (16 KiB arm64 alignment + verified SHA-256 signature)
	for _, tc := range []struct {
		arch      string
		wantCPU   macho.Cpu
		wantAlign uint64
	}{
		{"amd64", macho.CpuAmd64, 4096},
		{"arm64", macho.CpuArm64, 16384},
	} {
		prog := lowerPhase50Source(t, src, "darwin", tc.arch)
		bin, _, err := backend.NewJossNativeBackend(backend.Target{OS: "darwin", Arch: tc.arch}, false).Compile(prog)
		if err != nil {
			t.Fatalf("darwin/%s Compile failed: %v", tc.arch, err)
		}
		mf, err := macho.NewFile(bytes.NewReader(bin))
		if err != nil {
			t.Fatalf("macho.NewFile darwin/%s failed: %v", tc.arch, err)
		}
		if mf.Cpu != tc.wantCPU {
			t.Fatalf("darwin/%s CPU=%v, want %v", tc.arch, mf.Cpu, tc.wantCPU)
		}
		for _, segName := range []string{"__PAGEZERO", "__TEXT", "__DATA", "__LINKEDIT"} {
			if mf.Segment(segName) == nil {
				t.Fatalf("darwin/%s missing segment %s", tc.arch, segName)
			}
		}
		if textSeg := mf.Segment("__TEXT"); textSeg.Memsz%tc.wantAlign != 0 {
			t.Fatalf("darwin/%s __TEXT memsz=%d not aligned to %d", tc.arch, textSeg.Memsz, tc.wantAlign)
		}
		verifyMachOAdHocSignature(t, bin, mf)
		_ = mf.Close()
	}

	// 3. Android ARM64 ELF64
	progAnd := lowerPhase50Source(t, src, "android", "arm64")
	elfAnd, _, err := backend.NewJossNativeBackend(backend.Target{OS: "android", Arch: "arm64"}, false).Compile(progAnd)
	if err != nil {
		t.Fatalf("android/arm64 Compile failed: %v", err)
	}
	ef, err := elf.NewFile(bytes.NewReader(elfAnd))
	if err != nil {
		t.Fatalf("elf.NewFile android/arm64 failed: %v", err)
	}
	defer ef.Close()
	if ef.Class != elf.ELFCLASS64 || ef.Machine != elf.EM_AARCH64 || ef.Type != elf.ET_EXEC {
		t.Fatalf("android/arm64 invalid ELF header: %+v", ef.FileHeader)
	}
	if ef.Entry <= 0x400000 || len(ef.Progs) < 2 {
		t.Fatalf("android/arm64 invalid entry %#x or PHDR count %d", ef.Entry, len(ef.Progs))
	}
}
