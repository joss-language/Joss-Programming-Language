package nativeleaf

import (
	"encoding/binary"
	"fmt"
	"strings"
)

type referenceKey struct {
	operation string
	variant   uint32
}

// ReferencePlan is immutable after the bootstrap table has been validated.
// The final four bytes contain the signed displacement field.
type ReferencePlan struct {
	cpu, mnemonic, field, code string
}

func parseReferences(lines *[]string, read func() (uint64, error), fields map[string]relativeField) (map[referenceKey]*ReferencePlan, error) {
	n, err := read()
	if err != nil || n == 0 || n > 256 {
		return nil, fmt.Errorf("invalid reference count")
	}
	result := make(map[referenceKey]*ReferencePlan, n)
	for range n {
		if len(*lines) < 5 {
			return nil, fmt.Errorf("truncated reference plan")
		}
		op := (*lines)[0]
		*lines = (*lines)[1:]
		variant, e1 := read()
		mnemonic, field := (*lines)[0], (*lines)[1]
		*lines = (*lines)[2:]
		length, e2 := read()
		cpu, action, ok := strings.Cut(op, ".")
		f, exists := fields[field]
		key := referenceKey{op, uint32(variant)}
		if e1 != nil || e2 != nil || !ok || action == "" || mnemonic == "" || !exists || !strings.HasPrefix(field, cpu+".") || result[key] != nil || variant > 31 || !((cpu == "amd64" && length >= 5 && length <= 7) || (cpu == "arm64" && length == 4)) {
			return nil, fmt.Errorf("invalid reference plan %s/%d", op, variant)
		}
		code := make([]byte, length)
		for i := range code {
			b, err := read()
			if err != nil || b > 255 {
				return nil, fmt.Errorf("invalid reference byte for %s", op)
			}
			code[i] = byte(b)
		}
		word := binary.LittleEndian.Uint32(code[length-4:])
		if code[0] == 0 && word == 0 || word&((uint32(1)<<f.bits-1)<<f.dest) != 0 {
			return nil, fmt.Errorf("invalid reference placeholder for %s", op)
		}
		result[key] = &ReferencePlan{cpu, mnemonic, field, string(code)}
	}
	return result, nil
}

func Reference(operation string, variant uint32) (*ReferencePlan, error) {
	t, err := load()
	if err != nil {
		return nil, err
	}
	plan := t.references[referenceKey{operation, variant}]
	if plan == nil {
		return nil, fmt.Errorf("unsupported reference %s/%d", operation, variant)
	}
	return plan, nil
}

// ReferenceKeyOf returns the canonical (operation, variant) key for an embedded ReferencePlan.
func ReferenceKeyOf(plan *ReferencePlan) (string, uint32, bool) {
	if plan == nil {
		return "", 0, false
	}
	t, err := load()
	if err != nil {
		return "", 0, false
	}
	for k, p := range t.references {
		if p == plan {
			return k.operation, k.variant, true
		}
	}
	return "", 0, false
}

func (p *ReferencePlan) Text() string     { return p.code }
func (p *ReferencePlan) Mnemonic() string { return p.mnemonic }

func (p *ReferencePlan) Patch(cpu string, text []byte, off int, delta int64) error {
	if p == nil || cpu != p.cpu || len(p.code) < 4 || off < len(p.code)-4 || off > len(text)-4 || cpu == "arm64" && off%4 != 0 || string(text[off+4-len(p.code):off+4]) != p.code {
		return fmt.Errorf("malformed %s reference placeholder at %d", cpu, off)
	}
	value, err := Relative(p.field, binary.LittleEndian.Uint32(text[off:]), delta)
	if err != nil {
		return err
	}
	binary.LittleEndian.PutUint32(text[off:], value)
	return nil
}
