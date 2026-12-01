package native_test

import (
	"bytes"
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
	"github.com/jossecurity/joss/std"
)

func TestNativeCore_PureJossWin32AndLinuxZeroLLVM(t *testing.T) {
	const winSource = `
public func main(): int {
	int $pid = JossWin32::pid()
	int $ticks = JossWin32::ticksMs()
	int $ptr = JossWin32::allocZeroed(64)
	bool $freed = JossWin32::free($ptr)
	print($pid)
	print($ticks)
	print($ptr != 0)
	print($freed)
	return 0
}
`
	p := parser.NewParser(parser.NewLexer(winSource))
	progAST := p.ParseProgram()
	if diags := p.Diagnostics(); len(diags) > 0 {
		t.Fatalf("parse failed: %v", diags)
	}
	var sysUnits []analyzer.SourceUnit
	for _, u := range std.GetStdlibUnits() {
		if u.Path == "<std/sys/win32.joss>" || u.Path == "<std/sys/linux.joss>" {
			sysUnits = append(sysUnits, u)
		}
	}
	if len(sysUnits) != 2 {
		t.Fatalf("expected 2 std/sys native modules, got %d", len(sysUnits))
	}
	units := append([]analyzer.SourceUnit{{Path: "main.joss", Program: progAST}}, sysUnits...)
	prepared := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		t.Fatalf("analyze failed: %v", prepared.Diagnostics)
	}
	irProg, err := ir.LowerAndVerify(prepared, "pure_joss_win32_core", nil)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}

	if runtime.GOOS == "windows" {
		outPath := filepath.Join(t.TempDir(), "pure_joss_win32_core.exe")
		res, err := backend.BuildProgram(irProg, backend.BuildOptions{
			Target:     backend.HostTarget(),
			Backend:    backend.BackendAuto,
			OutputPath: outPath,
		})
		if err != nil {
			t.Fatalf("BuildProgram(BackendAuto) failed: %v", err)
		}
		if res.BackendUsed != backend.BackendNative {
			t.Fatalf("expected automatic BackendNative (zero LLVM), got %s", res.BackendUsed)
		}
		if res.ExecutableSize <= 0 || res.ExecutableSize >= 100*1024 {
			t.Fatalf("expected ultra-compact binary < 100 KB, got %d bytes", res.ExecutableSize)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		outBytes, err := exec.CommandContext(ctx, outPath).CombinedOutput()
		if err != nil {
			t.Fatalf("pure-Joss Win32 exe failed: %v, out=%q", err, string(outBytes))
		}
		lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(outBytes), "\r\n", "\n")), "\n")
		if len(lines) != 4 {
			t.Fatalf("expected 4 lines, got %q", string(outBytes))
		}
		if pid, err := strconv.ParseInt(strings.TrimSpace(lines[0]), 10, 64); err != nil || pid <= 0 {
			t.Fatalf("invalid pid %q", lines[0])
		}
		if ticks, err := strconv.ParseInt(strings.TrimSpace(lines[1]), 10, 64); err != nil || ticks <= 0 {
			t.Fatalf("invalid ticks %q", lines[1])
		}
		if strings.TrimSpace(lines[2]) != "true" || strings.TrimSpace(lines[3]) != "true" {
			t.Fatalf("expected allocZeroed/free true/true, got %q / %q", lines[2], lines[3])
		}
	}

	// Verify Linux x86_64 and AArch64 pure-Joss syscall compilation (< 100 KB)
	const linuxSource = `
public func main(): int {
	int $p1 = JossLinux::getpidAmd64()
	int $p2 = JossLinux::getpidArm64()
	print($p1)
	print($p2)
	return 0
}
`
	lp := parser.NewParser(parser.NewLexer(linuxSource))
	lAST := lp.ParseProgram()
	lUnits := append([]analyzer.SourceUnit{{Path: "main.joss", Program: lAST}}, sysUnits...)
	lPrep := analyzer.PrepareProgram(lUnits, core.BuildAnalysisEnvironment())
	if lPrep.HasErrors() {
		t.Fatalf("linux analyze failed: %v", lPrep.Diagnostics)
	}
	lIR, err := ir.LowerAndVerify(lPrep, "pure_joss_linux_core", nil)
	if err != nil {
		t.Fatalf("linux lower failed: %v", err)
	}

	x64Elf, _, err := backend.SelectCodeEmitter(backend.Target{OS: "linux", Arch: "amd64"}, false).Compile(lIR)
	if err != nil {
		t.Fatalf("linux/amd64 compile failed: %v", err)
	}
	if len(x64Elf) >= 100*1024 || !bytes.Contains(x64Elf, []byte{0x0F, 0x05}) {
		t.Fatalf("linux/amd64 ELF invalid (len=%d)", len(x64Elf))
	}

	arm64Elf, _, err := backend.SelectCodeEmitter(backend.Target{OS: "linux", Arch: "arm64"}, false).Compile(lIR)
	if err != nil {
		t.Fatalf("linux/arm64 compile failed: %v", err)
	}
	if len(arm64Elf) >= 100*1024 || !bytes.Contains(arm64Elf, []byte{0x01, 0x00, 0x00, 0xD4}) {
		t.Fatalf("linux/arm64 ELF invalid (len=%d)", len(arm64Elf))
	}
}
