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

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

// Replace only the scheduling primitives. The production worker must remove
// the timer and unregister the event before recycling it or throwing.
func TestTaskTimerLifetime(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "date", "task_timer.joss"))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(data), "}")
	if !ok {
		t.Fatal("missing task timer externs")
	}
	source := strings.NewReplacer("__joss_", "probe_", "joss_channel_event_", "event_", "unsafe {", "(true) ? {").Replace(body) + `
public class TimerTrace {
    public static int $cancelAt = 0
    public static int $step = 0
}
private func event_register(int $event): bool {
    echo $event
    TimerTrace::$step = TimerTrace::$step + 1
    return TimerTrace::$cancelAt == 0 || TimerTrace::$step < TimerTrace::$cancelAt
}
private func event_new(): int {
    echo "new"
    return TimerTrace::$cancelAt == 4 ? 0 : 7
}
private func probe_timer_enqueue(int $event, int $ns): int { echo "add" echo $event echo $ns return TimerTrace::$cancelAt == 5 ? 0 : 1 }
private func event_wait(int $event): void { echo "wait" echo $event }
private func probe_timer_cancel(int $event): void { echo "remove" echo $event }
private func event_destroy(int $event): void { echo "destroy" echo $event }
echo probe_task_delay(0)
int $i = 0
while ($i < 6) {
    TimerTrace::$step = 0
    TimerTrace::$cancelAt = $i
    try { echo probe_task_delay(13) } catch ($failure) { echo $failure }
    $i++
}
`
	const cancelled = "ExecutionCancelled: task cancelled "
	const waited = "0 new 7 add 7 13 wait 7 remove 7 0 destroy 7 "
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "0 0 "+waited+"0 0 "+cancelled+"0 new 7 0 destroy 7 "+cancelled+waited+cancelled+"0 new unable to allocate a task wait event 0 new 7 add 7 13 0 destroy 7 unable to start task timer")
}

func TestSynchronousTimerStaticELF(t *testing.T) {
	const source = "usleep(0)\nusleep(500)\nsleep(0.001)\nprint(\"timer\")"
	for _, target := range []backend.Target{
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}, {OS: "android", Arch: "arm64"},
	} {
		t.Run(target.DashString(), func(t *testing.T) {
			program := lowerTestProgram(t, source, "sync_timer", target, true)
			res, err := backend.BuildProgram(program, backend.BuildOptions{
				Target: target, Backend: backend.BackendNative, OutputPath: filepath.Join(t.TempDir(), "timer"),
			})
			if err != nil {
				t.Fatal(err)
			}
			assertStaticELF(t, res.OutputPath)
		})
	}
}

func TestTaskTimerTargetMatrix(t *testing.T) {
	const source = `var $worker = async { usleep(1000) return 7 }
cancel($worker)
try { echo await($worker) } catch ($err) { echo $err }`
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.DashString(), func(t *testing.T) {
			prog := lowerTestProgram(t, source, "task_timer", target, true)
			_, listing, err := backend.SelectCodeEmitter(target, false).Compile(prog)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(listing, "fn___joss_task_delay:") || !strings.Contains(listing, "fn___joss_timer_insert:") || !strings.Contains(listing, "fn___joss_timer_remove:") || !strings.Contains(listing, "fn___joss_timer_take_due:") || strings.Contains(listing, "__joss_task_timer_platform:") {
				t.Fatal("worker wait must use the Joss task timer")
			}
		})
	}
}

// Leave room for a worker and its task stack, but not another 8 MiB pthread.
func TestTaskTimerStartFailure(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("requires Linux AMD64 pthread stack limits")
	}
	const source = `try {
    var $worker = async { usleep(5000) return 42 }
    print(await($worker))
} catch ($error) { print(strval($error)) }
print(Memory::gcStats()["active_threads"] == 0)
print(Memory::gcStats()["thread_handles"] == 0)
`
	exe := buildNativeTestServerExe(t, source, "timer_start_failure")
	for _, tc := range []struct{ limit, want string }{
		{"16384", "unable to start task timer\ntrue\ntrue\n"},
		{"32768", "42\ntrue\ntrue\n"},
	} {
		t.Run(tc.limit, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "sh", "-c", `ulimit -s 8192 && ulimit -v "$1" && exec "$2"`, "sh", tc.limit, exe).CombinedOutput()
			if err != nil || string(out) != tc.want {
				t.Fatalf("timer startup: %v, output %q", err, out)
			}
		})
	}
}
