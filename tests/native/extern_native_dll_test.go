package native_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

// Exercise both register banks against a real OS library. The integer after
// a double occupies the second register on Win64 and the first on SysV and
// AAPCS64. Feeding the returned double into a second call tests both directions.
func TestNativeExternFloatingArguments(t *testing.T) {
	abi, library := "C", "libm.so.6"
	switch runtime.GOOS {
	case "windows":
		abi, library = "win64", "ucrtbase.dll"
	case "darwin":
		library = "/usr/lib/libSystem.B.dylib"
	}
	source := `extern "` + abi + `" library "` + library + `" {
    public func ldexp(float $value, int $exponent): float
    public func fmod(float $value, float $divisor): float
}
unsafe {
    float $result = ldexp(1.3125, 5)
    print($result == 42.0)
    print(fmod($result, 4.5) == 1.5)
}
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true")
}

func TestNativeBackend_ExternWindowsDLLDirectCall(t *testing.T) {
	const source = `
extern "win64" library "KERNEL32.dll" {
	public func GetCurrentProcessId(): int
	public func GetTickCount64(): int
}

public func main(): int {
	unsafe {
		int $pid = GetCurrentProcessId()
		int $ticks = GetTickCount64()
		print($pid)
		print($ticks)
	}
	return 0
}
`
	p := parser.NewParser(parser.NewLexer(source))
	progAST := p.ParseProgram()
	if diags := p.Diagnostics(); len(diags) > 0 {
		t.Fatalf("parse failed: %v", diags)
	}
	prepared := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "main.joss", Program: progAST}}, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		t.Fatalf("analyze failed: %v", prepared.Diagnostics)
	}
	irProg, err := ir.LowerAndVerify(prepared, "extern_win_dll", nil)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}

	// Cross-compile with BackendNative (zero LLVM) across all supported targets
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	} {
		exeBytes, _, err := backend.SelectCodeEmitter(target, false).Compile(irProg)
		if err != nil {
			t.Fatalf("BackendNative compile failed for %s: %v", target.DashString(), err)
		}
		if len(exeBytes) == 0 {
			t.Fatalf("BackendNative produced empty binary for %s", target.DashString())
		}
	}

	if runtime.GOOS != "windows" {
		return
	}

	outPath := filepath.Join(t.TempDir(), "extern_win_dll.exe")
	res, err := backend.BuildProgram(irProg, backend.BuildOptions{
		Target:     backend.HostTarget(),
		Backend:    backend.BackendNative,
		OutputPath: outPath,
	})
	if err != nil {
		t.Fatalf("BuildProgram(BackendNative) failed: %v", err)
	}
	if res.BackendUsed != backend.BackendNative {
		t.Fatalf("expected BackendNative, got %s", res.BackendUsed)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	outBytes, err := exec.CommandContext(ctx, outPath).CombinedOutput()
	if err != nil {
		t.Fatalf("native extern executable failed: %v, out=%q", err, string(outBytes))
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(outBytes), "\r\n", "\n")), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 output lines (pid, ticks), got %q", string(outBytes))
	}
	pid, err := strconv.ParseInt(strings.TrimSpace(lines[0]), 10, 64)
	if err != nil || pid <= 0 {
		t.Fatalf("invalid GetCurrentProcessId output %q: %v", lines[0], err)
	}
	ticks, err := strconv.ParseInt(strings.TrimSpace(lines[1]), 10, 64)
	if err != nil || ticks <= 0 {
		t.Fatalf("invalid GetTickCount64 output %q: %v", lines[1], err)
	}
}
