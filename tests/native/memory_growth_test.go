package native_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

// A 2^60-byte request is valid integer arithmetic but cannot fit the address
// space of any supported target. Exercise the actual OS allocation error path.
const memoryGrowthProbe = `
public func main(): int {
    int $objects = joss_memory_gc_stat_raw(0)
    int $live = joss_memory_gc_stat_raw(1)
    int $reserved = joss_memory_gc_stat_raw(7)
    unsafe {
        guard (__joss_gc_alloc(1152921504606846976) == 0) : { return 35 }
    }
    guard (joss_memory_gc_stat_raw(0) == $objects && joss_memory_gc_stat_raw(1) == $live && joss_memory_gc_stat_raw(7) == $reserved) : { return 36 }
    guard (__joss_mem_growth_capacity(8, 31, 31) == 31) : { return 1 }
    guard (__joss_mem_growth_capacity(8, 32, 31) == 0) : { return 2 }
    guard (__joss_mem_growth_capacity(4611686018427387904, 9223372036854775791, 9223372036854775791) == 9223372036854775791) : { return 3 }

    var $owner = new JossBuffer(16)
    defer { $owner->free() }
    guard (!$owner->ensure(-1) && !$owner->ensure(9223372036854775807)) : { return 4 }
    guard (!$owner->ensure(1152921504606846976) && $owner->cap() == 16) : { return 5 }
    guard ($owner->ensure(100) && $owner->cap() == 128) : { return 6 }
    $owner->free()
    $owner->free()
    guard ($owner->cap() == 0 && $owner->len() == 0 && !$owner->ensure(1)) : { return 7 }

    guard (__joss_buffer_create(-1) == 0 && __joss_buffer_create(9223372036854775807) == 0) : { return 8 }
    guard (__joss_buffer_create(1152921504606846976) == 0) : { return 9 }
    int $buf = __joss_buffer_create(16)
    guard ($buf != 0) : { return 10 }
    int $data = __joss_mem_read_word($buf)
    __joss_mem_write_word($data, 42)
    __joss_mem_write_word($buf + 8, 17)
    guard (__joss_buffer_grow($buf, 32) == 0) : { return 11 }
    __joss_mem_write_word($buf + 8, 8)
    guard (__joss_buffer_grow($buf, 1152921504606846976) == 0) : { return 12 }
    guard (__joss_mem_read_word($buf) == $data && __joss_mem_read_word($buf + 16) == 16) : { return 13 }
    guard (__joss_buffer_grow($buf, 129) == 1 && __joss_mem_read_word($buf + 16) == 256) : { return 14 }
    guard (__joss_mem_read_word($buf + 8) == 8 && __joss_mem_read_word(__joss_mem_read_word($buf)) == 42) : { return 15 }
    __joss_buffer_destroy($buf)

    guard (__joss_arr_new(-1) == 0 && __joss_arr_new(1152921504606846974) == 0) : { return 16 }
    guard (__joss_arr_new(144115188075855872) == 0) : { return 17 }
    int $arr = __joss_arr_new(8)
    guard ($arr != 0) : { return 18 }
    __joss_arr_push_i64($arr, 44)
    int $items = __joss_mem_read_word($arr + 24)
    guard (!__joss_arr_reserve($arr, 1152921504606846974) && !__joss_arr_reserve($arr, 144115188075855872)) : { return 19 }
    guard (__joss_mem_read_word($arr + 24) == $items && __joss_mem_read_word($arr + 16) == 8 && __joss_arr_len($arr) == 1) : { return 20 }
    __joss_arr_set_i64($arr, 37, 76)
    guard (__joss_arr_len($arr) == 38 && __joss_arr_get_i64($arr, 0) == 44 && __joss_arr_get_i64($arr, 36) == 0) : { return 21 }
    guard (__joss_arr_pop($arr) == 76) : { return 22 }
    __joss_arr_set_i64($arr, 40, 23)
    guard (__joss_arr_get_i64($arr, 37) == 0 && __joss_arr_get_i64($arr, 40) == 23) : { return 23 }
    __joss_arr_destroy($arr)

    var $vec = new JossRawVec(8)
    defer { $vec->free() }
    $vec->push(12)
    guard (!$vec->reserve(-1) && !$vec->reserve(144115188075855872)) : { return 24 }
    guard ($vec->cap == 8 && $vec->len == 1 && $vec->get(0) == 12) : { return 25 }
    guard ($vec->reserve(45) && $vec->cap == 64 && $vec->get(0) == 12) : { return 26 }
    $vec->free()
    $vec->free()
    guard (!$vec->reserve(8) && $vec->len == 0) : { return 27 }

    var $arena = new JossRawArena(48)
    defer { $arena->free() }
    guard ($arena->alloc(-1) == 0 && $arena->alloc(9223372036854775807) == 0) : { return 28 }
    int $first = $arena->alloc(17)
    guard ($first != 0 && $arena->alloc(17) == 0 && $arena->alloc(0) == $first + 32) : { return 29 }
    guard ($arena->alloc(1) == 0) : { return 30 }
    $arena->reset()
    guard ($arena->alloc(48) == $first) : { return 31 }
    $arena->free()
    $arena->free()
    guard ($arena->alloc(1) == 0) : { return 32 }
    int $failed = __joss_arr_new(8)
    __joss_arr_push_i64($failed, 123)
    try {
        __joss_arr_set_i64($failed, 144115188075855871, 99)
        return 33
    } catch ($err) {
        guard (__joss_arr_len($failed) == 1 && __joss_arr_get_i64($failed, 0) == 123) : { return 34 }
    }
    __joss_arr_destroy($failed)
    return 0
}`

