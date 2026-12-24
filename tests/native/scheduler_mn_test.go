package native_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

func TestSchedulerQueuePublication(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "mem", "scheduler_queue.joss"))
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(body), "__joss_sched_", "probe_") + `
int $head = JossOS::allocRaw(32)
int $tail = $head + 8
int $first = $head + 16
int $second = $head + 24
unsafe {
    explicit * int $h = $head
    explicit * int $t = $tail
    explicit * int $a = $first
    explicit * int $b = $second
    (*$h) = 0
    (*$t) = 0
    (*$a) = 0
    (*$b) = 0
}
echo probe_queue_push($head, $tail, $first, 0)
echo probe_queue_pop($head, $tail)
echo probe_queue_push($head, $tail, $first, 1)
echo probe_queue_push($head, $tail, $second, 1)
echo (probe_queue_pop($head, $tail) == $first)
echo (probe_queue_pop($head, $tail) == $second)
echo probe_queue_pop($head, $tail)
JossOS::freeRaw($head)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/scheduler_queue.joss>", source)
	if out != "0\n0\n1\n1\ntrue\ntrue\n0\n" || stderr != "" {
		t.Fatalf("queue stdout=%q stderr=%q", out, stderr)
	}
}

// Exercise the embedded pool with a deterministic mapping boundary. Returning
// an event during mapping models another task releasing its handle.
func TestSchedulerEventPool(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "mem", "scheduler_events.joss"))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(data), "}")
	if !ok {
		t.Fatal("missing event lock declarations")
	}
	source := strings.NewReplacer(
		"__joss_sched_event_pool", "probePool",
		"joss_sched_event_lock()", "probeLock($headSlot, 1)",
		"joss_sched_event_unlock()", "probeLock($headSlot, 0)",
		"__joss_os_alloc_pages(", "probePage($headSlot, ",
	).Replace(body) + `
private func probeLock(int $base, int $state): void {
    unsafe {
        explicit * int $held = $base + 8
        guard (*$held != $state) : { throw "unbalanced lock" }
        (*$held) = $state
    }
}
private func probePage(int $base, int $size): int {
    unsafe {
        explicit * int $held = $base + 8
        guard (*$held == 0 && $size == 4096) : { throw "mapping under lock or wrong size" }
        explicit * int $ready = $base + 16
        guard (*$ready != 0) : { return 0 }
        (*$ready) = 0
    }
    probePool($base, $base + 32)
    return $base + 64
}
int $base = JossOS::allocRaw(4160)
unsafe {
    explicit * int $head = $base
    explicit * int $held = $base + 8
    explicit * int $ready = $base + 16
    (*$head) = 0
    (*$held) = 0
    (*$ready) = 0
    echo (probePool($base, 0) == 0 && *$head == 0 && *$held == 0)
    (*$ready) = 1
}
int $i = 0
while ($i < 128) {
    int $event = probePool($base, 0)
    guard ($event == $base + 64 + $i * 32) : { throw "lost or duplicate event" }
    unsafe {
        explicit * int $handle = $event + 8
        explicit * int $next = $event + 16
        explicit * int $deadline = $event + 24
        (*$handle) = 7
        (*$next) = 8
        (*$deadline) = 9
    }
    probePool($base, $event)
    guard (probePool($base, 0) == $event) : { throw "lost recycled event" }
    int $offset = 0
    while ($offset < 32) {
        unsafe {
            explicit * int $word = $event + $offset
            guard (*$word == 0) : { throw "stale event state" }
        }
        $offset = $offset + 8
    }
    $i++
}
echo $i
echo (probePool($base, 0) == $base + 32)
echo (probePool($base, 0) == 0)
JossOS::freeRaw($base)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/scheduler_events.joss>", source)
	if out != "true\n128\ntrue\ntrue\n" || stderr != "" {
		t.Fatalf("pool stdout=%q stderr=%q", out, stderr)
	}
}

