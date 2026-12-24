package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

func TestNativeFutureIOEventUpdate(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "mem", "future_io.joss"))
	if err != nil {
		t.Fatal(err)
	}
	waitUpdate := strings.ReplaceAll(string(body), "__joss_future_io_update", "probe_future_io_update")
	source := waitUpdate + `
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

int $future = JossOS::allocRaw(96)
int $neighbor = JossOS::allocRaw(16)
put($future + 32, 32032)
put($future + 40, 0)
put($future + 48, 48048)
put($future + 64, 64064)
put($future + 72, 72072)
put($future + 80, 80080)
put($neighbor, 1111)
put($neighbor + 8, 2222)

print(probe_future_io_update($future, 1234) == 1)
print(word($future + 72) == 1234)
print(word($future + 32) == 32032 && word($future + 40) == 0 && word($future + 48) == 48048 && word($future + 64) == 64064 && word($future + 80) == 80080 && word($neighbor) == 1111 && word($neighbor + 8) == 2222)

put($future + 40, 1)
put($future + 72, 5678)
print(probe_future_io_update($future, 9999) == 0)
print(word($future + 72) == 5678)
print(word($future + 32) == 32032 && word($future + 48) == 48048 && word($future + 64) == 64064 && word($future + 80) == 80080 && word($neighbor) == 1111 && word($neighbor + 8) == 2222)

print(probe_future_io_update($future, 0) == 1)
print(word($future + 72) == 0 && word($future + 40) == 1)
print(probe_future_io_update($future, 0) == 1 && word($future + 72) == 0)

JossOS::freeRaw($future)
JossOS::freeRaw($neighbor)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/future_io.joss>", source)
	want := strings.Repeat("true ", 9)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(want) || stderr != "" {
		t.Fatalf("future I/O stdout=%q stderr=%q", out, stderr)
	}
}

func TestFutureIOStreamsAndProcessesMatrix(t *testing.T) {
	const source = `
var $stream = FileStream::open("input", "r")
var $reader = async { return $stream->read(4) }
cancel($reader)
try { print(await($reader)) } catch ($err) { print($err) }
$stream->close()
var $child = async { return System::Run("exit 7") }
cancel($child)
try { print(await($child)) } catch ($err) { print($err) }
`
	for _, osName := range []string{"windows", "linux", "darwin", "android"} {
		for _, arch := range []string{"amd64", "arm64"} {
			if osName == "android" && arch != "arm64" {
				continue
			}
			target := backend.Target{OS: osName, Arch: arch}
			t.Run(target.DashString(), func(t *testing.T) {
				prog := lowerTestProgram(t, source, "io_wait", target, true)
				_, listing, err := backend.SelectCodeEmitter(target, false).Compile(prog)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(listing, "__joss_future_join") || strings.Contains(listing, "__joss_future_wait_handle") {
					t.Fatal("a pooled Future cannot own a joinable worker thread")
				}
				checkIOEventOwners(t, listing, target, true)
				for owner, active := range map[string]bool{
					"__joss_file_ring_setup":   osName == "linux" || osName == "android",
					"__joss_file_aio_transfer": osName == "darwin",
					"__joss_process_run_task":  osName != "windows",
					"__joss_posix_io_release":  osName != "windows",
					"__joss_process_wait_task": osName == "windows",
				} {
					count := strings.Count(listing, "fn_"+owner+":")
					if active && count != 1 || !active && count != 0 {
						t.Errorf("unexpected %s definitions=%d, active=%t", owner, count, active)
					}
				}
				for _, fn := range []string{"__joss_worker_query", "__joss_worker_capacity", "__joss_future_cancel", "__joss_future_invalid", "__joss_future_cancelled", "__joss_future_for_cancel", "__joss_future_io_update", "__joss_sched_event_pool", "__joss_future_wait", "__joss_channel_wait_event", "__joss_future_subscribe", "__joss_future_unsubscribe", "__joss_future_notify", "__joss_future_start", "__joss_future_read", "__joss_future_finish", "__joss_future_wait_update", "__joss_sched_submit", "__joss_sched_queue_push", "__joss_sched_queue_pop", "__joss_sched_stack_pool", "__joss_sched_worker_action"} {
					if !strings.Contains(listing, "fn_"+fn+":") {
						t.Fatalf("missing Joss owner %s", fn)
					}
				}
			})
		}
	}
}

// Cancel subscribers while the producer remains blocked. Completion must
// still notify every remaining record, including the original tail.
func TestFutureWaitManySubscribers(t *testing.T) {
	const source = `var $gate = make_chan()
var $target = async { return recv($gate) }
array<mixed> $watchers = []
int $i = 0
while ($i < 16) {
    $watchers[] = async { return await($target) }
    $i++
}
int $tries = 0
while (Memory::gcStats()["parked_threads"] < 17 && $tries < 3000) {
    usleep(1000)
    $tries++
}
guard ($tries < 3000) : { throw "missing subscribers" }
Memory::gcCollect()
$i = 1
int $cancelled = 0
while ($i < 16) {
    cancel($watchers[$i])
    try { await($watchers[$i]) } catch ($e) {
        guard (strval($e) === "ExecutionCancelled: task cancelled") : { throw $e }
        $cancelled++
    }
    $i = $i + 2
}
send($gate, 19)
$i = 0
int $sum = 0
while ($i < 16) {
    $sum = $sum + intval(await($watchers[$i]))
    $i = $i + 2
}
print($cancelled)
print($sum)
print(await($target))
print(Memory::gcStats()["thread_handles"] == 0)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "8 152 19 true")
}