func TestNativeCheckedMemoryGrowth(t *testing.T) {
	target := backend.HostTarget()
	program := lowerTestProgram(t, memoryGrowthProbe, "<std/mem/growth_probe.joss>", target, true)
	assertNativeProbeSuccess(t, program)
}

func managedHeapProbeSource(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "mem", "managed_heap.joss"))
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if !strings.Contains(body, "__joss_os_alloc_pages(") || !strings.Contains(body, "__joss_os_free_pages(") {
		t.Fatal("missing physical page allocation or release in managed heap")
	}
	return strings.NewReplacer(
		"__joss_managed_arena_sync", "probeSync",
		"__joss_managed_arena_switch", "probeSwitch",
		"__joss_managed_arena_used", "probeUsed",
		"__joss_managed_arena_begin", "probeBegin",
		"__joss_managed_arena_pause", "probePause",
		"__joss_managed_arena_resume", "probeResume",
		"__joss_managed_arena_scope_begin", "probeScopeBegin",
		"__joss_managed_arena_detach", "probeDetach",
		"__joss_managed_arena_finish", "probeFinish",
		"__joss_managed_arena_scope_end", "probeScopeEnd",
		"__joss_managed_arena_scope_destroy", "probeScopeDestroy",
		"__joss_managed_arena_reset", "probeReset",
		"__joss_os_free_pages", "probeFree",
		"__joss_managed_heap_link", "probeLink",
		"__joss_managed_heap_sweep", "probeSweep",
		"__joss_managed_heap_release", "probeReleaseHeap",
		"__joss_managed_request_take", "probeTake",
		"__joss_managed_heap_promote", "probePromote",
		"__joss_managed_heap_allocate", "probeHeap",
		"__joss_managed_arena_allocate", "probeArena",
		"__joss_os_alloc_pages", "failMapping",
	).Replace(body) + `
private func failMapping(int $bytes): int { return 0 }
// Record release size and count in the reserved prefix of a simulated page.
private func probeFree(int $base, int $bytes): int {
    __joss_mem_write_word($base, $bytes)
    __joss_mem_write_word($base + 8, __joss_mem_read_word($base + 8) + 1)
    // Match NativePageABI: zero means the mapping was released.
    return 0
}
`
}

func TestNativeHeapReleaseIncludesRecycledSlabs(t *testing.T) {
	source := managedHeapProbeSource(t) + `
public func main(): int {
    int $state = __joss_raw_allocate(88, 1)
    int $first = __joss_raw_allocate(262144, 1)
    int $second = __joss_raw_allocate(262144, 1)
    int $large = __joss_raw_allocate(8192, 1)
    guard ($state != 0 && $first != 0 && $second != 0 && $large != 0) : { return 1 }
    __joss_mem_write_word($state, $large)
    __joss_mem_write_word($large + 8, 8168)
    __joss_mem_write_word($large + 16, 10)
    __joss_mem_write_word($state + 64, $first)
    __joss_mem_write_word($state + 80, $second + 262136)
    __joss_mem_write_word($second + 262136, $first + 262136)
    guard (probeReleaseHeap($state) == 1 && probeReleaseHeap($state) == 1) : { return 2 }
    guard (__joss_mem_read_word($large) == 8192 && __joss_mem_read_word($large + 8) == 8169) : { return 3 }
    guard (__joss_mem_read_word($first) == 262144 && __joss_mem_read_word($first + 8) == 1) : { return 4 }
    guard (__joss_mem_read_word($second) == 262144 && __joss_mem_read_word($second + 8) == 1) : { return 5 }
    guard (__joss_mem_read_word($state + 64) == 0 && __joss_mem_read_word($state + 80) == 0) : { return 6 }
    __joss_raw_release($large)
    __joss_raw_release($second)
    __joss_raw_release($first)
    __joss_raw_release($state)
    return 0
}`
	assertNativeProbeSuccess(t, lowerTestProgram(t, source, "<std/mem/release_probe.joss>", backend.HostTarget(), true))
}

