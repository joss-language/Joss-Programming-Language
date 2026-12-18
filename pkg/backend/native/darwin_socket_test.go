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
		for _, symbol := range []string{"fn___joss_socket_connect_wait:", "__joss_socket_connect_once:", "__joss_socket_error:", "__joss_socket_poll_once:"} {
			if strings.Count(listing, symbol) != 1 {
				t.Errorf("%s missing or duplicate %s", target, symbol)
			}
		}
		if strings.Contains(listing, "__joss_socket_connect_cancellable:") {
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
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(main)

	binary, _, err := SelectCodeEmitter(Target{OS: "darwin", Arch: "amd64"}, false).Compile(program)
	if err != nil {
		t.Fatalf("compile Darwin AMD64: %v", err)
	}

	// mov eax, Darwin syscall; syscall. These cover socket, bind, listen,
	// accept, read, write and close. Linux numbers must not leak into this path.
	for name, opcode := range map[string][]byte{
		"socket": {0xB8, 0x61, 0x00, 0x00, 0x02, 0x0F, 0x05},
		"bind":   {0xB8, 0x68, 0x00, 0x00, 0x02, 0x0F, 0x05},
		"listen": {0xB8, 0x6A, 0x00, 0x00, 0x02, 0x0F, 0x05},
		"accept": {0xB8, 0x1E, 0x00, 0x00, 0x02, 0x0F, 0x05},
		"read":   {0xB8, 0x03, 0x00, 0x00, 0x02, 0x0F, 0x05},
		"write":  {0xB8, 0x04, 0x00, 0x00, 0x02, 0x0F, 0x05},
		"close":  {0xB8, 0x06, 0x00, 0x00, 0x02, 0x0F, 0x05},
	} {
		if !bytes.Contains(binary, opcode) {
			t.Errorf("Darwin AMD64 server is missing %s syscall opcode", name)
		}
	}
	// The bind adapter places sockaddr_in immediately after the shadow area at [rsp+32].
	if !bytes.Contains(binary, []byte{0x66, 0xC7, 0x44, 0x24, 0x20, 0x10, 0x02}) {
		t.Error("Darwin AMD64 sockaddr_in is missing sin_len=16 and AF_INET=2")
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
			for _, symbol := range []string{
				"fn___joss_socket_poll:", "__joss_socket_poll_once:", "fn___joss_socket_transfer:",
				"__joss_socket_recv_once:", "__joss_socket_send_once:", "fn___joss_socket_accept_wait:",
				"__joss_socket_nonblock_mask:", "__joss_socket_accept_once:", "__joss_socket_fcntl:",
				"__joss_socket_close_fd:", "fn___joss_socket_connect_wait:", "__joss_socket_connect_once:",
				"__joss_socket_error:",
			} {
				want := 1
				if target.OS == "windows" {
					want = 0
				}
				if got := strings.Count(listing, symbol); got != want {
					t.Errorf("%s has %d definitions of %s, want %d", target, got, symbol, want)
				}
			}
			for _, owner := range []string{"__joss_socket_tls_wait", "__joss_socket_tls_retry", "__joss_socket_tls_ready", "__joss_future_for_cancel", "__joss_future_io_update", "__joss_tcp_socket", "__joss_listen_socket", "__joss_tls_socket", "__joss_tls_handshake", "__joss_tls_step", "__joss_close_tls_socket"} {
				if strings.Count(listing, "fn_"+owner+":") != 1 {
					t.Errorf("%s missing Joss socket owner %s", target, owner)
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
