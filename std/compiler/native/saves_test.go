package nativeleaf

import (
	"encoding/binary"
	"encoding/hex"
	"slices"
	"testing"
)

func TestPreservedRegisterABI(t *testing.T) {
	for _, tc := range []struct {
		cpu         string
		pool        []int
		slot        int
		store, load string
	}{
		{"amd64", []int{3, 12, 13, 14, 15}, 1, "48899df0ffffff", "488b9df0ffffff"},
		{"arm64", []int{19, 20, 21, 22, 23, 24, 25, 26, 27, 28}, 1, "b30f00f9", "b30f40f9"},
	} {
		abi, err := Stack(tc.cpu)
		if err != nil {
			t.Fatal(err)
		}
		pool := abi.Preserved()
		if !slices.Equal(pool, tc.pool) {
			t.Fatalf("%s: unexpected saved registers %v", tc.cpu, pool)
		}
		pool[0] = 0
		if !slices.Equal(abi.Preserved(), tc.pool) {
			t.Fatal("caller mutated ABI")
		}
		for _, restore := range []bool{false, true} {
			want := tc.store
			if restore {
				want = tc.load
			}
			code, n, err := abi.SavedRegister(tc.pool[0], tc.slot, restore)
			if err != nil || hex.EncodeToString(code[:n]) != want {
				t.Errorf("%s restore=%v: %x %v, want %s", tc.cpu, restore, code[:n], err, want)
			}
			for _, reg := range []int{-1, int(abi.Register(0)), int(abi.saves.base), 31, 256} {
				if _, _, err := abi.SavedRegister(reg, 0, restore); err == nil {
					t.Errorf("%s saved invalid register %d", tc.cpu, reg)
				}
			}
			for _, slot := range []int{-1, 1 << 30} {
				if _, _, err := abi.SavedRegister(tc.pool[0], slot, restore); err == nil {
					t.Errorf("%s invalid slot %d", tc.cpu, slot)
				}
			}
		}
	}
}

func TestInvalidSaveABI(t *testing.T) {
	tables, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		names []string
		data  []uint64
	}{
		{nil, nil},
		{[]string{"amd64.StoreOffset32", "amd64.StoreOffset32"}, []uint64{5, 1, 1, 3}},
		{[]string{"arm64.Str", "arm64.Ldr"}, []uint64{5, 1, 1, 3}},
		{nil, []uint64{5, 1, 1, 1}},
		{nil, []uint64{5, 1, 1, 5}},
		{nil, []uint64{5, 1, 1, 16}},
		{nil, []uint64{5, 1, 2, 3, 3}},
		{nil, []uint64{5, 1, 2, 3}},
		{nil, []uint64{5, 0, 1, 3}},
		{nil, []uint64{5, 3, 1, 3}},
		{nil, []uint64{1, 1, 1, 3}},
	} {
		a := tables.frames["amd64"].stack
		names := tc.names
		if names == nil {
			names = []string{"amd64.StoreOffset32", "amd64.LoadOffset32"}
		}
		if err := a.readSaves("amd64", &names, reader(tc.data), tables.registers); err == nil {
			t.Errorf("accepted %v %v", tc.names, tc.data)
		}
	}
}

func TestPreservedSnapshots(t *testing.T) {
	for cpu, snapshot := range map[string]func() []int{"amd64": AMD64Preserved, "arm64": ARM64Preserved} {
		abi, err := Stack(cpu)
		if err != nil {
			t.Fatal(err)
		}
		first := snapshot()
		if !slices.Equal(first, abi.Preserved()) {
			t.Fatalf("%s: stale register pool", cpu)
		}
		first[0] = 0
		if !slices.Equal(snapshot(), abi.Preserved()) {
			t.Fatalf("%s: mutable snapshot", cpu)
		}
	}
}

func TestFrameAccessLargeDisplacements(t *testing.T) {
	a, err := Stack("arm64")
	if err != nil {
		t.Fatal(err)
	}
	for _, base := range []uint32{29, 31} {
		for _, load := range []bool{true, false} {
			for _, offset := range []int32{32760, 32768, 65536, 1<<31 - 8} {
				code, n, err := a.FrameAccess(16, base, offset, load)
				if err != nil {
					t.Fatal(err)
				}
				word := func(off int) uint32 { return binary.LittleEndian.Uint32(code[off:]) }
				op := uint32(0xf9000010)
				if load {
					op |= 1 << 22
				}
				if offset == 32760 {
					if n != 4 || word(0) != op|base<<5|4095<<10 {
						t.Fatalf("short: %x", code[:n])
					}
				} else if n != 16 || word(0) != 0xd2800011|(uint32(offset)&65535)<<5 || word(4) != 0xf2a00011|uint32(offset)>>16<<5 || word(8) != 0x8b316011|base<<5 || word(12) != op|17<<5 {
					t.Fatalf("base=%d offset=%d load=%v: %x", base, offset, load, code[:n])
				}
			}
		}
	}
	for _, args := range [][3]int32{{17, 29, 32768}, {16, 29, -8}, {16, 31, 32769}, {16, 30, 32768}, {32, 29, 8}} {
		if _, _, err := a.FrameAccess(uint32(args[0]), uint32(args[1]), args[2], false); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestFramePageWalk(t *testing.T) {
	for _, cpu := range []string{"arm64", "amd64"} {
		for _, tc := range []struct {
			os    string
			size  uint32
			entry bool
			pages int
		}{
			{"linux", 65536, true, 0}, {"windows", 4080, true, 0}, {"windows", 4096, false, 1}, {"windows", 8208, true, 3},
		} {
			data, err := StackWalk(cpu, tc.os, tc.size, tc.entry)
			step := 16
			if cpu == "amd64" {
				step = 8
			}
			if err != nil || len(data) != step*tc.pages {
				t.Fatalf("%s %v: %x %v", cpu, tc, data, err)
			}
			for i := range tc.pages {
				end := tc.size
				if tc.entry && cpu == "amd64" {
					end += 8
				}
				offset := min(end, uint32(i+1)*4096)
				words := data[i*step:]
				word := func(off int) uint32 { return binary.LittleEndian.Uint32(words[off:]) }
				if cpu == "amd64" {
					if word(0) != 0x249c8b4c || word(4) != -offset {
						t.Errorf("page %d: %x", i, words[:step])
					}
				} else if word(0) != 0xd2800011|offset<<5 || word(4) != 0xf2a00011 || word(8) != 0xcb3163f1 || word(12) != 0xf940023f {
					t.Errorf("page %d: %x", i, words[:step])
				}
			}
		}
	}
}