func TestNativeRequestArenaSwitch(t *testing.T) {
	source := managedHeapProbeSource(t) + `
public func main(): int {
    int $request = __joss_raw_allocate(512, 1)
    guard ($request != 0) : { return 1 }
    int $active = $request + 40
    int $bounds = $request + 48
    int $state = $request + 64
    int $scope = $request + 80
    int $chunk = $request + 128
    __joss_mem_write_word($request + 8, $chunk)
    __joss_mem_write_word($request + 16, 48)
    __joss_mem_write_word($chunk + 8, $chunk + 256)
    __joss_mem_write_word($chunk + 16, $chunk + 32)
    guard (probeBegin($request, $active, $bounds, $state) == 1 && __joss_mem_read_word($state) == 1) : { return 2 }
    guard (__joss_mem_read_word($bounds) == $chunk + 32 && __joss_mem_read_word($bounds + 8) == $chunk + 256) : { return 3 }
    __joss_mem_write_word($state, 2)
    __joss_mem_write_word($bounds, $chunk + 96)
    guard (probeUsed($request, $active, $bounds) == 112 && __joss_mem_read_word($chunk + 16) == $chunk + 96) : { return 4 }
    __joss_mem_write_word($bounds, $chunk + 104)
    int $previous = probePause($request, $active, $bounds)
    guard ($previous == 1 && probePause($request, $active, $bounds) == 0) : { return 5 }
    probeResume($request, $active, $bounds, 0)
    guard (__joss_mem_read_word($active) == 0 && __joss_mem_read_word($bounds) == 0 && __joss_mem_read_word($bounds + 8) == 0) : { return 6 }
    guard (probeUsed($request, $active, $bounds) == 120) : { return 7 }
    probeResume($request, $active, $bounds, $previous)
    guard (__joss_mem_read_word($active) == $request && __joss_mem_read_word($bounds) == $chunk + 104) : { return 8 }
    probeSwitch($scope, $active, $bounds)
    guard (__joss_mem_read_word($bounds) == 0 && probeUsed($request, $active, $bounds) == 0) : { return 9 }
    probeDetach($request, $active, $bounds, 1)
    guard (__joss_mem_read_word($active) == $scope) : { return 11 }
    probeDetach($request, $active, $bounds, 0)
    guard (__joss_mem_read_word($active) == 0) : { return 12 }
    probeBegin($request, $active, $bounds, $state)
    guard (__joss_mem_read_word($state) == 2 && probeUsed($request, $active, $bounds) == 120) : { return 10 }
    probeDetach($request, $active, $bounds, 1)
    guard (__joss_mem_read_word($active) == 0) : { return 13 }
    guard (probeFinish($request, 0) == 0 && __joss_mem_read_word($request + 32) == 0) : { return 14 }
    __joss_raw_release($request)
    return 0
}`
	assertNativeProbeSuccess(t, lowerTestProgram(t, source, "<std/mem/switch_probe.joss>", backend.HostTarget(), true))
}

