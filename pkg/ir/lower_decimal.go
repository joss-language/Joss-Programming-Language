package ir

import (
	"fmt"

	"github.com/jossecurity/joss/pkg/analyzer"
)

var decimalBoxRuntime = [...]string{"__joss_decimal_format", "__joss_decimal_truthy", "__joss_decimal_to_int"}

func (l *Lowerer) lowerIsDecimal(value Value) Value {
	if value.Type().Kind != TypeKindMixed {
		return NewConstBool(value.Type().Kind == TypeKindDecimal)
	}
	kind := l.currentFn.NewTemp(TypeI64, "value_kind")
	l.currBlock.AddInstruction(&CallBuiltinInst{Dest: kind, BuiltinID: "__joss_value_kind", Args: []Value{value}})
	matches := l.currentFn.NewTemp(TypeBool, "is_decimal")
	l.currBlock.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: matches, Left: kind, Right: NewConstInt(10, TypeI64)})
	return matches
}

// Decimal SSA values carry the same tagged reference as mixed values.
// The shared Joss arithmetic helpers receive the unboxed coefficient object.
func (l *Lowerer) emitDecimalCall(operation string, resultType Type, args ...Value) Value {
	partsType := PtrType(StructType("JossDecimalParts", nil))
	for index, arg := range args {
		if arg.Type().Kind == TypeKindDecimal {
			parts := l.currentFn.NewTemp(partsType, "decimal_parts")
			l.currBlock.AddInstruction(&UnboxValueInst{Dest: parts, Val: arg})
			args[index] = parts
		}
	}
	callType := resultType
	if resultType.Kind == TypeKindDecimal {
		callType = partsType
	} else if operation == "to_float_bits" {
		callType = TypeI64
	}
	result := l.currentFn.NewTemp(callType, "decimal_"+operation)
	l.currBlock.AddInstruction(&CallInst{
		Dest:   result,
		Callee: "__joss_decimal_" + operation,
		Args:   args,
	})
	if resultType.Kind == TypeKindDecimal {
		boxed := l.currentFn.NewTemp(TypeDecimal, "decimal")
		l.currBlock.AddInstruction(&BoxValueInst{Dest: boxed, Val: result})
		return boxed
	}
	if operation == "to_float_bits" && resultType.IsFloat() {
		// The helper returns the IEEE bit pattern in an integer ABI slot.
		decoded := l.currentFn.NewTemp(resultType, "float_bits")
		l.currBlock.AddInstruction(&MoveInst{Dest: decoded, Src: result})
		return decoded
	}
	return result
}

func (l *Lowerer) promoteDecimal(value Value) Value {
	if value.Type().Kind == TypeKindDecimal {
		return value
	}
	if value.Type().Kind == TypeKindMixed {
		return l.unboxIfTyped(value, TypeDecimal)
	}
	if constant, ok := value.(*ConstInt); ok {
		return l.emitDecimalCall("literal", TypeDecimal,
			NewConstString(fmt.Sprintf("%d", constant.Val)), NewConstInt(0, TypeI64))
	}
	text := l.currentFn.NewTemp(TypeString, "decimal_integer_text")
	l.currBlock.AddInstruction(&CallRuntimeInst{
		Dest: text,
		Func: stringFormatter(value.Type()),
		Args: []Value{value},
	})
	return l.emitDecimalCall("literal", TypeDecimal, text, NewConstInt(0, TypeI64))
}

func (l *Lowerer) convertMixedDecimal(value Value) Value {
	kind := l.currentFn.NewTemp(TypeI64, "decimal_input_kind")
	l.currBlock.AddInstruction(&CallBuiltinInst{Dest: kind, BuiltinID: "__joss_value_kind", Args: []Value{value}})
	isFloat := l.currentFn.NewTemp(TypeBool, "decimal_input_is_float")
	l.currBlock.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: isFloat, Left: kind, Right: NewConstInt(2, TypeI64)})

	slot := l.currentFn.NewTemp(PtrType(TypeDecimal), "decimal_conversion")
	l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: TypeDecimal})
	fromFloat := l.currentFn.NewBlock("decimal_convert_float")
	fromOther := l.currentFn.NewBlock("decimal_convert_other")
	done := l.currentFn.NewBlock("decimal_convert_done")
	l.currBlock.SetTerminator(&BranchTerminator{Cond: isFloat, TrueBlock: fromFloat, FalseBlock: fromOther})

	l.currBlock = fromFloat
	converted := l.emitDecimalCall("from_float_bits", TypeDecimal, l.unboxIfMixed(value))
	fromFloat.AddInstruction(&StoreInst{Val: converted, Ptr: slot})
	fromFloat.SetTerminator(&JumpTerminator{Target: done})

	l.currBlock = fromOther
	other := l.currentFn.NewTemp(TypeDecimal, "decimal_converted")
	fromOther.AddInstruction(&CallInst{Dest: other, Callee: "__joss_decimal_convert_nonfloat", Args: []Value{value, kind}})
	fromOther.AddInstruction(&StoreInst{Val: other, Ptr: slot})
	fromOther.SetTerminator(&JumpTerminator{Target: done})

	l.currBlock = done
	result := l.currentFn.NewTemp(TypeDecimal, "decimal_conversion_result")
	done.AddInstruction(&LoadInst{Dest: result, Ptr: slot})
	return result
}

