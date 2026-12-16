package nativeleaf

import (
	"encoding/binary"
	"encoding/hex"
	"io"
	"strconv"
	"strings"
	"testing"
)

func TestRegisterForms(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []uint32
		want string
	}{
		{"amd64.AddressRelative", []uint32{8}, "4c8d05"},
		{"amd64.AddressRelative", []uint32{7}, "488d3d"},
		{"amd64.LoadRelative", []uint32{1}, "488b0d"},
		{"amd64.StoreRelative", []uint32{2}, "488915"},
		{"amd64.LoadBase", []uint32{2, 2}, "488b12"},
		{"amd64.LoadStackOffset32", []uint32{9, 15, 0x12345678}, "4d8b8c2778563412"},
		{"amd64.CallImport", nil, "ff15"},
		{"amd64.Mov", []uint32{0, 1}, "4889c8"},
		{"amd64.Mov", []uint32{9, 14}, "4d89f1"},
		{"amd64.Mov", []uint32{15, 15}, "4d89ff"},
		{"arm64.AddImm", []uint32{31, 31, 4095}, "ffff3f91"},
		{"arm64.SubImm", []uint32{31, 31, 16}, "ff4300d1"},
		{"arm64.CmpImmHigh", []uint32{0, 16}, "1f4040f1"},
		{"arm64.CmpImm", []uint32{0, 1}, "1f0400f1"},
		{"arm64.MovK", []uint32{31, 65535, 3}, "fffffff2"},
		{"arm64.MovZ", []uint32{0, 1, 0}, "200080d2"},
		{"arm64.SaveFrame", []uint32{126}, "fd7bbfa9"},
		{"arm64.RestoreFrame", []uint32{2}, "fd7bc1a8"},
		{"arm64.Ldr", []uint32{0, 1, 1}, "200440f9"},
		{"arm64.Strb", []uint32{1, 2, 0}, "41000039"},
		{"arm64.Svc", []uint32{128}, "011000d4"},
		{"arm64.Add", []uint32{0, 0, 1}, "0000018b"},
		{"arm64.Sub", []uint32{1, 2, 3}, "410003cb"},
		{"arm64.MovReg", []uint32{7, 16}, "e70310aa"},
		{"arm64.Ret", []uint32{30}, "c0035fd6"},
		{"arm64.Fadd", []uint32{31, 31, 31}, "ff2b7f1e"},
		{"amd64.RoundScalarDouble", []uint32{5, 6, 2}, "660f3a0bee02"},
		{"amd64.Word64", []uint32{0x89abcdef, 0x01234567}, "efcdab8967452301"},
		{"arm64.Msub", []uint32{1, 2, 3, 4}, "4190039b"},
	} {
		got, n, err := Registers(tc.name, tc.args...)
		if err != nil || hex.EncodeToString(got[:n]) != tc.want {
			t.Errorf("%s %v: %x %v, want %s", tc.name, tc.args, got[:n], err, tc.want)
		}
	}
	for _, tc := range []struct {
		name string
		args []uint32
	}{
		{"amd64.Mov", []uint32{16, 0}},
		{"arm64.Add", []uint32{0, 32, 0}},
		{"arm64.Sub", []uint32{0, 1}},
		{"arm64.Ldr", []uint32{0, 1, 4096}},
		{"arm64.MovZ", []uint32{0, 65536, 0}},
		{"arm64.MovK", []uint32{0, 0, 4}},
		{"amd64.LoadBase", []uint32{0, 4}},
		{"amd64.LoadRelative", []uint32{16}},
		{"amd64.LoadStackOffset32", []uint32{16, 0, 0}},
		{"amd64.LoadStackOffset32", []uint32{0, 0}},
		{"amd64.RoundScalarDouble", []uint32{8, 0, 0}},
		{"amd64.RoundScalarDouble", []uint32{0, 0, 4}},
		{"amd64.RoundScalarDouble", []uint32{0, 0}},
		{"arm64.Msub", []uint32{0, 0, 0, 32}},
		{"arm64.Msub", []uint32{0, 0, 0}},
		{"amd64.Word64", []uint32{0}},
		{"unknown", []uint32{1}},
	} {
		_, n, err := Registers(tc.name, tc.args...)
		if err == nil || n != 0 {
			t.Errorf("accepted %s %v", tc.name, tc.args)
		}
	}
}

