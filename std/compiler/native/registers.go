package nativeleaf

import (
	"encoding/binary"
	"fmt"
	"strconv"
)

type catalog struct {
	words      map[wordKey]int64
	calls      map[callKey]CallTarget
	operands   operandTable
	arithmetic map[string][]arithmeticRule
	references map[referenceKey]*ReferencePlan
	constants  *constantTable
	addresses  *addressTable
	frames     map[string]frameABI
	choices    map[string][]choice
	blocks     map[string]string
	leaves     []plan
	registers  map[string]registerForm
	relatives  map[string]relativeField
}

type registerForm struct {
	size   uint64
	base   uint64
	fields []fragment
	limits [4]uint32
	arity  int
}

// Validate the generated layout once. Each input must use all its bits exactly
// once, and the output fields must be disjoint from each other and the base.
func parseRegisterForms(lines *[]string, read func() (uint64, error)) (map[string]registerForm, error) {
	count, err := read()
	if err != nil || count == 0 || count > 4096 {
		return nil, fmt.Errorf("invalid register form count")
	}
	forms := make(map[string]registerForm, count)
	for n := uint64(0); n < count; n++ {
		if len(*lines) == 0 {
			return nil, fmt.Errorf("truncated register form")
		}
		name := (*lines)[0]
		*lines = (*lines)[1:]
		if _, ok := forms[name]; ok || name == "" {
			return nil, fmt.Errorf("duplicate register form %q", name)
		}
		size, err := read()
		if err != nil || size == 0 || size > 8 {
			return nil, fmt.Errorf("%s: invalid register form width", name)
		}
		if len(*lines) == 0 {
			return nil, fmt.Errorf("%s: missing register form base", name)
		}
		base, err := strconv.ParseUint((*lines)[0], 10, 64)
		*lines = (*lines)[1:]
		if err != nil || base>>(8*size) != 0 {
			return nil, fmt.Errorf("%s: invalid register form base", name)
		}
		fields, err := read()
		if err != nil || fields > 32 {
			return nil, fmt.Errorf("%s: invalid field count", name)
		}
		form := registerForm{size: size, base: base}
		occupied := base
		for j := uint64(0); j < fields; j++ {
			var f fragment
			for _, v := range []*uint64{&f.operand, &f.source, &f.bits, &f.dest} {
				*v, err = read()
				if err != nil {
					return nil, err
				}
			}
			if f.operand >= uint64(len(form.limits)) || f.bits == 0 || f.bits+f.source > 32 || f.bits+f.dest > size*8 {
				return nil, fmt.Errorf("%s: field outside form", name)
			}
			mask := uint64(1)<<f.bits - 1
			input := uint32(mask << f.source)
			if occupied&(mask<<f.dest) != 0 || form.limits[f.operand]&input != 0 {
				return nil, fmt.Errorf("%s: overlapping fields", name)
			}
			occupied |= mask << f.dest
			form.limits[f.operand] |= input
			form.arity = max(form.arity, int(f.operand)+1)
			form.fields = append(form.fields, f)
		}
		for _, m := range form.limits[:form.arity] {
			if m == 0 || m&(m+1) != 0 {
				return nil, fmt.Errorf("%s: incomplete operand", name)
			}
		}
		forms[name] = form
	}
	return forms, nil
}

// Registers materializes a checked form from the embedded Joss schema.
// It never truncates an operand or publishes a partially written word.
func Registers(name string, operands ...uint32) ([8]byte, int, error) {
	var dst [8]byte
	table, err := load()
	if err != nil {
		return dst, 0, err
	}
	form, ok := table.registers[name]
	if !ok || len(operands) != form.arity {
		return dst, 0, fmt.Errorf("invalid register form %q with %d operands", name, len(operands))
	}
	for i, v := range operands {
		if v > form.limits[i] {
			return dst, 0, fmt.Errorf("%s: operand %d exceeds %d", name, i, form.limits[i])
		}
	}
	return form.encode(operands)
}

// The caller proves arity and ranges either directly or via a checked rule.
func (form *registerForm) encode(operands []uint32) ([8]byte, int, error) {
	var dst [8]byte
	word := form.base
	for _, f := range form.fields {
		mask := uint32(1)<<f.bits - 1
		word |= uint64((operands[f.operand]>>f.source)&mask) << f.dest
	}
	binary.LittleEndian.PutUint64(dst[:], word)
	return dst, int(form.size), nil
}

type relativeField struct{ bits, dest, scale, bias uint64 }

func parseRelatives(lines *[]string, read func() (uint64, error)) (map[string]relativeField, error) {
	count, err := read()
	if err != nil || count == 0 || count > 256 {
		return nil, fmt.Errorf("invalid relative form count")
	}
	forms := make(map[string]relativeField, count)
	for i := uint64(0); i < count; i++ {
		if len(*lines) == 0 {
			return nil, fmt.Errorf("missing relocation name")
		}
		name := (*lines)[0]
		*lines = (*lines)[1:]
		if _, ok := forms[name]; ok || name == "" {
			return nil, fmt.Errorf("duplicate relocation %q", name)
		}
		var f relativeField
		for _, v := range []*uint64{&f.bits, &f.dest, &f.scale, &f.bias} {
			*v, err = read()
			if err != nil {
				return nil, err
			}
		}
		if f.bits < 2 || f.bits+f.dest > 32 || f.scale == 0 || f.scale > 8 || f.scale&(f.scale-1) != 0 || f.bias > 4 {
			return nil, fmt.Errorf("invalid relocation layout %s", name)
		}
		forms[name] = f
	}
	return forms, nil
}

// Relative patches only the signed field specified by Joss. Check the range
// before subtracting the bias, so extreme deltas cannot wrap into the image.
func Relative(name string, original uint32, delta int64) (uint32, error) {
	table, err := load()
	if err != nil {
		return 0, err
	}
	f, ok := table.relatives[name]
	if !ok {
		return 0, fmt.Errorf("unknown relocation %q", name)
	}
	scale, bias := int64(f.scale), int64(f.bias)
	limit := int64(1) << (f.bits - 1)
	if delta < bias-limit*scale || delta >= bias+limit*scale || (delta-bias)%scale != 0 {
		return 0, fmt.Errorf("%s: displacement %d out of range or unaligned", name, delta)
	}
	mask := uint32(1)<<f.bits - 1
	encoded := uint32((delta-bias)/scale) & mask
	return original&^(mask<<f.dest) | encoded<<f.dest, nil
}
