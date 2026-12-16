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
