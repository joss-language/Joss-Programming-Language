package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSocketAcceptPolicy(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "socket_accept.joss"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	externEnd := strings.IndexByte(text, '}')
	if externEnd < 0 {
		t.Fatal("missing socket accept extern block")
	}
	policy := strings.ReplaceAll(text[externEnd+1:], "__joss_socket_", "probe_socket_")
	source := policy + `
public class AcceptTrace {
    public static int $mode = 0
    public static int $mask = 2048
    public static int $wouldBlock = 11
    public static int $listenerFlags = 0
    public static int $clientFlags = 0
    public static int $accepts = 0
    public static int $polls = 0
    public static int $sets = 0
    public static int $closes = 0
    public static int $closed = 0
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
private func probe_socket_nonblock_mask(): int {
    return AcceptTrace::$mask
}
private func probe_socket_fcntl(int $fd, int $cmd, int $flags): int {
    ($cmd == 3) ? {
        return $fd == 7 ? AcceptTrace::$listenerFlags : AcceptTrace::$clientFlags
    }
    ($cmd == 4) ? {
        AcceptTrace::$sets = AcceptTrace::$sets + 1
        (AcceptTrace::$mode == 7 && $fd == 99) ? { return -1 }
        ($fd == 7) ? {
            AcceptTrace::$listenerFlags = $flags
        } : {
            AcceptTrace::$clientFlags = $flags
        }
        return 0
    }
    return -1
}
private func probe_socket_accept_once(int $fd): int {
    AcceptTrace::$accepts = AcceptTrace::$accepts + 1
    (AcceptTrace::$mode == 2 && AcceptTrace::$accepts == 1) ? { return -4 }
    (AcceptTrace::$mode == 8) ? { return -9 }
    (AcceptTrace::$mode >= 3 && AcceptTrace::$mode <= 6 && AcceptTrace::$accepts == 1) ? { return -AcceptTrace::$wouldBlock }
    return 99
}
private func probe_socket_poll(int $fds): int {
    AcceptTrace::$polls = AcceptTrace::$polls + 1
    (AcceptTrace::$mode == 4) ? { return 1 }
    (AcceptTrace::$mode == 5) ? { return 0 }
    (AcceptTrace::$mode == 6) ? { return -1 }
    return 1
}
private func probe_socket_close_fd(int $fd): int {
    AcceptTrace::$closes = AcceptTrace::$closes + 1
    AcceptTrace::$closed = $fd
    return 0
}
private func reset(int $mode, int $mask, int $wouldBlock, int $listenerFlags, int $clientFlags, int $fds): void {
    AcceptTrace::$mode = $mode
    AcceptTrace::$mask = $mask
    AcceptTrace::$wouldBlock = $wouldBlock
    AcceptTrace::$listenerFlags = $listenerFlags
    AcceptTrace::$clientFlags = $clientFlags
    AcceptTrace::$accepts = 0
    AcceptTrace::$polls = 0
    AcceptTrace::$sets = 0
    AcceptTrace::$closes = 0
    AcceptTrace::$closed = 0
    put($fds, 7 + (1 << 32))
    put($fds + 8, 8080)
}
private func intact(int $fds, int $expected): bool {
    return word($fds) == (7 + (1 << 32)) && word($fds + 8) == $expected
}

int $fds = JossOS::allocRaw(16)
put($fds, 7 + (1 << 32))
put($fds + 8, 8080)

reset(1, 2048, 11, 1024 + 16, 2048 + 32, $fds)
print(probe_socket_accept_wait($fds, 11) == 99 && AcceptTrace::$listenerFlags == (1024 + 16) && AcceptTrace::$clientFlags == 32 && AcceptTrace::$closes == 0 && intact($fds, 8080))

reset(1, 4, 35, 4 + 64, 4 + 128, $fds)
print(probe_socket_accept_wait($fds, 35) == 99 && AcceptTrace::$listenerFlags == (4 + 64) && AcceptTrace::$clientFlags == 128 && AcceptTrace::$closes == 0 && intact($fds, 8080))

reset(2, 2048, 11, 16, 2048 + 32, $fds)
print(probe_socket_accept_wait($fds, 11) == 99 && AcceptTrace::$accepts == 2 && AcceptTrace::$polls == 0 && AcceptTrace::$listenerFlags == 16 && AcceptTrace::$clientFlags == 32)

reset(4, 4, 35, 16, 4 + 32, $fds)
print(probe_socket_accept_wait($fds, 35) == 99 && AcceptTrace::$accepts == 2 && AcceptTrace::$polls == 1 && AcceptTrace::$listenerFlags == 16 && AcceptTrace::$clientFlags == 32)

reset(5, 2048, 11, 16, 2048 + 32, $fds)
print(probe_socket_accept_wait($fds, 11) == -2 && AcceptTrace::$accepts == 1 && AcceptTrace::$polls == 1 && AcceptTrace::$listenerFlags == 16 && AcceptTrace::$closes == 0)

reset(6, 2048, 11, 16, 2048 + 32, $fds)
print(probe_socket_accept_wait($fds, 11) == -1 && AcceptTrace::$accepts == 1 && AcceptTrace::$polls == 1 && AcceptTrace::$listenerFlags == 16 && AcceptTrace::$closes == 0)

reset(7, 2048, 11, 16, 2048 + 32, $fds)
print(probe_socket_accept_wait($fds, 11) == -1 && AcceptTrace::$accepts == 1 && AcceptTrace::$polls == 0 && AcceptTrace::$listenerFlags == 16 && AcceptTrace::$closes == 1 && AcceptTrace::$closed == 99)

reset(8, 2048, 11, 16, 2048 + 32, $fds)
print(probe_socket_accept_wait($fds, 11) == -1 && AcceptTrace::$accepts == 1 && AcceptTrace::$polls == 0 && AcceptTrace::$listenerFlags == 16 && AcceptTrace::$closes == 0)

JossOS::freeRaw($fds)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/net/socket_accept.joss>", source)
	want := strings.Repeat("true ", 8)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(want) || stderr != "" {
		t.Fatalf("socket accept stdout=%q stderr=%q", out, stderr)
	}
}
