package native_test

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"runtime"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestARM64WindowsCoreRuntimeUsesWin32Imports(t *testing.T) {
	program := ir.NewProgram("windows_arm64_allocator")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(main)

	binaryImage, _, err := backend.NewARM64Builder(backend.Target{OS: "windows", Arch: "arm64"}, false).Compile(program)
	if err != nil {
		t.Fatal(err)
	}
	for _, symbol := range []string{"VirtualAlloc\x00", "ExitProcess\x00", "GetStdHandle\x00", "WriteFile\x00"} {
		if !bytes.Contains(binaryImage, []byte(symbol)) {
			t.Fatalf("Windows ARM64 core runtime does not import %s", strings.TrimSuffix(symbol, "\x00"))
		}
	}
	if !bytes.Contains(binaryImage, []byte("KERNEL32.dll\x00")) {
		t.Fatal("Windows ARM64 allocator is missing its kernel32 import descriptor")
	}
	image, err := pe.NewFile(bytes.NewReader(binaryImage))
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	header, ok := image.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || image.Machine != pe.IMAGE_FILE_MACHINE_ARM64 || header.DllCharacteristics&0x160 != 0x160 {
		t.Fatal("Windows ARM64 requires a relocatable PE32+ image with ASLR and NX")
	}
}

func TestARM64_JITExecutesSharedEmitterOutput(t *testing.T) {
	if runtime.GOARCH != "arm64" {
		t.Skip("ARM64 in-memory JIT requires an ARM64 host")
	}
	program := ir.NewProgram("arm64_jit_return")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(42, ir.TypeI64)})
	program.AddFunction(main)

	emitter := backend.NewARM64Builder(backend.HostTarget(), false)
	executable, err := emitter.CompileInMemory(program)
	if err != nil {
		t.Fatalf("CompileInMemory() error = %v", err)
	}
	defer executable.Free()
	if got, err := executable.Execute(); err != nil || got != 42 {
		t.Fatalf("ARM64 JIT Execute() = (%d, %v), want (42, nil)", got, err)
	}
}

func TestARM64_HelloWorld_InstructionsAndELF(t *testing.T) {
	prog := ir.NewProgram("hello_arm64")
	fn := ir.NewFunction("main", ir.TypeI64)

	cs := ir.NewConstString("Hello AArch64 World")
	fn.EntryBlock.AddInstruction(&ir.CallInst{
		Callee: "print",
		Args:   []ir.Value{cs},
	})
	fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(fn)

	// 1. Target Linux ARM64
	target := backend.Target{OS: "linux", Arch: "arm64"}
	builder := backend.NewARM64Builder(target, false)
	binBytes, asmListing, err := builder.Compile(prog)
	if err != nil {
		t.Fatalf("ARM64Builder.Compile falló: %v", err)
	}

	if len(binBytes) < 4096 {
		t.Fatalf("Binario generado demasiado pequeño: %d bytes", len(binBytes))
	}

	// Verificar cabecera ELF
	eIdentMagic := string(binBytes[0:4])
	if eIdentMagic != "\x7fELF" {
		t.Errorf("Cabecera ELF inválida: %q", eIdentMagic)
	}
	eMachine := binary.LittleEndian.Uint16(binBytes[18:20])
	if eMachine != 0x00B7 {
		t.Errorf("e_machine esperado 0x00B7 (EM_AARCH64), obtenido 0x%04X", eMachine)
	}

	// Verificar offset 0x1000 (.text)
	textOffset := 4096

	// En x86-64 era: 0x55 (push rbp), 0x48 0x89 0xE5 (mov rbp, rsp)
	if binBytes[textOffset] == 0x55 && binBytes[textOffset+1] == 0x48 {
		t.Fatalf("CRÍTICO: El binario ARM64 contiene instrucciones x86_64 en .text!")
	}

	// En AArch64 _start debe comenzar con STP x29, x30, [sp, #-32]! y MOV x29, sp
	inst1 := binary.LittleEndian.Uint32(binBytes[textOffset+4 : textOffset+8])
	if inst1 != 0x910003FD {
		t.Errorf("Instrucción 1 esperada 'mov x29, sp' (0x910003FD), obtenido 0x%08X", inst1)
	}

	// Verificar presencia de llamada al sistema Linux AArch64: svc #0 (0xD4000001)
	foundSVC0 := false
	for i := textOffset; i < len(binBytes)-4; i += 4 {
		inst := binary.LittleEndian.Uint32(binBytes[i : i+4])
		if inst == 0xD4000001 {
			foundSVC0 = true
			break
		}
	}
	if !foundSVC0 {
		t.Errorf("No se encontró instrucción 'svc #0' (0xD4000001) para syscalls de Linux ARM64")
	}

	// Verificar presencia de retorno AArch64: ret (0xD65F03C0)
	foundRET := false
	for i := textOffset; i < len(binBytes)-4; i += 4 {
		inst := binary.LittleEndian.Uint32(binBytes[i : i+4])
		if inst == 0xD65F03C0 {
			foundRET = true
			break
		}
	}
	if !foundRET {
		t.Errorf("No se encontró instrucción 'ret' (0xD65F03C0)")
	}

	_ = asmListing
}

