package native_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Constrain only the child until its first pthread fails, then let the same
// process reuse the failed task's stack. A stale queue link can create a cycle.
func TestSchedulerRetryAfterWorkerFailure(t *testing.T) {
	const source = `
try {
    var $first = async { print("unexpected") return 0 }
    print(await($first))
} catch ($err) {
    print(strval($err))
}
file_put_contents("ready", "1")
while (!file_exists("release")) { usleep(1000) }
var $retry = async { print("once") return 42 }
print(await($retry))
var $next = async { return 43 }
print(await($next))
`
	exe := buildNativeTestServerExe(t, source, "scheduler_retry")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", `ulimit -s 8192 && ulimit -S -v 8192 && exec "$1"`, "sh", exe)
	cmd.Dir = t.TempDir()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		if _, err := os.Stat(filepath.Join(cmd.Dir, "ready")); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("before retry: %v, stdout=%q stderr=%q", err, stdout.String(), stderr.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	var limit unix.Rlimit
	if err := unix.Prlimit(cmd.Process.Pid, unix.RLIMIT_AS, nil, &limit); err != nil {
		t.Fatal(err)
	}
	limit.Cur = limit.Max
	if err := unix.Prlimit(cmd.Process.Pid, unix.RLIMIT_AS, &limit, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmd.Dir, "release"), []byte("1"), 0600); err != nil {
		t.Fatal(err)
	}
	const want = "NativeTaskStartError: unable to start a native task\nonce\n42\n43\n"
	if err := <-done; err != nil || stdout.String() != want || stderr.Len() != 0 {
		t.Fatalf("retry: %v, stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
}
