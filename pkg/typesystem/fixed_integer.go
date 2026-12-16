package typesystem

// The supported 64-bit targets give each scalar its natural alignment.
// A native local still occupies a word. This describes the declared value,
// not the amount of memory safe to read through an arbitrary pointer.
type integerLayout struct {
	bytes  int64
	signed bool
}

var fixedIntegers = map[Kind]integerLayout{
	I8: {1, true}, I16: {2, true}, I32: {4, true}, I64: {8, true},
	U8: {1, false}, U16: {2, false}, U32: {4, false}, U64: {8, false}, Usize: {8, false},
}

func (t Type) IsFixedInteger() bool {
	_, ok := fixedIntegers[t.Kind]
	return ok
}

// FitsInteger tests source integers without truncating unsigned 64-bit limits.
func (t Type) FitsInteger(value int64) bool {
	info, ok := fixedIntegers[t.Kind]
	if !ok {
		return false
	}
	bits := info.bytes * 8
	if !info.signed {
		return value >= 0 && (uint64(value)>>bits) == 0
	}
	if bits == 64 {
		return true
	}
	limit := int64(1) << (bits - 1)
	return value >= -limit && value < limit
}

// ScalarLayoutBytes returns the natural scalar size and alignment. Non-scalar
// handles retain their existing single-word representation.
func (t Type) ScalarLayoutBytes() int64 {
	if t.Kind == Bool {
		return 1
	}
	if info, ok := fixedIntegers[t.Kind]; ok {
		return info.bytes
	}
	return 8
}
