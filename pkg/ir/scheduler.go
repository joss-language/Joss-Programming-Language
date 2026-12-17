package ir

import (
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

const schedulerQueueSource = "<std/mem/scheduler_queue.joss>"
const schedulerPolicySource = "<std/system/scheduler.joss>"

var schedulerLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedLibrary("scheduler", map[string]bool{schedulerQueueSource: true, schedulerPolicySource: true}, analyzer.NewEnvironment())
})

// LinkScheduler supplies missing hooks to direct IR users and verifies
// owners already retained by the analyzer. Both paths use the same Joss.
func LinkScheduler(prog *Program) (*Program, error) {
	queue, err := linkRuntimeFunction(prog, "__joss_sched_queue_push", schedulerQueueSource, schedulerLibrary, TypeI64, TypeI64, TypeI64, TypeI64, TypeI64)
	if err != nil {
		return nil, err
	}
	queue, err = linkRuntimeFunction(queue, "__joss_sched_queue_pop", schedulerQueueSource, schedulerLibrary, TypeI64, TypeI64, TypeI64)
	if err != nil {
		return nil, err
	}
	queue, err = linkRuntimeFunction(queue, "__joss_sched_stack_pool", schedulerQueueSource, schedulerLibrary, TypeI64, TypeI64, TypeI64, TypeI64)
	if err != nil {
		return nil, err
	}
	return linkRuntimeFunction(queue, "__joss_sched_worker_action", schedulerPolicySource, schedulerLibrary, TypeI64, TypeI64, TypeI64, TypeI64)
}

const futureCancelSource = "<std/mem/future_cancel.joss>"

var futureCancelLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	return prepareEmbeddedLibrary("future cancellation", map[string]bool{futureCancelSource: true}, env)
})

func LinkFutureCancellation(prog *Program) (*Program, error) {
	return linkRuntimeFunction(prog, "__joss_future_for_cancel", futureCancelSource, futureCancelLibrary, TypeI64, TypeI64, TypeI64)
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
	return prepareEmbeddedLibrary("future wait", map[string]bool{futureWaitSource: true, "<std/system/events.joss>": true}, analyzer.NewEnvironment())
})

// LinkFutureWait selects only operations required by the scheduler.
func LinkFutureWait(prog *Program, completion, registration bool) (*Program, error) {
	var err error
	if completion {
		prog, err = linkRuntimeFunction(prog, "__joss_future_subscribe", futureWaitSource, futureWaitLibrary, TypeI64, TypeI64, TypeI64)
		if err != nil {
			return nil, err
		}
		for _, name := range []string{"__joss_future_unsubscribe", "__joss_future_notify"} {
			prog, err = linkRuntimeFunction(prog, name, futureWaitSource, futureWaitLibrary, TypeVoid, TypeI64)
			if err != nil {
				return nil, err
			}
		}
	}
	if registration {
		return linkRuntimeFunction(prog, "__joss_future_wait_update", futureWaitSource, futureWaitLibrary, TypeI64, TypeI64, TypeI64)
	}
	return prog, nil
}
