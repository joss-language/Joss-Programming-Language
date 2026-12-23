package ir

import "testing"

func TestLocalOffsetClockIsolation(t *testing.T) {
	for _, os := range []string{"windows", "linux", "android", "darwin"} {
		t.Run(os, func(t *testing.T) {
			var labels, owners []string
			err := EmitClockOwners(NewProgram("offset"), os, false, false, true,
				func(label string) { labels = append(labels, label) },
				func(fn *Function) error {
					owners = append(owners, fn.Name)
					return nil
				})
			want := "__joss_posix_local_offset"
			if os == "windows" {
				want = "__joss_windows_local_offset"
			}
			if err != nil || len(labels) != 1 || labels[0] != "fn___joss_local_utc_offset" || len(owners) != 1 || owners[0] != want {
				t.Fatal(err, labels, owners)
			}
		})
	}
}

func TestWindowsClockIsolation(t *testing.T) {
	for _, tc := range []struct {
		seconds, precise bool
		count            int
	}{{false, false, 0}, {true, false, 1}, {false, true, 1}, {true, true, 2}} {
		p := NewProgram("direct")
		labels := map[string]bool{}
		emitted := 0
		err := EmitClock(p, "windows", tc.seconds, tc.precise, func(s string) { labels[s] = true }, func(fn *Function) error {
			if fn.SourceFile != windowsClockSource || len(fn.Blocks) == 0 {
				t.Fatal(fn.Name)
			}
			emitted++
			return nil
		})
		if err != nil || labels["fn_time"] != tc.seconds || labels["fn_microtime"] != tc.precise || len(labels) != tc.count || emitted != tc.count || len(p.Functions) != 0 {
			t.Fatalf("%+v %v %v", tc, err, labels)
		}
	}
	p := NewProgram("collision")
	p.AddFunction(NewFunction("time", TypeI64))
	if err := EmitClock(p, "windows", true, true, func(string) { t.Fatal("label published") }, nil); err == nil {
		t.Fatal("duplicate clock owner")
	}
}

func TestPOSIXClockIsolation(t *testing.T) {
	for _, os := range []string{"linux", "android", "darwin"} {
		t.Run(os, func(t *testing.T) {
			labels := map[string]bool{}
			names := map[string]bool{}
			err := EmitClock(NewProgram("clock"), os, true, true, func(s string) { labels[s] = true }, func(f *Function) error {
				if f.SourceFile != posixClockSource || len(f.Blocks) == 0 {
					t.Fatal(f.Name)
				}
				names[f.Name] = true
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if !labels["fn_time"] || !labels["fn_microtime"] || len(labels) != 2 || !names["__joss_posix_instant"] || !names["__joss_posix_time"] || len(names) != 3 || names["__joss_darwin_microtime"] != (os == "darwin") {
				t.Fatal(labels, names)
			}
		})
	}
}