func TestNativeOwnedScopeLifecycle(t *testing.T) {
	// Supply zeroed mappings and keep them readable after simulated release.
	source := strings.Replace(managedHeapProbeSource(t), "private func failMapping(int $bytes): int { return 0 }", `
private func failMapping(int $bytes): int {
    ($bytes == 16384) ? { return 0 }
    return __joss_raw_allocate($bytes, 1)
}`, 1) + `
public func main(): int {
    int $request = __joss_raw_allocate(256, 1)
    guard ($request != 0) : { return 1 }
    int $active = $request + 40
    int $bounds = $request + 48
    int $chunk = $request + 128
    __joss_mem_write_word($request + 8, $chunk)
    __joss_mem_write_word($chunk + 8, $chunk + 128)
    __joss_mem_write_word($chunk + 16, $chunk + 56)
    probeBegin($request, $active, $bounds, 0)
    guard (probeScopeBegin($request, $active, $bounds, 16384) == 0) : { return 2 }
    guard (__joss_mem_read_word($active) == $request && __joss_mem_read_word($request + 32) == 1) : { return 3 }
    int $outer = probeScopeBegin($request, $active, $bounds, 4096)
    guard ($outer != 0 && __joss_mem_read_word($bounds) == $outer + 80 && __joss_mem_read_word($bounds + 8) == $outer + 4096) : { return 4 }
    guard (probeArena(32, $outer, $bounds, 4096) == $outer + 80) : { return 5 }
    int $inner = probeScopeBegin($request, $active, $bounds, 4096)
    guard ($inner != 0 && __joss_mem_read_word($request + 32) == 0) : { return 6 }
    int $extra = probeArena(4064, $inner, $bounds, 4096)
    guard ($extra != 0 && $extra != $inner + 80) : { return 7 }
    probeScopeDestroy($request, $active, $bounds, $inner)
    guard (__joss_mem_read_word($active) == $outer && __joss_mem_read_word($bounds) == $outer + 112) : { return 8 }
    guard (__joss_mem_read_word($inner) == 4096 && __joss_mem_read_word($inner + 8) == 1) : { return 9 }
    guard (__joss_mem_read_word($extra - 56) == 8192 && __joss_mem_read_word($extra - 48) == 1) : { return 10 }
    probeScopeEnd($request, $active, $bounds, $outer)
    guard (__joss_mem_read_word($request + 32) == 1 && __joss_mem_read_word($bounds) == $chunk + 56) : { return 11 }
    probePause($request, $active, $bounds)
    probeScopeDestroy($request, $active, $bounds, $outer)
    guard (__joss_mem_read_word($active) == 0 && __joss_mem_read_word($request + 32) == 0) : { return 12 }
    guard (__joss_mem_read_word($outer) == 4096 && __joss_mem_read_word($outer + 8) == 1) : { return 13 }
    __joss_raw_release($extra - 56)
    __joss_raw_release($inner)
    __joss_raw_release($outer)
    __joss_raw_release($request)
    return 0
}`
	assertNativeProbeSuccess(t, lowerTestProgram(t, source, "<std/mem/owned_probe.joss>", backend.HostTarget(), true))
}

func TestNativeRequestPageReuse(t *testing.T) {
	source := managedHeapProbeSource(t) + `
public func main(): int {
    int $arena = __joss_raw_allocate(16448, 1)
    guard ($arena != 0) : { return 1 }
    int $large = $arena + 64
    int $keep = $large + 8192
    int $other = $keep + 4096
    __joss_mem_write_word($arena, $large + 24)
    __joss_mem_write_word($arena + 8, $other + 24)
    __joss_mem_write_word($arena + 16, 16)
    __joss_mem_write_word($arena + 24, 3)
    __joss_mem_write_word($large + 24, $keep + 24)
    __joss_mem_write_word($large + 48, 8192)
    __joss_mem_write_word($keep + 24, $other + 24)
    __joss_mem_write_word($keep + 32, $keep + 4096)
    __joss_mem_write_word($keep + 40, $keep + 72)
    __joss_mem_write_word($keep + 48, 4096)
    __joss_mem_write_word($keep + 56, 1234)
    __joss_mem_write_word($keep + 64, 5678)
    __joss_mem_write_word($other + 48, 4096)
    probeReset($arena, 4096)
    probeReset($arena, 4096)
    guard (__joss_mem_read_word($arena) == $keep + 24 && __joss_mem_read_word($arena + 8) == $keep + 24) : { return 2 }
    guard (__joss_mem_read_word($arena + 16) == 0 && __joss_mem_read_word($arena + 24) == 1) : { return 3 }
    guard (__joss_mem_read_word($keep + 24) == 0 && __joss_mem_read_word($keep + 40) == $keep + 56) : { return 4 }
    guard (__joss_mem_read_word($keep + 56) == 0 && __joss_mem_read_word($keep + 64) == 0) : { return 5 }
    guard (__joss_mem_read_word($large) == 8192 && __joss_mem_read_word($other) == 4096 && __joss_mem_read_word($keep) == 0) : { return 6 }
    probeReset($arena, 0)
    probeReset($arena, 0)
    guard (__joss_mem_read_word($arena) == 0 && __joss_mem_read_word($arena + 8) == 0 && __joss_mem_read_word($arena + 24) == 0) : { return 7 }
    guard (__joss_mem_read_word($large + 8) == 1 && __joss_mem_read_word($other + 8) == 1 && __joss_mem_read_word($keep + 8) == 1) : { return 8 }
    __joss_raw_release($arena)
    return 0
}`
	assertNativeProbeSuccess(t, lowerTestProgram(t, source, "<std/mem/reuse_probe.joss>", backend.HostTarget(), true))
}

