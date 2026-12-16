package ir

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/parser"
)

func (l *Lowerer) lowerChannelSelect(statement *parser.SelectStatement) error {
	if len(statement.Cases) == 0 {
		return nil
	}
	if len(statement.Cases) == 1 && statement.Cases[0].IsDefault {
		return l.lowerBlock(statement.Cases[0].Body)
	}
	if _, ok := l.resolveFunction("__joss_channel_select"); !ok {
		return &UnsupportedCapabilityError{Feature: "select requiere la biblioteca estándar de canales"}
	}
	operationType := PtrType(StructType("JossChannelOperation", nil))
	entryType := PtrType(StructType("JossChannelEntry", nil))
	operations := make([]Value, 0, len(statement.Cases))
	bindings := make([]*parser.Identifier, len(statement.Cases))
	defaultIndex := int64(-1)
	for index, arm := range statement.Cases {
		if arm.IsDefault {
			if defaultIndex >= 0 {
				return fmt.Errorf("select at line %d has more than one default", statement.Token.Line)
			}
			defaultIndex = int64(index)
			continue
		}
		call, binding, sending, valid := arm.ChannelOperation()
		if !valid {
			return fmt.Errorf("invalid select case at line %d", arm.Token.Line)
		}
		bindings[index] = binding
		channel, err := l.lowerExpression(call.Arguments[0])
		if err != nil {
			return err
		}
		channel = l.boxIfMixed(channel, TypeMixed)
		var value Value = NewConstNull(TypeMixed)
		if sending {
			value, err = l.lowerExpression(call.Arguments[1])
			if err != nil {
				return err
			}
			value = l.boxIfMixed(value, TypeMixed)
		}
		operation := l.currentFn.NewTemp(operationType, "select_operation")
		l.currBlock.AddInstruction(&CallInst{Dest: operation, Callee: "__joss_channel_operation", Args: []Value{channel, NewConstInt(int64(index), TypeI64), NewConstBool(sending), value}})
		operations = append(operations, operation)
	}
	array := l.currentFn.NewTemp(ArrayType(operationType), "select_operations")
	l.currBlock.AddInstruction(&NewArrayInst{Dest: array, ElemType: operationType, Elements: operations})
	entry := l.currentFn.NewTemp(entryType, "select_entry")
	l.currBlock.AddInstruction(&CallInst{Dest: entry, Callee: "__joss_channel_select", Args: []Value{array, NewConstInt(defaultIndex, TypeI64)}})
	chosen := l.currentFn.NewTemp(TypeI64, "select_case_index")
	l.currBlock.AddInstruction(&LoadFieldInst{Dest: chosen, Obj: entry, FieldName: "caseIndex"})
	exit := l.newDetachedBlock("select_exit_")
	for index, arm := range statement.Cases {
		body := l.currentFn.NewBlock("select_case_")
		next := l.newDetachedBlock("select_next_")
		match := l.currentFn.NewTemp(TypeBool, "select_match")
		l.currBlock.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: match, Left: chosen, Right: NewConstInt(int64(index), TypeI64)})
		l.currBlock.SetTerminator(&BranchTerminator{Cond: match, TrueBlock: body, FalseBlock: next})
		l.currBlock = body
		if binding := bindings[index]; binding != nil {
			value := l.currentFn.NewTemp(TypeMixed, "select_message")
			l.currBlock.AddInstruction(&LoadFieldInst{Dest: value, Obj: entry, FieldName: "value"})
			l.assignIdentifier(binding, value)
		}
		if err := l.lowerBlock(arm.Body); err != nil {
			return err
		}
		if l.currBlock.Terminator == nil {
			if strings.HasPrefix(l.currBlock.Label, "dead") {
				l.currBlock.SetTerminator(&UnreachableTerminator{})
			} else {
				l.currBlock.SetTerminator(&JumpTerminator{Target: exit})
			}
		}
		l.currentFn.Blocks = append(l.currentFn.Blocks, next)
		l.currBlock = next
	}
	l.currBlock.SetTerminator(&JumpTerminator{Target: exit})
	l.currentFn.Blocks = append(l.currentFn.Blocks, exit)
	l.currBlock = exit
	return nil
}
