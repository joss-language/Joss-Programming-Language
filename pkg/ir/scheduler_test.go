package ir

import "testing"

func TestSchedulerDirectIR(t *testing.T) {
	p := NewProgram("jobs")
	linked, err := LinkScheduler(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(linked.Functions) != 7 {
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
	for _, name := range []string{"__joss_sched_submit", "__joss_sched_queue_pop", "__joss_sched_queue_push", "__joss_sched_worker_action", "__joss_sched_stack_pool", "__joss_future_read", "__joss_future_finish"} {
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

func TestChannelEventOwners(t *testing.T) {
	for _, osName := range []string{"windows", "darwin", "linux", "android"} {
		source := posixEventSource
		if osName == "windows" {
			source = windowsEventSource
		}
		prog := NewProgram("events")
		linked, err := LinkChannelEvents(prog, osName)
		if err != nil {
			t.Fatal(osName, err)
		}
		if len(linked.Functions) != 4 || len(prog.Functions) != 0 {
			t.Fatal("unexpected event linkage", osName)
		}
		for _, fn := range linked.Functions {
			if fn.SourceFile != source {
				t.Fatal(osName, fn.SourceFile)
			}
		}
		if _, err := LinkChannelRegistration(linked); err != nil {
			t.Fatal(osName, err)
		}
	}
}

func TestDarwinPipeOwners(t *testing.T) {
	prog := NewProgram("events")
	linked, err := LinkDarwinPipe(prog)
	if err != nil {
		t.Fatal(err)
	}
	if len(prog.Functions) != 0 || len(linked.Functions) != 3 {
		t.Fatal("unexpected Darwin pipe linkage")
	}
	for _, name := range []string{"__joss_pipe_wait", "__joss_pipe_write"} {
		fn := linked.Functions[name]
		if fn == nil || fn.SourceFile != darwinPipeSource || len(fn.Params) != 3 {
			t.Fatalf("unexpected Darwin pipe owner for %s", name)
		}
	}
	bad := NewProgram("foreign")
	bad.AddFunction(NewFunction("__joss_pipe_wait", TypeI64))
	if _, err := LinkDarwinPipe(bad); err == nil {
		t.Fatal("accepted foreign wait owner")
	}
}

func TestFutureCancelOwner(t *testing.T) {
	p := NewProgram("cancel")
	linked, err := LinkFutureCancellation(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(linked.Functions) != 2 || linked.Functions["__joss_future_find"] == nil || linked.Functions["__joss_future_for_cancel"] == nil {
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

func TestFutureCancelRequestOwners(t *testing.T) {
	for _, tasks := range []bool{false, true} {
		p := NewProgram("cancel")
		linked, err := LinkFutureCancelRequest(p, tasks)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"__joss_future_invalid": futureControlSource}
		if tasks {
			want["__joss_future_cancel"] = futureControlSource
			want["__joss_future_find"] = futureCancelSource
			want["__joss_future_for_cancel"] = futureCancelSource
		}
		if len(p.Functions) != 0 || len(linked.Functions) != len(want) {
			t.Fatalf("unexpected cancel graph, tasks=%t: %v", tasks, linked.Functions)
		}
		if again, err := LinkFutureCancelRequest(linked, tasks); err != nil || again != linked {
			t.Fatalf("cancel relink: %v", err)
		}
		for name, owner := range want {
			if f := linked.Functions[name]; f == nil || f.SourceFile != owner {
				t.Fatalf("invalid owner for %s", name)
			}
			for _, alias := range []string{name, "fn_" + name} {
				p.Functions[alias] = NewFunction(alias, TypeI64)
				if _, err := LinkFutureCancelRequest(p, tasks); err == nil {
					t.Fatalf("accepted forged %s", alias)
				}
				delete(p.Functions, alias)
			}
		}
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

func TestFutureCheckSharesValidatedLookup(t *testing.T) {
	empty := NewProgram("check")
	checked, err := LinkFutureCheck(empty)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Functions) != 0 || len(checked.Functions) != 2 || checked.Functions["__joss_future_checked"].SourceFile != futureWaitSource || checked.Functions["__joss_future_find"].SourceFile != futureCancelSource {
		t.Fatal("unexpected lookup graph")
	}
	for _, reverse := range []bool{false, true} {
		first, second := LinkFutureCheck, LinkFutureCancellation
		if reverse {
			first, second = second, first
		}
		partial, err := first(empty)
		if err != nil {
			t.Fatal(err)
		}
		linked, err := second(partial)
		if err != nil || len(linked.Functions) != 3 || linked.Functions["__joss_future_find"] != partial.Functions["__joss_future_find"] {
			t.Fatalf("lost lookup: %v", err)
		}
	}
	for _, name := range []string{"__joss_future_find", "fn___joss_future_find", "__joss_future_checked", "fn___joss_future_checked"} {
		empty.Functions[name] = NewFunction(name, TypeI64)
		if _, err := LinkFutureCheck(empty); err == nil {
			t.Fatalf("accepted forged %s", name)
		}
		delete(empty.Functions, name)
	}
}

func TestFutureDetachedOwners(t *testing.T) {
	p := NewProgram("detached")
	linked, err := LinkFutureDetached(p)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"__joss_future_detach",
		"__joss_future_report_detached",
		"__joss_future_report_aborted",
		"__joss_future_write_stderr",
	}
	if len(p.Functions) != 0 || len(linked.Functions) != len(want) {
		t.Fatalf("unexpected detached linkage: %v", linked.Functions)
	}
	if again, err := LinkFutureDetached(linked); err != nil || again != linked {
		t.Fatalf("detached relink: %v", err)
	}
	abortOnly, err := LinkFutureAbortReport(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(abortOnly.Functions) != 2 {
		t.Fatalf("unexpected abort-only linkage: %v", abortOnly.Functions)
	}
	combined, err := LinkFutureDetached(abortOnly)
	if err != nil || len(combined.Functions) != len(want) || combined.Functions["__joss_future_report_aborted"] != abortOnly.Functions["__joss_future_report_aborted"] {
		t.Fatalf("detached reuse of abort report failed: %v", err)
	}
	for _, name := range want {
		fn := linked.Functions[name]
		if fn == nil || fn.SourceFile != futureControlSource {
			t.Fatalf("unexpected owner for %s: %v", name, fn)
		}
		for _, alias := range []string{name, "fn_" + name} {
			p.Functions[alias] = NewFunction(alias, TypeI64)
			if _, err := LinkFutureDetached(p); err == nil {
				t.Fatalf("accepted forged %s", alias)
			}
			delete(p.Functions, alias)
		}
	}
}
