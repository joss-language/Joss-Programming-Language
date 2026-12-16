package nativeleaf

import (
	"encoding/binary"
	"testing"
)

func TestAddressSlots(t *testing.T) {
	for reg := uint32(0); reg < 31; reg++ {
		slot, err := AddressPlaceholder(reg)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			base       uint64
			pc, target uint32
			pie        bool
			want       [3]uint32
		}{
			{0x123456780000, 0, 0x9abc, false, [3]uint32{0xd2800000 | 0x9abc<<5, 0xf2a00000 | 0x5678<<5, 0xf2c00000 | 0x1234<<5}},
			{0, 0xfffff000, 0xabc, true, [3]uint32{0xb0800000, 0x91000000 | reg<<5 | 0xabc<<10, 0xd503201f}},
			{0, 0, 0xffffffff, true, [3]uint32{0xf07fffe0, 0x91000000 | reg<<5 | 4095<<10, 0xd503201f}},
		} {
			got := slot
			if err := PatchAddress(got[:], 0, tc.base, tc.pc, tc.target, tc.pie); err != nil {
				t.Fatal(err)
			}
			for i, want := range tc.want {
				if !tc.pie || i != 2 {
					want |= reg
				}
				if v := binary.LittleEndian.Uint32(got[4*i:]); v != want {
					t.Fatalf("x%d word %d: %08x want %08x", reg, i, v, want)
				}
			}
		}
	}
	if _, err := AddressPlaceholder(31); err == nil {
		t.Fatal("invalid register")
	}
}

func TestARM64LocalAddress(t *testing.T) {
	for reg := uint32(0); reg < 29; reg++ {
		for _, offset := range []int32{0, 8, 4095, 4096, 65535, 65536, 65537, 2147483647} {
			value := uint32(offset)
			want := []uint32{0x91000000 | value<<10 | 29<<5 | reg}
			if offset > 4095 {
				want = []uint32{0xd2800000 | (value&65535)<<5 | reg}
				if offset > 65535 {
					want = append(want, 0xf2a00000|(value>>16)<<5|reg)
				}
				want = append(want, 0x8b000000|reg<<16|29<<5|reg)
			}
			data, n, err := ARM64LocalAddress(reg, offset)
			if err != nil || n != 4*len(want) {
				t.Fatalf("x%d offset %d size %d: %v", reg, offset, n, err)
			}
			for i, word := range want {
				if got := binary.LittleEndian.Uint32(data[i*4:]); got != word {
					t.Fatalf("x%d offset %d word %d: got %08x want %08x", reg, offset, i, got, word)
				}
			}
		}
	}
	for _, tc := range []struct {
		reg    uint32
		offset int32
	}{{0, -1}, {29, 0}, {30, 8}, {31, 16}} {
		if _, n, err := ARM64LocalAddress(tc.reg, tc.offset); err == nil || n != 0 {
			t.Fatalf("accepted %+v", tc)
		}
	}
}
