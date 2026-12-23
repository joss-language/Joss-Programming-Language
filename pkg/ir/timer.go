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

var posixTimerLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedUnits("POSIX timer", map[string]bool{posixTimerSource: true, pagesSource: true}, analyzer.NewEnvironment(), std.GetStdlibUnitsForTarget("linux", "amd64"))
})

func LinkPOSIXTimer(prog *Program) (*Program, error) {
	return linkRuntimeGroup(prog, posixTimerLibrary, runtimeEntry{"__joss_posix_timer_wait", posixTimerSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}})
}

var timerLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	for name, kind := range map[string]typesystem.Kind{"is_float": typesystem.Bool, "is_int": typesystem.Bool, "intval": typesystem.Int, "floatval": typesystem.Float} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
	}
	return prepareEmbeddedLibrary("timer", map[string]bool{timerSource: true}, env)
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
const taskTimerSource = "<std/date/task_timer.joss>"

var taskTimerLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedLibrary("task timer", map[string]bool{taskTimerSource: true, timerQueueSource: true, "<std/system/events.joss>": true}, analyzer.NewEnvironment())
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
	return linkRuntimeFunction(prog, "__joss_task_delay", taskTimerSource, taskTimerLibrary, TypeI64, TypeI64)
}
