package typesystem

import (
	"fmt"
	"math"
	"strings"

	"github.com/jossecurity/joss/pkg/parser"
)

// ObjectLayout is the managed object ABI. RTTI occupies the first word and
// every field reserves one whole word, including narrow integer fields.
// An object is referenced by a handle. This is not an extern by-value ABI.
type ObjectLayout struct {
	Name         string
	Parent       string
	FieldOffsets map[string]int32
	AllocSize    uint32
	IsStruct     bool
	FieldTypes   map[string]Type
}

const ObjectWord = 8

func StructLayout(decl *parser.ClassStatement) (*ObjectLayout, error) {
	if decl == nil || !decl.IsStruct || decl.Name == nil || decl.Body == nil {
		return nil, fmt.Errorf("invalid struct declaration")
	}
	layout := &ObjectLayout{Name: decl.Name.Value, IsStruct: true, FieldOffsets: map[string]int32{"__joss_cls": 0}, FieldTypes: map[string]Type{}}
	for _, stmt := range decl.Body.Statements {
		field, ok := stmt.(*parser.LetStatement)
		if !ok {
			continue
		}
		if field.Name == nil {
			return nil, fmt.Errorf("unnamed field in %s", layout.Name)
		}
		name := strings.TrimPrefix(field.Name.Value, "$")
		if _, exists := layout.FieldOffsets[name]; exists || name == "" {
			return nil, fmt.Errorf("invalid or duplicate field %s.%s", layout.Name, name)
		}
		offset := int64(len(layout.FieldOffsets)) * ObjectWord
		if offset > math.MaxInt32-ObjectWord-15 {
			return nil, fmt.Errorf("object %s exceeds native layout limit", layout.Name)
		}
		layout.FieldOffsets[name] = int32(offset)
		layout.FieldTypes[name] = Parse(field.Token.Literal)
	}
	layout.AllocSize = ObjectAllocationBytes(len(layout.FieldOffsets))
	return layout, nil
}

// ObjectAllocationBytes includes the tail padding of managed allocations.
func ObjectAllocationBytes(words int) uint32 {
	return uint32((int64(words)*ObjectWord + 15) &^ 15)
}

// ABILayout describes natural C-ABI byte layout (offsets, field sizes,
// field alignments, and tail-padded total size) for extern/FFI structs.
type ABILayout struct {
	Name         string
	FieldOffsets map[string]int32
	FieldSizes   map[string]int32
	FieldAligns  map[string]int32
	Size         uint32
	Align        uint32
}

// StructABILayout computes C-ABI layout for a struct without altering the
// managed ObjectLayout returned by StructLayout.
func StructABILayout(decl *parser.ClassStatement) (*ABILayout, error) {
	if decl == nil || !decl.IsStruct || decl.Name == nil || decl.Body == nil {
		return nil, fmt.Errorf("invalid struct declaration")
	}
	layout := &ABILayout{
		Name:         decl.Name.Value,
		FieldOffsets: make(map[string]int32),
		FieldSizes:   make(map[string]int32),
		FieldAligns:  make(map[string]int32),
	}
	var cursor int64
	var maxAlign int64 = 1
	fieldCount := 0
	for _, stmt := range decl.Body.Statements {
		field, ok := stmt.(*parser.LetStatement)
		if !ok {
			continue
		}
		fieldCount++
		if field.Name == nil {
			return nil, fmt.Errorf("unnamed field in %s", layout.Name)
		}
		name := strings.TrimPrefix(field.Name.Value, "$")
		if name == "" || name == "__joss_cls" {
			return nil, fmt.Errorf("invalid field name %s.%s", layout.Name, name)
		}
		if _, exists := layout.FieldOffsets[name]; exists {
			return nil, fmt.Errorf("duplicate field %s.%s", layout.Name, name)
		}
		ft := Parse(field.Token.Literal)
		if ft.Kind == Void {
			return nil, fmt.Errorf("void field %s.%s not allowed in ABI layout", layout.Name, name)
		}
		size := ft.ScalarLayoutBytes()
		if size <= 0 {
			return nil, fmt.Errorf("invalid field size for %s.%s", layout.Name, name)
		}
		align := size
		if align > ObjectWord {
			align = ObjectWord
		}
		offset := (cursor + align - 1) &^ (align - 1)
		if offset < 0 || offset > math.MaxInt32 || size > math.MaxInt32 || offset+size > math.MaxInt32 {
			return nil, fmt.Errorf("struct %s exceeds ABI layout limit", layout.Name)
		}
		layout.FieldOffsets[name] = int32(offset)
		layout.FieldSizes[name] = int32(size)
		layout.FieldAligns[name] = int32(align)
		cursor = offset + size
		if align > maxAlign {
			maxAlign = align
		}
	}
	if fieldCount == 0 {
		return nil, fmt.Errorf("empty struct %s has no ABI fields", layout.Name)
	}
	total := (cursor + maxAlign - 1) &^ (maxAlign - 1)
	if total <= 0 || total > math.MaxInt32 {
		return nil, fmt.Errorf("struct %s exceeds ABI total size limit", layout.Name)
	}
	layout.Size = uint32(total)
	layout.Align = uint32(maxAlign)
	return layout, nil
}
