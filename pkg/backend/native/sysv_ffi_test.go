package native

import (
	"bytes"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestLocalExternFifthArgument(t *testing.T) {
	for _, osName := range []string{"darwin", "linux", "windows"} {
		encode := func(write bool) []byte {
			b := NewMachineCodeBuilder(Target{OS: osName, Arch: "amd64"}, false)
			const name = "joss_darwin_file_aio_transfer"
			b.defineLabel(name)
			b.emitExternCall(&fnFrameLayout{}, &ir.ExternCallInst{
				Symbol: name, CallingConv: "c", RetType: ir.TypeI64,
				Args: []ir.Value{ir.NewConstInt(7, ir.TypeI64), ir.NewConstInt(0, ir.TypeI64),
					ir.NewConstInt(1024, ir.TypeI64), ir.NewConstInt(5, ir.TypeI64), ir.NewConstBool(write)},
			})
			if b.registers.err != nil {
				t.Fatal(b.registers.err)
			}
			return b.text.Bytes()
		}
		read, write := encode(false), encode(true)
		if bytes.Equal(read, write) {
			t.Fatalf("%s: read and write omit the fifth argument", osName)
		}
	}
}

func TestSysVExternClassifiesRegistersAndSpillsOverflowArgs(t *testing.T) {
	program := ir.NewProgram("sysv_ffi_args")
	main := ir.NewFunction("main", ir.TypeI64)
	result := main.NewTemp(ir.TypeI64, "result")
	args := make([]ir.Value, 0, 16)
	for index := 0; index < 9; index++ {
		args = append(args, ir.NewConstFloat(float64(index)+0.25, ir.TypeF64))
	}
	for index := 0; index < 7; index++ {
		args = append(args, ir.NewConstInt(int64(100+index), ir.TypeI64))
	}
	main.EntryBlock.AddInstruction(&ir.ExternCallInst{
		Dest: result, Symbol: "joss_test_sysv_args", LibraryPath: "libjoss_test.so",
		CallingConv: "c", Args: args, RetType: ir.TypeI64,
	})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
	program.AddFunction(main)

	binary, _, err := SelectCodeEmitter(Target{OS: "linux", Arch: "amd64"}, false).Compile(program)
	if err != nil {
		t.Fatalf("compile Linux AMD64 extern: %v", err)
	}
	for index, modRM := range []byte{0xC0, 0xC8, 0xD0, 0xD8, 0xE0, 0xE8, 0xF0, 0xF8} {
		if !bytes.Contains(binary, []byte{0x66, 0x48, 0x0F, 0x6E, modRM}) {
			t.Errorf("missing SysV floating argument register XMM%d", index)
		}
	}
	if !bytes.Contains(binary, []byte{0x48, 0x81, 0xEC, 0x10, 0x00, 0x00, 0x00}) {
		t.Error("missing aligned 16-byte stack area for overflow integer and float arguments")
	}
	if !bytes.Contains(binary, []byte{0x48, 0x89, 0x84, 0x24, 0x08, 0x00, 0x00, 0x00}) {
		t.Error("missing second overflow argument at [rsp+8]")
	}
	if !bytes.Contains(binary, []byte{0xB8, 0x08, 0x00, 0x00, 0x00, 0xFF, 0x15}) {
		t.Error("extern call does not report eight vector registers in AL")
	}
	if !bytes.Contains(binary, []byte{0x48, 0x81, 0xC4, 0x10, 0x00, 0x00, 0x00}) {
		t.Error("overflow argument stack area is not restored after extern call")
	}
}