func (l *Lowerer) convertMixedFloat(value Value) Value {
	kind := l.currentFn.NewTemp(TypeI64, "float_input_kind")
	l.currBlock.AddInstruction(&CallBuiltinInst{Dest: kind, BuiltinID: "__joss_value_kind", Args: []Value{value}})
	slot := l.currentFn.NewTemp(PtrType(TypeF64), "float_conversion")
	l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: TypeF64})
	checkFloat := l.currBlock
	fromFloat := l.currentFn.NewBlock("float_convert_float")
	fromOther := l.currentFn.NewBlock("float_convert_other")
	done := l.currentFn.NewBlock("float_convert_done")
	if l.reachGraph.HasCapability(analyzer.CapDecimal) {
		isDecimal := l.currentFn.NewTemp(TypeBool, "float_input_is_decimal")
		l.currBlock.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: isDecimal, Left: kind, Right: NewConstInt(10, TypeI64)})
		fromDecimal := l.currentFn.NewBlock("float_convert_decimal")
		checkFloat = l.currentFn.NewBlock("float_check_kind")
		l.currBlock.SetTerminator(&BranchTerminator{Cond: isDecimal, TrueBlock: fromDecimal, FalseBlock: checkFloat})

		l.currBlock = fromDecimal
		converted := l.emitDecimalCall("to_float_bits", TypeF64, l.unboxIfTyped(value, TypeDecimal))
		fromDecimal.AddInstruction(&StoreInst{Val: converted, Ptr: slot})
		fromDecimal.SetTerminator(&JumpTerminator{Target: done})
	}
	isFloat := l.currentFn.NewTemp(TypeBool, "float_input_is_float")
	checkFloat.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: isFloat, Left: kind, Right: NewConstInt(2, TypeI64)})
	checkText := l.currentFn.NewBlock("float_check_text")
	checkFloat.SetTerminator(&BranchTerminator{Cond: isFloat, TrueBlock: fromFloat, FalseBlock: checkText})
	isText := l.currentFn.NewTemp(TypeBool, "float_input_is_text")
	checkText.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: isText, Left: kind, Right: NewConstInt(4, TypeI64)})
	fromText := l.currentFn.NewBlock("float_convert_text")
	checkText.SetTerminator(&BranchTerminator{Cond: isText, TrueBlock: fromText, FalseBlock: fromOther})
	text := l.currentFn.NewTemp(TypeString, "float_text")
	fromText.AddInstruction(&UnboxValueInst{Dest: text, Val: value})
	parsed := l.currentFn.NewTemp(TypeF64, "parsed_float")
	fromText.AddInstruction(&CallBuiltinInst{Dest: parsed, BuiltinID: "floatval", Args: []Value{text}})
	fromText.AddInstruction(&StoreInst{Val: parsed, Ptr: slot})
	fromText.SetTerminator(&JumpTerminator{Target: done})

	unchanged := l.currentFn.NewTemp(TypeF64, "float_unboxed")
	fromFloat.AddInstruction(&UnboxValueInst{Dest: unchanged, Val: value})
	fromFloat.AddInstruction(&StoreInst{Val: unchanged, Ptr: slot})
	fromFloat.SetTerminator(&JumpTerminator{Target: done})

	l.currBlock = fromOther
	other := l.currentFn.NewTemp(TypeF64, "float_converted")
	fromOther.AddInstruction(&CallBuiltinInst{Dest: other, BuiltinID: "floatval", Args: []Value{l.unboxIfMixed(value)}})
	fromOther.AddInstruction(&StoreInst{Val: other, Ptr: slot})
	fromOther.SetTerminator(&JumpTerminator{Target: done})

	l.currBlock = done
	result := l.currentFn.NewTemp(TypeF64, "float_conversion_result")
	done.AddInstruction(&LoadInst{Dest: result, Ptr: slot})
	return result
}

func decimalCanBeMixed(operator string, left, right Type) bool {
	if left.Kind != TypeKindMixed && right.Kind != TypeKindMixed {
		return false
	}
	switch operator {
	case "+", "-", "*", "/", "%", "==", "!=", "<", ">", "<=", ">=", "<=>":
		return true
	default:
		return false
	}
}