func TestARM64_Darwin_MachO(t *testing.T) {
	prog := ir.NewProgram("hello_darwin_arm64")
	fn := ir.NewFunction("main", ir.TypeI64)

	cs := ir.NewConstString("Hello Apple Silicon")
	fn.EntryBlock.AddInstruction(&ir.CallInst{
		Callee: "print",
		Args:   []ir.Value{cs},
	})
	fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(fn)

	target := backend.Target{OS: "darwin", Arch: "arm64"}
	builder := backend.NewARM64Builder(target, false)
	binBytes, _, err := builder.Compile(prog)
	if err != nil {
		t.Fatalf("ARM64Builder.Compile Darwin falló: %v", err)
	}

	// Verificar Mach-O 64 magic (0xfeedfacf)
	magic := binary.LittleEndian.Uint32(binBytes[0:4])
	if magic != 0xfeedfacf {
		t.Errorf("Mach-O magic inválido: 0x%08X", magic)
	}

	cpuType := binary.LittleEndian.Uint32(binBytes[4:8])
	if cpuType != 0x0100000c {
		t.Errorf("Mach-O cpuType esperado 0x0100000c (CPU_TYPE_ARM64), obtenido 0x%08X", cpuType)
	}

	// Verificar presencia de syscall Darwin: svc #0x80 (0xD4001001)
	foundSVC80 := false
	for i := 0; i < len(binBytes)-4; i += 4 {
		inst := binary.LittleEndian.Uint32(binBytes[i : i+4])
		if inst == 0xD4001001 {
			foundSVC80 = true
			break
		}
	}
	if !foundSVC80 {
		t.Errorf("No se encontró instrucción 'svc #0x80' (0xD4001001) para syscalls de macOS Darwin ARM64")
	}
}

