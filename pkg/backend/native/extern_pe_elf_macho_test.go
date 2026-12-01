package native

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestPEEmitter_DynamicMultiDLLImports_AMD64AndARM64(t *testing.T) {
	extra := []PEImportSpec{
		{DLL: "KERNEL32.dll", Symbol: "GetCurrentProcessId"},
		{DLL: "KERNEL32.dll", Symbol: "GetTickCount64"},
		{DLL: "ws2_32.dll", Symbol: "WSAStartup"},
		{DLL: "bcrypt.dll", Symbol: "BCryptGenRandom"},
	}
	text := make([]byte, 64)
	rodata := []byte("hello-pe\x00")
	layout := PreparePERDataWithImports(len(text), rodata, false, extra)

	for _, spec := range extra {
		key := PEImportKey(spec.DLL, spec.Symbol)
		rva, ok := layout.DynamicIATRVAs[key]
		if !ok || rva == 0 {
			t.Fatalf("missing dynamic IAT RVA for %s", key)
		}
	}

	for _, arch := range []string{"amd64", "arm64"} {
		peBytes := EmitPE32PlusExecutableForArch(layout, text, dataFixedSize, false, false, arch)
		if len(peBytes) < 512 {
			t.Fatalf("%s PE too small: %d", arch, len(peBytes))
		}
		if peBytes[0] != 'M' || peBytes[1] != 'Z' {
			t.Fatalf("%s missing MZ header", arch)
		}
		if !bytes.Contains(peBytes, []byte("ws2_32.dll\x00")) {
			t.Fatalf("%s PE missing ws2_32.dll in import table", arch)
		}
		if !bytes.Contains(peBytes, []byte("bcrypt.dll\x00")) {
			t.Fatalf("%s PE missing bcrypt.dll in import table", arch)
		}
		if !bytes.Contains(peBytes, []byte("BCryptGenRandom\x00")) {
			t.Fatalf("%s PE missing BCryptGenRandom hint/name", arch)
		}
		expectedMachine := uint16(0x8664)
		if arch == "arm64" {
			expectedMachine = 0xAA64
		}
		gotMachine := binary.LittleEndian.Uint16(peBytes[68:70])
		if gotMachine != expectedMachine {
			t.Fatalf("%s COFF machine = 0x%x, want 0x%x", arch, gotMachine, expectedMachine)
		}
	}
}

func TestMachO64Emitter_CompleteLoadCommands_AMD64AndARM64(t *testing.T) {
	text := make([]byte, 128)
	rodata := []byte("hello-macho\x00")
	layout := PrepareMachOLayout(len(text), len(rodata))

	for _, arch := range []string{"amd64", "arm64"} {
		bin := EmitMachO64Executable(layout, text, rodata, 4096, arch)
		if len(bin) < 0x3000 {
			t.Fatalf("%s Mach-O too small: %d", arch, len(bin))
		}
		magic := binary.LittleEndian.Uint32(bin[0:4])
		if magic != macho64Magic {
			t.Fatalf("%s magic = 0x%x, want 0x%x", arch, magic, macho64Magic)
		}
		ncmds := binary.LittleEndian.Uint32(bin[16:20])
		if ncmds != 6 {
			t.Fatalf("%s ncmds = %d, want 6", arch, ncmds)
		}
		for _, expected := range []string{"__PAGEZERO", "__TEXT", "__DATA", "/usr/lib/dyld", "/usr/lib/libSystem.B.dylib"} {
			if !bytes.Contains(bin, []byte(expected)) {
				t.Fatalf("%s Mach-O missing %q", arch, expected)
			}
		}
	}
}

func TestELF64Emitter_AMD64AndARM64(t *testing.T) {
	text := make([]byte, 64)
	rodata := []byte("hello-elf\x00")
	layout := PrepareELFLayout(len(text), len(rodata))

	for _, arch := range []string{"amd64", "arm64"} {
		bin := EmitELF64Executable(layout, text, rodata, 4096, arch)
		if len(bin) < 0x2000 {
			t.Fatalf("%s ELF too small: %d", arch, len(bin))
		}
		if string(bin[0:4]) != "\x7fELF" {
			t.Fatalf("%s missing ELF magic", arch)
		}
		wantMachine := uint16(0x3E)
		if arch == "arm64" {
			wantMachine = 0xB7
		}
		gotMachine := binary.LittleEndian.Uint16(bin[18:20])
		if gotMachine != wantMachine {
			t.Fatalf("%s e_machine = 0x%x, want 0x%x", arch, gotMachine, wantMachine)
		}
	}
}

