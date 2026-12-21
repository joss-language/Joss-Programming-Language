package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Inject errors that regular files and short-lived children rarely produce.
// The policy is the actual std source. Only the OS operations are simulated.
func TestNativeFileAndProcessWaitInterruption(t *testing.T) {
	readBody := func(name string) string {
		t.Helper()
		src, err := os.ReadFile(filepath.Join("..", "..", "std", "sys", name))
		if err != nil {
			t.Fatal(err)
		}
		_, body, ok := strings.Cut(string(src), "}")
		if !ok {
			t.Fatalf("missing extern declarations in %s", name)
		}
		return body
	}
	reader, _, ok := strings.Cut(readBody("file_reader.joss"), "private func __joss_read_contents")
	if !ok {
		t.Fatal("missing file contents owner")
	}
	reader = strings.NewReplacer("__joss_stream_read_retry", "probeRead", "joss_stream_read", "readOnce").Replace(reader)
	wait := strings.NewReplacer("__joss_process_wait", "probeWait", "joss_process_wait_raw", "waitOnce").Replace(readBody("process_wait.posix.joss"))
	source := reader + wait + `
public class IOTrace {
    public static int $reads = 0
    public static int $waits = 0
}
private func readOnce(int $stream, int $buffer, int $bytes): int {
    IOTrace::$reads = IOTrace::$reads + 1
    guard ($stream == 11 && $buffer == 22 && $bytes == 4) : { return -1 }
    return IOTrace::$reads < 3 ? -4 : 2
}
private func waitOnce(int $pid, int $status): int {
    IOTrace::$waits = IOTrace::$waits + 1
    ($pid == 7) ? { return -10 }
    ($pid == 8) ? { return 9 }
    (IOTrace::$waits < 3) ? { return -4 }
    unsafe {
        explicit * int $slot = $status
        guard (* $slot == 0) : { return -1 }
        (* $slot) = 1792
    }
    return $pid
}
int $slot = JossOS::allocRaw(8)
__joss_mem_write_word($slot, -1)
print(probeRead(11, 22, 4) == 2 && IOTrace::$reads == 3)
print(probeRead(11, 22, 0) == -1 && IOTrace::$reads == 4)
print(probeWait(1, $slot, 1) == -2147483649 && IOTrace::$waits == 0)
print(probeWait(0, $slot, 0) == -1 && IOTrace::$waits == 0)
print(probeWait(42, $slot, 0) == 1792 && IOTrace::$waits == 3)
print(probeWait(7, $slot, 0) == -1 && IOTrace::$waits == 4)
print(probeWait(8, $slot, 0) == -1 && IOTrace::$waits == 5)
JossOS::freeRaw($slot)
`
	stdout, stderr := compileAndRunNativeMemoryProbe(t, "<std/sys/io_wait_probe.joss>", source)
	if strings.Join(strings.Fields(stdout), " ") != strings.TrimSpace(strings.Repeat("true ", 7)) || stderr != "" {
		t.Fatalf("IO wait stdout=%q stderr=%q", stdout, stderr)
	}
}