func TestARM64_ArithmeticAndFunctions(t *testing.T) {
	prog := ir.NewProgram("math_arm64")

	// Function: add(a, b) -> a + b
	fnAdd := ir.NewFunction("add", ir.TypeI64)
	pA := fnAdd.AddParam("a", ir.TypeI64)
	pB := fnAdd.AddParam("b", ir.TypeI64)
	tAdd := fnAdd.NewTemp(ir.TypeI64, "add_res")
	fnAdd.EntryBlock.AddInstruction(&ir.BinaryInst{
		Op:    ir.OpAdd,
		Dest:  tAdd,
		Left:  pA,
		Right: pB,
	})
	fnAdd.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: tAdd})
	prog.AddFunction(fnAdd)

	// Function: main()
	fnMain := ir.NewFunction("main", ir.TypeI64)
	c10 := ir.NewConstInt(10, ir.TypeI64)
	c20 := ir.NewConstInt(20, ir.TypeI64)
	tRes := fnMain.NewTemp(ir.TypeI64, "main_res")
	fnMain.EntryBlock.AddInstruction(&ir.CallInst{
		Callee: "add",
		Args:   []ir.Value{c10, c20},
		Dest:   tRes,
	})
	fnMain.EntryBlock.AddInstruction(&ir.CallInst{
		Callee: "print",
		Args:   []ir.Value{tRes},
	})
	fnMain.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: tRes})
	prog.AddFunction(fnMain)

	target := backend.Target{OS: "linux", Arch: "arm64"}
	builder := backend.NewARM64Builder(target, false)
	binBytes, asmListing, err := builder.Compile(prog)
	if err != nil {
		t.Fatalf("ARM64Builder.Compile math falló: %v", err)
	}

	if len(binBytes) == 0 {
		t.Fatal("Binario vacío")
	}

	// Verificar presencia de instrucción ADD en AArch64: add x2, x0, x1 = 0x8B010002
	foundADD := false
	for i := 4096; i < len(binBytes)-4; i += 4 {
		inst := binary.LittleEndian.Uint32(binBytes[i : i+4])
		if inst == 0x8B010002 {
			foundADD = true
			break
		}
	}
	if !foundADD {
		t.Errorf("No se encontró instrucción AArch64 'add x2, x0, x1' (0x8B010002)")
	}

	_ = asmListing
}

func TestARM64_StringLengthCountsUTF8Runes(t *testing.T) {
	p := parser.NewParser(parser.NewLexer(`public func main(): int { return strlen("Ñ🚀") }`))
	units := []analyzer.SourceUnit{{Path: "strlen_arm64.joss", Program: p.ParseProgram()}}
	if len(p.Errors()) != 0 {
		t.Fatal(p.Errors())
	}
	for _, target := range []backend.Target{
		{OS: "linux", Arch: "arm64"}, {OS: "windows", Arch: "arm64"}, {OS: "darwin", Arch: "arm64"}, {OS: "android", Arch: "arm64"},
	} {
		t.Run(target.OS, func(t *testing.T) {
			prepared := core.AnalyzeSourceUnitsForTarget(units, target.OS, target.Arch).Prepared
			if prepared.HasErrors() {
				t.Fatal(prepared.Diagnostics)
			}
			reach := analyzer.BuildReachabilityGraph(prepared, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
			prog, err := ir.LowerAndVerify(prepared, "strlen_arm64", reach)
			if err != nil {
				t.Fatal(err)
			}
			if owner := prog.Functions["__joss_utf8_length"]; owner == nil || owner.SourceFile != "<std/strings/utf8.joss>" {
				t.Fatal("missing canonical UTF-8 owner")
			}
			builder := backend.NewARM64Builder(target, false)
			bin, listing, err := builder.Compile(prog)
			if err != nil {
				t.Fatalf("Compile(%s) failed: %v", target, err)
			}
			if len(bin) == 0 || !strings.Contains(listing, "fn___joss_utf8_length:") || strings.Contains(listing, ".strlen_rune_loop:") {
				t.Fatalf("%s must use the shared Joss UTF-8 implementation", target)
			}
		})
	}
}

func TestARM64_TimeBuiltinHasPerOSClockPrimitive(t *testing.T) {
	prog := ir.NewProgram("time_arm64")
	fn := ir.NewFunction("main", ir.TypeI64)
	seconds := fn.NewTemp(ir.TypeI64, "seconds")
	fn.EntryBlock.AddInstruction(&ir.CallBuiltinInst{Dest: seconds, BuiltinID: "time"})
	fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: seconds})
	prog.AddFunction(fn)

	targets := []struct {
		target backend.Target
		want   string
	}{
		{backend.Target{OS: "linux", Arch: "arm64"}, "CLOCK_REALTIME via clock_gettime syscall"},
		{backend.Target{OS: "android", Arch: "arm64"}, "CLOCK_REALTIME via clock_gettime syscall"},
		{backend.Target{OS: "darwin", Arch: "arm64"}, "gettimeofday syscall"},
		{backend.Target{OS: "windows", Arch: "arm64"}, "Windows KUSER_SHARED_DATA SystemTime"},
	}
	for _, tc := range targets {
		t.Run(tc.target.DashString(), func(t *testing.T) {
			builder := backend.NewARM64Builder(tc.target, false)
			binary, listing, err := builder.Compile(prog)
			if err != nil {
				t.Fatalf("Compile(%s) failed: %v", tc.target, err)
			}
			if len(binary) == 0 || !strings.Contains(listing, "fn_time:") || !strings.Contains(listing, tc.want) {
				t.Fatalf("%s did not emit its clock primitive", tc.target)
			}
		})
	}
}

