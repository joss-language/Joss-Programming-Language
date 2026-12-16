package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSocketTransferPolicy(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "socket_transfer.joss"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	externEnd := strings.IndexByte(text, '}')
	if externEnd < 0 {
		t.Fatal("missing socket transfer extern block")
	}
	policy := strings.ReplaceAll(text[externEnd+1:], "__joss_socket_", "probe_socket_")
	source := policy + `
public class TransferTrace {
    public static int $mode = 0
    public static int $step = 0
    public static int $polls = 0
    public static int $reads = 0
    public static int $writes = 0
    public static int $wouldBlock = 11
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
private func probe_socket_poll(int $fds): int {
    TransferTrace::$polls = TransferTrace::$polls + 1
    (TransferTrace::$mode == 6) ? { return 0 }
    (TransferTrace::$mode == 7) ? { return -1 }
    return 1
}
private func probe_socket_recv_once(int $fd, int $buffer, int $size): int {
    TransferTrace::$reads = TransferTrace::$reads + 1
    (TransferTrace::$mode == 3 && TransferTrace::$reads == 1) ? { return -4 }
    (TransferTrace::$mode == 5 && TransferTrace::$reads == 1) ? { return -TransferTrace::$wouldBlock }
    (TransferTrace::$mode == 8) ? { return 0 }
    (TransferTrace::$mode == 1) ? { return 5 }
    return 6
}
private func probe_socket_send_once(int $fd, int $buffer, int $size): int {
    TransferTrace::$writes = TransferTrace::$writes + 1
    (TransferTrace::$mode == 10 && TransferTrace::$writes == 1) ? { return -TransferTrace::$wouldBlock }
    (TransferTrace::$mode == 11) ? { return -9 }
    (TransferTrace::$mode == 4 && TransferTrace::$writes == 1) ? { return -4 }
    (TransferTrace::$mode == 2) ? { return 4 }
    (TransferTrace::$mode == 9) ? { return 3 }
    return 2
}
private func reset(int $mode, int $wouldBlock, int $events, int $fds, int $buffer): void {
    TransferTrace::$mode = $mode
    TransferTrace::$step = 0
    TransferTrace::$polls = 0
    TransferTrace::$reads = 0
    TransferTrace::$writes = 0
    TransferTrace::$wouldBlock = $wouldBlock
    put($fds, 7 + ($events << 32))
    put($fds + 8, 0)
    put($fds + 16, 1616)
    put($fds + 24, 2424)
    put($buffer, 3131)
    put($buffer + 8, 3838)
}
private func intact(int $fds, int $buffer, int $events): bool {
    return word($fds) == (7 + ($events << 32)) && word($fds + 8) == 0 && word($fds + 16) == 1616 && word($fds + 24) == 2424 && word($buffer) == 3131 && word($buffer + 8) == 3838
}

int $fds = JossOS::allocRaw(32)
int $buffer = JossOS::allocRaw(16)

reset(1, 11, 1, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == 5 && TransferTrace::$polls == 1 && TransferTrace::$reads == 1 && TransferTrace::$writes == 0 && intact($fds, $buffer, 1))

reset(2, 11, 4, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == 4 && TransferTrace::$polls == 0 && TransferTrace::$writes == 1 && intact($fds, $buffer, 4))

reset(3, 11, 1, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == 6 && TransferTrace::$polls == 2 && TransferTrace::$reads == 2 && intact($fds, $buffer, 1))

reset(4, 11, 4, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == 2 && TransferTrace::$polls == 0 && TransferTrace::$writes == 2 && intact($fds, $buffer, 4))

reset(5, 11, 1, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == 6 && TransferTrace::$polls == 2 && TransferTrace::$reads == 2 && intact($fds, $buffer, 1))

reset(5, 35, 1, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 35) == 6 && TransferTrace::$polls == 2 && TransferTrace::$reads == 2 && intact($fds, $buffer, 1))

reset(6, 11, 1, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == -125 && TransferTrace::$polls == 1 && intact($fds, $buffer, 1))

reset(7, 11, 1, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == -1 && TransferTrace::$polls == 1 && intact($fds, $buffer, 1))

reset(8, 11, 1, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == 0 && TransferTrace::$polls == 1 && TransferTrace::$reads == 1 && intact($fds, $buffer, 1))

reset(9, 11, 4, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == 3 && TransferTrace::$polls == 0 && TransferTrace::$writes == 1 && intact($fds, $buffer, 4))

reset(10, 35, 4, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 35) == 2 && TransferTrace::$polls == 1 && TransferTrace::$writes == 2 && intact($fds, $buffer, 4))
reset(11, 11, 4, $fds, $buffer)
print(probe_socket_transfer($fds, $buffer, 8, 11) == -1 && TransferTrace::$polls == 0 && TransferTrace::$writes == 1 && intact($fds, $buffer, 4))

JossOS::freeRaw($fds)
JossOS::freeRaw($buffer)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/net/socket_transfer.joss>", source)
	want := strings.Repeat("true ", 12)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(want) || stderr != "" {
		t.Fatalf("socket transfer stdout=%q stderr=%q", out, stderr)
	}
}
