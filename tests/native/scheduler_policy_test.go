package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func schedulerPolicySource(t *testing.T, module string, extern bool) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "std", module+".joss"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if extern {
		_, tail, found := strings.Cut(body, "}")
		if !found {
			t.Fatalf("missing extern in %s", module)
		}
		body = tail
	}
	return body
}

// Simulate transient failures and a mask wider than the first mapping.
// The release trace checks every exit after a successful mapping.
func TestWorkerCapacitySamples(t *testing.T) {
	body := schedulerPolicySource(t, "system/worker_capacity", true) + "\n" + schedulerPolicySource(t, "sys/worker_capacity.linux", false)
	source := strings.NewReplacer(
		"__joss_worker_capacity", "probeCapacity", "__joss_affinity_bits", "probeBits",
		"__joss_worker_query", "probeQuery", "__joss_worker_affinity", "probeAffinity",
		"__joss_os_alloc_pages", "probeMap", "__joss_os_free_pages", "probeUnmap",
		"joss_worker_capacity_publish", "probePublish",
	).Replace(body) + `
private func probeMap(int $bytes): int {
    guard ($bytes != 64) : { return 0 }
    return JossOS::allocRaw($bytes)
}
private func probeUnmap(int $mask, int $bytes): void {
    echo $bytes
    JossOS::freeRaw($mask)
}
private func probeAffinity(int $mask, int $bytes): int {
    ($bytes == 8) ? { return -22 }
    ($bytes == 24) ? { return 7 }
    ($bytes == 32) ? { return 40 }
    ($bytes == 40) ? { return -1 }
    ($bytes == 48) ? { return 0 }
    unsafe {
        explicit * int $low = $mask
        explicit * int $high = $mask + 8
        (*$low) = -9223372036854775807 - 1
        (*$high) = 5
    }
    return 16
}
private func probePublish(int $count): int {
    guard ($count == 3) : { throw "bad sample" }
    echo "publish"
    return 17
}
echo probeBits(0)
echo probeBits(-1)
echo probeBits(9223372036854775807)
echo probeBits(-9223372036854775807)
echo probeCapacity(0)
echo probeCapacity(2147483648)
echo probeCapacity(64)
echo probeCapacity(24)
echo probeCapacity(32)
echo probeCapacity(40)
echo probeCapacity(48)
echo probeCapacity(8)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/scheduler_queue.joss>", source)
	const want = "0\n64\n63\n2\n1\n1\n1\n24\n1\n32\n1\n40\n1\n48\n1\n8\n16\npublish\n17\n"
	if out != want || stderr != "" {
		t.Fatalf("sample stdout=%q stderr=%q", out, stderr)
	}
}

// Exercise the real launch body with a controlled allocator and queue.
// Rollback must run exactly once for a failed reservation or enqueue.
// A failed launch must not retain the closure or publish the request.
func TestFutureLaunchRollback(t *testing.T) {
	body := schedulerPolicySource(t, "mem/future_start", true)
	source := strings.NewReplacer(
		"__joss_future_start", "probeStart", "__joss_future_cancelled", "probeCancelled",
		"__joss_gc_alloc", "probeAlloc", "joss_future_reserve()", "probeReserve($closure)",
		"joss_future_rollback", "probeRollback", "__joss_sched_spawn", "probeSpawn",
		"__joss_request_publish", "probePublish",
	).Replace(body) + `
private func probeAlloc(int $base): int {
    guard ($base != 0) : { return 0 }
    unsafe {
        explicit * int $flags = $base
        (*$flags) = 2
    }
    return $base + 8
}
private func probeReserve(int $closure): int {
    echo "reserve"
    return $closure == 11 ? 0 : 1
}
private func probeRollback(): void { echo "rollback" }
private func probeSpawn(int $target): int {
    echo "spawn"
    int $launched = 0
    unsafe {
        explicit * int $flags = $target - 8
        explicit * int $entry = $target
        guard (*$flags == 6) : { throw "lost flags" }
        $launched = *$entry == 12 ? 0 : 1
    }
    return $launched
}
private func probePublish(int $request): void { echo $request }
int $page = JossOS::allocRaw(32)
try { probeStart(10, 1, 0) } catch ($error) { echo strval($error) }
try { probeStart(11, 2, $page) } catch ($error) { echo strval($error) }
unsafe {
    explicit * int $first = $page + 8
    echo (*$first == 0)
}
try { probeStart(12, 3, $page) } catch ($error) { echo strval($error) }
unsafe {
    explicit * int $second = $page + 8
    echo (*$second == 0)
}
echo (probeStart(13, 4, $page) == $page + 8)
unsafe {
    explicit * int $last = $page + 8
    echo (*$last == 13)
}
JossOS::freeRaw($page)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/scheduler_queue.joss>", source)
	const fail = "NativeTaskStartError: unable to start a native task\n"
	const want = fail + "reserve\nrollback\n" + fail + "true\nreserve\nspawn\nrollback\n" + fail + "true\nreserve\nspawn\n4\ntrue\ntrue\n"
	if out != want || stderr != "" {
		t.Fatalf("launch stdout=%q stderr=%q", out, stderr)
	}
}