func TestSchedulerStackPoolLimit(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "mem", "scheduler_queue.joss"))
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(body), "__joss_sched_", "probe_") + `
int $head = JossOS::allocRaw(16 + 129 * 8)
int $count = $head + 8
int $base = $head + 16
unsafe {
    explicit * int $h = $head
    explicit * int $c = $count
    (*$h) = 0
    (*$c) = 0
}
echo probe_stack_pool($head, $count, 0)
int $i = 0
while ($i < 128) {
    guard (probe_stack_pool($head, $count, $base + $i * 8) == 0) : { throw "early eviction" }
    $i++
}
int $extra = $base + 128 * 8
echo (probe_stack_pool($head, $count, $extra) == $extra)
while ($i > 0) {
    $i--
    int $item = probe_stack_pool($head, $count, 0)
    guard ($item == $base + $i * 8) : { throw "wrong stack" }
    unsafe {
        explicit * int $next = $item
        guard (*$next == 0) : { throw "stale link" }
    }
}
echo probe_stack_pool($head, $count, 0)
unsafe {
    explicit * int $size = $count
    echo *$size
}
JossOS::freeRaw($head)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/scheduler_queue.joss>", source)
	if out != "0\ntrue\n0\n0\n" || stderr != "" {
		t.Fatalf("stack pool stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_MNSchedulerSleepingTasksReusePool(t *testing.T) {
	const source = `
array<mixed> $tasks = []
int $i = 0
while ($i < 64) {
    int $id = $i
    $tasks[] = async {
        usleep(150000)
        return $id + 1
    }
    $i = $i + 1
}
int $sum = 0
$i = 0
while ($i < 64) {
    $sum = $sum + intval(await($tasks[$i]))
    $i = $i + 1
}
print($sum)
print(Memory::gcStats()["active_threads"] == 0)
print(Memory::gcStats()["thread_handles"] == 0)
`
	const want = "2080\ntrue\ntrue"
	workDir := t.TempDir()
	file := filepath.Join(workDir, "sleep64_mn.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	exe, output, err := wbBuildWithCLI(t, workDir, file, "sleep64_mn", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, output)
	}
	joss := wbBuildJossCLI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, tc := range []struct {
		name string
		cmd  *exec.Cmd
	}{
		{"AOT", exec.CommandContext(ctx, exe)},
		{"JIT", exec.CommandContext(ctx, joss, "run", file)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.cmd.Dir = workDir
			start := time.Now()
			out, err := tc.cmd.CombinedOutput()
			elapsed := time.Since(start)
			got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
			if err != nil || got != want {
				t.Fatalf("%s: output %q, err %v, want %q", tc.name, got, err, want)
			}
			// 64 * 150ms serially would take 9.6s. macOS Intel runners add
			// several seconds of JIT startup before the first instruction runs,
			// so keep the same concurrency guard with a platform-specific budget.
			limit := 4 * time.Second
			if tc.name == "JIT" && runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
				limit = 6 * time.Second
			}
			if elapsed > limit {
				t.Fatalf("%s: 64 sleeping tasks took %v (expected concurrent execution)", tc.name, elapsed)
			}
		})
	}
}

func TestNative_MNSchedulerSuspensionPreservesTryCatchGCAndChannels(t *testing.T) {
	const source = `
var $ch = make_chan(64)
array<mixed> $tasks = []
int $i = 0
while ($i < 32) {
    int $id = $i
    $tasks[] = async {
        string $msg = "task-" . strval($id)
        try {
            usleep(20000)
            (($id % 2) == 0) ? {
                throw "err-" . $msg
            }
            send($ch, $msg)
            return $msg
        } catch ($e) {
            send($ch, strval($e))
            return strval($e)
        }
    }
    $i = $i + 1
}
usleep(5000)
Memory::gcCollect()
int $ok = 0
$i = 0
while ($i < 32) {
    string $v = strval(await($tasks[$i]))
    (($i % 2) == 0) ? {
        ($v == ("err-task-" . strval($i))) ? {
            $ok = $ok + 1
        }
    } : {
        ($v == ("task-" . strval($i))) ? {
            $ok = $ok + 1
        }
    }
    $i = $i + 1
}
int $recvCount = 0
while ($recvCount < 32) {
    var $x = recv($ch)
    ($x != null) ? {
        $recvCount = $recvCount + 1
    }
}
close($ch)
print($ok)
print($recvCount)
print(Memory::gcStats()["active_threads"] == 0)
`
	const want = "32\n32\ntrue"
	workDir := t.TempDir()
	file := filepath.Join(workDir, "mn_try_gc_chan.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	exe, output, err := wbBuildWithCLI(t, workDir, file, "mn_try_gc_chan", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, output)
	}
	joss := wbBuildJossCLI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, cmd := range []*exec.Cmd{exec.CommandContext(ctx, exe), exec.CommandContext(ctx, joss, "run", file)} {
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
		if err != nil || got != want {
			t.Fatalf("%v: output %q, err %v, want %q", cmd.Args, got, err, want)
		}
	}
}

func TestNative_MNSchedulerCompilesAllTargets(t *testing.T) {
	const source = `
