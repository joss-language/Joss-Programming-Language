package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const capacitySource = "<std/system/worker_capacity.joss>"

const workerContextSource = "<std/system/worker_context.joss>"
const workerPoolSource = "<std/system/worker_pool.joss>"
const workerTasksSource = "<std/system/worker_tasks.joss>"
const workerTimerSource = "<std/system/worker_timer.joss>"

func workerContextPlatform(osName string) string {
	if osName == "windows" {
		return "<std/sys/worker_context.windows.joss>"
	}
	return "<std/sys/worker_context.posix.joss>"
}

func LinkWorkerContext(prog *Program, osName, arch string) (*Program, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := capacityLibraries[osName+"/"+arch]
	if prepare == nil {
		return nil, fmt.Errorf("unknown worker context target %s/%s", osName, arch)
	}
	source := workerContextPlatform(osName)
	return linkRuntimeGroup(prog, prepare,
		runtimeEntry{"__joss_task_submit", workerTasksSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_task_run", workerTasksSource, TypeI64, []Type{TypeI64}},
		runtimeEntry{"__joss_task_checkpoint", workerTasksSource, TypeVoid, nil},
		runtimeEntry{"__joss_task_cancel_release", workerTasksSource, TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_task_park", workerTasksSource, TypeVoid, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_task_await", workerTasksSource, TypeI64, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_sched_submit", schedulerSubmitSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_sched_queue_push", schedulerQueueSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_sched_queue_pop", schedulerQueueSource, TypeI64, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_sched_worker_action", schedulerPolicySource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_future_finish", futureWaitSource, TypeVoid, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_future_read", futureWaitSource, TypeI64, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_future_wait", futureWaitSource, TypeVoid, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_channel_wait_event", "<std/system/events.joss>", TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_future_subscribe", futureWaitSource, TypeI64, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_future_unsubscribe", futureWaitSource, TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_future_notify", futureWaitSource, TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_pool_start", workerPoolSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_pool_bind", workerPoolSource, TypeBool, []Type{TypeI64}},
		runtimeEntry{"__joss_pool_stop", workerPoolSource, TypeBool, []Type{TypeI64}},
		runtimeEntry{"__joss_pool_wait", workerPoolSource, TypeBool, []Type{TypeI64}},
		runtimeEntry{"__joss_pool_signal", workerPoolSource, TypeBool, []Type{TypeI64}},
		runtimeEntry{"__joss_pool_wake", workerPoolSource, TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_worker_launch", source, TypeI64, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_worker_join", source, TypeBool, []Type{TypeI64}},
		runtimeEntry{"__joss_worker_key_new", source, TypeI64, nil},
		runtimeEntry{"__joss_worker_key_free", source, TypeBool, []Type{TypeI64}},
		runtimeEntry{"__joss_worker_context_set", source, TypeBool, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_worker_context_get", source, TypeI64, []Type{TypeI64}},
		runtimeEntry{"__joss_worker_slot", workerContextSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_worker_cancel_address", workerContextSource, TypeI64, []Type{TypeI64}})
}

func newCapacityLibrary(osName, arch string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		paths := map[string]bool{capacitySource: true, "<std/sys/worker_capacity." + osName + ".joss>": true}
		paths[workerContextSource] = true
		paths[workerPoolSource] = true
		paths[workerTasksSource] = true
		paths["<std/mem/request_arena.joss>"] = true
		paths[workerTimerSource] = true
		paths[timerQueueSource] = true
		paths[schedulerSubmitSource] = true
		paths[schedulerQueueSource] = true
		paths[schedulerPolicySource] = true
		paths[futureWaitSource] = true
		paths[futureCancelSource] = true
		paths[pagesSource] = true
		paths[schedulerEventsSource] = true
		paths["<std/system/events.joss>"] = true
		paths[workerContextPlatform(osName)] = true
		if osName == "windows" {
			paths["<std/sys/win32.joss>"] = true
			paths[windowsEventSource] = true
		} else {
			paths[posixEventSource] = true
			paths[posixClockSource] = true
		}
		env := analyzer.NewEnvironment()
		env.Builtins["intval"] = analyzer.Callable{Name: "intval", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		env.Builtins["floatval"] = analyzer.Callable{Name: "floatval", ReturnType: typesystem.Type{Kind: typesystem.Float}, Variadic: true}
		env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		if osName == "linux" {
			paths["<std/sys/worker_capacity.linux-"+arch+".joss>"] = true
			env.Builtins["__joss_syscall"] = analyzer.Callable{Name: "__joss_syscall", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		}
		return prepareEmbeddedUnits("worker capacity", paths, env, std.GetStdlibUnitsForTarget(osName, arch))
	})
}

var capacityLibraries = map[string]func() (*analyzer.PreparedProgram, error){
	"linux/amd64":   newCapacityLibrary("linux", "amd64"),
	"linux/arm64":   newCapacityLibrary("linux", "arm64"),
	"windows/amd64": newCapacityLibrary("windows", "amd64"),
	"windows/arm64": newCapacityLibrary("windows", "arm64"),
	"darwin/amd64":  newCapacityLibrary("darwin", "amd64"),
	"darwin/arm64":  newCapacityLibrary("darwin", "arm64"),
}

// LinkWorkerCapacity also supports IR-only programs. Check every helper
// independently, including the target of an already linked call.
func LinkWorkerCapacity(prog *Program, osName, arch string) (*Program, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := capacityLibraries[osName+"/"+arch]
	if prepare == nil {
		return nil, fmt.Errorf("unknown worker capacity target %s/%s", osName, arch)
	}
	entries := []runtimeEntry{
		{"__joss_worker_capacity", capacitySource, TypeI64, []Type{TypeI64}},
		{"__joss_worker_query", "<std/sys/worker_capacity." + osName + ".joss>", TypeI64, []Type{TypeI64}},
	}
	if osName != "darwin" {
		entries = append(entries, runtimeEntry{"__joss_affinity_bits", capacitySource, TypeI64, []Type{TypeI64}})
	}
	if osName == "linux" {
		entries = append(entries, runtimeEntry{"__joss_worker_affinity", "<std/sys/worker_capacity.linux-" + arch + ".joss>", TypeI64, []Type{TypeI64, TypeI64}})
	}
	return linkRuntimeGroup(prog, prepare, entries...)
}