func TestARM64_WindowsPE32Plus_And_ObjectsCollections(t *testing.T) {
	prog := ir.NewProgram("full_arm64")
	fnMain := ir.NewFunction("main", ir.TypeI64)

	tObj := fnMain.NewTemp(ir.PtrType(ir.StructType("User", nil)), "obj")
	fnMain.EntryBlock.AddInstruction(&ir.NewObjectInst{
		Dest:      tObj,
		ClassName: "User",
	})
	fnMain.EntryBlock.AddInstruction(&ir.StoreFieldInst{
		Obj:       tObj,
		FieldName: "name",
		Val:       ir.NewConstString("Ada"),
	})
	tField := fnMain.NewTemp(ir.TypeString, "field")
	fnMain.EntryBlock.AddInstruction(&ir.LoadFieldInst{
		Dest:      tField,
		Obj:       tObj,
		FieldName: "name",
	})
	tConcat := fnMain.NewTemp(ir.TypeString, "concat")
	fnMain.EntryBlock.AddInstruction(&ir.CallRuntimeInst{
		Dest: tConcat,
		Func: "str_concat",
		Args: []ir.Value{ir.NewConstString("Hello "), tField},
	})
	fnMain.EntryBlock.AddInstruction(&ir.CallInst{
		Callee: "print",
		Args:   []ir.Value{tConcat},
	})
	fnMain.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(fnMain)

	for _, target := range []backend.Target{
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "windows", Arch: "arm64"},
	} {
		builder := backend.NewARM64Builder(target, false)
		binBytes, _, err := builder.Compile(prog)
		if err != nil {
			t.Fatalf("ARM64Builder.Compile(%s) falló: %v", target, err)
		}
		if builder.NeedsHostBridge() {
			t.Errorf("ARM64Builder(%s) no debe activar NeedsHostBridge", target)
		}
		if target.OS == "windows" {
			if string(binBytes[0:2]) != "MZ" {
				t.Errorf("Cabecera MZ inválida para windows/arm64")
			}
			machine := binary.LittleEndian.Uint16(binBytes[0x44:0x46])
			if machine != 0xAA64 {
				t.Errorf("PE Machine esperado 0xAA64 (IMAGE_FILE_MACHINE_ARM64), obtenido 0x%04X", machine)
			}
		}
	}
}

