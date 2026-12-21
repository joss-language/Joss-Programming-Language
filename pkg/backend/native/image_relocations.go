package native

import (
	"fmt"
	"math"

	leaf "github.com/jossecurity/joss/std/compiler/native"
)

type relocKind int

const (
	relocTextLabel relocKind = iota
	relocROData
	relocData
	relocIAT
	relocDynamicIAT
	relocBranch
)

type machineReloc struct {
	reference     *leaf.ReferencePlan
	kind          relocKind
	patchOffset   int
	targetLabel   string
	targetOff     uint32
	iatSlot       WinImportSlot
	dynamicIATKey string
}

// Symbols are resolved in image coordinates for both in-memory and file sinks.
// The final absolute base is used only for fixed-address ARM64 slots.
type imageRelocations struct {
	text, rodata, data uint32
	labels             map[string]int
	imports            map[string]uint32
	iat                []uint32
	arm64, pie         bool
	base               uint64
}

func (l imageRelocations) resolve(r machineReloc, size, alignment int) (uint32, error) {
	var target uint64
	switch r.kind {
	case relocTextLabel, relocBranch:
		var off int
		if r.kind == relocTextLabel && r.targetLabel == "" {
			off = int(r.targetOff)
		} else {
			var ok bool
			off, ok = l.labels[r.targetLabel]
			if !ok {
				return 0, fmt.Errorf("símbolo nativo no resuelto: %s", r.targetLabel)
			}
		}
		if off < 0 || off > size || off%alignment != 0 {
			return 0, fmt.Errorf("invalid label %s at %d", r.targetLabel, off)
		}
		target = uint64(l.text) + uint64(off)
	case relocROData:
		target = uint64(l.rodata) + uint64(r.targetOff)
	case relocData:
		target = uint64(l.data) + uint64(r.targetOff)
	case relocIAT:
		if l.arm64 || r.iatSlot < 0 || int(r.iatSlot) >= len(l.iat) {
			return 0, fmt.Errorf("slot IAT fuera de rango: %d", r.iatSlot)
		}
		return l.iat[r.iatSlot], nil
	case relocDynamicIAT:
		slot, ok := l.imports[r.dynamicIATKey]
		if !ok {
			return 0, fmt.Errorf("símbolo IAT dinámico no resuelto: %s", r.dynamicIATKey)
		}
		return slot, nil
	default:
		return 0, fmt.Errorf("unknown native relocation %d", r.kind)
	}
	if target > math.MaxUint32 {
		return 0, fmt.Errorf("relocation target exceeds image range")
	}
	return uint32(target), nil
}

func (l imageRelocations) apply(code []byte, relocs []machineReloc) error {
	cpu := "amd64"
	alignment := 1
	if l.arm64 {
		cpu = "arm64"
		alignment = 4
	}
	if l.text%uint32(alignment) != 0 || uint64(l.text)+uint64(len(code)) > 1<<32 {
		return fmt.Errorf("invalid native text range")
	}
	for _, r := range relocs {
		off := r.patchOffset
		if off < 0 || off%alignment != 0 || off > len(code)-4 {
			return fmt.Errorf("invalid patch offset %d", off)
		}
		target, err := l.resolve(r, len(code), alignment)
		if err != nil {
			return err
		}
		pc := l.text + uint32(off)
		if l.arm64 && r.kind != relocBranch {
			if err := patchARM64Address(code, off, l.base, pc, target, l.pie); err != nil {
				return err
			}
		} else if err := r.reference.Patch(cpu, code, off, int64(target)-int64(pc)); err != nil {
			return fmt.Errorf("relocation at %d (%s): %w", off, r.targetLabel, err)
		}
	}
	return nil
}