func TestNativeSyscallIntrinsic_X86_64AndAArch64(t *testing.T) {
	prog := ir.NewProgram("syscall_test")
	fn := ir.NewFunction("main", ir.TypeI64)
	bb := fn.EntryBlock
	res := fn.NewTemp(ir.TypeI64, "sys_res")
	bb.AddInstruction(&ir.CallBuiltinInst{
		Dest:      res,
		BuiltinID: "__joss_syscall",
		Args:      []ir.Value{&ir.ConstInt{Val: 39, ValueType: ir.TypeI64}}, // getpid
	})
	bb.SetTerminator(&ir.ReturnTerminator{Val: res})
	prog.AddFunction(fn)

	x64Bin, _, err := SelectCodeEmitter(Target{OS: "linux", Arch: "amd64"}, false).Compile(prog)
	if err != nil {
		t.Fatalf("linux/amd64 syscall compile failed: %v", err)
	}
	if !bytes.Contains(x64Bin, []byte{0x0F, 0x05}) {
		t.Fatalf("linux/amd64 binary missing syscall opcode 0F 05")
	}

	armLinuxBin, _, err := SelectCodeEmitter(Target{OS: "linux", Arch: "arm64"}, false).Compile(prog)
	if err != nil {
		t.Fatalf("linux/arm64 syscall compile failed: %v", err)
	}
	if !bytes.Contains(armLinuxBin, []byte{0x01, 0x00, 0x00, 0xD4}) {
		t.Fatalf("linux/arm64 binary missing svc #0 opcode")
	}

	armDarwinBin, _, err := SelectCodeEmitter(Target{OS: "darwin", Arch: "arm64"}, false).Compile(prog)
	if err != nil {
		t.Fatalf("darwin/arm64 syscall compile failed: %v", err)
	}
	if !bytes.Contains(armDarwinBin, []byte{0x01, 0x10, 0x00, 0xD4}) {
		t.Fatalf("darwin/arm64 binary missing svc #0x80 opcode")
	}
}

func TestELF64DynamicLinking_X86_64AndAArch64(t *testing.T) {
	prog := ir.NewProgram("elf_dyn_test")
	fn := ir.NewFunction("main", ir.TypeI64)
	bb := fn.EntryBlock
	res := fn.NewTemp(ir.TypeI64, "pid")
	bb.AddInstruction(&ir.ExternCallInst{
		Dest:        res,
		Symbol:      "getpid",
		LibraryPath: "libc.so.6",
		CallingConv: "c",
		RetType:     ir.TypeI64,
	})
	bb.SetTerminator(&ir.ReturnTerminator{Val: res})
	prog.AddFunction(fn)

	for _, arch := range []string{"amd64", "arm64"} {
		bin, _, err := SelectCodeEmitter(Target{OS: "linux", Arch: arch}, false).Compile(prog)
		if err != nil {
			t.Fatalf("linux/%s dynamic compile failed: %v", arch, err)
		}
		phnum := binary.LittleEndian.Uint16(bin[56:58])
		if phnum != 4 {
			t.Fatalf("linux/%s e_phnum = %d, want 4 (PT_LOADx2, PT_INTERP, PT_DYNAMIC)", arch, phnum)
		}
		if !bytes.Contains(bin, []byte("libc.so.6\x00")) {
			t.Fatalf("linux/%s missing DT_NEEDED libc.so.6", arch)
		}
		if !bytes.Contains(bin, []byte("getpid\x00")) {
			t.Fatalf("linux/%s missing .dynstr symbol getpid", arch)
		}
	}
}

