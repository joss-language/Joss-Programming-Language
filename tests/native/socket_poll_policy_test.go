package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSocketPollPolicy(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "socket_poll.joss"))
	if err != nil {
		t.Fatal(err)
	}
	externEnd := strings.IndexByte(string(body), '}')
	if externEnd < 0 {
		t.Fatal("missing socket poll extern block")
	}
	policy := strings.NewReplacer(
		"__joss_socket_poll", "probe_socket_poll",
	).Replace(string(body)[externEnd+1:])
	source := policy + `
private func word(int $address): int {
    int $value = 0
    unsafe {
        explicit * int $slot = $address
        $value = *$slot
    }
    return $value
}
private func put(int $address, int $value): void {
    unsafe {
        explicit * int $slot = $address
        (*$slot) = $value
    }
}
public class PollTrace {
    public static int $mode = 0
    public static int $step = 0
}
private func probe_socket_poll_once(int $fds): int {
    PollTrace::$step = PollTrace::$step + 1
    (PollTrace::$mode == 1) ? { return -7 }
    (PollTrace::$mode == 2 && PollTrace::$step == 1) ? { return -4 }
    (PollTrace::$mode == 3 && PollTrace::$step == 1) ? { return -4 }
    (PollTrace::$mode == 3 && PollTrace::$step == 2) ? { return 0 }
    (PollTrace::$mode == 2 || PollTrace::$mode == 4) ? {
        put($fds + 8, 281474976710656)
    } : {
        put($fds + 8, 4294967297)
    }
    return 1
}

private func resetPollMemory(int $base): void {
    put($base, 281474976710757)
    put($base + 8, 303)
    put($base + 16, 505)
}
private func neighborsIntact(int $base, int $secondWord): bool {
    return word($base) == 281474976710757 && word($base + 8) == $secondWord && word($base + 16) == 505
}

int $fds = JossOS::allocRaw(24)
resetPollMemory($fds)
PollTrace::$mode = 1
PollTrace::$step = 0
print(probe_socket_poll($fds) == -1)
print(PollTrace::$step == 1 && neighborsIntact($fds, 303))

resetPollMemory($fds)
PollTrace::$mode = 2
PollTrace::$step = 0
print(probe_socket_poll($fds) == 0)
print(PollTrace::$step == 2 && word($fds + 8) == 281474976710656 && neighborsIntact($fds, 281474976710656))

resetPollMemory($fds)
PollTrace::$mode = 3
PollTrace::$step = 0
print(probe_socket_poll($fds) == 1)
print(PollTrace::$step == 3 && neighborsIntact($fds, 4294967297))

resetPollMemory($fds)
PollTrace::$mode = 4
PollTrace::$step = 0
print(probe_socket_poll($fds) == 0)
print(PollTrace::$step == 1 && neighborsIntact($fds, 281474976710656))

JossOS::freeRaw($fds)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/net/socket_poll.joss>", source)
	want := strings.Repeat("true ", 8)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(want) || stderr != "" {
		t.Fatalf("socket poll stdout=%q stderr=%q", out, stderr)
	}
}
