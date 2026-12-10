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
			// 64 * 150ms serially would take 9.6s; concurrent M:N timer should finish well under 3s.
			if elapsed > 4*time.Second {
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
	if policy := irProg.Functions["__joss_sched_worker_action"]; policy == nil || policy.SourceFile != "<std/system/scheduler.joss>" {
		t.Fatal("async must retain the standard library worker policy through lowering")
	}
	for _, name := range []string{"__joss_sched_queue_push", "__joss_sched_queue_pop"} {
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
