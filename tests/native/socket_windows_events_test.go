package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Compile the real Windows policy on every host. Only the physical calls
// are replaced. Marker 42 is a manual-reset event held by the worker.
func TestWindowsTCPEventLifetime(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "socket_events.windows.joss"))
	if err != nil {
		t.Fatal(err)
	}
	_, policy, found := strings.Cut(string(data), "private func __joss_win_socket_restore(")
	if !found {
		t.Fatal("missing Windows socket policy")
	}
	source := strings.NewReplacer(
		"__joss_win_socket_", "probe_",
		"__joss_socket_watch(", "probe_watch(",
		"__joss_socket_unwatch(", "probe_unwatch(",
		"__joss_socket_wait_read(", "probe_sync_read(",
		"__joss_wait_windows_read(", "probe_wait_read(",
		"check_cancellation()", "probe_cancel()",
		"__joss_socket_tls_ready(", "probe_ready(",
		"__joss_socket_wait_accept(", "probe_sync_accept(",
		"__joss_win_CreateEventW(", "probe_create(",
		"CloseHandle(", "probe_release(",
		"__joss_win_ResetEvent(", "probe_reset(",
		"__joss_win_WSAEventSelect(", "probe_select(",
		"__joss_win_WSAGetLastError(", "probe_error(",
		"__joss_win_ioctlsocket(", "probe_mode(",
		"__joss_win_getsockopt(", "probe_option(",
		"accept(", "probe_accept(",
		"closesocket(", "probe_close(",
	).Replace("private func __joss_win_socket_restore(" + policy)
	source += `
public class ProbeState {
    public static int $mode = 0
    public static int $record = 0
    public static bool $cancelled = false
}
public class Events {
    public static int $scenario = 0
    public static int $events = 0
    public static int $registered = 0
    public static int $tries = 0
    public static int $waits = 0
    public static int $closed = 0
    public static int $mask = 0
}
private func probe_create(int $a, int $manual, int $initial, int $name): int {
    int $expected = ProbeState::$mode == 1 && Events::$events == 0 ? 0 : 1
    guard ($manual == $expected && $initial == 0) : { throw "event type" }
    (Events::$scenario == Events::$events + 1) ? { return 0 }
    Events::$events = Events::$events + 1
    return 40 + Events::$events * 2
}
private func probe_release(int $handle): int {
    guard (Events::$registered == 0 && $handle == 40 + Events::$events * 2) : { throw "release order" }
    Events::$events = Events::$events - 1
    return 1
}
private func probe_update(int $future, int $token): int {
    (ProbeState::$mode == 2) ? {
        guard ($future == 100 && $token == 0 && Events::$registered == ProbeState::$record) : { throw "invalid unlink" }
        Events::$registered = 0
        return 1
    }
    guard ($future == 100 && Events::$events == 2) : { throw "bad owner" }
    (Events::$scenario == 3) ? { return 0 }
    guard ($token + Events::$registered == 45) : { throw "invalid token" }
    Events::$registered = $token
    return 1
}
private func probe_cancel(): void {
    guard (Events::$registered == 0 && Events::$events == 0) : { throw "cancelled before cleanup" }
    (ProbeState::$mode != 2 || ProbeState::$cancelled) ? { throw "ExecutionCancelled: task cancelled" }
}
private func probe_check(int $future): int { return Events::$scenario == 14 ? 1 : 0 }
private func probe_select(int $fd, int $handle, int $mask): int {
    ($handle != 0) ? {
        guard ($handle == 42 && Events::$registered == 45) : { throw "not registered" }
        Events::$mask = $mask
    }
    return Events::$scenario == 4 ? -1 : 0
}
private func probe_mode(int $fd, int $command, int $value): int {
    return ($fd == 12 && Events::$scenario == 9) || ($fd == 1000 && Events::$scenario == 10) ? -1 : 0
}
private func probe_option(int $fd, int $level, int $name, int $value, int $length): int {
    guard ($level == 65535 && $name == 4103 && $length == $value + 4) : { throw "SO_ERROR" }
    unsafe {
        explicit *int $slot = $value
        (*$slot) = Events::$scenario == 5 ? 0 : (4 << 32)
    }
    return 0
}
private func probe_error(): int { return Events::$scenario == 13 ? 10061 : 10035 }
private func probe_reset(int $handle): int { return Events::$scenario == 12 ? 0 : 1 }
private func probe_ready(int $fd, int $handles, int $flags): int {
    Events::$waits = Events::$waits + 1
    guard (Events::$waits == 1) : { throw "unexpected retry" }
    return Events::$scenario == 7 || Events::$scenario == 8 || Events::$scenario == 15 ? 0 : 1
}
private func probe_sync_accept(int $fd): int { return 77 }
private func probe_accept(int $fd, int $addr, int $length): int {
    Events::$tries = Events::$tries + 1
    return Events::$tries == 1 ? -1 : 1000
}
private func probe_close(int $fd): int {
    guard ($fd == 1000) : { throw "listener closed" }
    Events::$closed = Events::$closed + 1
    return 0
}
private func probe_connect(int $fd, int $addr, int $length): int {
    Events::$tries = Events::$tries + 1
    return -1
}
private func probe_send(int $fd, int $addr, int $length): int {
    Events::$tries = Events::$tries + 1
    return Events::$tries == 1 ? -1 : 3
}
private func probe_sync_read(int $fd, int $address, int $size): int { return 91 }
private func probe_submit(int $future, int $work): int {
    guard ($future == 100 && ProbeState::$record == $work && Events::$events == 1) : { throw "submit without owner" }
    unsafe {
        explicit *int $fd = $work
        explicit *int $internal = $work + 8
        explicit *int $high = $work + 16
        explicit *int $offset = $work + 24
        explicit *int $event = $work + 32
        explicit *int $size = $work + 40
        explicit *int $address = $work + 48
        explicit *int $flags = $work + 56
        guard (*$fd == 12 && *$internal == 0 && *$high == 0 && *$offset == 0) : { throw "invalid overlapped" }
        guard (*$event == 42 && *$size == 32 && *$address == 1024 && *$flags == 0) : { throw "invalid buffer" }
    }
    Events::$tries = Events::$tries + 1
    (Events::$scenario == 21) ? { return -1 }
    (Events::$scenario == 22) ? {
        ProbeState::$cancelled = true
        return -995
    }
    Events::$registered = $work
    return 0
}
private func probe_wait_read(int $work): int {
    guard ($work == Events::$registered && Events::$events == 1) : { throw "unpublished wait" }
    Events::$waits = Events::$waits + 1
    (Events::$scenario == 23) ? {
        ProbeState::$cancelled = true
        return -995
    }
    return Events::$scenario == 24 ? -1 : 11
}
private func attemptRead(int $work, int $scenario): int {
    Events::$scenario = $scenario
    Events::$tries = 0
    Events::$waits = 0
    ProbeState::$mode = 2
    ProbeState::$record = $work
    ProbeState::$cancelled = $scenario == 14
    unsafe {
        explicit *int $slot = $work
        (*$slot) = $scenario == 17 ? 0 : 100
    }
    int $status = 0
    try {
        $status = probe_read(12, 1024, 32, $work)
    } catch ($err) {
        guard ($err == "ExecutionCancelled: task cancelled" || $err == "unable to allocate a socket cancellation event") : { throw $err }
        $status = $err == "ExecutionCancelled: task cancelled" ? -9 : -8
    }
    guard (Events::$events == 0 && Events::$registered == 0) : { throw "read leak" }
    return $status
}
private func attemptTLS(int $work, int $scenario, int $operation, int $result): int {
    Events::$scenario = $scenario
    Events::$mask = 0
    ProbeState::$mode = 1
    unsafe {
        explicit *int $fd = $work + 40
        (*$fd) = 12
    }
    int $status = 0
    try {
        $status = probe_watch($work, $work + 32, $operation, 100)
        ($status == 0) ? {
            guard (Events::$registered == 45 && Events::$mask == 35) : { throw "invalid TLS events" }
            $status = probe_unwatch($work, $result, $operation, 100)
        }
    } catch ($err) {
        guard ($err == "ExecutionCancelled: task cancelled") : { throw $err }
        $status = -9
    }
    guard (Events::$events == 0 && Events::$registered == 0) : { throw "TLS leak" }
    return $status
}
private func attempt(int $work, int $scenario, int $op): int {
    unsafe {
        explicit *int $slot = $work + 24
        (*$slot) = $scenario == 17 ? 0 : 100
    }
    Events::$scenario = $scenario
    Events::$tries = 0
    Events::$waits = 0
    Events::$closed = 0
    Events::$mask = 0
    int $status = 0
    try {
        $status = probe_dispatch(12, 1024, 32, $op, $work)
    } catch ($err) {
        guard ($err == "ExecutionCancelled: task cancelled") : { throw $err }
        $status = -9
    }
    guard (Events::$events == 0 && Events::$registered == 0) : { throw "resource leak" }
    return $status
}
int $work = JossOS::allocRaw(64)
print(attempt($work, 1, 3) == -1 && Events::$tries == 0)
print(attempt($work, 2, 3) == -1 && Events::$tries == 0)
print(attempt($work, 3, 2) == -2 && Events::$tries == 0)
print(attempt($work, 4, 3) == -1 && Events::$tries == 0)
print(attempt($work, 5, 2) == -1 && Events::$tries == 1)
print(attempt($work, 6, 2) == 0 && Events::$tries == 1 && Events::$mask == 16)
print(attempt($work, 7, 2) == -2 && Events::$tries == 1)
print(attempt($work, 8, 1) == -9 && Events::$closed == 0)
print(attempt($work, 9, 1) == -1 && Events::$closed == 1)
print(attempt($work, 10, 1) == -1 && Events::$closed == 1)
print(attempt($work, 11, 3) == 3 && Events::$tries == 2 && Events::$mask == 34)
print(attempt($work, 12, 1) == -1 && Events::$tries == 0)
print(attempt($work, 13, 2) == -1 && Events::$waits == 0)
print(attempt($work, 14, 3) == -9 && Events::$tries == 0)
print(attempt($work, 15, 3) == -9 && Events::$tries == 1)
print(attempt($work, 16, 1) == 1000 && Events::$closed == 0 && Events::$mask == 40)
print(attempt($work, 17, 1) == 77 && Events::$mask == 0)
print(attemptTLS($work, 1, 0, 11) == -1)
print(attemptTLS($work, 2, 1, 11) == -1)
print(attemptTLS($work, 3, 0, 11) == -2)
print(attemptTLS($work, 4, 1, 11) == -1)
print(attemptTLS($work, 5, 0, 11) == 11)
print(attemptTLS($work, 6, 0, -2) == -2)
print(attemptTLS($work, 7, 1, -2) == -9)
print(attemptTLS($work, 8, 2, 7) == 7)
print(attemptTLS($work, 9, 2, 7) == -1)
print(attemptRead($work, 1) == -8 && Events::$tries == 0)
print(attemptRead($work, 14) == -9 && Events::$tries == 0)
print(attemptRead($work, 17) == 91 && Events::$tries == 0)
print(attemptRead($work, 20) == 11 && Events::$waits == 1)
print(attemptRead($work, 21) == -1 && Events::$waits == 0)
print(attemptRead($work, 22) == -9 && Events::$waits == 0)
print(attemptRead($work, 23) == -9 && Events::$waits == 1)
print(attemptRead($work, 24) == -1 && Events::$waits == 1)
JossOS::freeRaw($work)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/net/socket_events.windows.joss>", source)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(strings.Repeat("true ", 34)) || stderr != "" {
		t.Fatalf("Windows event trace stdout=%q stderr=%q", out, stderr)
	}
}