// Keep the existing scalar lowering for dynamic values that contain no decimal.
// When a tagged decimal is present, both inputs use the exact numeric contract.
func (l *Lowerer) lowerMixedDecimalInfix(operator string, left, right Value) (Value, error) {
	isDecimal := l.lowerIsDecimal(left)
	if left.Type().Kind != TypeKindMixed {
		isDecimal = l.lowerIsDecimal(right)
	} else if right.Type().Kind == TypeKindMixed {
		either := l.currentFn.NewTemp(TypeBool, "either_is_decimal")
		rightDecimal := l.lowerIsDecimal(right)
		l.currBlock.AddInstruction(&BinaryInst{Op: OpOr, Dest: either, Left: isDecimal, Right: rightDecimal})
		isDecimal = either
	}

	destinationType := TypeMixed
	if _, comparison := mapInfixOp(operator); comparison {
		destinationType = TypeBool
		if operator == "<=>" {
			destinationType = TypeI64
		}
	}
	slot := l.currentFn.NewTemp(PtrType(destinationType), "numeric_result")
	l.currentFn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: destinationType})
	exact := l.currentFn.NewBlock("numeric_decimal")
	plain := l.currentFn.NewBlock("numeric_plain")
	done := l.currentFn.NewBlock("numeric_done")
	l.currBlock.SetTerminator(&BranchTerminator{Cond: isDecimal, TrueBlock: exact, FalseBlock: plain})

	l.currBlock = exact
	asMixed := func(value Value) Value {
		boxed := l.boxIfMixed(value, TypeMixed)
		if boxed.Type().Kind == TypeKindMixed {
			return boxed
		}
		dynamic := l.currentFn.NewTemp(TypeMixed, "mixed_operand")
		l.currBlock.AddInstruction(&MoveInst{Dest: dynamic, Src: boxed})
		return dynamic
	}
	result, err := l.lowerDecimalInfix(operator, asMixed(left), asMixed(right))
	if err != nil {
		return nil, err
	}
	exact.AddInstruction(&StoreInst{Val: l.boxIfMixed(result, destinationType), Ptr: slot})
	exact.SetTerminator(&JumpTerminator{Target: done})

	l.currBlock = plain
	result, err = l.lowerPlainInfix(operator, left, right)
	if err != nil {
		return nil, err
	}
	plain.AddInstruction(&StoreInst{Val: l.boxIfMixed(result, destinationType), Ptr: slot})
	plain.SetTerminator(&JumpTerminator{Target: done})

	l.currBlock = done
	merged := l.currentFn.NewTemp(destinationType, "numeric_merged")
	done.AddInstruction(&LoadInst{Dest: merged, Ptr: slot})
	return merged, nil
}

func (l *Lowerer) lowerDecimalInfix(operator string, left, right Value) (Value, error) {
	if operator == "==" || operator == "!=" {
		if left.Type().Kind == TypeKindMixed || right.Type().Kind == TypeKindMixed {
			equal := l.emitDecimalCall("loose_equal", TypeBool, l.boxIfMixed(left, TypeMixed), l.boxIfMixed(right, TypeMixed))
			if operator == "!=" {
				different := l.currentFn.NewTemp(TypeBool, "decimal_not_equal")
				l.currBlock.AddInstruction(&UnaryInst{Op: OpNot, Dest: different, Val: equal})
				return different, nil
			}
			return equal, nil
		}
	}
	if operator == "===" || operator == "!==" {
		if left.Type().Kind != right.Type().Kind && left.Type().Kind != TypeKindMixed && right.Type().Kind != TypeKindMixed {
			return NewConstBool(operator == "!=="), nil
		}
	}
	if (!left.Type().IsInteger() && left.Type().Kind != TypeKindDecimal && left.Type().Kind != TypeKindMixed) ||
		(!right.Type().IsInteger() && right.Type().Kind != TypeKindDecimal && right.Type().Kind != TypeKindMixed) {
		return nil, fmt.Errorf("decimal operator %s requires decimal or int operands, got %s and %s", operator, left.Type(), right.Type())
	}

	left = l.promoteDecimal(left)
	right = l.promoteDecimal(right)
	switch operator {
	case "+", "-", "*", "/", "%":
		return l.emitDecimalCall("arithmetic", TypeDecimal, NewConstString(operator), left, right), nil
	case "==", "!=", "===", "!==", "<", ">", "<=", ">=", "<=>":
		comparison := l.emitDecimalCall("compare", TypeI64, left, right)
		if operator == "<=>" {
			return comparison, nil
		}
		op, _ := mapInfixOp(operator)
		result := l.currentFn.NewTemp(TypeBool, "decimal_order")
		l.currBlock.AddInstruction(&CompareInst{Op: op, Dest: result, Left: comparison, Right: NewConstInt(0, TypeI64)})
		return result, nil
	default:
		return nil, fmt.Errorf("unsupported decimal operator %s", operator)
	}
}
