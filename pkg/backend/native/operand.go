package native

import (
	"fmt"
	"math"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// Each ABI supplies the physical locations for a single function. The Joss
// selector decides whether a temporary denotes storage, a register or a value.
type operandLocations struct {
	slots      map[int]int32
	addresses  map[int]bool
	parameters map[string]int32
	allocation *RegAllocResult
}

type operandKind uint8

const (
	operandImmediate operandKind = iota
	operandString
	operandCode
	operandRegister
	operandAddress
	operandLoad
)

type nativeOperand struct {
	kind operandKind
	mode leaf.ConstantMode
	bits uint64
	name string
	slot int32
	reg  int
}

func (frame operandLocations) resolve(value ir.Value) (nativeOperand, error) {
	var out nativeOperand
	switch v := value.(type) {
	case *ir.TempValue:
		slot, hasSlot := frame.slots[v.ID]
		reg, assigned := frame.allocation.AssignedReg(v.ID)
		action, err := leaf.SelectTemp(frame.addresses[v.ID], assigned, hasSlot)
		if err != nil {
			return out, fmt.Errorf("temporary %d: %w", v.ID, err)
		}
		switch action {
		case leaf.FrameLoad:
			out.kind, out.slot = operandLoad, slot
		case leaf.FrameAddress:
			out.kind, out.slot = operandAddress, slot
		case leaf.RegisterValue:
			out.kind, out.reg = operandRegister, reg
		default:
			return out, fmt.Errorf("invalid temporary operand plan %d", action)
		}
	case *ir.ParamValue:
		slot, ok := frame.parameters[cleanName(v.Name)]
		if !ok {
			slot, ok = frame.parameters[v.Name]
		}
		if !ok {
			return out, fmt.Errorf("missing parameter slot %q", v.Name)
		}
		out.kind, out.slot = operandLoad, slot
	case *ir.ConstInt:
		out.bits = uint64(v.Val)
	case *ir.ConstFloat:
		out.bits, out.mode = math.Float64bits(v.Val), leaf.FloatBits
	case *ir.ConstBool:
		if v.Val {
			out.bits = 1
		}
	case *ir.ConstNull:
		out.bits = 0
	case *ir.ConstString:
		out.kind, out.name = operandString, v.Val
	case *ir.ConstFnPtr:
		out.kind, out.name = operandCode, v.FnName
		if out.name == "" {
			return out, fmt.Errorf("empty function symbol")
		}
		if !strings.HasPrefix(out.name, "fn_") {
			out.name = "fn_" + out.name
		}
	default:
		return out, fmt.Errorf("unsupported scalar operand %T", value)
	}
	return out, nil
}

func (layout *fnFrameLayout) operands() operandLocations {
	return operandLocations{layout.tempOffsets, layout.allocaTemps, layout.paramOffsets, layout.regAlloc}
}

func (layout *arm64FrameLayout) operands() operandLocations {
	return operandLocations{layout.tempOffsets, layout.allocaTemps, layout.paramOffsets, layout.regAlloc}
}

// Destinations write a value, never the pointer represented by an alloca.
func (frame operandLocations) destination(dest *ir.TempValue) (nativeOperand, error) {
	op, err := frame.resolve(dest)
	if err == nil && op.kind != operandRegister && op.kind != operandLoad {
		return nativeOperand{}, fmt.Errorf("temporary %d is not a writable value location", dest.ID)
	}
	return op, err
}

// Alloca creation initializes the backing slot. Using the same temporary
// as an operand later must instead yield its address.
func (frame operandLocations) addressSlot(temp *ir.TempValue) (int32, error) {
	op, err := frame.resolve(temp)
	if err != nil {
		return 0, err
	}
	if op.kind != operandAddress {
		return 0, fmt.Errorf("temporary %d is not addressable", temp.ID)
	}
	return op.slot, nil
}
