package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Drive the same worker policy with a Linux eventfd (one descriptor)
// and a Darwin pipe (two descriptors), including the race with cancellation.
func TestPosixSocketEventLifetime(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "socket_events.posix.joss"))
	if err != nil {
		t.Fatal(err)
	}
	const head = "private func __joss_socket_release_event("
	_, policy, found := strings.Cut(string(data), head)
	if !found {
		t.Fatal("missing POSIX socket policy")
	}
	source := strings.NewReplacer(
		"__joss_socket_", "probe_",
		"check_cancellation()", "probe_cancel()",
	).Replace(head + policy)
	source += `
public class ProbeEvents {
    public static int $reader = 0
    public static int $writer = 0
    public static int $open = 0
    public static int $token = 0
    public static int $updates = 0
    public static int $scenario = 0
}
private func probe_event_pair(int $pair): int {
    guard (ProbeEvents::$scenario != 1 && ProbeEvents::$open == 0) : { throw "unexpected open" }
    (ProbeEvents::$scenario == 2) ? { return -1 }
    ProbeEvents::$open = ProbeEvents::$reader == ProbeEvents::$writer ? 1 : 2
    unsafe {
        explicit *int $slot = $pair
        (*$slot) = ProbeEvents::$reader + (ProbeEvents::$writer << 32)
    }
    return 0
}
private func probe_event_close(int $fd): int {
    guard (ProbeEvents::$token == 0 && ProbeEvents::$open > 0) : { throw "event leaked or released twice" }
    int $expected = ProbeEvents::$open == 2 ? ProbeEvents::$reader : ProbeEvents::$writer
    guard ($expected == $fd) : { throw "wrong descriptor" }
    ProbeEvents::$open = ProbeEvents::$open - 1
    return 0
}
private func probe_event_update(int $future, int $token): int {
    guard ($future == 400 && ProbeEvents::$open > 0) : { throw "invalid owner" }
    guard ($token + ProbeEvents::$token == ProbeEvents::$writer + 1) : { throw "invalid token" }
    ProbeEvents::$updates = ProbeEvents::$updates + 1
    (ProbeEvents::$scenario == 3) ? { return 0 }
    ProbeEvents::$token = $token
    return 1
}
private func probe_event_cancelled(int $future): int {
    return ProbeEvents::$scenario == 1 ? 1 : 0
}
private func probe_cancel(): void {
    guard (ProbeEvents::$open == 0 && ProbeEvents::$token == 0) : { throw "premature cancellation" }
    throw "cancelled"
}
private func attempt(int $work, int $operation, int $scenario, int $result): int {
    ProbeEvents::$scenario = $scenario
    ProbeEvents::$updates = 0
    int $status = 0
    try {
        $status = probe_watch($work, 27, $operation, 400)
        ($status == 0) ? {
            guard ($scenario == 0) : { throw "started a failed operation" }
            int $events = ($operation == 3 || $operation == 5) ? 1 : 4
            int $mask = $operation < 3 ? 0 : 27 + ($events << 32)
            unsafe {
                explicit *int $socket = $work
                explicit *int $event = $work + 8
                guard (*$socket == $mask && *$event == ProbeEvents::$reader + (1 << 32)) : { throw "invalid pollfd" }
                // The first word may now contain SO_ERROR.
                (*$socket) = 4 << 32
            }
            $status = probe_unwatch($work, $result, $operation, 400)
        }
    } catch ($error) {
        guard ($error == "cancelled" || $error == "unable to allocate a socket cancellation event") : { throw $error }
        $status = $error == "cancelled" ? -9 : -8
    }
    int $updates = $scenario == 0 ? 2 : 0
    ($scenario == 3) ? { $updates = 1 }
    guard (ProbeEvents::$open == 0 && ProbeEvents::$token == 0 && ProbeEvents::$updates == $updates) : { throw "invalid lifetime" }
    return $status
}
int $work = JossOS::allocRaw(24)
// An eventfd may be fd zero. Its published token must still be nonzero.
print(attempt($work, 3, 0, 13) == 13)
print(attempt($work, 4, 0, -125) == -9)
print(attempt($work, 5, 0, -2) == -9)
print(attempt($work, 6, 0, -2) == -2)
ProbeEvents::$reader = 17
ProbeEvents::$writer = 42
print(attempt($work, 0, 0, -2) == -2)
print(attempt($work, 1, 0, -2) == -9)
print(attempt($work, 2, 0, 17) == 17)
print(attempt($work, 3, 0, -1) == -1)
print(attempt($work, 4, 1, 0) == -9)
print(attempt($work, 0, 1, 0) == -2)
print(attempt($work, 3, 2, 0) == -8)
print(attempt($work, 4, 2, 0) == -1)
print(attempt($work, 5, 3, 0) == -9)
print(attempt($work, 6, 3, 0) == -2)
print(probe_watch($work, 27, 7, 400) == -1 && ProbeEvents::$open == 0)
JossOS::freeRaw($work)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/net/socket_events.posix.joss>", source)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(strings.Repeat("true ", 15)) || stderr != "" {
		t.Fatalf("POSIX event trace stdout=%q stderr=%q", out, stderr)
	}
}
