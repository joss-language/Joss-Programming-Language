package ir

import "testing"

func TestSocketTransferOwners(t *testing.T) {
	for _, target := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}} {
		osName, arch := target[0], target[1]
		t.Run(osName+"-"+arch, func(t *testing.T) {
			prog := NewProgram("transfer")
			seen := map[string]int{}
			err := EmitSocketTransfer(prog, osName, arch, func(label string) { seen[label]++ }, func(f *Function) error {
				seen[f.Name]++
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if (seen["__joss_darwin_send_once"] == 1) != (osName == "darwin") {
				t.Errorf("unexpected Darwin send owner: %v", seen)
			}
			if len(prog.Functions) != 0 {
				t.Fatal("socket linker modified its input")
			}
			for _, name := range []string{"__joss_socket_transfer", "__joss_socket_accept_wait", "__joss_socket_connect_wait", "__joss_socket_tls_wait", "__joss_socket_poll", "__joss_socket_nonblock_mask", "__joss_socket_send_once"} {
				if seen[name] != 1 {
					t.Errorf("expected a single %s", name)
				}
			}
			for _, name := range []string{"__joss_socket_recv_once", "__joss_socket_accept_once", "__joss_socket_connect_once", "__joss_socket_error", "__joss_socket_fcntl"} {
				if (seen[name] == 1) != (osName == "linux") {
					t.Errorf("unexpected syscall alias count for %s: %d", name, seen[name])
				}
			}
			for _, name := range []string{"__joss_socket_transfer", "fn___joss_socket_accept_wait", "__joss_socket_recv_once", "__joss_darwin_send_raw", "__joss_socket_error", "fn___joss_socket_tls_wait", "fn___joss_tls_step"} {
				prog.Functions[name] = NewFunction(name, TypeI64)
				err := EmitSocketTransfer(prog, osName, arch, func(string) { t.Fatal("published a shadowed alias") }, func(*Function) error { t.Fatal("emitted a shadowed function"); return nil })
				if err == nil {
					t.Fatalf("accepted reserved name %s", name)
				}
				delete(prog.Functions, name)
			}
		})
	}
	if err := EmitSocketTransfer(NewProgram("unsupported"), "windows", "amd64", nil, nil); err == nil {
		t.Fatal("linked POSIX waits on Windows")
	}
}

func TestSocketTLSWindowsOwners(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		prog := NewProgram("windows_tls")
		seen := map[string]int{}
		err := EmitWindowsSocketTLS(prog, arch, func(f *Function) error {
			seen[f.Name]++
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(seen) != 3 || len(prog.Functions) != 0 {
			t.Fatalf("%s unexpected Windows TLS graph %v", arch, seen)
		}
		for _, name := range []string{"__joss_socket_tls_wait", "__joss_socket_tls_ready", "__joss_socket_tls_retry"} {
			if seen[name] != 1 {
				t.Fatalf("%s missing unique owner %s", arch, name)
			}
		}
		for _, name := range []string{"__joss_win_wait_multiple", "fn___joss_socket_tls_retry", "__joss_socket_tls_ready", "fn___joss_tls_step"} {
			prog.Functions[name] = NewFunction(name, TypeI64)
			err := EmitWindowsSocketTLS(prog, arch, func(*Function) error { t.Fatal("emitted a shadowed TLS function"); return nil })
			if err == nil {
				t.Fatalf("accepted reserved name %s", name)
			}
			delete(prog.Functions, name)
		}
	}
}
