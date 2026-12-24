package native

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestDarwinDialWithoutWorkerUsesConnectWait(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		target := Target{OS: "darwin", Arch: arch}
		p := ir.NewProgram("darwin_dial")
		main := ir.NewFunction("main", ir.TypeI64)
		main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
			ClassName: "Socket", MethodName: "tcp",
			Args: []ir.Value{ir.NewConstString("127.0.0.1"), ir.NewConstString("80")},
		})
		main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
		p.AddFunction(main)
		_, listing, err := SelectCodeEmitter(target, false).Compile(p)
		if err != nil {
			t.Fatal(target, err)
		}
		for _, symbol := range []string{"fn___joss_socket_connect_wait:", "fn___joss_darwin_connect_once:", "fn___joss_darwin_socket_error:", "fn___joss_darwin_socket_poll:"} {
			if strings.Count(listing, symbol) != 1 {
				t.Errorf("%s missing or duplicate %s", target, symbol)
			}
		}
		if strings.Contains(listing, "fn___joss_worker_tcp_connect:") || strings.Contains(listing, "fn___joss_socket_connect_cancellable:") {
			t.Fatalf("%s linked cancellation for a synchronous dial", target)
		}
	}
}

func TestDarwinAMD64ServerUsesDarwinSocketABI(t *testing.T) {
	program := ir.NewProgram("darwin_socket_abi")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		ClassName: "Socket", MethodName: "listen",
		Args: []ir.Value{ir.NewConstString("0.0.0.0"), ir.NewConstInt(8080, ir.TypeI64)},
	})
	main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		ClassName: "Socket", MethodName: "accept", Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64)},
	})
	ioArgs := []ir.Value{ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(32, ir.TypeI64)}
	main.EntryBlock.AddInstruction(&ir.ExternCallInst{Symbol: "__joss_socket_receive_into", CallingConv: "c", RetType: ir.TypeI64, Args: ioArgs})
	main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{BuiltinID: "__joss_socket_send_raw", Args: ioArgs})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(main)
	img := socketImage(t, program, Target{OS: "darwin", Arch: "amd64"})
	// The POSIX Joss owners use libSystem to obtain a stable errno on Darwin.
	for _, symbol := range []string{"socket", "bind", "listen", "accept", "recv", "send", "close"} {
		if !bytes.Contains(img.ExecutableBytes, []byte("_"+symbol+"\x00")) {
			t.Errorf("Darwin AMD64 missing libSystem binding for %s", symbol)
		}
	}
	// sin_len=16 and AF_INET=2 are passed together as the third argument
	// of the shared sockaddr_in constructor (EDX, little endian).
	code := socketOwnerCode(t, img, "__joss_socket_bind_darwin")
	if !bytes.Contains(code, []byte{0xba, 0x10, 0x02, 0, 0, 0xe8}) {
		t.Error("Darwin AMD64 sockaddr_in is missing sin_len=16 and AF_INET=2")
	}
	if _, ok := img.TextSymbols["fn___joss_socket_bind_ipv4"]; ok {
		t.Error("Darwin AMD64 linked the Linux sockaddr_in layout")
	}
}

func TestDarwinCSPRNGUsesArc4RandomBufOnAMD64AndARM64(t *testing.T) {
	for _, target := range []Target{
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	} {
		program := ir.NewProgram("darwin_csprng")
		main := ir.NewFunction("main", ir.TypeI64)
		res := main.NewTemp(ir.TypeI64, "res")
		main.EntryBlock.AddInstruction(&ir.CallRuntimeInst{
			Dest: res,
			Func: "joss_csprng_bytes",
			Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(16, ir.TypeI64)},
		})
		main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: res})
		program.AddFunction(main)

		binary, _, err := SelectCodeEmitter(target, false).Compile(program)
		if err != nil {
			t.Fatalf("compile %s: %v", target, err)
		}
		if !bytes.Contains(binary, []byte("_arc4random_buf\x00")) {
			t.Errorf("%s CSPRNG missing _arc4random_buf dyld binding", target)
		}
	}
}