func TestARM64_FloatingPoint_TryCatch_And_GranDB(t *testing.T) {
	prog := ir.NewProgram("fp_try_grandb_arm64")

	fnMain := ir.NewFunction("main", ir.TypeI64)
	tSum := fnMain.NewTemp(ir.TypeF64, "fp_sum")
	fnMain.EntryBlock.AddInstruction(&ir.BinaryInst{
		Op:    ir.OpAdd,
		Dest:  tSum,
		Left:  ir.NewConstFloat(1.5, ir.TypeF64),
		Right: ir.NewConstFloat(2.5, ir.TypeF64),
	})
	tCmp := fnMain.NewTemp(ir.TypeBool, "fp_cmp")
	fnMain.EntryBlock.AddInstruction(&ir.CompareInst{
		Op:    ir.OpCmpEq,
		Dest:  tCmp,
		Left:  tSum,
		Right: ir.NewConstFloat(4.0, ir.TypeF64),
	})

	tryBlock := &ir.BasicBlock{Label: "try_body"}
	catchBlock := &ir.BasicBlock{Label: "catch_body"}
	excTemp := fnMain.NewTemp(ir.TypeString, "err")

	tryBlock.AddInstruction(&ir.ThrowInst{Val: ir.NewConstString("boom")})

	catchBlock.AddInstruction(&ir.CallInst{
		Callee: "print",
		Args:   []ir.Value{excTemp},
	})

	fnMain.EntryBlock.AddInstruction(&ir.TryCatchInst{
		ID:          1,
		TryBlocks:   []*ir.BasicBlock{tryBlock},
		CatchVar:    "err",
		CatchBlocks: []*ir.BasicBlock{catchBlock},
		CatchVarPtr: excTemp,
	})
	fnMain.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(fnMain)

	for _, target := range []backend.Target{
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "windows", Arch: "arm64"},
	} {
		builder := backend.NewARM64Builder(target, false)
		binBytes, asmListing, err := builder.Compile(prog)
		if err != nil {
			t.Fatalf("ARM64Builder.Compile(%s) falló en FP/TryCatch: %v", target, err)
		}
		if len(binBytes) < 4096 {
			t.Fatalf("Binario(%s) demasiado pequeño: %d", target, len(binBytes))
		}
		// Verificar presencia de fadd d2, d0, d1 (0x1E612802)
		foundFadd := false
		for i := 0; i <= len(binBytes)-4; i += 4 {
			if binary.LittleEndian.Uint32(binBytes[i:i+4]) == 0x1E612802 {
				foundFadd = true
				break
			}
		}
		if !foundFadd {
			t.Errorf("No se encontró instrucción hardware 'fadd d2, d0, d1' (0x1E612802) en %s\nASM:\n%s", target, asmListing)
		}
	}
}

func TestARM64_RejectsUnownedGranDBHostServices(t *testing.T) {
	prog := ir.NewProgram("grandb_arm64")
	fnMain := ir.NewFunction("main", ir.TypeI64)

	tTable := fnMain.NewTemp(ir.TypeI64, "q1")
	fnMain.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		Dest:       tTable,
		ClassName:  "GranDB",
		MethodName: "table",
		Args:       []ir.Value{ir.NewConstString("users")},
	})

	tWhere := fnMain.NewTemp(ir.TypeI64, "q2")
	fnMain.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		Dest:       tWhere,
		ClassName:  "GranDB",
		MethodName: "where",
		Args:       []ir.Value{tTable, ir.NewConstString("role"), ir.NewConstString("="), ir.NewConstString("admin")},
	})

	tSql := fnMain.NewTemp(ir.TypeString, "sql")
	fnMain.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		Dest:       tSql,
		ClassName:  "GranDB",
		MethodName: "toSql",
		Args:       []ir.Value{tWhere},
	})

	fnMain.EntryBlock.AddInstruction(&ir.CallInst{
		Callee: "print",
		Args:   []ir.Value{tSql},
	})
	fnMain.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(fnMain)

	for _, target := range []backend.Target{
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "windows", Arch: "arm64"},
	} {
		builder := backend.NewARM64Builder(target, false)
		if _, _, err := builder.Compile(prog); err == nil || !strings.Contains(err.Error(), "JOSS-NATIVE-001") || !strings.Contains(err.Error(), "GranDB::table") {
			t.Errorf("ARM64 %s must reject direct GranDB host shims without a Joss owner, got %v", target, err)
		}
	}
}