func TestRegisterPlanRejectsMalformedFields(t *testing.T) {
	for _, input := range []string{
		"1\nreg\n4 0 1 0 1 4 0",
		"1\nreg\n4 1 1 0 0 4 0",
		"1\nreg\n4 0 2 0 0 4 0 1 0 4 1",
		"1\nreg\n4 0 1 0 0 4 31",
		"1\nreg\n4 0 1 0 0 4",
	} {
		lines := strings.Fields(input)
		_, err := parseRegisterForms(&lines, func() (uint64, error) {
			if len(lines) == 0 {
				return 0, io.ErrUnexpectedEOF
			}
			field := lines[0]
			lines = lines[1:]
			return strconv.ParseUint(field, 10, 32)
		})
		if err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
}

func TestSignedRelativeFields(t *testing.T) {
	for _, tc := range []struct {
		name     string
		original uint32
		delta    int64
		want     uint32
	}{
		{"amd64.rel32", 0, 4, 0},
		{"amd64.rel32", 0, 0, 0xfffffffc},
		{"amd64.rel32", 0, 4 - 1<<31, 0x80000000},
		{"arm64.branch", 0x94000000, -4, 0x97ffffff},
		{"arm64.branch", 0x14000000, 4, 0x14000001},
		{"arm64.conditional", 0x54000001, -4, 0x54ffffe1},
		{"arm64.conditional", 0xb4000010, 8, 0xb4000050},
	} {
		got, err := Relative(tc.name, tc.original, tc.delta)
		if err != nil || got != tc.want {
			t.Errorf("%s delta %d: %#x %v, want %#x", tc.name, tc.delta, got, err, tc.want)
		}
	}
	for name, values := range map[string][]int64{
		"arm64.branch":      {2, 1 << 27, -1<<27 - 4},
		"arm64.conditional": {6, 1 << 20, -1<<20 - 4},
		"amd64.rel32":       {4 + 1<<31, 3 - 1<<31, -1 << 63, 1<<63 - 1},
		"invalid":           {0},
	} {
		for _, delta := range values {
			if _, err := Relative(name, 0, delta); err == nil {
				t.Errorf("accepted %s delta %d", name, delta)
			}
		}
	}
}

// These vectors were checked against the previous native Cache::has
// binaries, independently of the Joss seed and the register decoder.
func TestMutexBlockABI(t *testing.T) {
	for name, want := range map[string]string{
		"amd64.windows.lock":   "4885c90f840f000000b801000000870185c00f85f1ffffffc3",
		"amd64.windows.unlock": "4885c90f8406000000c70100000000c3",
		"amd64.sysv.lock":      "4889f94885c90f840f000000b801000000870185c00f85f1ffffffc3",
		"amd64.sysv.unlock":    "4889f94885c90f8406000000c70100000000c3",
		"arm64.lock":           "1f001feb00010054210080d202fc5f885f001febc1ffff54017c03887f001feb61ffff54c0035fd6",
		"arm64.unlock":         "1f001feb400000541ffc9f88c0035fd6",
	} {
		code, err := Block(name)
		if err != nil || hex.EncodeToString([]byte(code)) != want {
			t.Errorf("%s: %x %v, want %s", name, code, err, want)
		}
	}
}

func TestTransferBlockABI(t *testing.T) {
	for name, want := range map[string]string{
		"amd64.windows.zero": "574889cf4889d131c0f3aa5fc3",
		"amd64.windows.copy": "57564889cf4889d64c89c1f3a45e5fc3",
		"amd64.sysv.zero":    "4889f131c0f3aac3",
		"amd64.sysv.copy":    "4889d1f3a4c3",
	} {
		code, err := Block(name)
		if err != nil || hex.EncodeToString([]byte(code)) != want {
			t.Fatalf("%s: %x %v, want %s", name, code, err, want)
		}
	}
	if code, err := Block("unknown"); err == nil || code != "" {
		t.Fatal("missing block was accepted")
	}
}

// Check both back edges and both forward exits independently of the
// relocation table. The final destination is the shared return instruction.
func TestTransferBlockARM64Branches(t *testing.T) {
	for name, stride := range map[string]int{"arm64.zero": 24, "arm64.copy": 32} {
		code, err := Block(name)
		if err != nil || len(code) != 2*stride+4 {
			t.Fatalf("%s: length %d, error %v", name, len(code), err)
		}
		for start := 0; start < 2*stride; start += stride {
			word := func(i int) uint32 { return binary.LittleEndian.Uint32([]byte(code[i : i+4])) }
			out, back := word(start+4), word(start+stride-4)
			if out&0xff00001f != 0x54000003 || int(out>>5&0x7ffff)*4 != stride-4 {
				t.Fatalf("%s: invalid unsigned exit %08x", name, out)
			}
			if back>>26 != 5 || int(int32(back<<6)>>6)*4 != 4-stride {
				t.Fatalf("%s: invalid loop %08x", name, back)
			}
		}
	}
}
