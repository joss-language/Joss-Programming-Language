package native

import (
	"fmt"
	"sort"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/typesystem"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

func wordKind(t ir.Type) string {
	if t.IsInteger() {
		return "integer"
	}
	return string(t.Kind)
}

// Selection happens after SSA optimization and never mutates the original IR.
// The ordinary runtime call path owns register placement for both architectures.
func selectWordInstruction(inst ir.Instruction) (ir.Instruction, error) {
	switch i := inst.(type) {
	case *ir.CastInst:
		dst := wordKind(i.TargetType)
		if i.TargetType.Kind == ir.TypeKindArray && i.TargetType.Elem != nil {
			dst = "typed-array"
		}
		if _, err := leaf.WordRule("cast", wordKind(i.Val.Type()), dst); err != nil {
			return nil, err
		}
		return &ir.MoveInst{Dest: i.Dest, Src: i.Val}, nil
	case *ir.BoxValueInst:
		t := i.Val.Type()
		src := wordKind(t)
		if t.Kind == ir.TypeKindPtr && t.Elem != nil && t.Elem.Kind == ir.TypeKindVoid {
			src = "null"
		}
		tag, err := leaf.WordRule("box", src, wordKind(i.Dest.Type()))
		if err != nil {
			return nil, err
		}
		return &ir.CallRuntimeInst{Dest: i.Dest, Func: "joss_box_value", Args: []ir.Value{ir.NewConstInt(tag, ir.TypeI64), i.Val}}, nil
	case *ir.UnboxValueInst:
		return &ir.CallRuntimeInst{Dest: i.Dest, Func: "joss_unbox_value", Args: []ir.Value{i.Val}}, nil
	}
	return inst, nil
}

// Both targets pass the verified layout size. The Joss owner allocates and
// initializes the header for fixed layouts and dynamic objects alike.
func selectObjectAllocation(prog *ir.Program, inst ir.Instruction) ir.Instruction {
	obj, ok := inst.(*ir.NewObjectInst)
	if !ok {
		return inst
	}
	var size uint32
	if layout := prog.ClassLayouts[obj.ClassName]; layout != nil {
		size = layout.AllocSize
	}
	return &ir.CallRuntimeInst{Dest: obj.Dest, Func: "joss_obj_new", Args: []ir.Value{ir.NewConstString(obj.ClassName), ir.NewConstInt(int64(size), ir.TypeI64)}}
}

// Expand collection operations after register allocation. The original IR
// still describes the lifetime of each input and the allocating safepoint.
// Send every generated call through the ordinary internal ABI on both CPUs.
func emitCollectionCalls(inst ir.Instruction, emit func(ir.Instruction) error) error {
	set := func(receiver, key, value ir.Value) error {
		name := "joss_map_set_i64"
		if value.Type().Kind == ir.TypeKindString {
			name = "joss_map_set_str"
		}
		return emit(&ir.CallRuntimeInst{Func: name, Args: []ir.Value{receiver, key, value}})
	}
	switch i := inst.(type) {
	case *ir.NewArrayInst:
		if err := emit(&ir.CallRuntimeInst{Func: "joss_arr_new", Dest: i.Dest, Args: []ir.Value{ir.NewConstInt(int64(len(i.Elements)), ir.TypeI64)}}); err != nil {
			return err
		}
		for _, value := range i.Elements {
			if err := emit(&ir.CallRuntimeInst{Func: "joss_arr_push_i64", Args: []ir.Value{i.Dest, value}}); err != nil {
				return err
			}
		}
	case *ir.NewMapInst:
		if err := emit(&ir.CallRuntimeInst{Func: "joss_map_new", Dest: i.Dest}); err != nil {
			return err
		}
		for _, pair := range i.Pairs {
			if err := set(i.Dest, pair[0], pair[1]); err != nil {
				return err
			}
		}
	case *ir.ArrayGetInst:
		name, args := i.ManagedCall()
		return emit(&ir.CallRuntimeInst{Func: name, Args: args, Dest: i.Dest})
	case *ir.ArraySetInst:
		name, args := i.ManagedCall()
		return emit(&ir.CallRuntimeInst{Func: name, Args: args})
	case *ir.MapGetInst:
		name := "joss_map_get_i64"
		if i.Dest.Type().Kind == ir.TypeKindString {
			name = "joss_map_get_str"
		}
		return emit(&ir.CallRuntimeInst{Func: name, Args: []ir.Value{i.Map, i.Key}, Dest: i.Dest})
	case *ir.MapSetInst:
		return set(i.Map, i.Key, i.Val)
	case *ir.MapDeleteInst:
		return emit(&ir.CallRuntimeInst{Func: "joss_map_delete_i64", Args: []ir.Value{i.Map, i.Key}})
	default:
		return fmt.Errorf("unsupported collection instruction %T", inst)
	}
	return nil
}

// Fixed fields use the same verified displacement on both targets.
// Unknown names use the managed object owner through the ordinary ABI.
func selectField(prog *ir.Program, obj ir.Value, name string, dest *ir.TempValue, value ir.Value) (int32, *ir.CallRuntimeInst) {
	if offset, ok := prog.FieldOffset(obj, name, false); ok {
		return offset, nil
	}

	// Encode only offsets checked by the IR verifier. Include absent fields
	// on structs to prevent interpreting their first word as a linked list.
	var rows []string
	for class, layout := range prog.ClassLayouts {
		if layout == nil || strings.HasPrefix(class, "@env.") {
			continue
		}
		off, exists := layout.FieldOffsets[name]
		if (exists && off > 0) || layout.IsStruct {
			rows = append(rows, fmt.Sprintf("%d%d:%s\n", fieldEncoding(layout.FieldTypes[name].Kind), off, class))
		}
	}
	sort.Strings(rows)
	var access ir.Type
	if value != nil {
		access = value.Type()
	} else {
		access = dest.Type()
	}
	encoding := fieldEncoding(typesystem.Kind(access.Kind))
	if access.IsInteger() {
		encoding = 1
	}
	args := []ir.Value{obj, ir.NewConstString(name), ir.NewConstString(fmt.Sprint(encoding) + strings.Join(rows, ""))}
	if value != nil {
		return 0, &ir.CallRuntimeInst{Func: "joss_obj_resolved_write", Args: append(args, value)}
	}
	fn := "joss_obj_resolved_read"
	if dest.Type().Kind == ir.TypeKindString {
		fn = "joss_obj_resolved_read_text"
	}
	return 0, &ir.CallRuntimeInst{Dest: dest, Func: fn, Args: args}
}

// Single decimal digit shared with managed_object.joss. Zero leaves
// reference-like words unchanged. Nine denotes a mixed boundary.
func fieldEncoding(kind typesystem.Kind) int {
	switch kind {
	case typesystem.Int, typesystem.I8, typesystem.I16, typesystem.I32, typesystem.I64, typesystem.U8, typesystem.U16, typesystem.U32, typesystem.U64, typesystem.Usize:
		return 1
	case typesystem.Float, "f32", "f64":
		return 2
	case typesystem.Bool:
		return 3
	case typesystem.String:
		return 4
	case typesystem.Mixed:
		return 9
	}
	return 0
}
