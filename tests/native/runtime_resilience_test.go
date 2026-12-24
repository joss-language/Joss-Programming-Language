package native_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNativeBuildRejectsRetiredBackends(t *testing.T) {
	cli := wbBuildJossCLI(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(`echo "ok"`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{
		{"--backend=llvm"}, {"--backend", "unknown"}, {"--backend="}, {"--backend"},
		{"--backend=native", "--backend=llvm"}, {"--backend", "auto", "--backend=native"},
	} {
		t.Run(strings.Join(flags, "_"), func(t *testing.T) {
			out := filepath.Join(dir, "rejected.exe")
			cmd := exec.Command(cli, append([]string{"build", "main.joss", "-o", out}, flags...)...)
			cmd.Dir = dir
			data, err := cmd.CombinedOutput()
			if err == nil || !bytes.Contains(data, []byte("JOSS-EXEC-001")) {
				t.Fatalf("expected JOSS-EXEC-001 for %v, got %v\n%s", flags, err, data)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("invalid backend produced output: %v", err)
			}
		})
	}
	exe, log, err := wbBuildWithCLI(t, dir, "main.joss", "explicit", "", "--backend", "native")
	if err != nil {
		t.Fatalf("valid backend: %v\n%s", err, log)
	}
	if got, err := exec.Command(exe).CombinedOutput(); err != nil || string(got) != "ok\n" {
		t.Fatalf("valid backend output %q, err=%v", got, err)
	}
}

func TestNative_FileExistsChecksPresentAndMissingPaths(t *testing.T) {
	exe := buildNativeTestServerExe(t, `
public func main(): int {
    (file_exists("present.txt") && !file_exists("missing.txt")) ? { return 0 }
    return 1
}`, "file_exists_probe")
	workdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workdir, "present.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Dir = workdir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native file_exists probe failed: %v\n%s", err, out)
	}
}

func TestNative_SleepUsesJossCallingConvention(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		minimum      time.Duration
	}{
		{"fractional", `sleep(0.125); print("SLEEP_DONE")`, 110 * time.Millisecond},
		{"sleep", `sleep(1); print("SLEEP_DONE")`, 950 * time.Millisecond},
		{"usleep", `usleep(200000); print("SLEEP_DONE")`, 180 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe := buildNativeTestServerExe(t, tc.source, tc.name)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			started := time.Now()
			out, err := exec.CommandContext(ctx, exe).CombinedOutput()
			if err != nil || !strings.Contains(string(out), "SLEEP_DONE") {
				t.Fatalf("native %s failed: %v\n%s", tc.name, err, out)
			}
			if elapsed := time.Since(started); elapsed < tc.minimum {
				t.Fatalf("native %s returned after %s, want at least %s", tc.name, elapsed, tc.minimum)
			}
		})
	}
}

func TestNative_ReadableStackTraceOnUncaughtThrow(t *testing.T) {
	jossBin := wbBuildJossCLI(t)
	tmpDir := t.TempDir()

	src := `public func nivel2(int $x): int {
	($x < 0) ? {
		throw "valor negativo no permitido"
	}
	return $x * 2
}

public func nivel1(int $v): int {
	return nivel2($v)
}

print(nivel1(-5))
`
	srcPath := filepath.Join(tmpDir, "trace_demo.joss")
	if err := os.WriteFile(srcPath, []byte(src), 0644); err != nil {
		t.Fatalf("write source: %v", err)
	}
	binPath := filepath.Join(tmpDir, "trace_demo")

	buildCmd := exec.Command(jossBin, "build", srcPath, "--backend=native", "--release", "-o", binPath)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("joss build failed: %v\n%s", err, string(out))
	}

	runCmd := exec.Command(binPath)
	var stdout, stderr bytes.Buffer
	runCmd.Stdout = &stdout
	runCmd.Stderr = &stderr
	err := runCmd.Run()
	if err == nil {
		t.Fatalf("expected non-zero exit on uncaught throw, got exit 0 (stdout=%q stderr=%q)", stdout.String(), stderr.String())
	}

	errText := stderr.String()
	t.Logf("Native stderr:\n%s", errText)
	for _, want := range []string{
		"Panic: valor negativo no permitido",
		"Stack trace:",
		"at nivel2 (trace_demo.joss:3)",
		"at nivel1 (trace_demo.joss:8)",
		"at main (trace_demo.joss:1)",
	} {
		if !strings.Contains(errText, want) {
			t.Errorf("expected stderr to contain %q, got:\n%s", want, errText)
		}
	}
}