var $ch = make_chan(4)
var $t1 = async {
    usleep(1000)
    send($ch, 42)
    return 1
}
var $t2 = async {
    try {
        usleep(50000)
        return 0
    } catch ($e) {
        return 2
    }
}
cancel($t2)
int $v = intval(recv($ch))
int $r1 = intval(await($t1))
int $r2 = intval(await($t2))
print($v + $r1 + $r2)
`
	p := parser.NewParser(parser.NewLexer(source))
	astProg := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parse errors: %v", p.Errors())
	}
	units := append([]analyzer.SourceUnit{{Path: "mn_targets.joss", Program: astProg}}, std.GetStdlibUnits()...)
	prep := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prep.HasErrors() {
		t.Fatalf("analyze errors: %v", prep.Diagnostics)
	}
	reach := analyzer.BuildReachabilityGraph(prep, analyzer.ReachabilityOptions{Entrypoint: "mn_targets.joss"})
	irProg, err := ir.NewLowerer(prep, reach).LowerProgram("mn_targets")
	if err != nil {
		t.Fatalf("lower error: %v", err)
	}
	if submit := irProg.Functions["__joss_sched_submit"]; submit == nil || submit.SourceFile != "<std/mem/scheduler_submit.joss>" {
		t.Fatal("async must retain Joss queue publication through lowering")
	}
	if policy := irProg.Functions["__joss_sched_worker_action"]; policy == nil || policy.SourceFile != "<std/system/scheduler.joss>" {
		t.Fatal("async must retain the standard library worker policy through lowering")
	}
	for _, name := range []string{"__joss_sched_queue_push", "__joss_sched_queue_pop", "__joss_sched_stack_pool"} {
		if operation := irProg.Functions[name]; operation == nil || operation.SourceFile != "<std/mem/scheduler_queue.joss>" {
			t.Fatalf("async must retain the standard library queue operation %s through lowering", name)
		}
	}
	if err := ir.NewVerifier().Verify(irProg); err != nil {
		t.Fatalf("verify error: %v", err)
	}
	targets := []backend.Target{
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	}
	for _, target := range targets {
		t.Run(target.OS+"_"+target.Arch, func(t *testing.T) {
			outPath := filepath.Join(t.TempDir(), "mn_targets")
			if target.OS == "windows" {
				outPath += ".exe"
			}
			if _, err := backend.BuildProgram(irProg, backend.BuildOptions{
				Target:     target,
				Backend:    backend.BackendNative,
				OutputPath: outPath,
			}); err != nil {
				t.Fatalf("BuildProgram(%s/%s): %v", target.OS, target.Arch, err)
			}
		})
	}
	_ = runtime.GOOS
}

func TestNative_MNScheduler256TasksJITCleanShutdown(t *testing.T) {
	const source = `
array<mixed> $tasks = []
int $i = 0
while ($i < 256) {
    $tasks[] = async {
        usleep(50000)
        return 1
    }
    $i = $i + 1
}
int $sum = 0
$i = 0
while ($i < 256) {
    $sum = $sum + intval(await($tasks[$i]))
    $i = $i + 1
}
print($sum)
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "sleep256_jit.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	for run := 0; run < 5; run++ {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		cmd := exec.CommandContext(ctx, joss, "run", file)
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		cancel()
		got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
		if err != nil || got != "256" {
			t.Fatalf("run %d: output %q, err %v, want \"256\"", run, got, err)
		}
	}
}

func TestChannelRequestOwnership(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "mem", "channel_owner.joss"))
	if err != nil {
		t.Fatal(err)
	}
	body, _, ok := strings.Cut(string(data), "private func __joss_channel_validate")
	if !ok {
		t.Fatal("missing channel validation")
	}
	source := strings.ReplaceAll(body, "__joss_", "probe_") + `
int $slot = JossOS::allocRaw(8)
unsafe {
    explicit * int $state = $slot
    (* $state) = 0
    echo probe_channel_share(1, $slot, 16, 0)
    echo * $state
    (* $state) = 1
    echo probe_channel_share(1, $slot, 16, 32)
    echo * $state
    echo probe_channel_share(0, $slot, 16, 16)
    echo * $state
    echo probe_channel_share(1, $slot, 16, 16)
    echo * $state
    probe_request_publish($slot)
    echo * $state
}
JossOS::freeRaw($slot)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/channel_owner.joss>", source)
	if out != "true\n0\nfalse\n1\ntrue\n1\ntrue\n2\n2\n" || stderr != "" {
		t.Fatalf("ownership stdout=%q stderr=%q", out, stderr)
	}
}
