package ir

import (
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const schedulerSubmitSource = "<std/mem/scheduler_submit.joss>"
const schedulerQueueSource = "<std/mem/scheduler_queue.joss>"
const schedulerPolicySource = "<std/system/scheduler.joss>"

var schedulerLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedLibrary("scheduler", map[string]bool{schedulerQueueSource: true, schedulerPolicySource: true, schedulerSubmitSource: true, schedulerEventsSource: true, pagesSource: true}, analyzer.NewEnvironment())
})

// LinkScheduler supplies missing hooks to direct IR users and verifies
// owners already retained by the analyzer. Both paths use the same Joss.
func LinkScheduler(prog *Program) (*Program, error) {
	queue, err := linkRuntimeGroup(prog, schedulerLibrary,
		runtimeEntry{"__joss_sched_submit", schedulerSubmitSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_sched_queue_push", schedulerQueueSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_sched_queue_pop", schedulerQueueSource, TypeI64, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_sched_stack_pool", schedulerQueueSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_sched_worker_action", schedulerPolicySource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
	)
	if err != nil {
		return nil, err
	}
	return linkRuntimeGroup(queue, futureWaitLibrary,
		runtimeEntry{"__joss_future_finish", futureWaitSource, TypeVoid, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_future_read", futureWaitSource, TypeI64, []Type{TypeI64, TypeI64}},
	)
}

func LinkChannelRegistration(prog *Program) (*Program, error) {
	return linkRuntimeGroup(prog, futureWaitLibrary,
		runtimeEntry{"__joss_channel_event_register", futureWaitSource, TypeBool, []Type{TypeI64}},
		runtimeEntry{"__joss_future_wait_update", futureWaitSource, TypeI64, []Type{TypeI64, TypeI64}},
	)
}

const futureControlSource = "<std/mem/future_control.joss>"
const futureCancelSource = "<std/mem/future_cancel.joss>"

var futureCancelLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	return prepareEmbeddedLibrary("future cancellation", map[string]bool{futureCancelSource: true, futureControlSource: true, futureWaitSource: true, "<std/mem/byte_view.joss>": true, "<std/system/events.joss>": true}, env)
})

func LinkFutureCancellation(prog *Program) (*Program, error) {
	return linkRuntimeGroup(prog, futureCancelLibrary, futureFindEntry(),
		runtimeEntry{"__joss_future_for_cancel", futureCancelSource, TypeI64, []Type{TypeI64, TypeI64}})
}

func futureFindEntry() runtimeEntry {
	return runtimeEntry{"__joss_future_find", futureCancelSource, TypeI64, []Type{TypeI64, TypeI64}}
}

func LinkFutureCheck(prog *Program) (*Program, error) {
	return linkRuntimeGroup(prog, futureWaitLibrary, futureFindEntry(),
		runtimeEntry{"__joss_future_checked", futureWaitSource, TypeI64, []Type{TypeI64}})
}

// A program without async cannot hold a Future. It still needs the same
// invalid-argument diagnostic, but no queue or platform wakeup symbols.
func LinkFutureCancelRequest(prog *Program, tasks bool) (*Program, error) {
	entries := []runtimeEntry{{"__joss_future_invalid", futureControlSource, TypeVoid, nil}}
	if tasks {
		entries = append(entries, futureFindEntry(),
			runtimeEntry{"__joss_future_cancel", futureControlSource, TypeVoid, []Type{TypeI64, TypeI64}},
			runtimeEntry{"__joss_future_for_cancel", futureCancelSource, TypeI64, []Type{TypeI64, TypeI64}},
		)
	}
	return linkRuntimeGroup(prog, futureCancelLibrary, entries...)
}

// LinkFutureDetached links detached Future teardown and stderr reporting owners.
func LinkFutureDetached(prog *Program) (*Program, error) {
	return linkRuntimeGroup(prog, futureCancelLibrary,
		runtimeEntry{"__joss_future_detach", futureControlSource, TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_future_report_detached", futureControlSource, TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_future_report_aborted", futureControlSource, TypeVoid, nil},
		runtimeEntry{"__joss_future_write_stderr", futureControlSource, TypeVoid, []Type{TypeI64, TypeI64}},
	)
}

// LinkFutureAbortReport links only the allocation-free runtime-abort stderr writer.
func LinkFutureAbortReport(prog *Program) (*Program, error) {
	return linkRuntimeGroup(prog, futureCancelLibrary,
		runtimeEntry{"__joss_future_report_aborted", futureControlSource, TypeVoid, nil},
		runtimeEntry{"__joss_future_write_stderr", futureControlSource, TypeVoid, []Type{TypeI64, TypeI64}},
	)
}

const futureIOSource = "<std/mem/future_io.joss>"

var futureIOLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedLibrary("future I/O", map[string]bool{futureIOSource: true}, analyzer.NewEnvironment())
})

func LinkFutureIO(prog *Program) (*Program, error) {
	return linkRuntimeFunction(prog, "__joss_future_io_update", futureIOSource, futureIOLibrary, TypeI64, TypeI64, TypeI64)
}

const futureWaitSource = "<std/mem/future_wait.joss>"

var futureWaitLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	return prepareEmbeddedLibrary("future wait", map[string]bool{futureWaitSource: true, futureCancelSource: true, "<std/system/events.joss>": true}, env)
})

// LinkFutureWait selects only operations required by the scheduler.
func LinkFutureWait(prog *Program, completion, registration bool) (*Program, error) {
	var entries []runtimeEntry
	if completion {
		entries = append(entries,
			runtimeEntry{"__joss_future_wait", futureWaitSource, TypeVoid, []Type{TypeI64, TypeI64}},
			runtimeEntry{"__joss_channel_wait_event", "<std/system/events.joss>", TypeVoid, []Type{TypeI64}},
			runtimeEntry{"__joss_future_subscribe", futureWaitSource, TypeI64, []Type{TypeI64, TypeI64}},
			runtimeEntry{"__joss_future_unsubscribe", futureWaitSource, TypeVoid, []Type{TypeI64}},
			runtimeEntry{"__joss_future_notify", futureWaitSource, TypeVoid, []Type{TypeI64}},
		)
	}
	if registration {
		entries = append(entries, runtimeEntry{"__joss_future_wait_update", futureWaitSource, TypeI64, []Type{TypeI64, TypeI64}})
	}
	return linkRuntimeGroup(prog, futureWaitLibrary, entries...)
}

func channelEventLibrary(osName, source string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		paths := map[string]bool{source: true}
		env := analyzer.NewEnvironment()
		if osName == "windows" {
			paths["<std/sys/win32.joss>"] = true
		} else {
			env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		}
		return prepareEmbeddedUnits("channel events", paths, env, std.GetStdlibUnitsForTarget(osName, "amd64"))
	})
}

const windowsEventSource = "<std/sys/channel_events.windows.joss>"
const posixEventSource = "<std/sys/channel_events.posix.joss>"
const linuxPipeSource = "<std/sys/channel_pipe.linux.joss>"
const darwinPipeSource = "<std/sys/channel_pipe.darwin.joss>"
const posixABISource = "<std/sys/abi.posix.joss>"

var linuxPipeLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	env.Builtins["__joss_syscall"] = analyzer.Callable{Name: "__joss_syscall", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	return prepareEmbeddedUnits("Linux channel pipe", map[string]bool{linuxPipeSource: true, posixABISource: true}, env, std.GetStdlibUnitsForTarget("linux", "amd64"))
})

func LinkLinuxPipe(prog *Program) (*Program, error) {
	return linkRuntimeGroup(prog, linuxPipeLibrary,
		runtimeEntry{"__joss_pipe_create", linuxPipeSource, TypeI64, []Type{TypeI64}},
		runtimeEntry{"__joss_pipe_wait", linuxPipeSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_pipe_write", linuxPipeSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_pipe_close", linuxPipeSource, TypeI64, []Type{TypeI64}},
	)
}

var darwinPipeLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	for _, name := range []string{"__joss_binary_length", "__joss_bit_and"} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	}
	paths := map[string]bool{darwinPipeSource: true, "<std/mem/byte_view.joss>": true}
	return prepareEmbeddedUnits("Darwin channel pipe", paths, env, std.GetStdlibUnitsForTarget("darwin", "amd64"))
})

func LinkDarwinPipe(prog *Program) (*Program, error) {
	return linkRuntimeGroup(prog, darwinPipeLibrary,
		runtimeEntry{"__joss_pipe_wait", darwinPipeSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_pipe_write", darwinPipeSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_mem_read_u32_le", "<std/mem/byte_view.joss>", TypeI64, []Type{TypeI64}})
}

var windowsEvents = channelEventLibrary("windows", windowsEventSource)
var posixEvents = channelEventLibrary("linux", posixEventSource)

func LinkChannelEvents(prog *Program, osName string) (*Program, error) {
	source, prepare := posixEventSource, posixEvents
	if osName == "windows" {
		source, prepare = windowsEventSource, windowsEvents
	}
	return linkRuntimeGroup(prog, prepare,
		runtimeEntry{"__joss_channel_event_new", source, TypeI64, nil},
		runtimeEntry{"__joss_channel_event_wait", source, TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_channel_event_signal", source, TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_channel_event_destroy", source, TypeVoid, []Type{TypeI64}},
	)
}
