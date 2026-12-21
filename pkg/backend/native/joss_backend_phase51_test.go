package native_test

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

func runAOTAndCapture(t *testing.T, name string, emitter backend.NativeCodeEmitter, prog *ir.Program) (int, string) {
	t.Helper()
	bin, _, err := emitter.Compile(prog)
	if err != nil {
		t.Fatalf("%s Compile failed: %v", name, err)
	}
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	exePath := filepath.Join(t.TempDir(), name+ext)
	if err := os.WriteFile(exePath, bin, 0755); err != nil {
		t.Fatalf("%s write exe failed: %v", name, err)
	}
	cmd := exec.Command(exePath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("%s exec failed: %v (stderr=%q)", name, err, stderr.String())
		}
	}
	return code, stdout.String()
}

func TestPhase51_Differential_LegacyVsJossBackend_HostAOTAndJIT(t *testing.T) {
	host := backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}

	cases := []struct {
		name     string
		source   string
		wantExit int
	}{
		{
			name: "LoopsAndLiveVars",
			source: `
public func main(): int {
	int $i = 1;
	int $sum = 0;
	while ($i <= 10) {
		int $j = 1;
		while ($j <= $i) {
			$sum = $sum + $j;
			$j = $j + 1;
		}
		$i = $i + 1;
	}
	return $sum;
}
`,
			wantExit: 220,
		},
		{
			name: "RegisterPressure12Vars",
			source: `
public func mix(int $a, int $b): int {
	return ($a + $b) - 1;
}

public func main(): int {
	int $v0 = 1;
	int $v1 = 2;
	int $v2 = 3;
	int $v3 = 4;
	int $v4 = 5;
	int $v5 = 6;
	int $v6 = 7;
	int $v7 = 8;
	int $v8 = 9;
	int $v9 = 10;
	int $v10 = 11;
	int $v11 = 12;
	int $m = mix($v0, $v11);
	return $v0 + $v1 + $v2 + $v3 + $v4 + $v5 + $v6 + $v7 + $v8 + $v9 + $v10 + $v11 + $m;
}
`,
			wantExit: 90,
		},
		{
			name: "RecursionFib",
			source: `
public func fib(int $n): int {
	($n <= 1) ? {
		return $n;
	}
	return fib($n - 1) + fib($n - 2);
}

public func main(): int {
	return fib(11);
}
`,
			wantExit: 89,
		},
		{
			name: "StackOverflow9Args",
			source: `
public func sum9(int $a, int $b, int $c, int $d, int $e, int $f, int $g, int $h, int $i): int {
	return $a + $b + $b + $c + $d + $e + $f + $g + $h + $i;
}

public func main(): int {
	return sum9(1, 2, 3, 4, 5, 6, 7, 8, 9);
}
`,
			wantExit: 47,
		},
		{
			name: "BitwiseAndMod",
			source: `
public func main(): int {
	int $x = 123;
	int $y = 45;
	int $a = __joss_bit_and($x, $y);
	int $o = __joss_bit_or($x, $y);
	int $xr = __joss_bit_xor($x, $y);
	int $r = 100 % 7;
	return ($a + $o + $xr + $r) % 250;
}
`,
			wantExit: 6,
		},
		{
			name: "ShiftsAndStrengthReduction",
			source: `
public func scale(int $x): int {
	return ($x * 2) + ($x * 4);
}

public func main(): int {
	return scale(7) + scale(5);
}
`,
			wantExit: 72,
		},
		{
			name: "BranchingAndNestedHelpers",
			source: `
public func clamp(int $v, int $lo, int $hi): int {
	($v < $lo) ? {
		return $lo;
	}
	($v > $hi) ? {
		return $hi;
	}
	return $v;
}

public func main(): int {
	return clamp(-5, 0, 10) + clamp(15, 0, 10) + clamp(7, 0, 10) + 25;
}
`,
			wantExit: 42,
		},
		{
			name: "NegativeNumbersAndComparisons",
			source: `
public func score(int $a, int $b): int {
	int $s = 0;
	($a < $b) ? { $s = $s + 1; }
	($a <= $b) ? { $s = $s + 2; }
	($b > $a) ? { $s = $s + 4; }
	($b >= $a) ? { $s = $s + 8; }
	($a != $b) ? { $s = $s + 16; }
	($a == $a) ? { $s = $s + 32; }
	return $s + ((-15) % 4 == -3 ? 1 : 0);
}

public func main(): int {
	return score(-5, 3);
}
`,
			wantExit: 64,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prog := lowerPhase50Source(t, tc.source, host.OS, host.Arch)

			legacy := backend.SelectCodeEmitter(host, false)
			joss := backend.NewJossNativeBackend(host, false)

			legExit, legOut := runAOTAndCapture(t, tc.name+"_legacy", legacy, prog)
			jossExit, jossOut := runAOTAndCapture(t, tc.name+"_joss", joss, prog)

			if legExit != tc.wantExit || jossExit != tc.wantExit {
				t.Fatalf("exit mismatch: want=%d legacy=%d joss=%d", tc.wantExit, legExit, jossExit)
			}
			if legOut != jossOut {
				t.Fatalf("stdout mismatch: legacy=%q joss=%q", legOut, jossOut)
			}

			// Verify JIT in-memory parity on the same Joss backend image.
			memExec, err := joss.CompileInMemory(prog)
			if err != nil {
				t.Fatalf("joss CompileInMemory failed: %v", err)
			}
			jitExit, err := memExec.Execute()
			_ = memExec.Free()
			if err != nil {
				t.Fatalf("joss JIT Execute failed: %v", err)
			}
			if jitExit != tc.wantExit {
				t.Fatalf("JIT exit mismatch: want=%d got=%d", tc.wantExit, jitExit)
			}
		})
	}
}

