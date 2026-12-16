package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSocketTLSPolicy(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "socket_tls.joss"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	externEnd := strings.IndexByte(text, '}')
	if externEnd < 0 {
		t.Fatal("missing socket TLS extern block")
	}
	posix, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "socket_tls.posix.joss"))
	if err != nil {
		t.Fatal(err)
	}
	text += "\n" + string(posix)
	policy := strings.NewReplacer("__joss_socket_", "probe_socket_", "fn___joss_tls_step", "probe_tls_step").Replace(text[externEnd+1:])
	source := policy + `
public class TLSTrace {
    public static int $mode = 0
    public static int $oldFlags = 64
    public static int $step = 0
    public static int $polls = 0
    public static int $flagsCalls = 0
    public static bool $pollWordOK = true
}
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
private func probe_socket_mode(int $fd, int $enabled): int {
    return TLSTrace::$mode == 5 ? -1 : TLSTrace::$oldFlags
}
private func probe_socket_flags(int $fd, int $cmd, int $flags): int {
    TLSTrace::$flagsCalls = TLSTrace::$flagsCalls + 1
    return TLSTrace::$mode == 6 ? -1 : 0
}
private func probe_socket_poll(int $fds): int {
    TLSTrace::$polls = TLSTrace::$polls + 1
    int $expected = 1
    (TLSTrace::$mode == 1 && TLSTrace::$polls == 2) ? { $expected = 4 }
    TLSTrace::$pollWordOK = TLSTrace::$pollWordOK && word($fds) == 7 + ($expected << 32) && word($fds + 8) == 8080
    (TLSTrace::$mode == 2) ? { return 0 }
    return 1
}
private func probe_tls_step(int $socket, int $address, int $size, int $operation): int {
    TLSTrace::$step = TLSTrace::$step + 1
    (TLSTrace::$mode == 1 && TLSTrace::$step == 1) ? { return -3 }
    (TLSTrace::$mode == 1 && TLSTrace::$step == 2) ? { return -4 }
    (TLSTrace::$mode == 2 && TLSTrace::$step == 1) ? { return -3 }
    (TLSTrace::$mode == 3) ? { return -1 }
    (TLSTrace::$mode == 4) ? { return 0 }
    (TLSTrace::$mode == 7 && TLSTrace::$step == 1) ? { return -3 }
    (TLSTrace::$mode == 7) ? { return 3 }
    return 7
}
private func reset(int $mode, int $socket, int $fds, int $address): void {
    TLSTrace::$mode = $mode
    TLSTrace::$oldFlags = 64
    TLSTrace::$step = 0
    TLSTrace::$polls = 0
    TLSTrace::$flagsCalls = 0
    TLSTrace::$pollWordOK = true
    put($socket, 1010)
    put($socket + 8, 7)
    put($socket + 16, 1616)
    put($socket + 24, 2424)
    put($fds, 7)
    put($fds + 8, 8080)
    put($address, 9090)
    put($address + 8, 9191)
}
private func intact(int $socket, int $fds, int $address): bool {
    return word($socket) == 1010 && word($socket + 8) == 7 && word($socket + 16) == 1616 && word($socket + 24) == 2424 && word($fds + 8) == 8080 && word($address) == 9090 && word($address + 8) == 9191
}

int $socket = JossOS::allocRaw(32)
int $fds = JossOS::allocRaw(16)
int $address = JossOS::allocRaw(16)

reset(1, $socket, $fds, $address)
print(probe_socket_tls_wait($socket, $address, 8, 1, $fds) == 7 && TLSTrace::$step == 3 && TLSTrace::$polls == 2 && TLSTrace::$flagsCalls == 1 && TLSTrace::$pollWordOK && intact($socket, $fds, $address))

reset(2, $socket, $fds, $address)
print(probe_socket_tls_wait($socket, $address, 8, 1, $fds) == -2 && TLSTrace::$step == 1 && TLSTrace::$polls == 1 && TLSTrace::$flagsCalls == 1 && TLSTrace::$pollWordOK && intact($socket, $fds, $address))

reset(3, $socket, $fds, $address)
print(probe_socket_tls_wait($socket, $address, 8, 1, $fds) == -1 && TLSTrace::$step == 1 && TLSTrace::$polls == 0 && TLSTrace::$flagsCalls == 1 && intact($socket, $fds, $address))

reset(4, $socket, $fds, $address)
print(probe_socket_tls_wait($socket, $address, 8, 1, $fds) == 0 && TLSTrace::$step == 1 && TLSTrace::$polls == 0 && TLSTrace::$flagsCalls == 1 && intact($socket, $fds, $address))

reset(5, $socket, $fds, $address)
print(probe_socket_tls_wait($socket, $address, 8, 1, $fds) == -1 && TLSTrace::$step == 0 && TLSTrace::$polls == 0 && TLSTrace::$flagsCalls == 0 && intact($socket, $fds, $address))

reset(6, $socket, $fds, $address)
print(probe_socket_tls_wait($socket, $address, 8, 1, $fds) == -1 && TLSTrace::$step == 1 && TLSTrace::$polls == 0 && TLSTrace::$flagsCalls == 1 && intact($socket, $fds, $address))

reset(7, $socket, $fds, $address)
print(probe_socket_tls_wait($socket, $address, 8, 1, $fds) == 3 && TLSTrace::$step == 2 && TLSTrace::$polls == 1 && TLSTrace::$flagsCalls == 1 && TLSTrace::$pollWordOK && intact($socket, $fds, $address))

reset(1, $socket, $fds, $address)
print(probe_socket_tls_wait($socket, $address, 8, 77, $fds) == -1 && TLSTrace::$step == 0 && TLSTrace::$polls == 0 && TLSTrace::$flagsCalls == 0 && intact($socket, $fds, $address))

JossOS::freeRaw($socket)
JossOS::freeRaw($fds)
JossOS::freeRaw($address)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/net/socket_tls.joss>", source)
	want := strings.Repeat("true ", 8)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(want) || stderr != "" {
		t.Fatalf("socket TLS stdout=%q stderr=%q", out, stderr)
	}
}

func TestNativeSocketTLSWindowsPolicy(t *testing.T) {
	var source string
	for _, file := range []string{"socket_tls.joss", "socket_tls.windows.joss"} {
		body, err := os.ReadFile(filepath.Join("..", "..", "std", "net", file))
		if err != nil {
			t.Fatal(err)
		}
		_, policy, ok := strings.Cut(string(body), "}")
		if !ok {
			t.Fatal("missing extern block")
		}
		source += policy + "\n"
	}
	source = strings.NewReplacer("__joss_socket_", "probe_socket_", "fn___joss_tls_step", "probe_tls_step", "__joss_win_wait_multiple", "probe_wait").Replace(source)
	source += `
