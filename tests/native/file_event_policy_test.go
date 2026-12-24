package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Run the installed Joss implementation against deterministic event queues.
// Only external operations change. A host can exercise all three OS policies.
func filePolicyProbe(t *testing.T, file, entry string, names ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "sys", file+".joss"))
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	index := strings.Index(source, "private func "+entry+"(")
	if index < 0 {
		t.Fatalf("missing Joss owner %s", entry)
	}
	return strings.NewReplacer(names...).Replace(source[index:])
}

func checkFilePolicyProbe(t *testing.T, source string, total int) {
	t.Helper()
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/sys/file_policy_probe.joss>", source)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(strings.Repeat("true ", total)) || stderr != "" {
		t.Fatalf("file policy stdout=%q stderr=%q", out, stderr)
	}
}

func TestNativeProcessEventPriority(t *testing.T) {
	const shared = `
public class EventTrace {
    public static int $token = 0
    public static int $closed = 0
    public static int $polls = 0
    public static int $mode = 0
}
private func probeEvent(): int {
    return 8
}
private func probeRegister(int $token): int {
    ($token != 0 && EventTrace::$mode == 3) ? { return 0 }
    EventTrace::$token = $token
    return 1
}
private func probeClose(int $fd): int {
    guard (EventTrace::$token == 0) : { throw "event closed while published" }
    EventTrace::$closed = EventTrace::$closed * 10 + $fd
    return 0
}
`
	const linux = `
private func probeOpen(int $call, int $pid, int $flags): int {
    guard ($call == 434 && $pid == 7 && $flags == 0) : { throw "pidfd_open" }
    return 2
}
private func probePoll(int $records): int {
    guard (EventTrace::$token == 9 && __joss_mem_read_word($records) == 4294967298 && __joss_mem_read_word($records + 8) == 4294967304) : { throw "pollfd layout" }
    EventTrace::$polls = EventTrace::$polls + 1
    (EventTrace::$polls == 1) ? { return -4 }
    (EventTrace::$mode == 2) ? { return -5 }
    __joss_mem_write_word($records + 8, 281474976710656)
    (EventTrace::$mode == 1) ? {
        __joss_mem_write_word($records, 281474976710656)
        return 2
    }
    return 1
}
`
	const darwin = `
public class KqueueTrace {
    public static int $signals = 0
    public static int $subscriptions = 0
}
private func probeSubscribe(int $queue, int $records, int $count): int {
    ($count == 1) ? {
        guard ($queue == 8 && __joss_mem_read_word($records) == 0 && __joss_mem_read_word($records + 8) == 72057594037993462 && __joss_mem_read_word($records + 16) == 0 && __joss_mem_read_word($records + 24) == 0) : { throw "EVFILT_USER trigger" }
        KqueueTrace::$signals = KqueueTrace::$signals + 1
        return KqueueTrace::$signals == 1 ? -4 : 0
    }
    guard ($count == 2) : { throw "kevent count" }
    KqueueTrace::$subscriptions = KqueueTrace::$subscriptions + 1
    (KqueueTrace::$subscriptions == 1) ? { return -4 }
    guard ($queue == 8 && __joss_mem_read_word($records) == 7 && __joss_mem_read_word($records + 8) == -9223372036854644741 && __joss_mem_read_word($records + 40) == 131062) : { throw "kevent layout" }
    return 0
}
private func probePoll(int $queue, int $records): int {
    guard ($queue == 8 && EventTrace::$token == -9) : { throw "kqueue token" }
    EventTrace::$polls = EventTrace::$polls + 1
    (EventTrace::$polls == 1) ? { return -4 }
    (EventTrace::$mode == 2) ? { return -5 }
    __joss_mem_write_word($records + 8, 65526)
    return EventTrace::$mode == 1 ? 2 : 1
}
`
	const windows = `
private func probePoll(int $records): int {
    guard (EventTrace::$token == 9 && __joss_mem_read_word($records) == 7 && __joss_mem_read_word($records + 8) == 8) : { throw "Win64 handle order" }
    EventTrace::$polls = EventTrace::$polls + 1
    (EventTrace::$mode == 2) ? { return 4294967295 }
    return EventTrace::$mode == 1 ? 0 : 1
}
`
	const run = `
int $records = JossOS::allocRaw(64)
print(probeEvents(7, $records) == 1 && EventTrace::$closed == CLOSES && EventTrace::$polls == POLLS)
EventTrace::$closed = 0
EventTrace::$mode = 1
print(probeEvents(7, $records) == 0 && EventTrace::$closed == CLOSES)
EventTrace::$closed = 0
EventTrace::$mode = 2
print(probeEvents(7, $records) == ERRORRESULT && EventTrace::$closed == CLOSES)
EventTrace::$closed = 0
EventTrace::$mode = 3
int $before = EventTrace::$polls
print(probeEvents(7, $records) == 1 && EventTrace::$polls == $before && EventTrace::$closed == CLOSES)
JossOS::freeRaw($records)
`
	for _, tc := range []struct{ osName, operations, closes, polls, failed string }{
		{"linux", linux, "82", "2", "0"}, {"darwin", darwin, "8", "2", "0"}, {"windows", windows, "8", "1", "4294967295"},
	} {
		t.Run(tc.osName, func(t *testing.T) {
			body := filePolicyProbe(t, "process_events."+tc.osName, "__joss_process_events",
				"__joss_process_events", "probeEvents", "__joss_process_signal", "probeSignal", "__joss_syscall", "probeOpen", "joss_process_eventfd", "probeEvent",
				"joss_process_register", "probeRegister", "joss_process_poll", "probePoll", "joss_process_close", "probeClose", "joss_process_subscribe", "probeSubscribe")
			source := shared + tc.operations + body + strings.NewReplacer("CLOSES", tc.closes, "POLLS", tc.polls, "ERRORRESULT", tc.failed).Replace(run)
			count := 4
			if tc.osName == "darwin" {
				source += `
int $trigger = JossOS::allocRaw(32)
print(probeSignal(-9, $trigger) == 0 && KqueueTrace::$signals == 2 && KqueueTrace::$subscriptions == 5)
JossOS::freeRaw($trigger)
`
				count++
			}
			checkFilePolicyProbe(t, source, count)
		})
	}
}