func TestPhase51_CrossTargetImageGeneration_All7Targets(t *testing.T) {
	source := `
public func sum9(int $a, int $b, int $c, int $d, int $e, int $f, int $g, int $h, int $i): int {
	return $a + $b + $c + $d + $e + $f + $g + $h + $i;
}

public func fib(int $n): int {
	($n <= 1) ? {
		return $n;
	}
	return fib($n - 1) + fib($n - 2);
}

public func main(): int {
	return fib(8) + sum9(1, 2, 3, 4, 5, 6, 7, 8, 9);
}
`
	targets := []backend.Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	}

	for _, tgt := range targets {
		t.Run(tgt.OS+"_"+tgt.Arch, func(t *testing.T) {
			prog := lowerPhase50Source(t, source, tgt.OS, tgt.Arch)
			joss := backend.NewJossNativeBackend(tgt, false)
			bin, _, err := joss.Compile(prog)
			if err != nil {
				t.Fatalf("Compile(%s/%s) failed: %v", tgt.OS, tgt.Arch, err)
			}
			switch tgt.OS {
			case "windows":
				f, err := pe.NewFile(bytes.NewReader(bin))
				if err != nil {
					t.Fatalf("invalid PE: %v", err)
				}
				if f.Section(".text") == nil {
					t.Fatal("PE missing .text section")
				}
				_ = f.Close()
			case "linux", "android":
				f, err := elf.NewFile(bytes.NewReader(bin))
				if err != nil {
					t.Fatalf("invalid ELF: %v", err)
				}
				if len(f.Progs) == 0 {
					t.Fatal("ELF missing PT_LOAD program headers")
				}
				_ = f.Close()
			case "darwin":
				f, err := macho.NewFile(bytes.NewReader(bin))
				if err != nil {
					t.Fatalf("invalid Mach-O: %v", err)
				}
				if f.Section("__text") == nil {
					t.Fatal("Mach-O missing __text section")
				}
				_ = f.Close()
			}
		})
	}
}

func TestPhase51_DeclarativeISA_X86AndARM64ShiftAndCallVectors(t *testing.T) {
	source := `
public func helper(int $x): int {
	return ($x * 4) + ($x * 2);
}

public func main(): int {
	return helper(21);
}
`
	targets := []backend.Target{
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	}
	for _, tgt := range targets {
		t.Run(tgt.OS+"_"+tgt.Arch, func(t *testing.T) {
			p := lowerPhase50Source(t, source, tgt.OS, tgt.Arch)
			joss := backend.NewJossNativeBackend(tgt, false)
			img, err := joss.CompileJITWireImage(p)
			if err != nil {
				t.Fatalf("CompileJITWireImage(%s/%s) failed: %v", tgt.OS, tgt.Arch, err)
			}
			if len(img.Text) == 0 {
				t.Fatalf("empty text image for %s/%s", tgt.OS, tgt.Arch)
			}
		})
	}
}
