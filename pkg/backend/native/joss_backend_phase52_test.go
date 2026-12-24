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

type phase52ParityCase struct {
	name       string
	source     string
	wantExit   int
	wantStdout string
}

func runPhase52ParityCases(t *testing.T, cases []phase52ParityCase) {
	t.Helper()
	host := backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prog := lowerPhase50Source(t, tc.source, host.OS, host.Arch)
			selected := backend.SelectCodeEmitter(host, false)
			joss := backend.NewJossNativeBackend(host, false)

			selectedExit, selectedOut := runAOTAndCapture(t, tc.name+"_selected", selected, prog)
			jossExit, jossOut := runAOTAndCapture(t, tc.name+"_joss", joss, prog)

			if selectedExit != tc.wantExit || jossExit != tc.wantExit {
				t.Fatalf("exit mismatch: want=%d selected=%d joss=%d", tc.wantExit, selectedExit, jossExit)
			}
			if selectedOut != tc.wantStdout || jossOut != tc.wantStdout {
				t.Fatalf("stdout mismatch: want=%q selected=%q joss=%q", tc.wantStdout, selectedOut, jossOut)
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

func TestPhase52a_SpaceshipAndFieldLayoutParity(t *testing.T) {
	runPhase52ParityCases(t, []phase52ParityCase{
		{
			// Nine inputs exceed the register argument count on both CPUs.
			// Use each operand again after an operation that needs scratch
			// registers, including a write through a second object.
			name: "ReadOnlySourcesAcrossStoresAndShifts",
			source: `
struct Values {
    int x,
    int y
}
public func combine(int $a, int $b, int $c, int $d, int $e, int $f, int $g, int $h, int $i): int {
    Values $first = new Values($a, $b)
    Values $second = new Values($c, $d)
    $second->y = ($first->x - $first->y) << $e
    $first->x = ($second->y >> $e) + ($g % $f)
    guard ($second->x == $c && $first->y == $b && $first->x == 12 && $second->y == 40) : {
        return 1
    }
    guard ($a + $b + $c + $d + $e + $f + $g + $h + $i == 78) : { return 2 }
    return $first->x + $second->x + $h + $i
}
public func main(): int {
    return combine(14, 4, 7, 11, 2, 5, 12, 10, 13)
}
`,
			wantExit: 42,
		},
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
	})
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
	runPhase52ParityCases(t, []phase52ParityCase{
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
	})
}

func TestPhase52c_HeapObjectsAndBoxedThrowParity(t *testing.T) {
	runPhase52ParityCases(t, []phase52ParityCase{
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
	})
}

func TestPhase52d_ArraysAndClosuresParity(t *testing.T) {
	runPhase52ParityCases(t, []phase52ParityCase{
		{
			name: "ArrayLiteralIndexAndMutate",
			source: `
public func main(): int {
	array<int> $a = [10, 20, 30];
	$a[1] = 25;
	return $a[0] + $a[1] + $a[2] + count($a);
}
`,
			wantExit: 68,
		},
		{
			name: "ArraySumLoop",
			source: `
public func main(): int {
	array<int> $a = [1, 2, 3, 4, 5, 6];
	int $i = 0;
	int $sum = 0;
	while ($i < count($a)) {
		$sum = $sum + $a[$i];
		$i = $i + 1;
	}
	return $sum;
}
`,
			wantExit: 21,
		},
	})
}

func TestPhase52e_ClosuresMapsAndStringsParity(t *testing.T) {
	runPhase52ParityCases(t, []phase52ParityCase{
		{
			name: "NonCapturingClosure",
			source: `
public func main(): int {
	var $double = func(int $n): int {
		return $n * 2;
	};
	return $double(21);
}
`,
			wantExit: 42,
		},
		{
			name: "CapturingClosureFactory",
			source: `
public func makeAdder(int $base): mixed {
	return func(int $n): int {
		return $base + $n;
	};
}

public func main(): int {
	var $add10 = makeAdder(10);
	return $add10(15) + $add10(7);
}
`,
			wantExit: 42,
		},
		{
			name: "MapLiteralLookupUpdateAndInsert",
			source: `
public func main(): int {
	map<string, int> $m = {"a": 10, "b": 20};
	$m["a"] = 12;
	$m["c"] = 10;
	return $m["a"] + $m["b"] + $m["c"];
}
`,
			wantExit: 42,
		},
		{
			name:       "StringPrintAndConcat",
			wantStdout: "hello joss\n",
			source: `
public func main(): int {
	string $s = "hello" . " " . "joss";
	print($s);
	return 42;
}
`,
			wantExit: 42,
		},
	})
}

func TestPhase52e_CrossTargetClosuresMapsAndStrings(t *testing.T) {
	source := `
public func makeAdder(int $base): mixed {
	return func(int $n): int {
		return $base + $n;
	};
}

public func main(): int {
	var $add = makeAdder(10);
	map<string, int> $m = {"x": 20};
	$m["y"] = 12;
	return $add($m["x"]) + $m["y"];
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

func TestPhase52f_FloatsStringsAndDeferParity(t *testing.T) {
	runPhase52ParityCases(t, []phase52ParityCase{
		{
			name: "FloatArithmeticAndCast",
			source: `
public func main(): int {
	float $a = 3.5;
	float $b = 2.0;
	float $c = ($a + $b) * 4.0 - 1.0;
	return intval($c * 2.0);
}
`,
			wantExit: 42,
		},
		{
			name: "FloatComparisons",
			source: `
public func main(): int {
	float $x = 1.5;
	float $y = 2.5;
	int $score = 0;
	($x < $y) ? { $score = $score + 1; }
	($x <= $y) ? { $score = $score + 2; }
	($y > $x) ? { $score = $score + 4; }
	($y >= $y) ? { $score = $score + 8; }
	($x == 1.5) ? { $score = $score + 16; }
	($x != $y) ? { $score = $score + 11; }
	return $score;
}
`,
			wantExit: 42,
		},
		{
			name: "StringEqualityAndOrdering",
			source: `
public func main(): int {
	string $a = "he" . "llo";
	string $b = "hello";
	string $c = "world";
	int $ok = 0;
	($a == $b) ? { $ok = $ok + 20; }
	($a != $c) ? { $ok = $ok + 22; }
	return $ok;
}
`,
			wantExit: 42,
		},
		{
			name: "DeferNormalReturn",
			source: `
public class State {
	public static int $acc = 0;
}

public func work(): int {
	defer {
		State::$acc = State::$acc + 12;
	}
	State::$acc = State::$acc + 30;
	return State::$acc;
}

public func main(): int {
	work();
	return State::$acc;
}
`,
			wantExit: 42,
		},
	})
}

func TestPhase52f_CrossTargetFloatsAndDefer(t *testing.T) {
	source := `
public func main(): int {
	float $a = 3.5;
	float $b = 2.0;
	float $c = ($a + $b) * 4.0 - 1.0;
	return intval($c * 2.0);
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
