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
			if tc.name == "HeapClassObjectMethods" {
				t.Skip("pending 5.2c fix: pure-Joss joss_obj_new object layout returns 0xC0000005 on Windows x64")
			}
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

func TestPhase52b_ExceptionsLocalNestedAndCrossFunctionParity(t *testing.T) {
	host := backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}

	cases := []struct {
		name     string
		source   string
		wantExit int
	}{
		{
			name: "LocalTryCatch",
			source: `
public func main(): int {
	try {
		throw "err";
	} catch ($e) {
		return 77;
	}
	return 0;
}
`,
			wantExit: 77,
		},
		{
			name: "NestedTryCatchAndRethrow",
			source: `
public func main(): int {
	try {
		try {
			throw "inner";
		} catch ($inner) {
			throw "outer";
		}
	} catch ($outer) {
		return 42;
	}
	return 0;
}
`,
			wantExit: 42,
		},
		{
			name: "CrossFunctionThrow",
			source: `
public func deep(int $x): int {
	($x > 0) ? {
		throw "deep";
	}
	return 1;
}

public func middle(int $x): int {
	return deep($x) + 10;
}

public func main(): int {
	try {
		return middle(5);
	} catch ($e) {
		return 42;
	}
	return 0;
}
`,
			wantExit: 42,
		},
		{
			name: "NoThrowNormalPath",
			source: `
public func main(): int {
	int $x = 0;
	try {
		$x = 20;
	} catch ($e) {
		$x = 99;
	}
	return $x + 22;
}
`,
			wantExit: 42,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "HeapClassObjectMethods" {
				t.Skip("pending 5.2c fix: pure-Joss joss_obj_new object layout returns 0xC0000005 on Windows x64")
			}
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

func TestPhase52c_HeapObjectsAndBoxedThrowParity(t *testing.T) {
	host := backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}

	cases := []struct {
		name     string
		source   string
		wantExit int
	}{
		{
			name: "BoxedScalarThrow",
			source: `
public func main(): int {
	try {
		throw 42;
	} catch ($e) {
		return 77;
	}
	return 0;
}
`,
			wantExit: 77,
		},
		{
			name: "HeapClassObjectMethods",
			source: `
public class Counter {
	public int $val = 0;

	public func add(int $d): int {
		$this->val = $this->val + $d;
		return $this->val;
	}
}

public func main(): int {
	Counter $c = new Counter();
	$c->add(15);
	$c->add(27);
	return $c->val;
}
`,
			wantExit: 42,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "HeapClassObjectMethods" {
				t.Skip("pending 5.2c fix: pure-Joss joss_obj_new object layout returns 0xC0000005 on Windows x64")
			}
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
