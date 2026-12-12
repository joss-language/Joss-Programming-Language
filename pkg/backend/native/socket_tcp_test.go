package native

import (
	"bytes"
	"net"
	"runtime"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestAMD64SocketTCPEmitsResolverAndConnectPerPlatform(t *testing.T) {
	program := ir.NewProgram("socket_tcp")
	main := ir.NewFunction("main", ir.TypeI64)
	result := main.NewTemp(ir.TypeI64, "socket")
	main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		Dest: result, ClassName: "Socket", MethodName: "tcp",
		Args: []ir.Value{ir.NewConstString("localhost"), ir.NewConstString("8080")},
	})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(main)

	for _, target := range []Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "darwin", Arch: "amd64"},
	} {
		binary, _, err := SelectCodeEmitter(target, false).Compile(program)
		if err != nil {
			t.Fatalf("compile %s Socket::tcp: %v", target, err)
		}
		for _, symbol := range []string{"getaddrinfo\x00", "freeaddrinfo\x00"} {
			if !bytes.Contains(binary, []byte(symbol)) {
				t.Errorf("%s binary missing %s import", target, symbol[:len(symbol)-1])
			}
		}
		if target.OS == "windows" {
			if !bytes.Contains(binary, []byte("connect\x00")) || !bytes.Contains(binary, []byte("ws2_32.dll\x00")) {
				t.Errorf("%s binary missing Winsock connect imports", target)
			}
		} else if target.OS == "linux" {
			if !bytes.Contains(binary, []byte{0xB8, 0x2A, 0, 0, 0, 0x0F, 0x05}) {
				t.Error("linux-amd64 Socket::tcp missing connect syscall")
			}
		} else {
			if !bytes.Contains(binary, []byte{0xB8, 0x62, 0, 0, 2, 0x0F, 0x05}) {
				t.Error("darwin-amd64 Socket::tcp missing connect syscall")
			}
			if !bytes.Contains(binary, []byte("_getaddrinfo\x00")) || !bytes.Contains(binary, []byte("_freeaddrinfo\x00")) {
				t.Error("darwin-amd64 Socket::tcp missing dyld resolver bindings")
			}
		}
	}
}

func TestWindowsAMD64SocketTCPJITExecutesResolverAndRefusedConnect(t *testing.T) {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		t.Skip("requires real Windows AMD64")
	}
	program := ir.NewProgram("socket_tcp_jit")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		ClassName: "Socket", MethodName: "tcp",
		Args: []ir.Value{ir.NewConstString("127.0.0.1"), ir.NewConstString("1")},
	})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(main)

	executable, err := SelectCodeEmitter(Target{OS: "windows", Arch: "amd64"}, false).CompileInMemory(program)
	if err != nil {
		t.Fatalf("compile Socket::tcp JIT: %v", err)
	}
	defer executable.Free()
	exitCode, err := executable.Execute()
	if err != nil {
		t.Fatalf("execute Socket::tcp JIT: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("Socket::tcp refused-connect probe exit = %d, want 0", exitCode)
	}
}

func TestARM64SocketTCPEmitsResolverAndConnectPerPlatform(t *testing.T) {
	program := ir.NewProgram("socket_tcp_arm64")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		ClassName: "Socket", MethodName: "tcp",
		Args: []ir.Value{ir.NewConstString("localhost"), ir.NewConstString("8080")},
	})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(main)

	for _, target := range []Target{
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		binary, listing, err := SelectCodeEmitter(target, false).Compile(program)
		if err != nil {
			t.Fatalf("compile %s Socket::tcp: %v", target, err)
		}
		for _, symbol := range []string{"getaddrinfo\x00", "freeaddrinfo\x00"} {
			if !bytes.Contains(binary, []byte(symbol)) {
				t.Errorf("%s binary missing %s import", target, symbol[:len(symbol)-1])
			}
		}
		if target.OS == "windows" {
			if !bytes.Contains(binary, []byte("connect\x00")) || bytes.Contains([]byte(listing), []byte("svc #0")) {
				t.Errorf("%s did not use a pure Winsock outbound path", target)
			}
		} else if target.OS == "darwin" {
			if !bytes.Contains(binary, []byte("_getaddrinfo\x00")) || !bytes.Contains(binary, []byte("_freeaddrinfo\x00")) || !bytes.Contains([]byte(listing), []byte("svc #0x80")) {
				t.Errorf("%s missing dyld resolver binding or Darwin connect syscall", target)
			}
		} else if target.OS == "android" {
			if !bytes.Contains(binary, []byte("libc.so\x00")) {
				t.Error("android-arm64 Socket::tcp must bind Android libc.so")
			}
			// Android Bionic struct addrinfo places ai_addr at offset 32 (after ai_canonname).
			if !bytes.Contains([]byte(listing), []byte("ldr x1, [x21, #32]")) {
				t.Error("android-arm64 Socket::tcp must load ai_addr from offset 32")
			}
		}
	}
}

