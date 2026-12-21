package ir

import "testing"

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
