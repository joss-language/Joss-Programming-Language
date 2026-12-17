package ir

import "testing"

func TestSchedulerDirectIR(t *testing.T) {
	p := NewProgram("jobs")
	linked, err := LinkScheduler(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(linked.Functions) != 4 {
		t.Fatal("scheduler linkage must be isolated")
	}
	if again, err := LinkScheduler(linked); err != nil || again != linked {
		t.Fatalf("relink: %v", err)
	}
	for _, name := range []string{"__joss_sched_queue_pop", "__joss_sched_queue_push", "__joss_sched_worker_action", "__joss_sched_stack_pool"} {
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

func TestFutureWaitOwners(t *testing.T) {
	for _, tc := range []struct {
		completion, registration bool
		count                    int
	}{{false, false, 0}, {true, false, 3}, {false, true, 1}, {true, true, 4}} {
		p := NewProgram("wait")
		linked, err := LinkFutureWait(p, tc.completion, tc.registration)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Functions) != 0 || len(linked.Functions) != tc.count {
			t.Fatalf("wrong wait hooks for %+v", tc)
		}
		for name, fn := range linked.Functions {
			if fn.SourceFile != futureWaitSource {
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