func TestNativeWorkerPoolWakeAndShutdown(t *testing.T) {
	// The first 64 bytes belong to the pool, including its free list at +56.
	const source = `
private func workerEntry(int $ctx): int {
    guard ($ctx != 0) : { return 0 }
    guard (__joss_pool_bind($ctx)) : { return 1 }
    int $queue = __joss_mem_read_word($ctx + 8)
    while (__joss_pool_wait($ctx)) {
        joss_sched_event_lock()
        __joss_mem_write_word($queue + 64, __joss_mem_read_word($queue + 64) + 1)
        joss_sched_event_unlock()
    }
    return 0
}
private func allIdle(int $queue, int $expected): bool {
    int $attempts = 0
    while ($attempts < 2000) {
        joss_sched_event_lock()
        bool $ok = __joss_mem_read_word($queue + 24) == 2 && __joss_mem_read_word($queue + 64) == $expected
        joss_sched_event_unlock()
        ($ok) ? { return true }
        usleep(1000)
        $attempts++
    }
    return false
}
public func main(): int {
    int $queue = __joss_os_alloc_pages(4096)
    int $key = __joss_worker_key_new()
    guard ($queue != 0 && $key > 0) : { return 1 }
    int $started = 0
    while ($started < 2) {
        joss_sched_event_lock()
        int $ok = __joss_pool_start($queue, workerEntry(0), $key)
        joss_sched_event_unlock()
        ($ok == 0) ? { break }
        $started++
    }
    bool $ready = $started == 2 && allIdle($queue, 0)
    ($ready) ? { __joss_pool_wake($queue) }
    bool $woke = $ready && allIdle($queue, 1)
    guard (__joss_pool_stop($queue)) : { return 2 }
    guard (__joss_mem_read_word($queue + 24) == 0 && __joss_mem_read_word($queue + 32) == 0 && __joss_mem_read_word($queue + 40) == 0 && __joss_mem_read_word($queue + 56) == 0) : { return 3 }
    guard (__joss_worker_key_free($key) && __joss_os_free_pages($queue, 4096) == 0) : { return 4 }
    return $woke ? 0 : 5
}`
	assertWorkerEntry(t, source, "__joss_pool_start", 1)
}

func TestNativeWorkerThreadIsolation(t *testing.T) {
	const source = `
private func workerEntry(int $record): int {
    guard ($record != 0) : { return 0 }
    int $key = __joss_mem_read_word($record)
    guard (__joss_worker_context_get($key) == 0) : { return 1 }
    guard (__joss_worker_context_set($key, $record + 8)) : { return 2 }
    int $cancel = __joss_worker_cancel_address($key)
    guard (__joss_worker_context_set($key, 0)) : { return 3 }
    __joss_mem_write_word($record + 16, $cancel)
    return 0
}
public func main(): int {
    int $key = __joss_worker_key_new()
    int $record = __joss_raw_allocate(128, 1)
    guard ($key > 0 && $record != 0) : { return 1 }
    __joss_mem_write_word($record, $key)
    __joss_mem_write_word($record + 8, $record + 24)
    guard (__joss_worker_context_set($key, $record)) : { return 2 }
    int $thread = __joss_worker_launch(workerEntry(0), $record)
    guard ($thread != 0 && __joss_worker_join($thread)) : { return 3 }
    guard (__joss_mem_read_word($record + 16) == $record + 64) : { return 4 }
    guard (__joss_worker_context_get($key) == $record) : { return 5 }
    guard (__joss_worker_context_set($key, 0) && __joss_worker_key_free($key)) : { return 6 }
    __joss_raw_release($record)
    return 0
}`
	assertWorkerEntry(t, source, "__joss_worker_launch", 0)
}

