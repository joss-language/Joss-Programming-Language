package native

import (
	"bytes"
	"crypto/sha256"
	"debug/macho"
	"encoding/binary"
	"runtime"
	"strings"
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
		if ncmds != 8 {
			t.Fatalf("%s ncmds = %d, want 8 with __LINKEDIT and LC_CODE_SIGNATURE", arch, ncmds)
		}
		for _, expected := range []string{"__PAGEZERO", "__TEXT", "__DATA", "__LINKEDIT", "/usr/lib/dyld", "/usr/lib/libSystem.B.dylib"} {
			if !bytes.Contains(bin, []byte(expected)) {
				t.Fatalf("%s Mach-O missing %q", arch, expected)
			}
		}
		verifyMachOAdHocSignature(t, bin)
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

func TestUnixExternRequiresLinkedExecution(t *testing.T) {
	host := HostTarget()
	var library string
	switch host.OS {
	case "linux":
		library = "libc.so.6"
	case "darwin":
		library = "@rpath/libjoss_example.dylib"
		address, err := resolveDynamicImportAddress("/usr/lib/libSystem.B.dylib", "dispatch_semaphore_create")
		if err != nil || address == 0 {
			t.Fatalf("macOS JIT could not resolve dispatch_semaphore_create: %v", err)
		}
	default:
		t.Skip("requires a Linux or macOS host")
	}
	prog := ir.NewProgram("extern_requires_linking")
	fn := ir.NewFunction("main", ir.TypeI64)
	result := fn.NewTemp(ir.TypeI64, "pid")
	fn.EntryBlock.AddInstruction(&ir.ExternCallInst{
		Dest: result, Symbol: "getpid", LibraryPath: library, CallingConv: "c", RetType: ir.TypeI64,
	})
	fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
	prog.AddFunction(fn)

	image, err := SelectCodeEmitter(host, false).CompileInMemory(prog)
	if image != nil {
		defer image.Free()
	}
	if err == nil || !strings.Contains(err.Error(), "JOSS-NATIVE-001: dynamic import getpid") {
		t.Fatalf("CompileInMemory returned %v, want linked-execution diagnostic", err)
	}
}

func TestMachOExternEmitsDyldBinding_X86_64AndAArch64(t *testing.T) {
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
		parsed, err := macho.NewFile(bytes.NewReader(bin))
		if err != nil {
			t.Fatalf("darwin/%s malformed Mach-O: %v", arch, err)
		}
		_ = parsed.Close()
		ncmds := binary.LittleEndian.Uint32(bin[16:20])
		if ncmds != 10 {
			t.Fatalf("darwin/%s ncmds = %d, want 10 with dyld binding and code signature", arch, ncmds)
		}
		if !bytes.Contains(bin, []byte("/usr/lib/libSystem.B.dylib\x00")) || !bytes.Contains(bin, []byte("/usr/lib/libsqlite3.dylib\x00")) {
			t.Fatalf("darwin/%s missing expected LC_LOAD_DYLIB entries", arch)
		}
		if !bytes.Contains(bin, []byte("_sqlite3_libversion_number\x00")) {
			t.Fatalf("darwin/%s missing dyld bind symbol", arch)
		}
		var bindOff, bindSize uint32
		offset := uint32(32)
		for command := uint32(0); command < ncmds; command++ {
			cmd := binary.LittleEndian.Uint32(bin[offset : offset+4])
			cmdSize := binary.LittleEndian.Uint32(bin[offset+4 : offset+8])
			if cmd == 0x80000022 {
				bindOff = binary.LittleEndian.Uint32(bin[offset+16 : offset+20])
				bindSize = binary.LittleEndian.Uint32(bin[offset+20 : offset+24])
			}
			offset += cmdSize
		}
		if bindOff == 0 || bindSize == 0 || uint64(bindOff)+uint64(bindSize) > uint64(len(bin)) {
			t.Fatalf("darwin/%s invalid dyld bind range off=%d size=%d file=%d", arch, bindOff, bindSize, len(bin))
		}
		bind := bin[bindOff : bindOff+bindSize]
		if !bytes.Contains(bind, []byte("_sqlite3_libversion_number\x00")) || bind[len(bind)-1] != 0 {
			t.Fatalf("darwin/%s malformed dyld bind opcode stream", arch)
		}
		if arch == "amd64" && !bytes.Contains(bin, []byte{0xFF, 0x15}) {
			t.Fatal("darwin/amd64 extern is missing RIP-relative call through bound pointer")
		}
		if arch == "arm64" && !bytes.Contains(bin, []byte{0x00, 0x02, 0x3F, 0xD6}) {
			t.Fatal("darwin/arm64 extern is missing BLR X16 through bound pointer")
		}
		verifyMachOAdHocSignature(t, bin)
	}
}

