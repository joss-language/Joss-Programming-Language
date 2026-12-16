package native_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativePointerGuards(t *testing.T) {
	const source = `
public func probeGuard(int $address): void {
	unsafe {
		explicit *int $ptr = $address
		try {
			int $read = *$ptr
			print("unexpected read")
		} catch ($e) {
			print("read guarded")
		}
		try {
			(*$ptr) = 42
			print("unexpected write")
		} catch ($e) {
			print("write guarded")
		}
	}
}
probeGuard(0)
int $base = JossOS::allocRaw(16)
probeGuard($base + 1)
JossOS::freeRaw($base)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/address_guard.joss>", source)
	if got := strings.Fields(out); strings.Join(got, " ") != "read guarded write guarded read guarded write guarded" || stderr != "" {
		t.Fatalf("stdout=%q stderr=%q", out, stderr)
	}
}

func TestNativeAddressOfLocal(t *testing.T) {
	const source = `
public func probeAddress(): void {
	int $number = 7
	unsafe {
		explicit *int $ptr = &$number
		int $before = *$ptr
		(*$ptr) = 25
		print($before)
		print($number)
	}
}
probeAddress()
`
	dir := t.TempDir()
	path := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	exe, buildLog, err := wbBuildWithCLI(t, dir, path, "pointer_to_local", "")
	if err != nil {
		t.Fatalf("build: %v\n%s", err, buildLog)
	}
	run := func(program string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Dir = dir
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil || stderr.Len() != 0 {
			t.Fatalf("%s stdout=%q stderr=%q err=%v", program, out, stderr.String(), err)
		}
		return string(out)
	}
	jit, aot := run(wbBuildJossCLI(t), "run", path), run(exe)
	if jit != aot || strings.Join(strings.Fields(aot), " ") != "7 25" {
		t.Fatalf("JIT=%q AOT=%q", jit, aot)
	}
}
