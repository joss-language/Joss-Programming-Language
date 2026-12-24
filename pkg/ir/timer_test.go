package ir

import "testing"

func TestTimersIsolation(t *testing.T) {
	for _, tc := range []struct {
		seconds, micros bool
		count           int
	}{{false, false, 0}, {true, false, 1}, {false, true, 1}, {true, true, 2}} {
		p := NewProgram("direct")
		labels := map[string]bool{}
		emitted := 0
		helpers := 0
		if tc.count > 0 {
			helpers = 2
		}
		err := EmitTimers(p, tc.seconds, tc.micros, func(s string) { labels[s] = true }, func(fn *Function) error {
			if fn.SourceFile != timerSource || len(fn.Blocks) == 0 {
				t.Fatal(fn.Name)
			}
			emitted++
			return nil
		})
		if err != nil || labels["fn_sleep"] != tc.seconds || labels["fn_usleep"] != tc.micros || len(labels) != tc.count || emitted != tc.count+helpers || len(p.Functions) != 0 {
			t.Fatalf("%+v %v %v", tc, err, labels)
		}
	}
	p := NewProgram("collision")
	p.AddFunction(NewFunction("sleep", TypeI64))
	if err := EmitTimers(p, true, true, func(string) { t.Fatal("label published") }, nil); err == nil {
		t.Fatal("duplicate timer owner")
	}
}

func TestPOSIXTimerLibrary(t *testing.T) {
	for _, tc := range []struct{ os, arch, platform string }{
		{"linux", "amd64", "linux"}, {"linux", "arm64", "linux"}, {"android", "arm64", "linux"},
		{"darwin", "amd64", "darwin"}, {"darwin", "arm64", "darwin"},
	} {
		t.Run(tc.os+"-"+tc.arch, func(t *testing.T) {
			p := NewProgram("sync")
			linked, err := LinkPOSIXTimer(p, tc.os, tc.arch)
			if err != nil {
				t.Fatal(err)
			}
			owner := linked.Functions["__joss_timer_sleep"]
			if len(p.Functions) != 0 || len(linked.Functions) != 2 || owner == nil || owner.SourceFile != timerSleepSource(tc.platform) {
				t.Fatal("missing target-specific Joss wait or mutated caller")
			}
			if again, err := LinkPOSIXTimer(linked, tc.os, tc.arch); err != nil || again != linked {
				t.Fatalf("timer relink: %v", err)
			}
			p.AddFunction(NewFunction("__joss_timer_sleep", TypeI64))
			if _, err := LinkPOSIXTimer(p, tc.os, tc.arch); err == nil {
				t.Fatal("accepted a timer without the trusted platform owner")
			}
		})
	}
	if _, err := LinkPOSIXTimer(NewProgram("invalid"), "android", "amd64"); err == nil {
		t.Fatal("accepted an unsupported Android target")
	}
}

func TestTaskTimerLibrary(t *testing.T) {
	p := NewProgram("async")
	linked, err := LinkTaskTimer(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(linked.Functions) != 6 || linked.Functions["__joss_timer_insert"] == nil || linked.Functions["__joss_timer_remove"] == nil || linked.Functions["__joss_timer_take_due"] == nil || linked.Functions["__joss_task_delay"] == nil {
		t.Fatal("incorrect task timer linkage")
	}
	for _, name := range []string{"__joss_worker_delay", "__joss_entry_wait"} {
		if f := linked.Functions[name]; f == nil || f.SourceFile != workerDelaySource || len(f.Params) != 4 {
			t.Fatalf("missing timer dispatch ABI for %s", name)
		}
		forged := NewProgram("spoof")
		forged.AddFunction(NewFunction(name, TypeI64))
		if _, err := LinkTaskTimer(forged); err == nil {
			t.Fatalf("accepted forged %s", name)
		}
	}
	if again, err := LinkTaskTimer(linked); err != nil || again != linked {
		t.Fatalf("task timer relink: %v", err)
	}
	p.AddFunction(NewFunction("__joss_task_delay", TypeI64))
	if _, err := LinkTaskTimer(p); err == nil {
		t.Fatal("forged task delay")
	}
}
