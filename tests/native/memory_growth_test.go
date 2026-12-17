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
    $vec->push(12)
    guard (!$vec->reserve(-1) && !$vec->reserve(144115188075855872)) : { return 24 }
    guard ($vec->cap == 8 && $vec->len == 1 && $vec->get(0) == 12) : { return 25 }
    guard ($vec->reserve(45) && $vec->cap == 64 && $vec->get(0) == 12) : { return 26 }
    $vec->free()
    $vec->free()
    guard (!$vec->reserve(8) && $vec->len == 0) : { return 27 }

    var $arena = new JossRawArena(48)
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

func TestNativeMemoryMapFailurePreservesState(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "mem", "managed_heap.joss"))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(data), "}")
	if !ok {
		t.Fatal("missing physical page mapping declaration")
	}
	// Run the production policy with a deterministic failure at its sole
	// external mapping boundary. No real address-space exhaustion is needed.
	source := strings.NewReplacer("__joss_managed_heap_allocate", "probeHeap", "__joss_managed_arena_allocate", "probeArena", "__joss_os_alloc_pages", "failMapping").Replace(body) + `
private func failMapping(int $bytes): int { return 0 }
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