func assertWorkerEntry(t *testing.T, source, callee string, index int) {
	t.Helper()
	prog := lowerTestProgram(t, source, "<std/mem/worker_thread_probe.joss>", backend.HostTarget(), true)
	// The scheduler supplies a native entry address. Keep this out of the
	// public language and bind the verified function symbol in test IR.
	bound := 0
	for _, block := range prog.Functions["main"].Blocks {
		for _, inst := range block.Instructions {
			if call, ok := inst.(*ir.CallInst); ok && call.Callee == callee {
				call.Args[index] = ir.NewConstFnPtr("workerEntry", ir.TypeI64)
				bound++
			}
		}
	}
	if bound != 1 {
		t.Fatalf("worker entry bindings: %d", bound)
	}
	if err := ir.NewVerifier().Verify(prog); err != nil {
		t.Fatal(err)
	}
	assertNativeProbeSuccess(t, prog)
}

func TestNativeWorkerContextLifecycle(t *testing.T) {
	const source = `
public func main(): int {
    guard (__joss_worker_context_get(0) == 0 && !__joss_worker_context_set(0, 123) && !__joss_worker_key_free(0)) : { return 1 }
    int $key = __joss_worker_key_new()
    guard ($key > 0 && __joss_worker_cancel_address($key) == 0) : { return 2 }
    int $other = __joss_worker_key_new()
    guard ($other > 0 && $other != $key) : { return 3 }
    int $context = __joss_raw_allocate(96, 1)
    guard ($context != 0) : { return 4 }
    __joss_mem_write_word($context, $context + 8)
    guard (__joss_worker_context_set($key, $context)) : { return 5 }
    guard (__joss_worker_cancel_address($key) == $context + 48 && __joss_worker_cancel_address($other) == 0) : { return 6 }
    guard (__joss_worker_context_set($key, 0) && __joss_worker_cancel_address($key) == 0) : { return 7 }
    __joss_raw_release($context)
    guard (__joss_worker_key_free($other) && __joss_worker_key_free($key)) : { return 8 }
    return 0
}`
	assertNativeProbeSuccess(t, lowerTestProgram(t, source, "<std/mem/worker_context_probe.joss>", backend.HostTarget(), true))
}

func TestNativeClassTagLiteralIdentity(t *testing.T) {
	const source = `
private func classTag(): int {
    int $tag = 0
    unsafe { $tag = joss_storage_base("JossNativeChannel") }
    return $tag
}
public func main(): int {
    int $tag = classTag()
    unsafe {
        guard ($tag != 0 && $tag == joss_storage_base("JossNativeChannel")) : { return 1 }
        guard ($tag != joss_storage_base("JossNativeChannelOther")) : { return 2 }
    }
    return 0
}`
	assertNativeProbeSuccess(t, lowerTestProgram(t, source, "<std/mem/class_tag_probe.joss>", backend.HostTarget(), true))
}

func TestNativeSharedRequestPromotion(t *testing.T) {
	source := managedHeapProbeSource(t) + `
public func main(): int {
    int $heap = __joss_raw_allocate(12544, 1)
    guard ($heap != 0) : { return 1 }
    int $metrics = $heap + 96
    int $arena = $heap + 160
    int $slot = $heap + 192
    int $a = $heap + 256
    int $b = $a + 4096
    __joss_mem_write_word($heap, 88)
    __joss_mem_write_word($heap + 8, 3)
    __joss_mem_write_word($heap + 16, 48)
    __joss_mem_write_word($heap + 24, 9)
    __joss_mem_write_word($metrics, 104)
    __joss_mem_write_word($metrics + 32, 4096)
    __joss_mem_write_word($arena, $b + 24)
    __joss_mem_write_word($arena + 8, $a + 24)
    __joss_mem_write_word($arena + 16, 80)
    __joss_mem_write_word($arena + 24, 2)
    __joss_mem_write_word($b + 24, $a + 24)
    __joss_mem_write_word($a + 48, 4096)
    __joss_mem_write_word($b + 48, 8192)
    __joss_mem_write_word($b + 56, 123)
    __joss_mem_write_word($slot, 1)
    int $privateArena = probeTake($slot, $arena)
    probePromote($privateArena, $heap, $metrics)
    guard ($privateArena == 0 && __joss_mem_read_word($slot) == 0 && __joss_mem_read_word($arena) == $b + 24) : { return 2 }
    __joss_mem_write_word($slot, 2)
    int $shared = probeTake($slot, $arena)
    guard ($shared == $arena && probeTake($slot, $arena) == 0) : { return 3 }
    probePromote($shared, $heap, $metrics)
    probePromote($shared, $heap, $metrics)
    guard (__joss_mem_read_word($arena) == 0 && __joss_mem_read_word($arena + 8) == 0 && __joss_mem_read_word($arena + 16) == 0 && __joss_mem_read_word($arena + 24) == 0) : { return 4 }
    guard (__joss_mem_read_word($heap) == $a && __joss_mem_read_word($a) == $b && __joss_mem_read_word($b) == 88) : { return 5 }
    guard (__joss_mem_read_word($a + 8) == 4072 && __joss_mem_read_word($b + 8) == 8168) : { return 6 }
    guard (__joss_mem_read_word($a + 16) == 2 && __joss_mem_read_word($b + 16) == 2) : { return 7 }
    guard (__joss_mem_read_word($b + 24) == 0 && __joss_mem_read_word($b + 56) == 123) : { return 8 }
    guard (__joss_mem_read_word($heap + 8) == 5 && __joss_mem_read_word($heap + 24) == 11) : { return 9 }
    guard (__joss_mem_read_word($heap + 16) == 12288 && __joss_mem_read_word($metrics) == 12344 && __joss_mem_read_word($metrics + 32) == 16384) : { return 10 }
    __joss_raw_release($heap)
    return 0
}`
	assertNativeProbeSuccess(t, lowerTestProgram(t, source, "<std/mem/promotion_probe.joss>", backend.HostTarget(), true))
}

