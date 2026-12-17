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

func TestTaskTimerLibrary(t *testing.T) {
	p := NewProgram("async")
	linked, err := LinkTaskTimer(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(linked.Functions) != 4 || linked.Functions["__joss_timer_insert"] == nil || linked.Functions["__joss_timer_remove"] == nil || linked.Functions["__joss_timer_take_due"] == nil || linked.Functions["__joss_task_delay"] == nil {
		t.Fatal("incorrect task timer linkage")
	}
	if again, err := LinkTaskTimer(linked); err != nil || again != linked {
		t.Fatalf("task timer relink: %v", err)
	}
	p.AddFunction(NewFunction("__joss_task_delay", TypeI64))
	if _, err := LinkTaskTimer(p); err == nil {
		t.Fatal("forged task delay")
	}
}