public class EventTrace {
    public static int $index = 0
    public static int $calls = 0
    public static int $waits = 0
}
private func probe_wait(int $handles): int {
    EventTrace::$waits = EventTrace::$waits + 1
    return EventTrace::$index
}
private func probe_tls_step(int $socket, int $address, int $size, int $operation): int {
    EventTrace::$calls = EventTrace::$calls + 1
    (EventTrace::$calls == 1) ? { return -3 }
    (EventTrace::$calls == 2) ? { return -4 }
    return 7
}
private func attempt(int $pair, int $index): int {
    EventTrace::$calls = 0
    EventTrace::$waits = 0
    EventTrace::$index = $index
    return probe_socket_tls_wait(1, 2, 8, 1, $pair)
}
int $pair = JossOS::allocRaw(16)
unsafe {
    explicit * int $net = $pair
    explicit * int $cancel = $pair + 8
    (*$net) = 7
    (*$cancel) = 0
}
print(attempt($pair, 0) == -1 && EventTrace::$calls == 0 && EventTrace::$waits == 0)
unsafe {
    explicit * int $slot = $pair + 8
    (*$slot) = 8080
}
print(attempt($pair, 0) == 7 && EventTrace::$calls == 3 && EventTrace::$waits == 2)
print(attempt($pair, 1) == -2 && EventTrace::$calls == 1 && EventTrace::$waits == 1)
print(attempt($pair, 4294967295) == -1 && EventTrace::$calls == 1 && EventTrace::$waits == 1)
print(attempt($pair, 2) == -1 && EventTrace::$calls == 1 && EventTrace::$waits == 1)
JossOS::freeRaw($pair)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/net/socket_tls.joss>", source)
	if strings.Join(strings.Fields(out), " ") != "true true true true true" || stderr != "" {
		t.Fatalf("Windows TLS stdout=%q stderr=%q", out, stderr)
	}
}
