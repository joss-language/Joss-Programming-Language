package native_test

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"runtime"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

func TestPhase52a_SpaceshipAndFieldLayoutParity(t *testing.T) {
	host := backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}

	cases := []struct {
		name     string
		source   string
		wantExit int
	}{
		{
			name: "SpaceshipOperator",
			source: `
public func main(): int {
	int $a = (-5) <=> 3;
	int $b = 7 <=> 7;
	int $c = 10 <=> 2;
	return ($a + 1) * 100 + ($b + 1) * 10 + ($c + 1);
}
`,
			wantExit: 12,
		},
		{
			name: "StackStructFixedOffsetFields",
			source: `
struct Point {
	int x,
	int y
}

public func sumPoint(int $ax, int $ay): int {
	Point $p = new Point($ax, $ay);
	$p->x = $p->x + 5;
	$p->y = $p->y + 10;
	return $p->x + $p->y;
}

public func main(): int {
	return sumPoint(12, 15);
}
`,
			wantExit: 42,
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

func TestPhase52a_CrossTargetSpaceshipAndStructs(t *testing.T) {
	source := `
struct Pair {
	int a,
	int b
}

public func main(): int {
	Pair $p = new Pair(3, 9);
	int $cmp = $p->a <=> $p->b;
	return $p->a + $p->b + $cmp;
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
				_ = f.Close()
			case "linux", "android":
				f, err := elf.NewFile(bytes.NewReader(bin))
				if err != nil {
					t.Fatalf("invalid ELF: %v", err)
				}
				if len(f.Progs) == 0 {
					t.Fatal("ELF missing PT_LOAD")
				}
				_ = f.Close()
			case "darwin":
				f, err := macho.NewFile(bytes.NewReader(bin))
				if err != nil {
					t.Fatalf("invalid Mach-O: %v", err)
				}
				_ = f.Close()
			}
		})
	}
}
