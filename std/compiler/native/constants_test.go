package nativeleaf

import (
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestConstantAMD64(t *testing.T) {
	for _, tc := range []struct {
		reg   uint32
		value uint64
		mode  ConstantMode
		want  string
	}{
		{0, 0, Integer, "31c0"}, {8, 0, FloatBits, "4d31c0"},
		{1, 0x7fffffff, Integer, "b9ffffff7f"}, {8, 1, Integer, "41b801000000"},
		{2, 0xffffffff80000000, Integer, "48c7c200000080"},
		{8, ^uint64(0), Integer, "49c7c0ffffffff"},
		{0, 0x80000000, Integer, "48b80000008000000000"},
		{1, 0xffffffff7fffffff, Integer, "48b9ffffff7fffffffff"},
		{2, 1, FloatBits, "48ba0100000000000000"},
		{1, 1 << 63, FloatBits, "48b90000000000000080"},
		{15, 0, PreserveFlags, "49bf0000000000000000"},
		{11, 0x0123456789abcdef, PreserveFlags, "49bbefcdab8967452301"},
	} {
		got, n, err := Constant("amd64", tc.reg, tc.value, tc.mode)
		if err != nil || hex.EncodeToString(got[:n]) != tc.want {
			t.Errorf("%+v got %x %v", tc, got[:n], err)
		}
	}
}

func TestConstantARM64(t *testing.T) {
	for reg := uint32(0); reg < 31; reg++ {
		for mask := range 16 {
			var value uint64
			var want []uint32
			for lane := range 4 {
				if mask&(1<<lane) == 0 {
					continue
				}
				part := uint32(0xfedc - lane)
				value |= uint64(part) << (16 * lane)
				op := uint32(0xf2800000)
				if len(want) == 0 {
					op = 0xd2800000
				}
				want = append(want, op|uint32(lane)<<21|part<<5|reg)
			}
			if mask == 0 {
				want = []uint32{0xaa1f03e0 | reg}
			}
			got, n, err := Constant("arm64", reg, value, Integer)
			if err != nil || n != 4*len(want) {
				t.Fatalf("x%d mask %d length %d: %v", reg, mask, n, err)
			}
			for i, w := range want {
				if v := binary.LittleEndian.Uint32(got[i*4:]); v != w {
					t.Fatalf("x%d mask %d word %d: %08x want %08x", reg, mask, i, v, w)
				}
			}
		}
	}
}

func TestConstantErrors(t *testing.T) {
	for _, tc := range []struct {
		cpu  string
		reg  uint32
		mode ConstantMode
	}{{"arm64", 31, Integer}, {"amd64", 16, Integer}, {"unknown", 0, Integer}, {"amd64", 0, 255}} {
		data, n, err := Constant(tc.cpu, tc.reg, 1, tc.mode)
		if err == nil || n != 0 || data != [32]byte{} {
			t.Errorf("accepted %+v", tc)
		}
	}
}