// Exercise publication and idle accounting with deterministic launches.
func TestSchedulerSubmissionProtocol(t *testing.T) {
	source := strings.NewReplacer(
		"__joss_sched_submit", "probeSubmit",
		"joss_sched_event_lock()", "probeLock($queue,1)",
		"joss_sched_event_unlock()", "probeLock($queue,0)",
		"__joss_sched_start_worker()", "probeStart($queue)",
		"__joss_sched_wake_one()", "probeWake($queue)",
	).Replace(schedulerPolicySource(t, "mem/scheduler_submit", true)) + `
private func probeLock(int $q, int $state): void {
    guard (__joss_mem_read_word($q + 32) != $state) : { throw "unbalanced lock" }
    __joss_mem_write_word($q + 32, $state)
}
private func probeStart(int $q): int {
    guard (__joss_mem_read_word($q + 32) == 1) : { throw "unlocked launch" }
    echo "start"
    return __joss_mem_read_word($q + 40)
}
private func probeWake(int $q): void {
    guard (__joss_mem_read_word($q + 32) == 0) : { throw "locked wake" }
    echo "wake"
}
int $q = JossOS::allocRaw(320)
int $a = $q + 48
int $b = $a + 64
int $c = $b + 64
int $d = $c + 64
int $i = 0
while ($i < 48) {
    __joss_mem_write_word($q + $i, 0)
    $i = $i + 8
}
__joss_mem_write_word($a, 77)
__joss_mem_write_word($a + 40, 4)
echo probeSubmit($q, $a, 2, 1)
echo (__joss_mem_read_word($q) == 0 && __joss_mem_read_word($q + 8) == 0 && __joss_mem_read_word($q + 16) == 0)
__joss_mem_write_word($q + 40, 1)
echo probeSubmit($q, $a, 2, 1)
echo (__joss_mem_read_word($q) == $a && __joss_mem_read_word($a) == 0 && __joss_mem_read_word($a + 40) == 0)
__joss_mem_write_word($q + 40, 0)
echo probeSubmit($q, $b, 2, 1)
echo (__joss_mem_read_word($a) == $b && __joss_mem_read_word($q + 16) == 1)
__joss_mem_write_word($q + 24, 1)
echo probeSubmit($q, $c, 2, 1)
echo (__joss_mem_read_word($b) == $c && __joss_mem_read_word($q + 24) == 0)
__joss_mem_write_word($q + 24, 1)
echo probeSubmit($q, $d, 2, 0)
echo (__joss_mem_read_word($c) == $d && __joss_mem_read_word($q + 24) == 1)
echo (__joss_mem_read_word($q + 8) == $d && __joss_mem_read_word($q + 32) == 0)
JossOS::freeRaw($q)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/scheduler_submit.joss>", source)
	const want = "start\n0\ntrue\nstart\n1\ntrue\nstart\n1\ntrue\nwake\n1\ntrue\nwake\n1\ntrue\ntrue\n"
	if out != want || stderr != "" {
		t.Fatalf("submit stdout=%q stderr=%q", out, stderr)
	}
}
