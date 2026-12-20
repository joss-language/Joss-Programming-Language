package ir

import "testing"

func TestSchedulerDirectIR(t *testing.T) {
	p := NewProgram("jobs")
	linked, err := LinkScheduler(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(linked.Functions) != 6 {
		t.Fatal("scheduler linkage must be isolated")
	}
	for _, name := range []string{"__joss_future_finish", "__joss_future_read"} {
		if fn := linked.Functions[name]; fn == nil || fn.SourceFile != futureWaitSource {
			t.Fatalf("unexpected owner for %s", name)
		}
	}
	if again, err := LinkScheduler(linked); err != nil || again != linked {
		t.Fatalf("relink: %v", err)
	}
	for _, name := range []string{"__joss_sched_queue_pop", "__joss_sched_queue_push", "__joss_sched_worker_action", "__joss_sched_stack_pool", "__joss_future_read", "__joss_future_finish"} {
		if linked.Functions[name] == nil {
			t.Fatalf("missing %s", name)
		}
		for _, symbol := range []string{name, "fn_" + name} {
			p.Functions[symbol] = NewFunction(symbol, TypeI64)
			if _, err := LinkScheduler(p); err == nil {
				t.Fatalf("accepted forged %s", symbol)
			}
			delete(p.Functions, symbol)
		}
	}
}

func TestFutureCancelOwner(t *testing.T) {
	p := NewProgram("cancel")
	linked, err := LinkFutureCancellation(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(linked.Functions) != 1 || linked.Functions["__joss_future_for_cancel"] == nil {
		t.Fatal("unexpected cancellation linkage")
	}
	for _, name := range []string{"__joss_future_for_cancel", "fn___joss_future_for_cancel"} {
		p.Functions[name] = NewFunction(name, TypeI64)
		if _, err := LinkFutureCancellation(p); err == nil {
			t.Fatalf("forged %s", name)
		}
		delete(p.Functions, name)
	}
}

func TestFutureIOOwner(t *testing.T) {
	p := NewProgram("cancel")
	linked, err := LinkFutureIO(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(linked.Functions) != 1 || linked.Functions["__joss_future_io_update"] == nil {
		t.Fatal("unexpected I/O linkage")
	}
	for _, name := range []string{"__joss_future_io_update", "fn___joss_future_io_update"} {
		p.Functions[name] = NewFunction(name, TypeI64)
		if _, err := LinkFutureIO(p); err == nil {
			t.Fatalf("forged %s", name)
		}
		delete(p.Functions, name)
	}
}

func TestFutureWaitReusesChannelWait(t *testing.T) {
	p := NewProgram("channel")
	channel, err := linkRuntimeFunction(p, "__joss_channel_wait_event", "<std/system/events.joss>", futureWaitLibrary, TypeVoid, TypeI64)
	if err != nil {
		t.Fatal(err)
	}
	linked, err := LinkFutureWait(channel, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(channel.Functions) != 1 || linked.Functions["__joss_channel_wait_event"] != channel.Functions["__joss_channel_wait_event"] {
		t.Fatal("linking the future must preserve the channel owner's identity and input program")
	}
}

func TestFutureWaitOwners(t *testing.T) {
	for _, tc := range []struct {
		completion, registration bool
		count                    int
	}{{false, false, 0}, {true, false, 5}, {false, true, 1}, {true, true, 6}} {
		p := NewProgram("wait")
		linked, err := LinkFutureWait(p, tc.completion, tc.registration)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Functions) != 0 || len(linked.Functions) != tc.count {
			t.Fatalf("wrong wait hooks for %+v", tc)
		}
		for name, fn := range linked.Functions {
			source := futureWaitSource
			if name == "__joss_channel_wait_event" {
				source = "<std/system/events.joss>"
			}
			if fn.SourceFile != source {
				t.Fatalf("unexpected owner for %s", name)
			}
			for _, symbol := range []string{name, "fn_" + name} {
				p.Functions[symbol] = NewFunction(symbol, TypeI64)
				if _, err := LinkFutureWait(p, true, true); err == nil {
					t.Fatalf("accepted forged %s", symbol)
				}
				delete(p.Functions, symbol)
			}
		}
	}
}