func TestNativeMemoryMapFailurePreservesState(t *testing.T) {
	// Fail at the physical mapping boundary without exhausting address space.
	source := managedHeapProbeSource(t) + `
public func main(): int {
    int $state = __joss_raw_allocate(256, 1)
    guard ($state != 0) : { return 1 }
    int $metrics = $state + 96
    int $arena = $state + 160
    int $bounds = $state + 192
    int $old = $state + 208
    __joss_mem_write_word($state + 16, 71)
    __joss_mem_write_word($metrics + 32, 42)
    __joss_mem_write_word($arena, $old)
    __joss_mem_write_word($arena + 8, $old)
    __joss_mem_write_word($old + 24, 4096)
    __joss_mem_write_word($bounds, $old + 40)
    __joss_mem_write_word($bounds + 8, $old + 40)
    guard (probeHeap(16, $state, $metrics, 4096) == 0) : { return 2 }
    guard (probeHeap(8192, $state, $metrics, 4096) == 0) : { return 3 }
    guard (__joss_mem_read_word($state + 16) == 71 && __joss_mem_read_word($metrics + 32) == 42) : { return 4 }
    guard (__joss_mem_read_word($state) == 0 && __joss_mem_read_word($state + 72) == 0 && __joss_mem_read_word($state + 80) == 0) : { return 5 }
    guard (probeArena(32, $arena, $bounds, 4096) == 0 && probeArena(65537, $arena, $bounds, 4096) == 0) : { return 6 }
    guard (__joss_mem_read_word($arena) == $old && __joss_mem_read_word($arena + 8) == $old) : { return 7 }
    guard (__joss_mem_read_word($arena + 16) == 0 && __joss_mem_read_word($arena + 24) == 0) : { return 8 }
    guard (__joss_mem_read_word($bounds) == $old + 40 && __joss_mem_read_word($old + 16) == 0) : { return 9 }
    __joss_raw_release($state)
    return 0
}`
	assertNativeProbeSuccess(t, lowerTestProgram(t, source, "<std/mem/failure_probe.joss>", backend.HostTarget(), true))
}

