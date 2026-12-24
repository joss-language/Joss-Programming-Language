package native

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

// Socket event ownership is linked exactly once for a cancellable worker,
// including Android's Linux syscall ABI. Synchronous sockets need no owner.
func TestSocketWorkerEventLinkage(t *testing.T) {
	for _, target := range []Target{
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.String(), func(t *testing.T) {
			for _, worker := range []bool{false, true} {
				p := ir.NewProgram("event_owners")
				main := ir.NewFunction("main", ir.TypeI64)
				if worker {
					f := main.NewTemp(ir.TypeI64, "f")
					main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{Dest: f, BuiltinID: "async", Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64)}})
					main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{BuiltinID: "cancel", Args: []ir.Value{f}})
				}
				main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
					ClassName: "Socket", MethodName: "tcp",
					Args: []ir.Value{ir.NewConstString("127.0.0.1"), ir.NewConstString("80")},
				})
				main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
				p.AddFunction(main)
				binary, listing, err := SelectCodeEmitter(target, false).Compile(p)
				if err != nil || len(binary) == 0 {
					t.Fatalf("worker=%t failed to build socket: %v", worker, err)
				}
				check := func(enabled bool, names ...string) {
					t.Helper()
					want := 0
					if enabled {
						want = 1
					}
					for _, name := range names {
						if got := strings.Count(listing, name+":"); got != want {
							t.Errorf("worker=%t: %s emitted %d times, want %d", worker, name, got, want)
						}
					}
				}
				check(worker, "fn___joss_worker_tcp_dispatch", "fn___joss_worker_tcp_connect", "fn___joss_future_wait_update")
				check(worker && target.OS == "windows", "fn___joss_socket_watch", "fn___joss_socket_unwatch",
					"fn___joss_win_socket_perform", "fn___joss_win_socket_restore", "fn___joss_worker_tcp_wait",
					"fn___joss_worker_tcp_update", "fn___joss_worker_tcp_connect_once")
				if target.OS == "windows" && worker {
					for _, name := range []string{"WSAEventSelect", "WaitForMultipleObjects", "ioctlsocket", "recv", "WSAGetLastError"} {
						if !bytes.Contains(binary, []byte(name+"\x00")) {
							t.Errorf("missing worker socket import %s", name)
						}
					}
				}
				if target.OS != "windows" {
					// POSIX sockets now share the channel event lifecycle, including
					// unregister on either cancellation or normal completion.
					check(worker, "fn___joss_channel_event_new", "fn___joss_channel_event_register",
						"fn___joss_channel_event_destroy", "fn___joss_channel_event_signal")
					// A synchronous Darwin connect also waits for EINPROGRESS,
					// without acquiring a worker event.
					check(worker || target.OS == "darwin", "fn___joss_socket_poll")
					check(target.OS == "darwin", "fn___joss_darwin_socket_poll")
					check(worker && target.OS != "darwin", "fn___joss_linux_socket_poll")
				}
			}
		})
	}
}

// WSARecv and CancelIoEx borrow the same OVERLAPPED record as the Joss worker.
func TestSocketWindowsOverlappedLayout(t *testing.T) {
	if winReadSocket != 0 || winReadOverlapped != 8 || winReadEvent != 32 || winReadBuffer != 40 || winReadBufferPtr != 48 || winReadFlags != 56 || winReadCount != 60 || winReadBytes != 64 || winIOAborted != 995 {
		t.Fatal("update std/net/socket_events.windows.joss and the event lifecycle probe when changing the OVERLAPPED ABI")
	}
}