func TestNative_StackTraceRetainsOuterFramesAfterDeepRecursion(t *testing.T) {
	exe := buildNativeTestServerExe(t, `private func descend(int $depth): int {
	return $depth == 0 ? 1 : descend($depth - 1)
}
private func finish(): void {
	int $value = descend(80)
	($value == 1) ? { throw "after deep recursion" }
}
private func start(): void {
	finish()
}
start()
print("continued after uncaught throw")`, "deep_trace")
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(exe)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || stdout.Len() != 0 {
		t.Fatalf("expected exit 1 and empty stdout, got %v, stdout=%q, stderr=%q", err, stdout.String(), stderr.String())
	}
	for _, want := range []string{"Panic: after deep recursion", "at finish (", "at start (", "at main ("} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("expected stderr to contain %q, got:\n%s", want, stderr.String())
		}
	}
}

// Keep the async trace path active even after the worker has completed.
// Nested throws must preserve the outer frames and the original call arguments.
func TestNativeSharedTraceParity(t *testing.T) {
	const source = `private func deepest(int $a,int $b,int $c,int $d,int $e,int $f,int $g,int $h,int $i): int {
    try { throw "caught" } catch ($message) {
        ($message == "caught" && $a + $b + $c + $d + $e + $f + $g + $h + $i == 45) ? {
            throw "trace-ok"
        }
    }
    return 0
}
private func middle(): int {
    return deepest(1,2,3,4,5,6,7,8,9)
}
mixed $job = async { return 7 }
(intval(await($job)) == 7) ? { echo middle() }
`
	dir := t.TempDir()
	path := filepath.Join(dir, "shared.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	cli := wbBuildJossCLI(t)
	exe := filepath.Join(dir, "probe")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	build := exec.Command(cli, "build", "shared.joss", "-o", exe)
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	var previous string
	for _, args := range [][]string{{exe}, {cli, "run", "shared.joss", "--no-watch"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir = dir
		var out, stderr bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &stderr
		err := cmd.Run()
		cancel()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || out.Len() != 0 {
			t.Fatalf("%v exit=%v stdout=%q stderr=%q", args, err, out.String(), stderr.String())
		}
		trace := stderr.String()
		for _, want := range []string{"Panic: trace-ok", "at deepest (shared.joss:4)", "at middle (shared.joss:9)", "at main (shared.joss:1)"} {
			if !strings.Contains(trace, want) {
				t.Fatalf("missing %q in %q", want, trace)
			}
		}
		if previous != "" && previous != trace {
			t.Fatalf("different traces: %q, %q", previous, trace)
		}
		previous = trace
	}
}

func TestNativePanicReportParity(t *testing.T) {
	t.Run("exception", func(t *testing.T) { checkPanicReport(t, `new Exception("smoke", 77)`, "smoke") })
	t.Run("zero", func(t *testing.T) { checkPanicReport(t, "0", "0") })
	t.Run("false", func(t *testing.T) { checkPanicReport(t, "false", "false") })
	t.Run("negative", func(t *testing.T) { checkPanicReport(t, "-42", "-42") })
	t.Run("decimal", func(t *testing.T) { checkPanicReport(t, "0.125m", "0.125") })
	t.Run("float", func(t *testing.T) { checkPanicReport(t, "1.5", "1.5000") })
	t.Run("text", func(t *testing.T) { checkPanicReport(t, `"límite excedido"`, "límite excedido") })
	t.Run("binary", func(t *testing.T) { checkPanicReport(t, `file_get_contents("message.bin")`, "A\x00B\xff") })
}

func checkPanicReport(t *testing.T, expression, message string) {
	cli := wbBuildJossCLI(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "message.bin"), []byte(message), 0600); err != nil {
		t.Fatal(err)
	}
	source := `private func fail(int $depth): int {
    ($depth == 0) ? { throw ` + expression + ` }
    return 1 + fail($depth - 1)
}
print(fail(48))
`
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	exe, log, err := wbBuildWithCLI(t, dir, "main.joss", "panic_depth", "")
	if err != nil {
		t.Fatalf("build: %v %s", err, log)
	}
	run := func(name string, args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || stdout.Len() != 0 {
			t.Fatalf("exit=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
		}
		return stderr.String()
	}
	aot := run(exe)
	jit := run(cli, "run", "main.joss")
	if jit != aot || !strings.HasPrefix(aot, "Panic: "+message+"\nStack trace:\n") ||
		strings.Count(aot, "  at ") != 30 || !strings.Contains(aot, "  at main (") {
		t.Fatalf("unexpected trace: AOT=%q JIT=%q", aot, jit)
	}
}

func TestNative_UncaughtThrowExitParity(t *testing.T) {
	joss := wbBuildJossCLI(t)
	for _, tc := range []struct {
		name string
		call string
	}{
		{"entry", "print(fail())"},
		{"worker", "mixed $job = async { return fail() }\nprint(await($job))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := "private func fail(): int {\n\tthrow \"uncaught in " + tc.name + "\"\n}\n" + tc.call + "\nprint(\"continued after panic\")\n"
			exe := buildNativeTestServerExe(t, source, "panic_"+tc.name)
			path := filepath.Join(t.TempDir(), "panic_"+tc.name+".joss")
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []struct {
				name string
				args []string
			}{
				{"aot", []string{exe}},
				{"run", []string{joss, "run", path}},
			} {
				t.Run(mode.name, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					var stdout, stderr bytes.Buffer
					cmd := exec.CommandContext(ctx, mode.args[0], mode.args[1:]...)
					cmd.Stdout = &stdout
					cmd.Stderr = &stderr
					err := cmd.Run()
					if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || stdout.Len() != 0 ||
						!strings.Contains(stderr.String(), "Panic: uncaught in "+tc.name) {
						t.Fatalf("expected panic to end the process with exit 1, got %v, stdout=%q, stderr=%q", err, stdout.String(), stderr.String())
					}
				})
			}
		})
	}
}

func TestNative_NominalFlatSlotsTreeParity(t *testing.T) {
	src := `public class TreeNode {
	public int $item
	public mixed $left
	public mixed $right

	Init(int $item, mixed $left, mixed $right) {
		$this->item = $item
		$this->left = $left
		$this->right = $right
	}

	public func check(): int {
		($this->left == null) ? {
			return $this->item
		}
		TreeNode $l = $this->left
		TreeNode $r = $this->right
		return $this->item + $l->check() - $r->check()
	}
}

public func makeTree(int $item, int $depth): TreeNode {
	($depth == 0) ? {
		return new TreeNode($item, null, null)
	}
	int $item2 = $item * 2
	int $d = $depth - 1
	return new TreeNode($item, makeTree($item2 - 1, $d), makeTree($item2, $d))
}

TreeNode $t = makeTree(0, 10)
print("CHECK:" . strval($t->check()))
`
	wbRunCLISourceAcrossBackends(t, "nominal_tree", src, []string{"native"}, nil)
}

func TestNative_MiniGCAutoReclaimsGarbageAndPreservesLongLivedRoot(t *testing.T) {
	src := `public class Node {
	public int $val
	public mixed $next

	Init(int $val, mixed $next) {
		$this->val = $val
		$this->next = $next
	}
}

Node $longLived = new Node(42, new Node(99, null))
int $sum = 0
int $i = 0
while ($i < 4000) {
	Node $a = new Node($i, null)
	Node $b = new Node($i + 1, $a)
	$a->next = $b
	$sum = $sum + $a->val
	$i = $i + 1
}
Node $child = $longLived->next
print("GC_OK:" . strval($longLived->val) . ":" . strval($child->val) . ":" . strval($sum))
`
	wbRunCLISourceAcrossBackends(t, "mini_gc_cycles", src, []string{"native"}, nil)
}

func TestNative_ConsoleWriteFailure(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires the Linux /dev/full device")
	}
	full, err := os.OpenFile("/dev/full", os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer full.Close()
	exe := buildNativeTestServerExe(t, `echo "unwritable"`, "console_write_failure")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Stdout = full
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !strings.Contains(stderr.String(), "ConsoleWriteError: cannot write stream") || !strings.Contains(stderr.String(), "word_format.joss:") {
		t.Fatalf("expected console failure, got %v, %q", err, stderr.String())
	}
}