func TestNativeDarwinFileAIOOwnership(t *testing.T) {
	body := filePolicyProbe(t, "file_aio.darwin", "__joss_file_aio_wait", "__joss_file_aio_wait", "probeTransfer", "__joss_syscall", "probeCall", "joss_file_aio_suspend", "probeSuspend", "joss_file_aio_result", "probeResult", "joss_stream_register", "probeRegister")
	source := body + `
public class AIOTrace {
    public static int $block = 0
    public static int $base = 0
    public static int $mode = 0
    public static int $suspends = 0
    public static int $results = 0
    public static int $cancel = 0
    public static int $token = 0
}
private func probeCall(int $number, int $first, int $second = 0): int {
    int $call = $number - AIOTrace::$base
    ($call == 316) ? {
        guard ($first == 7 && $second == AIOTrace::$block) : { throw "aio_cancel" }
        AIOTrace::$cancel = AIOTrace::$cancel + 1
        return 0
    }
    guard ($first == AIOTrace::$block) : { throw "aiocb address" }
    ($call == 317) ? {
        (AIOTrace::$suspends == 1) ? { return 36 }
        return AIOTrace::$mode == 1 ? 89 : 0
    }
    guard (($call == 318 && AIOTrace::$mode == 0) || ($call == 319 && AIOTrace::$mode != 0)) : { throw "aio_read/write" }
    guard (__joss_mem_read_word($first + 32) == 0 && __joss_mem_read_word($first + 72) == 0) : { throw "aiocb not cleared" }
    return AIOTrace::$mode == 2 ? 22 : 0
}
private func probeRegister(int $token): int {
    ($token != 0) ? {
        guard ($token == AIOTrace::$block + 4611686018427387904) : { throw "aiocb tag" }
        (AIOTrace::$mode == 1) ? { return 0 }
    }
    AIOTrace::$token = $token
    return 1
}
private func probeSuspend(int $list): int {
    guard (__joss_mem_read_word($list) == AIOTrace::$block) : { throw "invalid suspend list" }
    AIOTrace::$suspends = AIOTrace::$suspends + 1
    return 0
}
private func probeResult(int $block): int {
    guard ($block == AIOTrace::$block) : { throw "aio_return" }
    AIOTrace::$results = AIOTrace::$results + 1
    return 3
}
int $block = JossOS::allocRaw(88)
AIOTrace::$block = $block
__joss_mem_write_word($block, 7)
__joss_mem_write_word($block + 32, 1)
__joss_mem_write_word($block + 72, 1)
print(probeTransfer($block, false, 0) == 3 && AIOTrace::$suspends == 2 && AIOTrace::$results == 1 && AIOTrace::$token == 0)
AIOTrace::$mode = 1
AIOTrace::$base = 33554432
print(probeTransfer($block, true, 33554432) == -995 && AIOTrace::$cancel == 1 && AIOTrace::$results == 2 && AIOTrace::$token == 0)
AIOTrace::$mode = 2
print(probeTransfer($block, true, 33554432) == -2147483650 && AIOTrace::$suspends == 3 && AIOTrace::$results == 2)
JossOS::freeRaw($block)
`
	checkFilePolicyProbe(t, source, 3)
}