func TestMachO64MultiDylib_X86_64AndAArch64(t *testing.T) {
	prog := ir.NewProgram("macho_dyn_test")
	fn := ir.NewFunction("main", ir.TypeI64)
	bb := fn.EntryBlock
	res := fn.NewTemp(ir.TypeI64, "res")
	bb.AddInstruction(&ir.ExternCallInst{
		Dest:        res,
		Symbol:      "sqlite3_libversion_number",
		LibraryPath: "/usr/lib/libsqlite3.dylib",
		CallingConv: "c",
		RetType:     ir.TypeI64,
	})
	bb.SetTerminator(&ir.ReturnTerminator{Val: res})
	prog.AddFunction(fn)

	for _, arch := range []string{"amd64", "arm64"} {
		bin, _, err := SelectCodeEmitter(Target{OS: "darwin", Arch: arch}, false).Compile(prog)
		if err != nil {
			t.Fatalf("darwin/%s dynamic compile failed: %v", arch, err)
		}
		ncmds := binary.LittleEndian.Uint32(bin[16:20])
		if ncmds != 7 {
			t.Fatalf("darwin/%s ncmds = %d, want 7 (with extra LC_LOAD_DYLIB)", arch, ncmds)
		}
		if !bytes.Contains(bin, []byte("/usr/lib/libSystem.B.dylib\x00")) || !bytes.Contains(bin, []byte("/usr/lib/libsqlite3.dylib\x00")) {
			t.Fatalf("darwin/%s missing expected LC_LOAD_DYLIB entries", arch)
		}
	}
}

func TestNativeByteBuffer_MultiArchAndJIT(t *testing.T) {
	prog := ir.NewProgram("bytebuf_test")
	fn := ir.NewFunction("main", ir.TypeI64)
	bb := fn.EntryBlock

	buf := fn.NewTemp(ir.PtrType(ir.TypeI64), "buf")
	bb.AddInstruction(&ir.AllocBufferInst{Dest: buf, Cap: &ir.ConstInt{Val: 32, ValueType: ir.TypeI64}})
	bb.AddInstruction(&ir.BufferSetInst{Buf: buf, Index: &ir.ConstInt{Val: 0, ValueType: ir.TypeI64}, Val: &ir.ConstInt{Val: 65, ValueType: ir.TypeI64}})
	bb.AddInstruction(&ir.BufferSetInst{Buf: buf, Index: &ir.ConstInt{Val: 1, ValueType: ir.TypeI64}, Val: &ir.ConstInt{Val: 7, ValueType: ir.TypeI64}})

	blen := fn.NewTemp(ir.TypeI64, "blen")
	bb.AddInstruction(&ir.BufferLenInst{Dest: blen, Buf: buf})
	b0 := fn.NewTemp(ir.TypeI64, "b0")
	bb.AddInstruction(&ir.BufferGetInst{Dest: b0, Buf: buf, Index: &ir.ConstInt{Val: 0, ValueType: ir.TypeI64}})
	b1 := fn.NewTemp(ir.TypeI64, "b1")
	bb.AddInstruction(&ir.BufferGetInst{Dest: b1, Buf: buf, Index: &ir.ConstInt{Val: 1, ValueType: ir.TypeI64}})

	sum1 := fn.NewTemp(ir.TypeI64, "s1")
	bb.AddInstruction(&ir.BinaryInst{Op: ir.OpAdd, Dest: sum1, Left: b0, Right: b1})
	sum2 := fn.NewTemp(ir.TypeI64, "s2")
	bb.AddInstruction(&ir.BinaryInst{Op: ir.OpAdd, Dest: sum2, Left: sum1, Right: blen})
	bb.AddInstruction(&ir.FreeBufferInst{Buf: buf})
	bb.SetTerminator(&ir.ReturnTerminator{Val: sum2})
	prog.AddFunction(fn)

	for _, tgt := range []Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	} {
		if _, _, err := SelectCodeEmitter(tgt, false).Compile(prog); err != nil {
			t.Fatalf("%s ByteBuffer compile failed: %v", tgt, err)
		}
	}

	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		jitExe, err := NewMachineCodeBuilder(HostTarget(), false).CompileInMemory(prog)
		if err != nil {
			t.Fatalf("CompileInMemory ByteBuffer failed: %v", err)
		}
		defer jitExe.Free()
		code, err := jitExe.Execute()
		if err != nil {
			t.Fatalf("Execute ByteBuffer failed: %v", err)
		}
		// 65 + 7 + len(2) = 74
		if code != 74 {
			t.Fatalf("ByteBuffer JIT result = %d, want 74", code)
		}
	}
}