func TestDarwinResidentMemoryEmitsKernelQuery(t *testing.T) {
	for _, test := range []struct {
		arch  string
		query []byte
	}{
		{"amd64", []byte{0xb8, 0x50, 0x01, 0x00, 0x02, 0x0f, 0x05}},       // eax = SYS_proc_info, syscall
		{"arm64", []byte{0x10, 0x2a, 0x80, 0xd2, 0x01, 0x10, 0x00, 0xd4}}, // x16 = SYS_proc_info, svc #0x80
	} {
		t.Run(test.arch, func(t *testing.T) {
			program := ir.NewProgram("darwin_rss")
			entry := ir.NewFunction("main", ir.TypeI64)
			resident := entry.NewTemp(ir.TypeI64, "resident")
			entry.EntryBlock.AddInstruction(&ir.ExternCallInst{Dest: resident, Symbol: "joss_memory_rss_raw", CallingConv: "c", RetType: ir.TypeI64})
			entry.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: resident})
			program.AddFunction(entry)

			binary, _, err := SelectCodeEmitter(Target{OS: "darwin", Arch: test.arch}, false).Compile(program)
			if err != nil {
				t.Fatalf("compile resident memory query: %v", err)
			}
			if !bytes.Contains(binary, test.query) || bytes.Contains(binary, []byte("_proc_pidinfo\x00")) {
				t.Fatal("expected a kernel query independent of dynamic imports")
			}
		})
	}
}

func verifyMachOAdHocSignature(t *testing.T, bin []byte) {
	t.Helper()
	ncmds := binary.LittleEndian.Uint32(bin[16:20])
	offset := uint32(32)
	var signatureOff, signatureSize uint32
	for command := uint32(0); command < ncmds; command++ {
		cmd := binary.LittleEndian.Uint32(bin[offset : offset+4])
		cmdSize := binary.LittleEndian.Uint32(bin[offset+4 : offset+8])
		if cmd == 0x1D {
			signatureOff = binary.LittleEndian.Uint32(bin[offset+8 : offset+12])
			signatureSize = binary.LittleEndian.Uint32(bin[offset+12 : offset+16])
		}
		offset += cmdSize
	}
	if signatureOff == 0 || signatureSize == 0 || uint64(signatureOff)+uint64(signatureSize) != uint64(len(bin)) {
		t.Fatalf("invalid LC_CODE_SIGNATURE range off=%d size=%d file=%d", signatureOff, signatureSize, len(bin))
	}
	signature := bin[signatureOff:]
	if binary.BigEndian.Uint32(signature[0:4]) != 0xFADE0CC0 || binary.BigEndian.Uint32(signature[8:12]) != 1 {
		t.Fatal("invalid embedded-signature SuperBlob")
	}
	codeDirectoryOffset := binary.BigEndian.Uint32(signature[16:20])
	codeDirectory := signature[codeDirectoryOffset:]
	if binary.BigEndian.Uint32(codeDirectory[0:4]) != 0xFADE0C02 {
		t.Fatal("missing SHA-256 CodeDirectory")
	}
	hashOffset := binary.BigEndian.Uint32(codeDirectory[16:20])
	codeSlots := binary.BigEndian.Uint32(codeDirectory[28:32])
	codeLimit := binary.BigEndian.Uint32(codeDirectory[32:36])
	if codeLimit != signatureOff || codeDirectory[36] != sha256.Size || codeDirectory[37] != 2 || codeDirectory[39] != 12 {
		t.Fatalf("invalid CodeDirectory geometry limit=%d slots=%d", codeLimit, codeSlots)
	}
	for slot := uint32(0); slot < codeSlots; slot++ {
		start := slot * 4096
		end := start + 4096
		if end > codeLimit {
			end = codeLimit
		}
		want := sha256.Sum256(bin[start:end])
		hashStart := hashOffset + slot*sha256.Size
		if !bytes.Equal(codeDirectory[hashStart:hashStart+sha256.Size], want[:]) {
			t.Fatalf("CodeDirectory page hash %d does not match", slot)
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