func TestARM64_ServerStart_FullEmission(t *testing.T) {
	prog := ir.NewProgram("server_arm64")
	fnMain := ir.NewFunction("main", ir.TypeI64)
	fnMain.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		ClassName:  "Server",
		MethodName: "start",
		Args:       nil,
	})
	fnMain.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(fnMain)
	httpStart := ir.NewFunction("HttpServer_start", ir.TypeI64)
	loop := httpStart.NewBlock("server_accept_loop")
	httpStart.EntryBlock.SetTerminator(&ir.JumpTerminator{Target: loop})
	loop.AddInstruction(&ir.CallHostServiceInst{ClassName: "Socket", MethodName: "listen", Args: []ir.Value{ir.NewConstString("0.0.0.0"), ir.NewConstInt(80, ir.TypeI64)}})
	// Force both I/O owners to be reachable even in this synthetic server.
	args := []ir.Value{ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(0, ir.TypeI64), ir.NewConstInt(32, ir.TypeI64)}
	loop.AddInstruction(&ir.ExternCallInst{Symbol: "__joss_socket_receive_into", CallingConv: "c", RetType: ir.TypeI64, Args: args})
	loop.AddInstruction(&ir.CallBuiltinInst{BuiltinID: "__joss_socket_send_raw", Args: args})
	loop.SetTerminator(&ir.JumpTerminator{Target: loop})
	prog.AddFunction(httpStart)

	for _, target := range []backend.Target{
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "windows", Arch: "arm64"},
	} {
		builder := backend.NewARM64Builder(target, false)
		binBytes, asmListing, err := builder.Compile(prog)
		if err != nil {
			t.Fatalf("ARM64Builder.Compile(%s) falló con Server.start: %v", target, err)
		}
		if len(binBytes) < 4096 {
			t.Fatalf("Binario ARM64(%s) demasiado pequeño: %d", target, len(binBytes))
		}
		if strings.Contains(asmListing, "fn_Server_start:") || !strings.Contains(asmListing, "fn_HttpServer_start:") {
			t.Errorf("asmListing(%s) debe enlazar directamente con HttpServer_start sin trampolín", target)
		}
		if !strings.Contains(asmListing, "server_accept_loop") {
			t.Errorf("asmListing(%s) no contiene el bucle de aceptación Joss", target)
		}
		if target.OS == "windows" {
			if strings.Contains(asmListing, "svc #0") {
				t.Error("Windows ARM64 server path emitted a Unix syscall")
			}
			for _, symbol := range []string{"WSAStartup\x00", "socket\x00", "bind\x00", "listen\x00", "accept\x00", "recv\x00", "send\x00", "closesocket\x00"} {
				if !bytes.Contains(binBytes, []byte(symbol)) {
					t.Errorf("Windows ARM64 server socket adapter is missing %s", strings.TrimSuffix(symbol, "\x00"))
				}
			}
		}
		for _, label := range []string{"fn_Socket_receive:", "fn_Socket_send:", "fn___joss_socket_recv_bytes:", "fn___joss_socket_send_bytes:"} {
			if strings.Contains(asmListing, label) {
				t.Errorf("server adapter %s still defines retired socket policy %s", target, label)
			}
		}
		if target.OS == "darwin" {
			for _, fragment := range []string{
				"strb w2, [x29, #17]",
				"b.cs .arm_listener_open_fail",
				"b.cs .arm_listener_bind_fail", "b.cs .arm_listener_start_fail", "b.cs .arm_listener_release_fail",
				"b.cs .arm_platform_accept_failed",
				"b.lt .arm_acc_fail",
				"b.cs .arm_platform_read_failed",
				"fn___joss_socket_read_checked:", "fn___joss_socket_io_address:",
				"fn___joss_socket_send_checked:",
				"b.cs .arm_send_raw_zero",
			} {
				if !strings.Contains(asmListing, fragment) {
					t.Errorf("Darwin ARM64 server ABI is missing %q", fragment)
				}
			}
		}
	}
}

func TestARM64_ArrayLastCompiles(t *testing.T) {
	program := ir.NewProgram("array_last_arm64")
	main := ir.NewFunction("main", ir.TypeI64)
	values := main.NewTemp(ir.ArrayType(ir.TypeI64), "values")
	main.EntryBlock.AddInstruction(&ir.NewArrayInst{
		Dest: values, ElemType: ir.TypeI64,
		Elements: []ir.Value{ir.NewConstInt(5, ir.TypeI64), ir.NewConstInt(7, ir.TypeI64)},
	})
	last := main.NewTemp(ir.TypeI64, "last")
	main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{
		Dest: last, BuiltinID: "array_pop", Args: []ir.Value{values},
	})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: last})
	program.AddFunction(main)
	builder := backend.NewARM64Builder(backend.Target{OS: "linux", Arch: "arm64"}, false)
	if _, _, err := builder.Compile(program); err != nil {
		t.Fatal(err)
	}
}