func TestNativeOverlappedFileCompletion(t *testing.T) {
	// A Joss test double cannot expose the raw pointer of a Win32 extern.
	// Name its address inside the unsafe block and check the actual record slot.
	body := filePolicyProbe(t, "file_overlapped.windows", "__joss_file_overlapped_begin",
		"__joss_file_overlapped_begin", "probeBegin", "__joss_file_overlapped_complete", "probeComplete",
		"__joss_win_CreateEventA", "probeEvent", "__joss_win_SetFilePointerEx", "probeCursor",
		"explicit * int $cursor = $record + 48", "int $address = $record + 48\n        explicit * int $cursor = $address",
		", $cursor, ", ", $address, ",
		"__joss_win_CancelIoEx", "probeCancel", "__joss_stream_overlapped_wait", "probeWait",
		"joss_stream_register", "probeRegister", "CloseHandle", "probeClose")
	source := body + `
public class OverlappedTrace {
    public static int $record = 0
    public static int $cursor = 0
    public static int $registration = 1
    public static int $token = 0
    public static int $closed = 0
    public static int $cancel = 0
    public static int $wait = 0
}
private func probeEvent(int $a, int $manual, int $initial, int $name): int {
    return 8
}
private func probeCursor(int $handle, int $offset, int $output, int $method): int {
    guard ($handle == 7 && $output == OverlappedTrace::$record + 48) : { throw "invalid handle or cursor" }
    ($method == 1) ? {
        __joss_mem_write_word($output, 13)
    } : {
        OverlappedTrace::$cursor = $method == 2 ? -1 : $offset
    }
    return 1
}
private func probeCancel(int $handle, int $overlapped): int {
    guard ($handle == 7 && $overlapped == OverlappedTrace::$record + 8) : { throw "CancelIoEx" }
    OverlappedTrace::$cancel = OverlappedTrace::$cancel + 1
    return 1
}
private func probeRegister(int $token): int {
    (OverlappedTrace::$registration == 1) ? { OverlappedTrace::$token = $token }
    return OverlappedTrace::$registration
}
private func probeWait(int $record): int {
    guard ($record == OverlappedTrace::$record && __joss_mem_read_word($record + 32) == 8) : { throw "event lost before wait" }
    OverlappedTrace::$wait = OverlappedTrace::$wait + 1
    return OverlappedTrace::$cancel == 0 ? 3 : -995
}
private func probeClose(int $event): int {
    guard ($event == 8 && OverlappedTrace::$token == 0) : { throw "event ownership" }
    OverlappedTrace::$closed = OverlappedTrace::$closed + 1
    return 1
}
int $record = JossOS::allocRaw(64)
OverlappedTrace::$record = $record
__joss_mem_write_word($record, 7)
__joss_mem_write_word($record + 40, 2)
print(probeBegin($record, false) == 0 && __joss_mem_read_word($record + 24) == 13)
print(probeComplete($record, 997, false) == 3 && OverlappedTrace::$cursor == 16 && OverlappedTrace::$closed == 1)
__joss_mem_write_word($record + 40, 3)
OverlappedTrace::$registration = 2
print(probeBegin($record, true) == 0 && __joss_mem_read_word($record + 24) == -1)
print(probeComplete($record, 0, true) == 3 && OverlappedTrace::$cursor == -1 && OverlappedTrace::$closed == 2)
__joss_mem_write_word($record + 40, 1)
OverlappedTrace::$registration = 0
print(probeBegin($record, false) == 0 && __joss_mem_read_word($record + 24) == 0)
print(probeComplete($record, 997, false) == -995 && OverlappedTrace::$cancel == 1 && OverlappedTrace::$wait == 3 && OverlappedTrace::$closed == 3)
print(probeBegin($record, false) == 0 && probeComplete($record, 5, false) == -1 && OverlappedTrace::$wait == 3 && OverlappedTrace::$closed == 4)
JossOS::freeRaw($record)
`
	checkFilePolicyProbe(t, source, 7)
}
