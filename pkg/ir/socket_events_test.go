package ir

import "testing"

func TestWindowsSocketEventsOwners(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			p := NewProgram("events")
			owners := map[string]int{}
			err := EmitWindowsSocketOperations(p, arch, func(f *Function) error {
				owners[f.Name]++
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Functions) != 0 {
				t.Fatal("linkage mutated the caller")
			}
			for _, fn := range []string{"__joss_win_socket_dispatch", "__joss_win_socket_perform", "__joss_win_socket_restore", "__joss_socket_watch", "__joss_socket_unwatch", "__joss_win_socket_read", "__joss_socket_tls_wait", "__joss_socket_tls_retry", "__joss_socket_tls_ready"} {
				if owners[fn] != 1 {
					t.Fatalf("expected a unique owner of %s, got %v", fn, owners)
				}
			}
			for _, name := range []string{"__joss_win_socket_dispatch", "__joss_win_socket_perform", "__joss_win_socket_restore", "__joss_win_socket_update",
				"__joss_socket_watch", "__joss_socket_unwatch", "__joss_win_socket_read", "__joss_socket_wait_read", "__joss_win_socket_submit", "__joss_wait_windows_read",
				"__joss_win_socket_check", "__joss_win_socket_connect", "__joss_win_socket_send", "__joss_socket_wait_accept"} {
				for _, key := range []string{name, "fn_" + name} {
					p.Functions[key] = NewFunction(key, TypeI64)
					err := EmitWindowsSocketOperations(p, arch, func(*Function) error {
						t.Fatal("emitted a shadowed socket operation")
						return nil
					})
					if err == nil {
						t.Errorf("accepted reserved symbol %s", key)
					}
					delete(p.Functions, key)
				}
			}
		})
	}
}

func TestPosixSocketEventOwners(t *testing.T) {
	for _, os := range []string{"linux", "darwin"} {
		for _, arch := range []string{"amd64", "arm64"} {
			t.Run(os+"/"+arch, func(t *testing.T) {
				p := NewProgram("events")
				seen := map[string]int{}
				label := func(key string) { seen[key]++ }
				emit := func(f *Function) error { seen[f.Name]++; return nil }
				if err := EmitSocketTransfer(p, os, arch, label, emit); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"__joss_socket_watch", "__joss_socket_unwatch", "__joss_socket_release_event"} {
					if seen[name] != 1 {
						t.Fatalf("expected a unique owner of %s, got %v", name, seen)
					}
				}
				for _, name := range []string{"__joss_socket_event_pair", "__joss_platform_socket_event"} {
					if (seen[name] == 1) != (os == "linux") {
						t.Errorf("unexpected owner count of %s: %d", name, seen[name])
					}
				}
				if len(p.Functions) != 0 {
					t.Fatal("linkage mutated the caller")
				}
				names := []string{"__joss_socket_watch", "__joss_socket_unwatch", "__joss_socket_release_event",
					"__joss_socket_event_pair", "__joss_socket_event_close", "__joss_socket_event_cancelled", "__joss_socket_event_update"}
				if os == "linux" {
					names = append(names, "__joss_platform_socket_event")
				}
				for _, name := range names {
					for _, key := range []string{name, "fn_" + name} {
						p.Functions[key] = NewFunction(key, TypeI64)
						err := EmitSocketTransfer(p, os, arch, func(string) { t.Fatal("published shadowed alias") }, func(*Function) error {
							t.Fatal("emitted shadowed operation")
							return nil
						})
						if err == nil {
							t.Errorf("accepted reserved symbol %s", key)
						}
						delete(p.Functions, key)
					}
				}
				if os == "darwin" {
					seen = map[string]int{}
					if err := EmitDarwinDial(p, arch, label, emit); err != nil {
						t.Fatal(err)
					}
					for _, name := range names {
						if seen[name] != 0 {
							t.Errorf("synchronous dial linked %s", name)
						}
					}
				}
			})
		}
	}
}
