package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const timerSource = "<std/date/timer.joss>"

const posixTimerSource = "<std/sys/timer.posix.joss>"

func timerSleepSource(osName string) string { return "<std/sys/timer." + osName + ".joss>" }

func posixTimerLibrary(osName string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		paths := map[string]bool{posixTimerSource: true, pagesSource: true, timerSleepSource(osName): true}
		env := analyzer.NewEnvironment()
		if osName == "linux" {
			paths[posixABISource] = true
			env.Builtins["__joss_syscall"] = analyzer.Callable{Name: "__joss_syscall", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		}
		return prepareEmbeddedUnits("POSIX timer", paths, env, std.GetStdlibUnitsForTarget(osName, "amd64"))
	})
}

var posixTimerLibraries = map[string]func() (*analyzer.PreparedProgram, error){
	"linux":  posixTimerLibrary("linux"),
	"darwin": posixTimerLibrary("darwin"),
}

func LinkPOSIXTimer(prog *Program, osName, arch string) (*Program, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := posixTimerLibraries[osName]
	if prepare == nil || (arch != "amd64" && arch != "arm64") {
		return nil, fmt.Errorf("no POSIX timer ABI for %s/%s", osName, arch)
	}
	return linkRuntimeGroup(prog, prepare,
		runtimeEntry{"__joss_posix_timer_wait", posixTimerSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_timer_sleep", timerSleepSource(osName), TypeI64, []Type{TypeI64, TypeI64}})
}

func timerEnvironment() analyzer.Environment {
	env := analyzer.NewEnvironment()
	for name, kind := range map[string]typesystem.Kind{"is_float": typesystem.Bool, "is_int": typesystem.Bool, "intval": typesystem.Int, "floatval": typesystem.Float} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
	}
	return env
}

var timerLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedLibrary("timer", map[string]bool{timerSource: true}, timerEnvironment())
})

// EmitTimers resolves the time units once in Joss, even for direct IR inputs.
func EmitTimers(prog *Program, seconds, micros bool, label func(string), emit func(*Function) error) error {
	if !seconds && !micros {
		return nil
	}
	prepared, err := timerLibrary()
	if err != nil {
		return err
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[timerSource] = true
	entries := []struct {
		enabled     bool
		name, alias string
		result      Type
		params      []Type
	}{
		{true, "__joss_wait_nanos", "", TypeI64, []Type{TypeI64}},
		{true, "__joss_delay_nanos", "", TypeI64, []Type{TypeMixed, TypeI64, TypeI64}},
		{seconds, "__joss_sleep_seconds", "sleep", TypeMixed, []Type{TypeMixed}},
		{micros, "__joss_sleep_micros", "usleep", TypeMixed, []Type{TypeMixed}},
	}
	for _, entry := range entries {
		if !entry.enabled {
			continue
		}
		if prog.Functions[entry.name] != nil || prog.Functions["fn_"+entry.name] != nil ||
			prog.Functions["joss_timer_wait"] != nil || (entry.alias != "" && (prog.Functions[entry.alias] != nil || prog.Functions["fn_"+entry.alias] != nil)) {
			return fmt.Errorf("reserved timer symbol for %s", entry.name)
		}
		graph.LiveFunctions[entry.name] = true
	}
	lib, err := LowerAndVerify(prepared, "timer", graph)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.enabled {
			continue
		}
		f := lib.Functions[entry.name]
		if f == nil || f.SourceFile != timerSource || len(f.Params) != len(entry.params) || !f.ReturnType.Equal(entry.result) {
			return fmt.Errorf("invalid timer ABI for %s", entry.name)
		}
		for i, typ := range entry.params {
			if !f.Params[i].Type().Equal(typ) {
				return fmt.Errorf("invalid timer argument for %s", entry.name)
			}
		}
		if entry.alias != "" {
			label("fn_" + entry.alias)
		}
		if err := emit(f); err != nil {
			return err
		}
	}
	return nil
}

const timerQueueSource = "<std/date/timer_queue.joss>"

func LinkWorkerTimer(prog *Program, osName, arch string) (*Program, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := capacityLibraries[osName+"/"+arch]
	if prepare == nil {
		return nil, fmt.Errorf("unknown worker timer target %s/%s", osName, arch)
	}
	platform := workerContextPlatform(osName)
	clock, event := platform, posixEventSource
	if osName == "windows" {
		clock, event = windowsEventSource, windowsEventSource
	}
	entries := []runtimeEntry{
		{"__joss_timer_service", workerTimerSource, TypeI64, []Type{TypeI64}},
		{"__joss_timer_add", workerTimerSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		{"__joss_timer_withdraw", workerTimerSource, TypeVoid, []Type{TypeI64, TypeI64}},
		{"__joss_timer_stop", workerTimerSource, TypeBool, []Type{TypeI64}},
		{"__joss_worker_clock", clock, TypeI64, []Type{TypeI64}},
		{"__joss_worker_timeout", event, TypeBool, []Type{TypeI64, TypeI64}},
		{"__joss_worker_launch", platform, TypeI64, []Type{TypeI64, TypeI64}},
		{"__joss_worker_join", platform, TypeBool, []Type{TypeI64}},
	}
	if osName != "windows" {
		entries = append(entries, runtimeEntry{"__joss_posix_monotonic", posixClockSource, TypeI64, []Type{TypeI64, TypeI64}})
	}
	for _, name := range []string{"__joss_timer_insert", "__joss_timer_remove", "__joss_timer_take_due"} {
		entries = append(entries, runtimeEntry{name, timerQueueSource, TypeI64, []Type{TypeI64, TypeI64}})
	}
	return linkRuntimeGroup(prog, prepare, entries...)
}

const taskTimerSource = "<std/date/task_timer.joss>"
const workerDelaySource = "<std/date/worker_delay.joss>"

var taskTimerLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedLibrary("task timer", map[string]bool{timerSource: true, taskTimerSource: true, workerDelaySource: true, timerQueueSource: true, "<std/system/events.joss>": true}, timerEnvironment())
})

// LinkTaskTimer retains the event owner only for a program that can park a
// scheduled worker. A synchronous sleep goes directly to the platform wait.
func LinkTaskTimer(prog *Program) (*Program, error) {
	for _, name := range []string{"__joss_timer_insert", "__joss_timer_remove", "__joss_timer_take_due"} {
		linked, err := linkRuntimeFunction(prog, name, timerQueueSource, taskTimerLibrary, TypeI64, TypeI64, TypeI64)
		if err != nil {
			return nil, err
		}
		prog = linked
	}
	return linkRuntimeGroup(prog, taskTimerLibrary,
		runtimeEntry{"__joss_task_delay", taskTimerSource, TypeI64, []Type{TypeI64}},
		runtimeEntry{"__joss_worker_delay", workerDelaySource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_entry_wait", workerDelaySource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}})
}
