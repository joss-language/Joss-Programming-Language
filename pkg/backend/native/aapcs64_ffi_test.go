package native

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestAAPCS64ExternClassifiesRegistersAndSpillsOverflowArgs(t *testing.T) {
	for _, target := range []Target{{OS: "linux", Arch: "arm64"}, {OS: "windows", Arch: "arm64"}} {
		program := ir.NewProgram("aapcs64_ffi_args")
		main := ir.NewFunction("main", ir.TypeF64)
		result := main.NewTemp(ir.TypeF64, "result")
		args := make([]ir.Value, 0, 18)
		for index := 0; index < 9; index++ {
			args = append(args, ir.NewConstFloat(float64(index)+0.5, ir.TypeF64))
		}
		for index := 0; index < 9; index++ {
			args = append(args, ir.NewConstInt(int64(200+index), ir.TypeI64))
		}
		main.EntryBlock.AddInstruction(&ir.ExternCallInst{
			Dest: result, Symbol: "joss_test_aapcs_args", LibraryPath: "joss_test",
			CallingConv: "c", Args: args, RetType: ir.TypeF64,
		})
		main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
		program.AddFunction(main)

		_, listing, err := SelectCodeEmitter(target, false).Compile(program)
		if err != nil {
			t.Fatalf("compile %s extern: %v", target, err)
		}
		for _, fragment := range []string{
			"fmov d0, x16", "fmov d7, x16",
			"str x16, [x31, #0]", "str x16, [x31, #8]",
			"sub x31, x31, #16", "add x31, x31, #16",
			"fmov x0, d0",
		} {
			if !strings.Contains(listing, fragment) {
				t.Errorf("%s listing missing %q", target, fragment)
			}
		}
	}
}

func TestDarwinARM64AddressRelocationUsesPositionIndependentADRPADD(t *testing.T) {
	builder := NewARM64Builder(Target{OS: "darwin", Arch: "arm64"}, false)
	code := make([]byte, 12)
	binary.LittleEndian.PutUint32(code[0:4], 0xD2800010) // MOVZ X16 placeholder
	builder.patchAdrpAdd(code, 0, 0x1000, 0x5234)

	adrp := binary.LittleEndian.Uint32(code[0:4])
	add := binary.LittleEndian.Uint32(code[4:8])
	if adrp&0x9F000000 != 0x90000000 || adrp&0x1F != regX16 {
		t.Fatalf("first relocation instruction is not ADRP X16: 0x%08x", adrp)
	}
	if add&0xFF000000 != 0x91000000 || add&0x1F != regX16 || (add>>5)&0x1F != regX16 {
		t.Fatalf("second relocation instruction is not ADD X16, X16: 0x%08x", add)
	}
	imm21 := int64(((adrp>>5)&0x7FFFF)<<2 | ((adrp >> 29) & 0x3))
	if imm21&(1<<20) != 0 {
		imm21 |= ^int64(0x1FFFFF)
	}
	resolved := uint32(int64(0x1000&^0xFFF)+(imm21<<12)) + ((add >> 10) & 0xFFF)
	if resolved != 0x5234 {
		t.Fatalf("ADRP+ADD resolved 0x%x, want 0x5234", resolved)
	}
	if got := binary.LittleEndian.Uint32(code[8:12]); got != 0xD503201F {
		t.Fatalf("third relocation instruction = 0x%08x, want NOP", got)
	}
}
