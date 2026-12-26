package native_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNative_AutoDynamicProgramming_Fib50AndGridPaths(t *testing.T) {
	const functions = `
public func fib(int $n): int {
    guard ($n >= 2) : { return $n; }
    return fib($n - 1) + fib($n - 2);
}
public func grid(int $x, int $memo): int {
    guard ($x > 0 && $memo > 0) : { return 1; }
    return grid($x - 1, $memo) + grid($x, $memo - 1);
}
public func split(int $lo, int $hi): int {
    guard ($lo < $hi) : { return $lo; }
    int $middle = $lo + (($hi - $lo) >> 1);
    return split($lo, $middle) + split($middle + 1, $hi);
}
public func observed(int $n): int {
    print($n);
    guard ($n >= 2) : { return $n; }
    return observed($n - 1) + observed($n - 2);
}
public func linear(int $n): int {
    guard ($n > 0) : { return 0; }
    return ($n > 2) ? (1 + linear($n - 1)) : (1 + linear($n - 2));
}
`
	work := t.TempDir()
	cli := wbBuildJossCLI(t)
	run := func(disable, executable string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "JOSS_DISABLE_AUTODP="+disable)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v (%v)\n%s", cmd.Args, err, ctx.Err(), output)
		}
		return strings.TrimSpace(strings.ReplaceAll(string(output), "\r\n", "\n"))
	}
	fixture := filepath.Join(work, "main.joss")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(fixture, []byte(functions+body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("print(fib(21)); print(grid(7, 9)); print(split(1, 256)); print(linear(4)); print(observed(4));")
	baseline := run("1", cli, "run", fixture)
	if got := run("0", cli, "run", fixture); got != baseline {
		t.Fatalf("memoization changed results or effects\nwith memoization:\n%s\nwithout:\n%s", got, baseline)
	}
	if !strings.HasPrefix(baseline, "10946\n11440\n32896\n3\n4\n") {
		t.Fatalf("invalid baseline: %q", baseline)
	}
	irFile := filepath.Join(work, "memo.ir")
	run("0", cli, "emit-ir", fixture, "-o", irFile)
	dump, err := os.ReadFile(irFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"fib", "grid"} {
		if !strings.Contains(string(dump), "func @__joss_autodp_impl_"+name+"(") {
			t.Errorf("missing memoized implementation for %s", name)
		}
	}
	for _, name := range []string{"observed", "linear"} {
		if strings.Contains(string(dump), "func @__joss_autodp_impl_"+name+"(") {
			t.Errorf("ineligible function was memoized: %s", name)
		}
	}
	for _, disable := range []string{"1", "0"} {
		artifact := filepath.Join(work, "autodp-small-"+disable)
		if runtime.GOOS == "windows" {
			artifact += ".exe"
		}
		run(disable, cli, "build", fixture, "--native", "-o", artifact)
		if got := run(disable, artifact); got != baseline {
			t.Fatalf("AOT disable=%s output %q, want %q", disable, got, baseline)
		}
	}
	write(`
var $f = async { return fib(50); };
var $g = async { return grid(25, 25); };
print(await $f);
print(await $g);

var $cache = __joss_autodp_begin();
__joss_autodp_store($cache, -9223372036854775807, 9223372036854775807, 0);
print(__joss_autodp_probe($cache, -9223372036854775807, 9223372036854775807) == 1 && __joss_autodp_value($cache) == 0);
print(__joss_autodp_probe($cache, 9223372036854775807, -9223372036854775807) == 0);

var $unique = __joss_autodp_begin();
int $page = $unique["budget"];
int $i = 0;
while ($i < $page && __joss_autodp_probe($unique, $i, 0) == 0) {
    __joss_autodp_store($unique, $i, 0, $i);
    $i += 1;
}
print($page > 0 && $unique["disabled"] == 1 && $unique["bytes"] <= $page);
`)
	const want = "12586269025\n126410606437752\ntrue\ntrue\ntrue"
	if got := run("0", cli, "run", fixture); got != want {
		t.Fatalf("parallel JIT results %q, want %q", got, want)
	}
	artifact := filepath.Join(work, "autodp")
	if runtime.GOOS == "windows" {
		artifact += ".exe"
	}
	run("0", cli, "build", fixture, "--native", "-o", artifact)
	if got := run("0", artifact); got != want {
		t.Fatalf("parallel AOT results %q, want %q", got, want)
	}
}

func TestNative_ParallelAsyncAwaitMatchesReference(t *testing.T) {

	source := `
public func work_sum(int $n): int {
	int $acc = 0;
	int $i = 1;
	while ($i <= $n) {
		$acc = $acc + $i;
		$i = $i + 1;
	}
	return $acc;
}

var $f1 = async { return work_sum(10000); };
var $f2 = async { return work_sum(20000); };
var $f3 = async { return work_sum(30000); };
var $f4 = async { return work_sum(40000); };

int $r1 = intval(await $f1);
int $r2 = intval(await $f2);
int $r3 = intval(await $f3);
int $r4 = intval(await $f4);

print($r1);
print($r2);
print($r3);
print($r4);
print($r1 + $r2 + $r3 + $r4);
`
	const want = "50005000\n200010000\n450015000\n800020000\n1500050000"
	interpreted, ok, errInfo := runInterpreter(t, source)
	if !ok || interpreted != want {
		t.Fatalf("reference output %q, error %q, want %q", interpreted, errInfo, want)
	}
	workDir := t.TempDir()
	file := filepath.Join(workDir, "parallel_async.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, output, err := wbBuildWithCLI(t, workDir, file, "parallel_async", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, output)
	}
	joss := wbBuildJossCLI(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, cmd := range []*exec.Cmd{exec.CommandContext(ctx, joss, "run", file), exec.CommandContext(ctx, binary)} {
		cmd.Dir = workDir
		output, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(strings.ReplaceAll(string(output), "\r\n", "\n")); err != nil || got != want {
			t.Fatalf("%v: output %q, error %v, want %q", cmd.Args, got, err, want)
		}
	}
}

func TestNative_HTTPTaskStateIsolatedAcrossCollection(t *testing.T) {
	const source = `
__joss_flash_put("message", "entry")
var $ready = make_chan(1)
var $release = make_chan(1)
var $worker = async {
    __joss_flash_put("message", strval(17) . "-worker")
    __joss_session_load("worker", "invalid-worker")
    send($ready, true)
    recv($release)
    return __joss_flash_get("message") === "17-worker" && __joss_session_last_error() === "invalid SESSION_DRIVER: invalid-worker"
}
recv($ready)
int $attempts = 0
while (Memory::gcStats()["parked_threads"] == 0 && $attempts < 5000) {
    usleep(1000)
    $attempts = $attempts + 1
}
int $before = Memory::gcStats()["collections"]
Memory::gcCollect()
print(Memory::gcStats()["collections"] > $before)
print(__joss_flash_get("message") === "entry" && __joss_session_last_error() === "")
send($release, true)
print(await($worker) === true)
__joss_http_request_begin()
__joss_flash_put("message", "request")
__joss_http_request_end()
print(__joss_flash_get("message", "cleared") === "cleared")
`
	dir := t.TempDir()
	file := filepath.Join(dir, "http_task_state.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, output, err := wbBuildWithCLI(t, dir, file, "http_task_state", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	for _, cmd := range []*exec.Cmd{
		exec.CommandContext(ctx, wbBuildJossCLI(t), "run", file),
		exec.CommandContext(ctx, binary),
	} {
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "SESSION_DRIVER=")
		out, err := cmd.CombinedOutput()
		got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
		if err != nil || got != "true\ntrue\ntrue\ntrue" {
			t.Fatalf("%v: output %q, error %v", cmd.Args, got, err)
		}
	}
}

func TestNative_HTTPPermitDoesNotPromoteTheRequestArena(t *testing.T) {
	const source = `
JossNativeChannel $gate = new JossNativeChannel(1)
$gate->sendPermit()
__joss_http_request_begin()
string $body = str_repeat("request", 50000)
int $active = Memory::arenaUsed()
$gate->receivePermit()
$gate->sendPermit()
int $beforeReset = Memory::gcStats()["bytes_live"]
int $length = strlen($body)
__joss_http_request_end()
int $afterReset = Memory::gcStats()["bytes_live"]
print($length == 350000 && $active >= $length && $afterReset - $beforeReset < $length)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "http_permit_arena", source)
	if strings.TrimSpace(out) != "true" {
		t.Fatalf("the HTTP gate should leave request pages with the arena: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_ConcurrentAllocationsKeepDistinctValues(t *testing.T) {
	source := `
public func allocateAndVerify(int $start): bool {
	array<string> $values = []
	int $i = 0
	while ($i < 512) {
		$values [] = "allocation:" . strval($start + $i)
		$i = $i + 1
	}
	$i = 0
	while ($i < 512) {
		guard ($values [$i] == ("allocation:" . strval($start + $i))) : { return false }
		$i = $i + 1
	}
	return true
}
var $first = async { return allocateAndVerify(1000) ? 1 : 0 }
var $second = async { return allocateAndVerify(2000) ? 1 : 0 }
bool $main = allocateAndVerify(3000)
bool $firstOK = intval(await($first)) == 1
bool $secondOK = intval(await($second)) == 1
print($main && $firstOK && $secondOK)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "concurrent_allocations", source)
	if strings.TrimSpace(out) != "true" {
		t.Fatalf("concurrent allocations corrupted values: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_ConcurrentAwaitSharesFutureResult(t *testing.T) {
	const source = `
private func result(mixed $task): mixed { return await($task) }
var $origin = async { usleep(500000); return 19 }
var $first = async { return result($origin) }
var $second = async { return result($origin) }
var $third = async { return result($origin) }
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 4 && $tries < 250) {
	usleep(1000)
	$tries = $tries + 1
}
print(Memory::gcStats()["parked_threads"] == 4)
Memory::gcCollect()
print(await($first) === 19 && await($second) === 19 && await($third) === 19 && await($origin) === 19)
print(Memory::gcStats()["thread_handles"] == 0)
`
	exe := buildNativeTestServerExe(t, source, "concurrent_await")
	path := filepath.Join(t.TempDir(), "concurrent_await.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{exe}, {wbBuildJossCLI(t), "run", path}} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput()
		cancel()
		got := strings.ReplaceAll(strings.TrimSpace(string(out)), "\r\n", "\n")
		if err != nil || got != "true\ntrue\ntrue" {
			t.Fatalf("%v: expected each await to return one shared result and close all handles, got %v\n%s", args, err, out)
		}
	}
}

func TestNative_RuntimeGCCollectsWithPublishedWorkerRoots(t *testing.T) {
	src := `
private func worker(bool $useSeconds, int $value): array<mixed> {
	array<mixed> $root = [[str_repeat("parked root ", 20), $value]]
	($useSeconds) ? { sleep(1) } : { usleep(800000) }
	return $root
}
private func discardCycles(): void {
	int $i = 0
	while ($i < 500) {
		array<mixed> $cycle = []
		array_push($cycle, $cycle)
		$i = $i + 1
	}
}
var $first = async {
	var $child = async { return worker(true, 137) }
	return await($child)
}
var $second = async { return worker(false, 219) }
discardCycles()
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 3 && $tries < 250) {
	usleep(1000)
	$tries = $tries + 1
}
print(Memory::gcStats()["parked_threads"] == 3)
int $before = Memory::gcStats()["collections"]
int $freed = Memory::gcCollect()
print($freed > 0 && Memory::gcStats()["collections"] > $before)
mixed $firstRoot = await($first)
mixed $secondRoot = await($second)
print($firstRoot[0][0] === str_repeat("parked root ", 20) && $firstRoot[0][1] === 137 && $secondRoot[0][1] === 219)
print(Memory::gcStats()["parked_threads"] == 0)
`
	stdout, stderr := compileAndRunNativeMemoryProbe(t, "gc_published_worker_roots", src)
	if strings.TrimSpace(stdout) != "true\ntrue\ntrue\ntrue" || stderr != "" {
		t.Fatalf("expected the sleeping and awaiting tasks to publish roots and survive collection, got stdout=%q stderr=%q", stdout, stderr)
	}
}

func TestNative_RuntimeGCWaitsForUnpublishedWorker(t *testing.T) {
	src := `
private func holdRequestArena(): int {
	__joss_http_request_begin()
	array<int> $root = [591]
	usleep(900000)
	int $value = $root[0]
	__joss_http_request_end()
	return $value
}
var $unpublished = async { return holdRequestArena() }
var $parked = async { sleep(1); return 733 }
int $tries = 0
while (Memory::gcStats()["parked_threads"] == 0 && $tries < 250) {
	usleep(1000)
	$tries = $tries + 1
}
int $before = Memory::gcStats()["collections"]
print(Memory::gcStats()["parked_threads"] == 1 && Memory::gcCollect() == 0 && Memory::gcStats()["collections"] == $before)
print(await($unpublished) === 591 && await($parked) === 733)
`
	stdout, stderr := compileAndRunNativeMemoryProbe(t, "gc_unpublished_worker", src)
	if strings.TrimSpace(stdout) != "true\ntrue" || stderr != "" {
		t.Fatalf("expected an unpublished task to defer collection, got stdout=%q stderr=%q", stdout, stderr)
	}
}

func TestNative_RuntimeGCResumesAfterAwait(t *testing.T) {
	source := `
public func buildNoise(): void {
	int $i = 0
	while ($i < 1024) {
		array<mixed> $cycle = []
		array_push($cycle, $cycle)
		$i = $i + 1
	}
}

var $future = async {
	int $during = Memory::gcCollect()
	return {"during": $during, "result": [42, 73]}
}
mixed $result = await($future)
buildNoise()
int $reclaimed = Memory::gcCollect()
print(($result["during"] == 0) && ($reclaimed > 0) && ($result["result"][1] == 73))
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "gc_after_await", source)
	if strings.TrimSpace(out) != "true" {
		t.Fatalf("expected GC to wait for the worker and preserve its result: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_FutureSurvivesRequestArenaReset(t *testing.T) {
	source := `
__joss_http_request_begin()
var $future = async { return 42 }
__joss_http_request_end()
__joss_http_request_begin()
string $body = str_repeat("a", 2048)
int $length = strlen($body)
__joss_http_request_end()
print(($length == 2048) && (intval(await($future)) == 42))
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "future_request_lifetime", source)
	if strings.TrimSpace(out) != "true" {
		t.Fatalf("future did not survive its creating request: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_WorkerAllocationsSurviveRequestReset(t *testing.T) {
	source := `
public class WorkerResult {
	public string $text = ""
}

public func makeWorkerResult(): WorkerResult {
	WorkerResult $result = new WorkerResult()
	$result->text = str_repeat("worker", 329)
	return $result
}
__joss_http_request_begin()
string $requestBody = str_repeat("a", 512)
var $future = async { return makeWorkerResult() }
WorkerResult $result = await($future)
int $requestLength = strlen($requestBody)
__joss_http_request_end()
__joss_http_request_begin()
string $replacement = str_repeat("b", 1024)
int $replacementLength = strlen($replacement)
__joss_http_request_end()
print($requestLength == 512 && $replacementLength == 1024 && $result->text == str_repeat("worker", 329))
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "worker_allocations", source)
	if strings.TrimSpace(out) != "true" {
		t.Fatalf("expected the worker's result to survive reset: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_AsyncRetainsRequestCaptureThroughResetAndGC(t *testing.T) {
	source := `
private func captureFromRequest(string $text, array<string> $values): mixed {
    return async {
        usleep(30000)
        return $text == str_repeat("a", 256) ? $values : []
    }
}
__joss_http_request_begin()
string $body = str_repeat("a", 256)
array<string> $values = [str_repeat("request", 10000)]
mixed $future = captureFromRequest($body, $values)
__joss_http_request_end()
__joss_http_request_begin()
string $newBody = str_repeat("b", 1024)
int $newLength = strlen($newBody)
__joss_http_request_end()
array<string> $result = await($future)
Memory::gcCollect()
print($newLength == 1024 && count($result) == 1)
print($result[0] == str_repeat("request", 10000))
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "future_request_capture", source)
	if got := strings.Join(strings.Fields(out), " "); got != "true true" {
		t.Fatalf("expected the capture and returned data to outlive the request: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_AsyncAfterClosedRequestDoesNotBlockGC(t *testing.T) {
	source := `
__joss_http_request_begin()
string $body = str_repeat("a", 25)
int $length = strlen($body)
__joss_http_request_end()
var $future = async { return 1 }
int $result = intval(await($future))
map<string, int> $before = Memory::gcStats()
Memory::gcCollect()
map<string, int> $after = Memory::gcStats()
print($length == 25 && $result == 1 && $after["collections"] > $before["collections"])
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "async_after_request", source)
	if strings.TrimSpace(out) != "true" {
		t.Fatalf("expected the retained empty arena page to allow GC: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_ExceptionFramesStayOnTheirOwningThread(t *testing.T) {
	source := `
private func raise(string $tag): void {
	throw $tag
}
private func task(string $tag, int $delay): int {
	try {
		usleep($delay)
		raise($tag)
	} catch ($error) {
		return $error == $tag ? 1 : 0
	}
	return 0
}
private func leaveTryInLoop(): bool {
	try {
		int $iteration = 0
		while ($iteration < 2) {
			try {
				$iteration = $iteration + 1
				($iteration == 1) ? { continue }
				break
			} catch ($wrong) {
				return false
			}
		}
		raise("outer")
	} catch ($error) {
		return $error == "outer"
	}
	return false
}
private func nested(int $depth): bool {
	try {
		($depth == 0) ? { raise("bottom") }
		return nested($depth - 1)
	} catch ($error) {
		return $error == "bottom"
	}
}
var $left = async { return task("left", 30000) }
var $right = async { return task("right", 60000) }
print(intval(await($left)) == 1 && intval(await($right)) == 1)
print(leaveTryInLoop())
print(nested(80))
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "concurrent_exception_frames", source)
	if got := strings.Join(strings.Fields(out), " "); got != "true true true" {
		t.Fatalf("expected independent handlers and balanced unwind state: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_RequestArenasAreIsolatedAcrossWorkers(t *testing.T) {
	source := `
private func independentRequest(string $marker): bool {
	int $before = Memory::arenaUsed()
	joss_req_arena_begin()
	string $body = str_repeat($marker, 1600)
	int $during = Memory::arenaUsed()
	int $owned = joss_owned_scope_begin()
	string $retained = str_repeat($marker, 2300)
	bool $scopeAllocated = Memory::arenaUsed() >= 2300
	joss_owned_scope_end($owned)
	usleep(30000)
	bool $valid = $body == str_repeat($marker, 1600) && $retained == str_repeat($marker, 2300)
	joss_owned_scope_destroy($owned)
	joss_req_arena_reset()
	return $before == 0 && $during >= 1600 && Memory::arenaUsed() == 0 && $scopeAllocated && $valid
}
joss_req_arena_begin()
string $parent = str_repeat("parent", 2000)
int $parentBytes = Memory::arenaUsed()
var $left = async { return independentRequest("left") ? 1 : 0 }
var $right = async { return independentRequest("right") ? 1 : 0 }
int $leftResult = intval(await($left))
int $rightResult = intval(await($right))
bool $parentIntact = Memory::arenaUsed() == $parentBytes && strlen($parent) == 12000
joss_req_arena_reset()
print($leftResult == 1 && $rightResult == 1)
print($parentIntact)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/thread_local_request_arenas.joss>", source)
	if got := strings.Join(strings.Fields(out), " "); got != "true true" {
		t.Fatalf("expected request allocations and resets to remain private to their threads: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_GCReleasesPromotedRequestPages(t *testing.T) {
	source := `
private func runRequest(): void {
	__joss_http_request_begin()
	string $body = str_repeat("request", 20000)
	var $future = async { return strlen($body) }
	__joss_http_request_end()
	print(intval(await($future)) == 140000)
}
private func measure(): void {
	runRequest()
	map<string, int> $before = Memory::gcStats()
	int $i = 0
	while ($i < 4) {
		Memory::gcCollect()
		$i = $i + 1
	}
	map<string, int> $after = Memory::gcStats()
	print($after["bytes_released"] > $before["bytes_released"])
	print($after["bytes_reserved"] < $before["bytes_reserved"])
}
measure()
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "future_request_reclaimed", source)
	if got := strings.Join(strings.Fields(out), " "); got != "true true true" {
		t.Fatalf("expected the GC to return unreachable request pages: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_ClosureInstancesKeepDistinctCaptures(t *testing.T) {
	source := `
private func makeAdder(int $captured): mixed {
	return func(int $a, int $b, int $c, int $d, int $e): int {
		return $captured + $a + $b + $c + $d + $e
	}
}
private func taskWithCapture(int $captured): mixed {
	return async { return $captured }
}
mixed $first = makeAdder(100)
mixed $second = makeAdder(200)
print(intval($first(1, 2, 3, 4, 5)) == 115)
print(intval($second(1, 2, 3, 4, 5)) == 215)
print(intval($first(1, 2, 3, 4, 5)) == 115)
array<mixed> $pending = []
int $index = 0
while ($index < 64) {
	$pending [] = taskWithCapture($index + 1)
	$index = $index + 1
}
$index = 0
bool $valid = true
while ($index < count($pending)) {
	$valid = (intval(await($pending[$index])) == $index + 1) && $valid
	$index = $index + 1
}
print($valid)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "closure_instances", source)
	if got := strings.Join(strings.Fields(out), " "); got != "true true true true" {
		t.Fatalf("expected each closure instance to retain its own captures: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_GCReleasesUnawaitedThreadHandles(t *testing.T) {
	source := `
public func startAndForget(): void {
	int $i = 0
	while ($i < 64) {
		var $future = async { return 1 }
		$i = $i + 1
	}
}
public func clearPriorStack(): void {
	array<int> $temporary = [1, 2, 3]
	int $i = 0
	while ($i < 16) {
		$temporary [0] = $i
		$i = $i + 1
	}
}
startAndForget()
map<string, int> $before = Memory::gcStats()
int $reclaimed = 0
int $attempts = 0
while ($reclaimed == 0 && $attempts < 100) {
	usleep(1000)
	clearPriorStack()
	$reclaimed = Memory::gcCollect()
	$attempts = $attempts + 1
}
map<string, int> $after = Memory::gcStats()
var $next = async { return 42 }
int $result = intval(await($next))
map<string, int> $joined = Memory::gcStats()
print($before["thread_handles"] == 0)
print($reclaimed > 0 && $after["thread_handles"] == 0)
print($result == 42 && $joined["thread_handles"] == 0)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "future_handle_lifetime", source)
	if got := strings.Join(strings.Fields(out), " "); got != "true true true" {
		t.Fatalf("expected collected and awaited futures to release native resources: stdout=%q stderr=%q", out, stderr)
	}
}

func TestNative_GoKeywordFireAndForgetAndHandle(t *testing.T) {
	source := `
public class Worker {
	public func notify(channel<string> $ch, string $msg): void {
		send($ch, $msg)
	}
	public static func notifyStatic(channel<string> $ch, string $msg): void {
		send($ch, $msg)
	}
}

public func notify(channel<string> $ch, string $msg): void {
	send($ch, $msg)
}

public func failingTask(channel<bool> $done): void {
	send($done, true)
	throw "boom-go"
}

public func compute(int $n): int {
	return $n * 2
}

public func waiter(channel<int> $blockCh): int {
	recv($blockCh)
	return 99
}

public func consumeOwn(own<int> $v): int {
	int $val = move $v
	return $val
}

channel<string> $ch = make_chan(4)
Worker $obj = new Worker()
go notify($ch, "fn")
go $obj->notify($ch, "obj")
go Worker::notifyStatic($ch, "static")
go {
	send($ch, "blk")
}

int $i = 0
while ($i < 4) {
	print("MSG:" . strval(recv($ch)))
	$i = $i + 1
}

channel<bool> $done = make_chan(1)
go failingTask($done)
recv($done)
usleep(50000)
print("alive")

var $t1 = go compute(21)
print("T1:" . strval(await $t1))

var $t2 = go compute(10)
print("T2:" . strval($t2->wait()))

channel<int> $blockCh = make_chan()
var $t3 = go waiter($blockCh)
usleep(20000)
cancel($t3)
try {
	$t3->wait()
	print("CANCEL:MISS")
} catch ($e) {
	print("CANCEL:" . strval($e))
}

own<int> $x = 42
var $t4 = go consumeOwn(move $x)
print("T4:" . strval(await $t4))
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "go_keyword.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, buildOut, err := wbBuildWithCLI(t, workDir, file, "go_keyword", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, buildOut)
	}
	joss := wbBuildJossCLI(t)
	runs := []struct {
		name string
		bin  string
		args []string
	}{
		{name: "jit", bin: joss, args: []string{"run", file}},
		{name: "aot", bin: binary, args: nil},
	}
	for _, run := range runs {
		t.Run(run.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, run.bin, run.args...)
			cmd.Dir = workDir
			var stdoutBuf, stderrBuf bytes.Buffer
			cmd.Stdout = &stdoutBuf
			cmd.Stderr = &stderrBuf
			if err := cmd.Run(); err != nil {
				t.Fatalf("%v: exit error %v (%v)\nstdout:\n%s\nstderr:\n%s", cmd.Args, err, ctx.Err(), stdoutBuf.String(), stderrBuf.String())
			}
			stdout := strings.ReplaceAll(stdoutBuf.String(), "\r\n", "\n")
			stderr := strings.ReplaceAll(stderrBuf.String(), "\r\n", "\n")
			for _, msg := range []string{"MSG:fn", "MSG:obj", "MSG:static", "MSG:blk"} {
				if count := strings.Count(stdout, msg+"\n"); count != 1 {
					t.Fatalf("expected %q exactly once in stdout, got %d\nstdout:\n%s\nstderr:\n%s", msg, count, stdout, stderr)
				}
			}
			for _, want := range []string{"alive\n", "T1:42\n", "T2:20\n", "T4:42\n"} {
				if !strings.Contains(stdout, want) {
					t.Fatalf("expected %q in stdout\nstdout:\n%s\nstderr:\n%s", want, stdout, stderr)
				}
			}
			if !strings.Contains(stdout, "CANCEL:") || !strings.Contains(stdout, "ExecutionCancelled") {
				t.Fatalf("expected cancelled wait error in stdout\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
			if !strings.Contains(stderr, "[JOSS-TASK-ERR]") || !strings.Contains(stderr, "boom-go") {
				t.Fatalf("expected [JOSS-TASK-ERR] and boom-go in stderr\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
			}
		})
	}
}