func TestSocketTLSEmitsDynamicAdapterAcrossAllTargets(t *testing.T) {
	program := ir.NewProgram("socket_tls")
	main := ir.NewFunction("main", ir.TypeI64)
	result := main.NewTemp(ir.TypeI64, "tls_socket")
	main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		Dest: result, ClassName: "Socket", MethodName: "tls",
		Args: []ir.Value{ir.NewConstString("example.com"), ir.NewConstString("443")},
	})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(main)

	for _, target := range []Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		binary, _, err := SelectCodeEmitter(target, false).Compile(program)
		if err != nil {
			t.Fatalf("compile %s Socket::tls: %v", target, err)
		}
		if target.OS == "windows" {
			for _, symbol := range []string{"LoadLibraryA\x00", "GetProcAddress\x00"} {
				if !bytes.Contains(binary, []byte(symbol)) {
					t.Errorf("%s Socket::tls missing %s import", target, symbol[:len(symbol)-1])
				}
			}
		} else {
			for _, symbol := range []string{"dlopen\x00", "dlsym\x00"} {
				if !bytes.Contains(binary, []byte(symbol)) {
					t.Errorf("%s Socket::tls missing %s import", target, symbol[:len(symbol)-1])
				}
			}
		}
		for _, tlsSym := range []string{"SSL_connect\x00", "SSL_read\x00", "SSL_write\x00", "SSL_set1_host\x00"} {
			if !bytes.Contains(binary, []byte(tlsSym)) {
				t.Errorf("%s Socket::tls missing dynamic TLS symbol %q", target, tlsSym[:len(tlsSym)-1])
			}
		}
	}
}

func TestWindowsAMD64SocketTLSJITExecutesCleanlyOnRefusedPort(t *testing.T) {
	if runtime.GOOS != "windows" || runtime.GOARCH != "amd64" {
		t.Skip("requires real Windows AMD64")
	}
	program := ir.NewProgram("socket_tls_jit")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		ClassName: "Socket", MethodName: "tls",
		Args: []ir.Value{ir.NewConstString("127.0.0.1"), ir.NewConstString("1")},
	})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(main)

	executable, err := SelectCodeEmitter(Target{OS: "windows", Arch: "amd64"}, false).CompileInMemory(program)
	if err != nil {
		t.Fatalf("compile Socket::tls JIT: %v", err)
	}
	defer executable.Free()
	exitCode, err := executable.Execute()
	if err != nil {
		t.Fatalf("execute Socket::tls JIT: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("Socket::tls refused-port probe exit = %d, want 0", exitCode)
	}
}

func TestSocketListenerOmitsOutboundResolver(t *testing.T) {
	port := "8080"
	if runtime.GOOS == "linux" {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, port, err = net.SplitHostPort(listener.Addr().String())
		closeErr := listener.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("choose loopback test port: address=%v close=%v", err, closeErr)
		}
	}

	program := ir.NewProgram("socket_listener")
	main := ir.NewFunction("main", ir.TypeI64)
	socket := main.NewTemp(ir.TypeI64, "listener")
	main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		Dest: socket, ClassName: "Socket", MethodName: "listen",
		Args: []ir.Value{ir.NewConstString("127.0.0.1"), ir.NewConstString(port)},
	})
	success := main.NewBlock("listening")
	failure := main.NewBlock("bind_failed")
	listening := main.NewTemp(ir.TypeBool, "socket_open")
	main.EntryBlock.AddInstruction(&ir.CompareInst{
		Op: ir.OpCmpNe, Dest: listening, Left: socket, Right: ir.NewConstInt(0, ir.TypeI64),
	})
	main.EntryBlock.SetTerminator(&ir.BranchTerminator{Cond: listening, TrueBlock: success, FalseBlock: failure})
	success.AddInstruction(&ir.CallHostServiceInst{
		ClassName: "Socket", MethodName: "close", Args: []ir.Value{socket},
	})
	success.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	failure.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(1, ir.TypeI64)})
	program.AddFunction(main)

	for _, target := range []Target{
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.OS+"-"+target.Arch, func(t *testing.T) {
			binary, _, err := SelectCodeEmitter(target, false).Compile(program)
			if err != nil {
				t.Fatal(err)
			}
			for _, symbol := range []string{"getaddrinfo", "freeaddrinfo"} {
				if bytes.Contains(binary, []byte(symbol+"\x00")) {
					t.Errorf("listener binary imports unused outbound resolver symbol %s", symbol)
				}
			}
		})
	}

	if runtime.GOOS == "linux" {
		t.Run("linux-in-memory", func(t *testing.T) {
			executable, err := SelectCodeEmitter(HostTarget(), false).CompileInMemory(program)
			if err != nil {
				t.Fatal(err)
			}
			defer executable.Free()
			exitCode, err := executable.Execute()
			if err != nil || exitCode != 0 {
				t.Fatalf("execute loopback listener: exit=%d, err=%v", exitCode, err)
			}
		})
	}
}
