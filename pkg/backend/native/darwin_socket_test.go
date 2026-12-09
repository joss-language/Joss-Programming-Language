package native

import (
	"bytes"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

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
	if !bytes.Contains(binary, []byte{0x66, 0xC7, 0x45, 0xA0, 0x10, 0x02}) {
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
			main.EntryBlock.AddInstruction(&ir.CallInst{Dest: f, Callee: "fn_async", Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64)}})
			main.EntryBlock.AddInstruction(&ir.CallInst{Callee: "fn_cancel", Args: []ir.Value{f}})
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
			main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
				ClassName: "Socket", MethodName: "receive",
				Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(32, ir.TypeI64)},
			})
			main.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
				ClassName: "Socket", MethodName: "send",
				Args: []ir.Value{ir.NewConstInt(0, ir.TypeI64), ir.NewConstString("hi")},
			})
			main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
			program.AddFunction(main)

			binary, _, err := SelectCodeEmitter(target, false).Compile(program)
			if err != nil {
				t.Fatalf("compile %s: %v", target, err)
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

				binary, _, err := SelectCodeEmitter(target, false).Compile(program)
				if err != nil {
					t.Fatalf("compile %s (cancellable=%t): %v", target, cancellable, err)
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
