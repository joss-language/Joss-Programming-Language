package native

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestAAPCS64ExternClassifiesRegistersAndSpillsOverflowArgs(t *testing.T) {
	for _, target := range []Target{{OS: "linux", Arch: "arm64"}, {OS: "windows", Arch: "arm64"}, {OS: "darwin", Arch: "arm64"}} {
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

		code, _, err := SelectCodeEmitter(target, false).Compile(program)
		if err != nil {
			t.Fatalf("compile %s extern: %v", target, err)
		}
		// The Joss listing names symbols. Check the instructions themselves
		// in execution order, including all eight independent vector slots.
		words := []uint32{0xd10043ff} // sub sp, sp, #16
		for d := uint32(0); d < 8; d++ {
			words = append(words, 0x9e670200|d) // fmov dN, x16
		}
		words = append(words,
			0xf90003f0, 0xf90007f0, // str x16, [sp] and [sp, #8]
			0xd63f0200, // blr x16
			0x910043ff, // add sp, sp, #16
			0x9e660000, // fmov x0, d0
		)
		for _, word := range words {
			offset := bytes.Index(code, binary.LittleEndian.AppendUint32(nil, word))
			if offset < 0 || offset%4 != 0 {
				t.Fatalf("%s missing ordered AAPCS64 instruction %#08x", target, word)
			}
			code = code[offset+4:]
		}
	}
}

func TestDarwinARM64AddressRelocationUsesPositionIndependentADRPADD(t *testing.T) {
	checkPositionIndependentARM64Address(t, "darwin")
}

func TestWindowsARM64AddressRelocationUsesPositionIndependentADRPADD(t *testing.T) {
	checkPositionIndependentARM64Address(t, "windows")
}

func checkPositionIndependentARM64Address(t *testing.T, os string) {
	t.Helper()
	builder := NewARM64Builder(Target{OS: os, Arch: "arm64"}, false)
	builder.emitLoadDataAddr(regX16, 0x234)
	code := builder.text.Bytes()
	if err := builder.applyRelocations(code, 0x1000, 0, 0x5000); err != nil {
		t.Fatal(err)
	}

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

func TestARM64AddressPatchBounds(t *testing.T) {
	builder := NewARM64Builder(Target{OS: "linux", Arch: "arm64"}, false)
	builder.emitLoadDataAddr(regX16, 0)
	original := builder.text.Bytes()
	for _, tc := range []struct {
		base       uint64
		pc, target uint32
		pie        bool
		want       string
	}{
		{0x123456789abc, 0, 0, false, "905793d210cfaaf29046c2f2"},
		{0, 0xfffff000, 0, true, "100080b0100200911f2003d5"},
		{0, 0, 0xffffffff, true, "f0ff7ff010fe3f911f2003d5"},
	} {
		slot := bytes.Clone(original)
		err := patchARM64Address(slot, 0, tc.base, tc.pc, tc.target, tc.pie)
		if err != nil || hex.EncodeToString(slot) != tc.want {
			t.Errorf("got %x (%v), want %s", slot, err, tc.want)
		}
	}
	for _, tc := range []struct {
		off, size int
		base      uint64
		malformed bool
	}{
		{-4, 12, 0, false}, {1, 16, 0, false}, {0, 11, 0, false}, {0, 12, 1 << 48, false}, {0, 12, ^uint64(0), false}, {0, 12, 0, true},
	} {
		slot := make([]byte, tc.size)
		copy(slot, original)
		if tc.malformed {
			slot[4]++
		}
		before := bytes.Clone(slot)
		if err := patchARM64Address(slot, tc.off, tc.base, 0, 1, false); err == nil || !bytes.Equal(before, slot) {
			t.Errorf("bad address patch accepted or partially written: %+v", tc)
		}
	}
}
func TestARM64RelocationRejectsInvalidTargets(t *testing.T) {
	for _, kind := range []relocKind{relocData, relocROData, relocTextLabel, relocDynamicIAT, relocBranch, 255} {
		b := NewARM64Builder(Target{OS: "linux", Arch: "arm64"}, false)
		b.emitLoadDataAddr(regX2, 1)
		b.labels["bad"] = 3
		b.relocs[0].kind = kind
		b.relocs[0].targetLabel = "bad"
		slot := bytes.Clone(b.text.Bytes())
		if err := b.applyRelocations(slot, 0, ^uint32(0), ^uint32(0)); err == nil || !bytes.Equal(slot, b.text.Bytes()) {
			t.Errorf("accepted invalid relocation %d", kind)
		}
	}
}
func TestARM64BranchRelocations(t *testing.T) {
	b := NewARM64Builder(Target{OS: "linux", Arch: "arm64"}, false)
	b.defineLabel("first")
	b.emitBranch("last")
	b.emitCall("first")
	b.emitBranchCond(condNE, "last")
	b.emitBranchZero(regX16, "first")
	b.defineLabel("last")
	b.emitRet(regX30)
	code := bytes.Clone(b.text.Bytes())
	if err := b.applyRelocations(code, 0x1000, 0, 0); err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(code[:16]); got != "04000014ffffff9741000054b0ffffb4" {
		t.Errorf("branch bytes %s", got)
	}
	invalid := bytes.Clone(b.text.Bytes())
	invalid[1]++
	if err := b.applyRelocations(invalid, 0, 0, 0); err == nil {
		t.Fatal("accepted invalid branch placeholder")
	}
}
func TestARM64JITImportRelocationUsesInMemorySlots(t *testing.T) {
	b := NewARM64Builder(Target{OS: "linux", Arch: "arm64"}, false)
	b.isJITMode = true
	b.emitDynamicImportCall("c", "puts")
	if len(b.elfRelocs) != 0 || len(b.relocs) != 1 {
		t.Fatal("JIT import did not use in-memory slot")
	}
	b.dynamicIATRVAs = map[string]uint32{PEImportKey("libc.so.6", "puts"): 0x2000}
	if err := b.applyRelocationsAt(b.text.Bytes(), 0, 0, 0, 0x10000); err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(b.text.Bytes()[:12]); got != "100084d23000a0f21000c0f2" {
		t.Errorf("JIT import bytes %s", got)
	}
}
func TestARM64ELFRejectsInvalidImportSlots(t *testing.T) {
	layout := PrepareDynamicELFLayout(12, 0, 1)
	imports := []ELFImportSpec{{Library: "c", Symbol: "puts"}}
	for _, sym := range []string{"puts", "missing"} {
		patches := []ELFRelocPatch{{Symbol: sym, IsARM64: true}}
		if image, err := emitELF64DynamicExecutable(layout, make([]byte, 12), nil, 0, imports, patches, "arm64"); err == nil || image != nil {
			t.Errorf("published malformed ELF for %s", sym)
		}
	}
}
