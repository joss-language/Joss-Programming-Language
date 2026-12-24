package ir

import "testing"

func TestPOSIXProcessLaunchOwners(t *testing.T) {
	for _, target := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"android", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}} {
		t.Run(target[0]+"-"+target[1], func(t *testing.T) {
			p := NewProgram("process")
			result, err := LinkPOSIXProcessLaunch(p, target[0], target[1], true)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Functions) != 0 || result.Functions["__joss_process_run"] == nil || result.Functions["__joss_process_wait_raw"] == nil {
				t.Fatal("process launch did not preserve the input or link the full ABI")
			}
			for name := range result.Functions {
				p.Functions[name] = NewFunction(name, TypeI64)
				if _, err := LinkPOSIXProcessLaunch(p, target[0], target[1], true); err == nil {
					t.Fatalf("accepted forged owner %s", name)
				}
				delete(p.Functions, name)
			}
		})
	}
}

func TestWindowsProcessWaitOwners(t *testing.T) {
	p := NewProgram("process")
	sync, err := LinkWindowsProcessWait(p, false)
	if err != nil {
		t.Fatal(err)
	}
	one := sync.Functions["__joss_process_wait_one"]
	if len(p.Functions) != 0 || len(sync.Functions) != 1 || one == nil || one.SourceFile != windowsProcessWaitSource {
		t.Fatal("blocking wait pulled task dependencies or changed the input")
	}
	worker, err := LinkWindowsProcessWait(sync, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(sync.Functions) != 1 || worker.Functions[one.Name] != one || worker.Functions["__joss_process_events"] == nil {
		t.Fatal("task wait did not reuse the blocking owner and the process event policy")
	}
	for _, name := range []string{"__joss_process_wait_task", "__joss_process_eventfd", "__joss_process_register", "__joss_process_poll", "__joss_process_close"} {
		if f := worker.Functions[name]; f == nil || f.SourceFile != windowsProcessWaitSource {
			t.Fatalf("missing trusted owner %s", name)
		}
		p.Functions[name] = NewFunction(name, TypeI64)
		if _, err := LinkWindowsProcessWait(p, true); err == nil {
			t.Fatalf("accepted forged owner %s", name)
		}
		delete(p.Functions, name)
	}
}

func TestProcessWaitOwner(t *testing.T) {
	p := NewProgram("process")
	linked, err := LinkProcessWait(p, "linux", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	fn := linked.Functions["__joss_process_wait"]
	if len(p.Functions) != 0 || len(linked.Functions) != 1 || fn == nil || fn.SourceFile != processWaitSource {
		t.Fatal("missing or unexpected wait owner")
	}
	if again, err := LinkProcessWait(linked, "darwin", "arm64"); err != nil || again != linked {
		t.Fatalf("POSIX wait ownership must be shared: %v", err)
	}
	if _, err := LinkProcessWait(p, "windows", "amd64"); err == nil {
		t.Fatal("POSIX wait must not be linked on Windows")
	}
	for _, name := range []string{"__joss_process_wait", "fn___joss_process_wait"} {
		p.Functions[name] = NewFunction(name, TypeI64)
		if _, err := LinkProcessWait(p, "android", "arm64"); err == nil {
			t.Fatalf("accepted forged %s", name)
		}
		delete(p.Functions, name)
	}
}

func TestProcessEventOwners(t *testing.T) {
	for _, target := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"android", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}} {
		osName, arch := target[0], target[1]
		t.Run(osName+"-"+arch, func(t *testing.T) {
			p := NewProgram("events")
			linked, err := LinkProcessEvents(p, osName, arch)
			if err != nil {
				t.Fatal(err)
			}
			f := linked.Functions["__joss_process_events"]
			unit := osName
			if unit == "android" {
				unit = "linux"
			}
			expected := 1
			if osName == "darwin" {
				expected++
				signal := linked.Functions["__joss_process_signal"]
				if signal == nil || signal.SourceFile != processEventsSource(unit) {
					t.Fatal("missing Darwin trigger owner")
				}
				p.Functions["__joss_process_signal"] = signal
				partial, err := LinkProcessEvents(p, osName, arch)
				if err != nil || partial.Functions["__joss_process_signal"] != signal {
					t.Fatalf("partial Darwin signal: %v", err)
				}
				delete(p.Functions, "__joss_process_signal")
			}
			if f == nil || f.SourceFile != processEventsSource(unit) || len(p.Functions) != 0 || len(linked.Functions) != expected {
				t.Fatal("unexpected event owner or mutated input")
			}
			if again, err := LinkProcessEvents(linked, osName, arch); err != nil || again != linked {
				t.Fatalf("not idempotent: %v", err)
			}
			wrong := "windows"
			if osName == "windows" {
				wrong = "darwin"
			}
			if _, err := LinkProcessEvents(linked, wrong, arch); err == nil {
				t.Fatal("accepted an event owner from another OS")
			}
			for _, name := range []string{"__joss_process_events", "fn___joss_process_events"} {
				p.Functions[name] = NewFunction(name, TypeI64)
				if _, err := LinkProcessEvents(p, osName, arch); err == nil {
					t.Fatalf("accepted forged %s", name)
				}
				delete(p.Functions, name)
			}
		})
	}
	if _, err := LinkProcessEvents(NewProgram("invalid"), "android", "amd64"); err == nil {
		t.Fatal("accepted unsupported OS/CPU pair")
	}
}
