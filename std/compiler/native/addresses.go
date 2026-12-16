package nativeleaf

import (
	"fmt"
	"math"
	"math/bits"
)

type addressSlot [12]byte
type addressTable struct {
	locals             [29][]localAddressPlan
	placeholders       [31]addressSlot
	bySlot             map[addressSlot]int
	absolute, relative [31][]frameStep
}

func parseAddresses(lines *[]string, read func() (uint64, error), forms map[string]registerForm) (*addressTable, error) {
	t := &addressTable{bySlot: make(map[addressSlot]int)}
	for reg := range t.placeholders {
		for _, width := range []int{48, 33} {
			steps, err := parseValueSteps("arm64", 0, width, width, true, lines, read, forms)
			if err != nil {
				return nil, fmt.Errorf("address x%d: %w", reg, err)
			}
			var zero addressSlot
			for _, s := range steps {
				if s.negative {
					return nil, fmt.Errorf("invalid address field sign")
				}
			}
			n, err := encodeValueSteps(zero[:], steps, 0)
			if err != nil || n != len(zero) {
				return nil, fmt.Errorf("invalid address width for x%d", reg)
			}
			if width == 48 {
				if _, exists := t.bySlot[zero]; exists {
					return nil, fmt.Errorf("duplicate address placeholder")
				}
				t.bySlot[zero] = reg
				t.placeholders[reg] = zero
				t.absolute[reg] = steps
			} else {
				t.relative[reg] = steps
			}
		}
	}
	if err := t.parseLocals(lines, read, forms); err != nil {
		return nil, err
	}
	return t, nil
}

func AddressPlaceholder(reg uint32) ([12]byte, error) {
	t, err := load()
	if err != nil {
		return addressSlot{}, err
	}
	if reg >= uint32(len(t.addresses.placeholders)) {
		return addressSlot{}, fmt.Errorf("invalid ARM64 address register %d", reg)
	}
	return t.addresses.placeholders[reg], nil
}

// PatchAddress validates the complete original slot before publishing a replacement.
func PatchAddress(text []byte, off int, base uint64, pc, target uint32, pie bool) error {
	var dst addressSlot
	if off < 0 || off%4 != 0 || off > len(text)-len(dst) || pc%4 != 0 {
		return fmt.Errorf("invalid ARM64 address relocation at %d", off)
	}
	t, err := load()
	if err != nil {
		return err
	}
	reg, ok := t.addresses.bySlot[addressSlot(text[off:])]
	if !ok {
		return fmt.Errorf("malformed ARM64 address placeholder at %d", off)
	}
	steps := t.addresses.absolute[reg]
	var value uint64
	if pie {
		// Both image offsets are 32-bit, so their page delta fits signed 21 bits.
		pages := int64(target>>12) - int64(pc>>12)
		value = (uint64(pages)&((1<<21)-1))<<12 | uint64(target&4095)
		steps = t.addresses.relative[reg]
	} else {
		if base > (1<<48)-1-uint64(target) {
			return fmt.Errorf("ARM64 address exceeds three 16-bit words")
		}
		value = base + uint64(target)
	}
	if _, err := encodeValueSteps(dst[:], steps, value); err != nil {
		return err
	}
	copy(text[off:], dst[:])
	return nil
}

type localAddressPlan struct {
	maximum uint32
	steps   []frameStep
}

func (t *addressTable) parseLocals(lines *[]string, read func() (uint64, error), forms map[string]registerForm) error {
	n, err := read()
	if err != nil || n != uint64(len(t.locals)) {
		return fmt.Errorf("invalid frame address register count")
	}
	for reg := range t.locals {
		count, err := read()
		if err != nil || count == 0 || count > 16 {
			return fmt.Errorf("invalid frame address alternatives for x%d", reg)
		}
		var last uint64
		for range count {
			maximum, err := read()
			if err != nil || maximum <= last || maximum > math.MaxInt32 {
				return fmt.Errorf("invalid frame address maximum for x%d", reg)
			}
			steps, err := parseValueSteps("arm64", 0, bits.Len64(maximum), 32, true, lines, read, forms)
			if err != nil {
				return fmt.Errorf("frame address x%d: %w", reg, err)
			}
			for _, step := range steps {
				if step.negative || step.slot == 1 || step.operands[0] != uint32(reg) {
					return fmt.Errorf("invalid frame address destination x%d", reg)
				}
			}
			t.locals[reg] = append(t.locals[reg], localAddressPlan{uint32(maximum), steps})
			last = maximum
		}
		if last != math.MaxInt32 {
			return fmt.Errorf("incomplete frame address range for x%d", reg)
		}
	}
	return nil
}

// ARM64LocalAddress consumes a checked frame displacement in bytes.
func ARM64LocalAddress(reg uint32, offset int32) ([32]byte, int, error) {
	var dst [32]byte
	t, err := load()
	if err != nil {
		return dst, 0, err
	}
	if reg < uint32(len(t.addresses.locals)) && offset >= 0 {
		for _, plan := range t.addresses.locals[reg] {
			if uint32(offset) <= plan.maximum {
				n, err := encodeFrameSteps(dst[:], plan.steps, uint32(offset))
				return dst, n, err
			}
		}
	}
	return dst, 0, fmt.Errorf("invalid ARM64 local address x%d offset %d", reg, offset)
}
