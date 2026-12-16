package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSocketConnectPolicy(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "socket_connect.joss"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	externEnd := strings.IndexByte(text, '}')
	if externEnd < 0 {
		t.Fatal("missing socket connect extern block")
	}
	policy := strings.ReplaceAll(text[externEnd+1:], "__joss_socket_", "probe_socket_")
	source := policy + `
public class ConnectTrace {
    public static int $mode = 0
    public static int $inProgress = 115
    public static int $soError = 0
    public static int $oldFlags = 64
    public static int $modeCalls = 0
    public static int $connectCalls = 0
    public static int $polls = 0
    public static int $errorCalls = 0
    public static int $flagCalls = 0
    public static int $restoredFlags = 0
    public static int $optlenOK = 0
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
    ConnectTrace::$modeCalls = ConnectTrace::$modeCalls + 1
    return ConnectTrace::$mode == 1 ? -1 : ConnectTrace::$oldFlags
}
private func probe_socket_flags(int $fd, int $cmd, int $flags): int {
    ConnectTrace::$flagCalls = ConnectTrace::$flagCalls + 1
    ConnectTrace::$restoredFlags = $flags
    return ConnectTrace::$mode == 3 ? -1 : 0
}
private func probe_socket_connect_once(int $fd, int $address, int $length): int {
    ConnectTrace::$connectCalls = ConnectTrace::$connectCalls + 1
    (ConnectTrace::$mode == 2) ? { return 0 }
    (ConnectTrace::$mode == 3) ? { return 0 }
    (ConnectTrace::$mode == 5 && ConnectTrace::$connectCalls == 1) ? { return -4 }
    (ConnectTrace::$mode == 4 || ConnectTrace::$mode == 6 || ConnectTrace::$mode == 7 || ConnectTrace::$mode == 8 || ConnectTrace::$mode >= 10) ? { return -ConnectTrace::$inProgress }
    return -9
}
private func probe_socket_poll(int $fds): int {
    ConnectTrace::$polls = ConnectTrace::$polls + 1
    (ConnectTrace::$mode == 6) ? { return 0 }
    (ConnectTrace::$mode == 11) ? { return -1 }
    return 1
}
private func probe_socket_error(int $fd, int $optval, int $optlen): int {
    ConnectTrace::$errorCalls = ConnectTrace::$errorCalls + 1
    ConnectTrace::$optlenOK = $optlen == $optval + 4 ? 1 : 0
    (ConnectTrace::$mode == 8) ? { return -1 }
    (ConnectTrace::$mode == 12) ? { put($optval, 2 << 32) return 0 }
    (ConnectTrace::$mode == 13) ? { return 0 }
    put($optval, ConnectTrace::$soError + (4 << 32))
    return 0
}
private func reset(int $mode, int $inProgress, int $soError, int $fds): void {
    ConnectTrace::$mode = $mode
    ConnectTrace::$inProgress = $inProgress
    ConnectTrace::$soError = $soError
    ConnectTrace::$oldFlags = 64
    ConnectTrace::$modeCalls = 0
    ConnectTrace::$connectCalls = 0
    ConnectTrace::$polls = 0
    ConnectTrace::$errorCalls = 0
    ConnectTrace::$flagCalls = 0
    ConnectTrace::$restoredFlags = 0
    ConnectTrace::$optlenOK = 0
    put($fds, 7 + (4 << 32))
    put($fds + 8, 8080)
    put($fds + 16, 1616)
}
private func intact(int $fds): bool {
    return word($fds + 8) == 8080 && word($fds + 16) == 1616
}

int $fds = JossOS::allocRaw(24)
int $address = 1234
int $length = 16

reset(1, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == -1 && ConnectTrace::$modeCalls == 1 && ConnectTrace::$connectCalls == 0 && ConnectTrace::$flagCalls == 0 && intact($fds))

reset(2, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == 0 && ConnectTrace::$modeCalls == 1 && ConnectTrace::$connectCalls == 1 && ConnectTrace::$flagCalls == 1 && ConnectTrace::$restoredFlags == 64 && intact($fds))

reset(3, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == -1 && ConnectTrace::$modeCalls == 1 && ConnectTrace::$connectCalls == 1 && ConnectTrace::$flagCalls == 1 && ConnectTrace::$restoredFlags == 64 && intact($fds))

reset(5, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == 0 && ConnectTrace::$connectCalls == 1 && ConnectTrace::$polls == 1 && ConnectTrace::$errorCalls == 1 && ConnectTrace::$flagCalls == 1 && ConnectTrace::$restoredFlags == 64 && intact($fds))

reset(4, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == 0 && ConnectTrace::$connectCalls == 1 && ConnectTrace::$polls == 1 && ConnectTrace::$errorCalls == 1 && ConnectTrace::$optlenOK == 1 && ConnectTrace::$flagCalls == 1 && ConnectTrace::$restoredFlags == 64 && intact($fds) && word($fds) == (4 << 32))

reset(10, 36, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 36) == 0 && ConnectTrace::$polls == 1 && ConnectTrace::$errorCalls == 1 && ConnectTrace::$optlenOK == 1 && ConnectTrace::$flagCalls == 1 && ConnectTrace::$restoredFlags == 64 && word($fds) == (4 << 32))

reset(6, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == -2 && ConnectTrace::$polls == 1 && ConnectTrace::$errorCalls == 0 && ConnectTrace::$flagCalls == 1 && ConnectTrace::$restoredFlags == 64 && intact($fds))

reset(7, 115, 111, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == -1 && ConnectTrace::$polls == 1 && ConnectTrace::$errorCalls == 1 && ConnectTrace::$optlenOK == 1 && ConnectTrace::$flagCalls == 1 && ConnectTrace::$restoredFlags == 64 && word($fds) == (111 + (4 << 32)) && intact($fds))

reset(8, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == -1 && ConnectTrace::$polls == 1 && ConnectTrace::$errorCalls == 1 && ConnectTrace::$optlenOK == 1 && ConnectTrace::$flagCalls == 1 && ConnectTrace::$restoredFlags == 64 && intact($fds))

reset(2, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, 0, 115) == -1 && ConnectTrace::$modeCalls == 0 && ConnectTrace::$connectCalls == 0 && ConnectTrace::$polls == 0 && intact($fds))

reset(11, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == -1 && ConnectTrace::$polls == 1 && ConnectTrace::$errorCalls == 0 && ConnectTrace::$restoredFlags == 64 && intact($fds))
reset(12, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == -1 && ConnectTrace::$errorCalls == 1 && ConnectTrace::$restoredFlags == 64 && intact($fds))
reset(13, 115, 0, $fds)
print(probe_socket_connect_wait($fds, $address, $length, 115) == -1 && ConnectTrace::$errorCalls == 1 && ConnectTrace::$restoredFlags == 64 && intact($fds))

JossOS::freeRaw($fds)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/net/socket_connect.joss>", source)
	want := strings.Repeat("true ", 13)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(want) || stderr != "" {
		t.Fatalf("socket connect stdout=%q stderr=%q", out, stderr)
	}
}
