package ir

import (
	"fmt"
	"math"

	"github.com/jossecurity/joss/pkg/typesystem"
)

// Neither a user type nor a captured variable can collide with the hidden
// descriptor or its RTTI slot. The sorted capture list is shared by the
// creator and the body, including nested and escaping closures.
func captureField(name string) string { return "$" + name }

func closureLayout(name string, keys []string, fields map[string]typesystem.Type, locals map[string]Value) (*ClassLayout, Type, error) {
	if len(keys) > (math.MaxInt32-15)/typesystem.ObjectWord-1 {
		return nil, Type{}, fmt.Errorf("closure %s exceeds the object size limit", name)
	}
	layout := &ClassLayout{Name: "@env." + name, IsStruct: true, FieldOffsets: map[string]int32{"__joss_cls": 0}, FieldTypes: fields, AllocSize: typesystem.ObjectAllocationBytes(len(keys) + 1)}
	slots := make([]Type, len(keys))
	for i, key := range keys {
		field := captureField(key)
		layout.FieldOffsets[field] = int32((i + 1) * typesystem.ObjectWord)
		if _, ok := fields[field]; !ok {
			fields[field] = typesystem.Type{Kind: typesystem.Unknown}
		}
		slots[i] = locals[key].Type().ElemType()
	}
	return layout, PtrType(StructType(layout.Name, slots)), nil
}

// Concrete slots preserve their native word. Only a mixed slot needs a tag.
func (l *Lowerer) writeCapture(name string, val Value) {
	if l.activeClosureEnv == nil || !l.activeClosureCaptured[name] {
		return
	}
	if l.varLocals[name].Type().ElemType().Kind == TypeKindMixed {
		val = l.boxIfMixed(val, TypeMixed)
	}
	l.currBlock.AddInstruction(&StoreFieldInst{Obj: l.activeClosureEnv, FieldName: captureField(name), Val: val})
}