func assertNativeProbeSuccess(t *testing.T, program *ir.Program) {
	t.Helper()
	target := backend.HostTarget()
	out := filepath.Join(t.TempDir(), "probe")
	if target.OS == "windows" {
		out += ".exe"
	}
	if _, err := backend.BuildProgram(program, backend.BuildOptions{
		Target: target, Backend: backend.BackendAuto, OutputPath: out,
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, out).CombinedOutput(); err != nil || len(output) > 0 {
		t.Fatalf("AOT probe: %v, output %q", err, output)
	}
	jit, err := backend.SelectCodeEmitter(target, true).CompileInMemory(program)
	if err != nil {
		t.Fatal(err)
	}
	defer jit.Free()
	if code, err := jit.Execute(); err != nil || code != 0 {
		t.Fatalf("JIT probe: exit %d, error %v", code, err)
	}
}

func TestCheckedMemoryGrowthAcrossTargets(t *testing.T) {
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		if target == backend.HostTarget() {
			continue
		}
		t.Run(target.OS+"-"+target.Arch, func(t *testing.T) {
			program := lowerTestProgram(t, memoryGrowthProbe, "<std/mem/growth_probe.joss>", target, true)
			if _, _, err := backend.SelectCodeEmitter(target, false).Compile(program); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Use a real heap list and a simulated release that overwrites its header
// on success. An unmap failure must retain the mapping for a later cycle.
func TestNativeHeapSweepRetainsFailedRelease(t *testing.T) {
	hook := "private func probeFree(int $base, int $bytes): int {"
	src := managedHeapProbeSource(t)
	if strings.Count(src, hook) != 1 {
		t.Fatal("missing page release hook")
	}
	src = strings.Replace(src, hook, hook+`
    guard ($bytes == 4096) : { throw "release size" }
    (__joss_mem_read_word($base + 24) == 1) ? {
        __joss_mem_write_word($base + 24, 0)
        return -1
    }
`, 1) + `
int $heap = JossOS::allocRaw(12288)
int $metrics = $heap + 96
int $pool = $heap + 192
int $small = $heap + 256
int $future = $heap + 320
int $leaf = $heap + 464
int $tail = $heap + 512
int $large = $heap + 4096
int $retry = $heap + 8192
int $i = 0
while ($i < 256) {
    __joss_mem_write_word($heap + $i, 0)
    $i = $i + 8
}
__joss_mem_write_word($heap + 64, $pool)
__joss_mem_write_word($metrics + 32, 12288)
__joss_mem_write_word($metrics + 40, 16)
__joss_mem_write_word($metrics + 48, 4096)
__joss_mem_write_word($tail + 16, 0)
__joss_mem_write_word($retry + 16, 2)
__joss_mem_write_word($retry + 24, 1)
__joss_mem_write_word($leaf + 16, 9)
__joss_mem_write_word($large + 16, 2)
__joss_mem_write_word($large + 24, 0)
__joss_mem_write_word($future + 16, 5)
__joss_mem_write_word($small + 16, 0)
probeLink($tail, $heap, $metrics, 24)
probeLink($retry, $heap, $metrics, 4072)
probeLink($leaf, $heap, $metrics, 16)
probeLink($large, $heap, $metrics, 4072)
probeLink($future, $heap, $metrics, 80)
probeLink($small, $heap, $metrics, 16)
echo (probeSweep($heap, $metrics) == 3)
echo (__joss_mem_read_word($heap) == $future && __joss_mem_read_word($future) == $leaf && __joss_mem_read_word($leaf) == $retry && __joss_mem_read_word($retry) == 0)
echo (__joss_mem_read_word($future + 16) == 4 && __joss_mem_read_word($leaf + 16) == 8)
echo (__joss_mem_read_word($heap + 64) == $tail && __joss_mem_read_word($tail) == $small && __joss_mem_read_word($small) == $pool)
echo (__joss_mem_read_word($heap + 8) == 3 && __joss_mem_read_word($heap + 16) == 4168 && __joss_mem_read_word($heap + 32) == 4112)
echo (__joss_mem_read_word($metrics + 32) == 8192 && __joss_mem_read_word($metrics + 40) == 56 && __joss_mem_read_word($metrics + 48) == 8192)
echo (__joss_mem_read_word($large) == 4096 && __joss_mem_read_word($retry + 24) == 0)
__joss_mem_write_word($future + 16, 5)
__joss_mem_write_word($leaf + 16, 9)
echo (probeSweep($heap, $metrics) == 1)
echo (__joss_mem_read_word($leaf) == 0 && __joss_mem_read_word($retry) == 4096)
echo (__joss_mem_read_word($heap + 8) == 2 && __joss_mem_read_word($heap + 16) == 96 && __joss_mem_read_word($heap + 32) == 8184)
echo (__joss_mem_read_word($metrics + 32) == 4096 && __joss_mem_read_word($metrics + 40) == 56 && __joss_mem_read_word($metrics + 48) == 12288)
echo (__joss_mem_read_word($heap + 24) == 6 && __joss_mem_read_word($heap + 40) == 2 && __joss_mem_read_word($metrics) == 8280)
echo (probeSweep($heap, $metrics) == 2 && probeSweep($heap, $metrics) == 0 && __joss_mem_read_word($heap) == 0)
JossOS::freeRaw($heap)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/managed_heap.joss>", src)
	if out != strings.Repeat("true\n", 13) || stderr != "" {
		t.Fatalf("sweep stdout=%q stderr=%q", out, stderr)
	}
}
