package ir

import (
	"strings"
	"testing"
)

func TestWorkerContextOwners(t *testing.T) {
	for target := range capacityLibraries {
		osName, arch, _ := strings.Cut(target, "/")
		p := NewProgram("context")
		linked, err := LinkWorkerContext(p, osName, arch)
		if err != nil {
			t.Fatalf("%s: %v", target, err)
		}
		if len(p.Functions) != 0 || len(linked.Functions) != 31 {
			t.Fatalf("%s: unexpected context functions", target)
		}
		for name, source := range map[string]string{
			"__joss_task_run":      workerTasksSource,
			"__joss_pool_start":    workerPoolSource,
			"__joss_pool_stop":     workerPoolSource,
			"__joss_sched_submit":  schedulerSubmitSource,
			"__joss_future_notify": futureWaitSource,
		} {
			if f := linked.Functions[name]; f == nil || f.SourceFile != source {
				t.Fatalf("%s: lost runtime entry %s from %s", target, name, source)
			}
			for _, symbol := range []string{name, "fn_" + name} {
				forged := NewProgram("forged")
				forged.Functions[symbol] = NewFunction(symbol, TypeI64)
				if _, err := LinkWorkerContext(forged, osName, arch); err == nil {
					t.Fatalf("%s accepted forged worker entry %s", target, symbol)
				}
			}
		}
		if again, err := LinkWorkerContext(linked, osName, arch); err != nil || again != linked {
			t.Fatalf("%s relink: %v", target, err)
		}
		if timers, err := LinkWorkerTimer(linked, osName, arch); err != nil || timers.Functions["__joss_timer_service"] == nil {
			t.Fatalf("%s timer: %v", target, err)
		}
		if (osName == "windows") != strings.Contains(linked.Functions["__joss_worker_context_get"].SourceFile, ".windows.") {
			t.Fatal(target)
		}
	}
	if _, err := LinkWorkerContext(NewProgram("android"), "android", "arm64"); err != nil {
		t.Fatal(err)
	}
	if _, err := LinkWorkerContext(NewProgram("bad"), "android", "amd64"); err == nil {
		t.Fatal("accepted unsupported target")
	}
}

func TestWorkerCapacityOwners(t *testing.T) {
	for _, target := range [][2]string{
		{"linux", "amd64"}, {"linux", "arm64"}, {"android", "arm64"},
		{"windows", "amd64"}, {"windows", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"},
	} {
		osName, arch := target[0], target[1]
		t.Run(osName+"/"+arch, func(t *testing.T) {
			p := NewProgram("capacity")
			linked, err := LinkWorkerCapacity(p, osName, arch)
			if err != nil {
				t.Fatal(err)
			}
			platform := osName
			if platform == "android" {
				platform = "linux"
			}
			want := map[string]string{
				"__joss_worker_capacity": capacitySource,
				"__joss_worker_query":    "<std/sys/worker_capacity." + platform + ".joss>",
			}
			if platform != "darwin" {
				want["__joss_affinity_bits"] = capacitySource
			}
			if platform == "linux" {
				want["__joss_worker_affinity"] = "<std/sys/worker_capacity.linux-" + arch + ".joss>"
			}
			if len(p.Functions) != 0 || len(linked.Functions) != len(want) {
				t.Fatalf("unexpected graph: %v", linked.Functions)
			}
			if again, err := LinkWorkerCapacity(linked, osName, arch); err != nil || again != linked {
				t.Fatalf("relink: %v", err)
			}
			for name, path := range want {
				f := linked.Functions[name]
				if f == nil || f.SourceFile != path {
					t.Fatalf("invalid owner of %s", name)
				}
				partial := NewProgram("partial")
				partial.Functions[name] = f
				if complete, err := LinkWorkerCapacity(partial, osName, arch); err != nil || complete.Functions[name] != f || len(complete.Functions) != len(want) || len(partial.Functions) != 1 {
					t.Fatalf("preserving %s: %v", name, err)
				}
				for _, alias := range []string{name, "fn_" + name} {
					bad := NewFunction(alias, TypeI64)
					bad.SourceFile = path
					p.Functions[alias] = bad
					if _, err := LinkWorkerCapacity(p, osName, arch); err == nil {
						t.Fatalf("accepted forged %s", alias)
					}
					delete(p.Functions, alias)
				}
			}
			other := "windows"
			if platform == other {
				other = "linux"
			}
			if _, err := LinkWorkerCapacity(linked, other, arch); err == nil {
				t.Fatalf("accepted %s for %s", platform, other)
			}
		})
	}
	for _, target := range [][2]string{{"android", "amd64"}, {"linux", "riscv64"}, {"unknown", "amd64"}} {
		if _, err := LinkWorkerCapacity(NewProgram("capacity"), target[0], target[1]); err == nil {
			t.Fatalf("accepted %v", target)
		}
	}
}
