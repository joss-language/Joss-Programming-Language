package native

import (
	"bytes"
	"net"
	"runtime"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

// Inspect the resolved Joss function in the same image that produced the
// executable. A matching instruction elsewhere in a large runtime is not proof.
func socketImage(t *testing.T, program *ir.Program, target Target) *JossBackendImageResult {
	t.Helper()
	linked, err := linkImageLibraries(program, target)
	if err != nil {
		t.Fatal(target, err)
	}
	if err := validateSharedBackendCapabilities(linked, target, false); err != nil {
		t.Fatal(target, err)
	}
	img, err := NewJossNativeBackend(target, false).compileViaWire(linked, "aot")
	if err != nil || len(img.ExecutableBytes) == 0 {
		t.Fatalf("%s socket image: %v", target, err)
	}
	return img
}

func socketOwnerCode(t *testing.T, img *JossBackendImageResult, name string) []byte {
	t.Helper()
	start, ok := img.TextSymbols["fn_"+name]
	if !ok || int(start) >= len(img.Text) {
		t.Fatalf("missing or invalid .text offset for %s", name)
	}
	end := uint32(len(img.Text))
	for symbol, offset := range img.TextSymbols {
		if offset > start && offset < end && strings.HasPrefix(symbol, "fn_") && !strings.Contains(symbol, "::") {
			end = offset
		}
	}
	return img.Text[start:end]
}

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
		img := socketImage(t, program, target)
		binary := img.ExecutableBytes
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
			code := socketOwnerCode(t, img, "__joss_linux_connect_once")
			// The declarative ABI stages the syscall number in the first
			// outgoing slot and reloads it into RAX immediately before syscall.
			if !bytes.Contains(code, []byte{0x41, 0xBA, 42, 0, 0, 0, 0x4c, 0x89, 0x94, 0x24, 0, 0, 0, 0}) ||
				!bytes.Contains(code, []byte{0x48, 0x8b, 0x84, 0x24, 0, 0, 0, 0, 0x0f, 0x05}) {
				t.Error("linux-amd64 Socket::tcp missing connect syscall 42")
			}
		} else {
			socketOwnerCode(t, img, "__joss_darwin_connect_once")
			if !bytes.Contains(binary, []byte("_connect\x00")) || !bytes.Contains(binary, []byte("___error\x00")) {
				t.Error("darwin-amd64 Socket::tcp missing libc connect or errno")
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
		img := socketImage(t, program, target)
		binary := img.ExecutableBytes
		for _, symbol := range []string{"getaddrinfo\x00", "freeaddrinfo\x00"} {
			if !bytes.Contains(binary, []byte(symbol)) {
				t.Errorf("%s binary missing %s import", target, symbol[:len(symbol)-1])
			}
		}
		if target.OS == "windows" {
			if !bytes.Contains(binary, []byte("connect\x00")) || bytes.Contains(socketOwnerCode(t, img, "__joss_socket_connect_address"), []byte{1, 0, 0, 0xd4}) {
				t.Errorf("%s did not use a pure Winsock outbound path", target)
			}
		} else if target.OS == "darwin" {
			socketOwnerCode(t, img, "__joss_darwin_connect_once")
			for _, sym := range []string{"_getaddrinfo", "_freeaddrinfo", "_connect", "___error"} {
				if !bytes.Contains(binary, []byte(sym+"\x00")) {
					t.Errorf("%s missing dyld binding for %s", target, sym)
				}
			}
		} else {
			code := socketOwnerCode(t, img, "__joss_linux_connect_once")
			if !bytes.Contains(code, []byte{0x6e, 0x19, 0x80, 0xd2}) || !bytes.Contains(code, []byte{0xe8, 3, 0x40, 0xf9, 1, 0, 0, 0xd4}) {
				t.Errorf("%s missing connect syscall 203 in x8", target)
			}
			if target.OS == "android" {
				if !bytes.Contains(binary, []byte("libc.so\x00")) || bytes.Contains(binary, []byte("libc.so.6\x00")) ||
					!bytes.Contains(binary, []byte("/system/bin/linker64\x00")) {
					t.Error("android-arm64 Socket::tcp must bind Bionic and the Android loader")
				}
				// The BSD/Bionic owner supplies ai_addr offset 32 as the
				// third argument (x2) to the shared address loader.
				if !bytes.Contains(socketOwnerCode(t, img, "__joss_socket_connect_bsd"), []byte{2, 4, 0x80, 0xd2}) {
					t.Error("android-arm64 Socket::tcp must load ai_addr from offset 32")
				}
				if _, found := img.TextSymbols["fn___joss_socket_connect_glibc"]; found {
					t.Fatal("unexpected glibc address layout in Bionic image")
				}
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
