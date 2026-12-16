package nativeleaf

import (
	"strconv"
	"strings"
	"testing"
)

func TestJossChoices(t *testing.T) {
	check := func(op string, inputs []int64, suffix string, fields ...uint32) {
		t.Helper()
		got, n, err := Select("amd64."+op, inputs...)
		want, m, refErr := Registers("amd64."+op+suffix, fields...)
		if err != nil || refErr != nil || n != m || got != want {
			t.Fatalf("%s %v: %x/%d %v, want %s %x/%d %v", op, inputs, got, n, err, suffix, want, m, refErr)
		}
	}
	for r := uint32(0); r < 16; r++ {
		for _, op := range []string{"Push", "Pop", "Call", "Jump"} {
			bank := "Low"
			if r >= 8 {
				bank = "High"
			}
			check(op, []int64{int64(r)}, bank, r)
		}
		for _, imm := range []uint32{0, 1, 1 << 31, 1<<32 - 1} {
			suffix := ""
			if r >= 8 {
				suffix = "Ext"
			}
			check("MoveInt", []int64{int64(r), int64(imm)}, suffix, r, imm)
		}
		for base := uint32(0); base < 16; base++ {
			for _, op := range []string{"Mov32", "Xor32", "Test32", "Add32"} {
				bank := "Low"
				if r >= 8 || base >= 8 {
					bank = "Ext"
				}
				check(op, []int64{int64(r), int64(base)}, bank, r, base)
			}
			for _, op := range []string{"Load", "Store", "Address"} {
				for _, d := range []int64{-1 << 31, -129, -128, -1, 0, 1, 127, 128, 1<<31 - 1} {
					suffix := ""
					if base&7 == 4 {
						suffix = "Stack"
					}
					fields := []uint32{r, base}
					if d != 0 || base&7 == 5 {
						if int64(int8(d)) == d {
							suffix += "Offset8"
							fields = append(fields, uint32(uint8(d)))
						} else {
							suffix += "Offset32"
							fields = append(fields, uint32(d))
						}
					}
					check(op, []int64{int64(r), int64(base), d}, suffix, fields...)
				}
			}
		}
	}
	for _, args := range [][]int64{{0, 16, 1}, {-1, 1, 0}, {0, 1, -1<<31 - 1}, {15, 15, 1 << 31}, {0, 1}, {1, 1, 1, 0}} {
		if _, n, err := Select("amd64.Load", args...); err == nil || n != 0 {
			t.Fatalf("accepted %v", args)
		}
	}
	if _, _, err := Select("amd64.Missing", 0); err == nil {
		t.Fatal("accepted unknown operation")
	}
}

func TestRejectMalformedChoices(t *testing.T) {
	forms := map[string]registerForm{"u8": {arity: 1, limits: [4]uint32{255}}}
	for _, src := range []string{
		"1 op 1 missing 1 2 0 1",
		"1 op 1 u8 0 2 0 255", "1 op 1 u8 3 2 0 255", "1 op 1 u8 1 2 0 256",
		"1 op 1 u8 1 2 -129 0",
		"1 op 1 u8 1 2 -1 128",
		"1 op 1 u8 1 2 1 0",
		"1 op 1 u8 1 4 0 1 0 1",
		"1 op 1 u8 1 2 0",
		"1 op 1 u8 1 0",
		"1 op 2 u8 1 2 0 255 u8 1 4 0 1 0 0",
		"2 op 1 u8 1 2 0 255 op 1 u8 1 2 0 255",
	} {
		lines := strings.Fields(src)
		read := func() (uint64, error) { v := lines[0]; lines = lines[1:]; return strconv.ParseUint(v, 10, 32) }
		if _, err := parseChoices(&lines, read, forms); err == nil {
			t.Errorf("accepted %q", src)
		}
	}
}

func TestJossScaledChoices(t *testing.T) {
	for _, op := range []string{"arm64.Str", "arm64.Ldr", "arm64.StrD", "arm64.LdrD"} {
		for i := int64(0); i < 4096; i++ {
			got, n, err := Select(op, 31, 31, i*8)
			want, m, refErr := Registers(op, 31, 31, uint32(i))
			if err != nil || refErr != nil || n != m || got != want {
				t.Fatalf("%s offset %d: %v %v", op, i*8, err, refErr)
			}
		}
		for _, off := range []int64{-8, 1, 7, 32761, 32768} {
			if _, n, err := Select(op, 0, 0, off); err == nil || n != 0 {
				t.Errorf("%s accepted %d", op, off)
			}
		}
	}
	for _, tt := range []struct {
		value  int64
		suffix string
		imm    uint32
	}{{0, "", 0}, {4095, "", 4095}, {4096, "High", 1}, {4095 * 4096, "High", 4095}} {
		got, n, err := Select("arm64.CmpImm", 1, tt.value)
		want, m, refErr := Registers("arm64.CmpImm"+tt.suffix, 1, tt.imm)
		if err != nil || refErr != nil || n != m || got != want {
			t.Errorf("compare %d: %v %v", tt.value, err, refErr)
		}
	}
	for _, v := range []int64{-1, 4097, 4096 * 4096} {
		if _, n, err := Select("arm64.CmpImm", 0, v); err == nil || n != 0 {
			t.Errorf("compare accepted %d", v)
		}
	}
}

func BenchmarkJossChoices(b *testing.B) {
	for _, tt := range []struct {
		name string
		args []int64
	}{
		{"amd64.Load", []int64{8, 5, -176}},
		{"amd64.Push", []int64{10}},
		{"arm64.CmpImm", []int64{9, 65536}},
	} {
		b.Run(tt.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, _, err := Select(tt.name, tt.args...); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