func TestSocketIOCancellationCompilesAcrossAllTargets(t *testing.T) {
	targets := []Target{
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	}
	for _, target := range targets {
		t.Run(target.String(), func(t *testing.T) {
			program := ir.NewProgram("socket_cancel_matrix")
			main := ir.NewFunction("main", ir.TypeI64)
			f := main.NewTemp(ir.TypeI64, "f")
			main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{Dest: f, BuiltinID: "async", Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64)}})
			main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{BuiltinID: "cancel", Args: []ir.Value{f}})
			main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
				ClassName: "Socket", MethodName: "listen",
				Args: []ir.Value{ir.NewConstString("127.0.0.1"), ir.NewConstString("0")},
			})
			main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
				ClassName: "Socket", MethodName: "accept",
				Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64)},
			})
			main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
				ClassName: "Socket", MethodName: "tcp",
				Args: []ir.Value{ir.NewConstString("127.0.0.1"), ir.NewConstString("80")},
			})
			main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
				ClassName: "Socket", MethodName: "tls",
				Args: []ir.Value{ir.NewConstString("127.0.0.1"), ir.NewConstString("443")},
			})
			main.EntryBlock.AddInstruction(&ir.ExternCallInst{Symbol: "__joss_socket_receive_into", CallingConv: "c", RetType: ir.TypeI64, Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(32, ir.TypeI64)}})
			main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{
				BuiltinID: "__joss_socket_send_raw",
				Args:      []ir.Value{ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(2, ir.TypeI64)},
			})
			main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
			program.AddFunction(main)

			binary, listing, err := SelectCodeEmitter(target, false).Compile(program)
			if err != nil {
				t.Fatalf("compile %s: %v", target, err)
			}
			owners := []string{"socket_tls_retry", "socket_tls_ready", "future_for_cancel", "future_wait_update", "tcp_socket", "listen_socket", "tls_socket", "tls_handshake", "tls_step", "close_tls_socket",
				"worker_tcp_read", "worker_tcp_send", "worker_tcp_accept", "worker_tcp_connect", "worker_tcp_dispatch"}
			posix := []string{"socket_poll", "socket_transfer", "socket_accept_wait", "socket_connect_wait", "socket_tls_wait", "platform_nonblock_mask"}
			switch target.OS {
			case "windows":
				owners = append(owners, "worker_tls", "socket_tls_once", "socket_watch", "socket_unwatch", "win_socket_perform", "win_socket_restore", "socket_close_descriptor")
				for _, name := range posix {
					if strings.Contains(listing, "fn___joss_"+name+":") {
						t.Errorf("Windows retained POSIX owner %s", name)
					}
				}
			case "darwin":
				owners = append(owners, posix...)
				owners = append(owners, "darwin_socket_poll", "darwin_receive_once", "darwin_send_once", "darwin_accept_once", "darwin_socket_fcntl", "socket_close_descriptor", "darwin_connect_once", "darwin_socket_error")
			default:
				owners = append(owners, posix...)
				owners = append(owners, "linux_socket_poll", "linux_recv_once", "linux_send_once", "linux_accept_once", "linux_socket_fcntl", "linux_tcp_close", "linux_connect_once", "linux_socket_error")
			}
			for _, owner := range owners {
				if got := strings.Count(listing, "fn___joss_"+owner+":"); got != 1 {
					t.Errorf("%s has %d definitions of Joss owner %s, want 1", target, got, owner)
				}
			}
			if len(binary) == 0 {
				t.Fatalf("empty binary for %s", target)
			}
		})
	}
}

func TestDarwinProcessCancellationImportsEventQueueOnlyWhenNeeded(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			target := Target{OS: "darwin", Arch: arch}
			for _, cancellable := range []bool{false, true} {
				program := ir.NewProgram("darwin_process_cancel")
				main := ir.NewFunction("main", ir.TypeI64)
				if cancellable {
					future := main.NewTemp(ir.TypeI64, "future")
					main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{Dest: future, BuiltinID: "async", Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64)}})
					main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{BuiltinID: "cancel", Args: []ir.Value{future}})
				}
				// System::Run allocates the native command buffer before calling its process primitive.
				main.EntryBlock.AddInstruction(&ir.CallRuntimeInst{
					Func: "joss_raw_map",
					Args: []ir.Value{ir.NewConstInt(64, ir.TypeI64)},
				})
				main.EntryBlock.AddInstruction(&ir.CallRuntimeInst{
					Func: "joss_process_run",
					Args: []ir.Value{ir.NewConstString("exit 0")},
				})
				main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
				program.AddFunction(main)

				binary, listing, err := SelectCodeEmitter(target, false).Compile(program)
				if err != nil {
					t.Fatalf("compile %s (cancellable=%t): %v", target, cancellable, err)
				}
				if strings.Contains(listing, "fn___joss_future_io_update:") != cancellable {
					t.Errorf("incorrect Future I/O linkage for cancellation=%t", cancellable)
				}
				for _, binding := range []string{"_kqueue\x00", "_kevent\x00"} {
					if imported := bytes.Contains(binary, []byte(binding)); imported != cancellable {
						t.Errorf("binding %q = %t, want %t", binding, imported, cancellable)
					}
				}
			}
		})
	}
}

// Keep the shared Joss layout in sync with the runtime allocation.
func TestFutureIOLayout(t *testing.T) {
	if nativeGCHeaderBytes != 24 || nativeGCFutureFlag != 4 || futureCancelOffset != 40 || futureWaitEvent != 48 || futureCompleted != 56 || futureWaiters != 64 || futureIOEvent != 72 || futureIOBytes < 80 {
		t.Fatal("update std/mem/future_io.joss and the event lifetime probe for the new Future ABI")
	}
}

func TestAsyncCancelWithoutIODoesNotLinkEventAdapter(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		p := ir.NewProgram("no_io")
		main := ir.NewFunction("main", ir.TypeI64)
		f := main.NewTemp(ir.TypeI64, "worker")
		main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{Dest: f, BuiltinID: "async", Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64)}})
		main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{BuiltinID: "cancel", Args: []ir.Value{f}})
		main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
		p.AddFunction(main)
		_, listing, err := SelectCodeEmitter(Target{OS: "linux", Arch: arch}, false).Compile(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(listing, "fn___joss_future_io_update:") || !strings.Contains(listing, "fn___joss_future_for_cancel:") {
			t.Fatalf("%s cancellation linkage", arch)
		}
	}
}
