package native

import (
	"fmt"
	"io"

	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// emitSeedLeaf runs after program verification, before allocating a frame.
// The generated images follow the integer-register ABI for the selected target.
// Unsupported shapes remain unselected. A selected leaf cannot fall through
// to a different implementation on a seed, trace or image write failure.
func emitSeedLeaf(target Target, fn *ir.Function, text, trace io.Writer) (bool, error) {
	if fn == nil || len(fn.Params) > 2 || len(fn.Attributes) != 0 || fn.ReturnType.Kind != ir.TypeKindI64 || len(fn.Blocks) != 1 || fn.EntryBlock == nil || fn.EntryBlock != fn.Blocks[0] {
		return false, nil
	}
	for _, param := range fn.Params {
		if param == nil || param.Type().Kind != ir.TypeKindI64 {
			return false, nil
		}
	}
	block := fn.EntryBlock
	ret, ok := block.Terminator.(*ir.ReturnTerminator)
	if !ok || ret == nil {
		return false, nil
	}
	var left, right int64
	op := ir.OpReturn
	switch len(block.Instructions) {
	case 0:
		if value, ok := ret.Val.(*ir.ConstInt); ok && value != nil && value.Type().Kind == ir.TypeKindI64 {
			if len(fn.Params) != 0 {
				return false, nil
			}
			left = value.Val
		} else if param, ok := ret.Val.(*ir.ParamValue); ok && param != nil && len(fn.Params) == 1 && param == fn.Params[0] && param.Index == 0 {
			op = "param_return"
		} else {
			return false, nil
		}
	case 1:
		step, ok := block.Instructions[0].(*ir.BinaryInst)
		if !ok || step == nil || step.Dest == nil || ret.Val != step.Dest || step.Dest.Type().Kind != ir.TypeKindI64 || step.Op != ir.OpAdd && step.Op != ir.OpSub {
			return false, nil
		}
		a, okA := step.Left.(*ir.ConstInt)
		b, okB := step.Right.(*ir.ConstInt)
		if okA && okB && a != nil && b != nil && a.Type().Kind == ir.TypeKindI64 && b.Type().Kind == ir.TypeKindI64 {
			if len(fn.Params) != 0 {
				return false, nil
			}
			op, left, right = step.Op, a.Val, b.Val
		} else {
			pa, okPA := step.Left.(*ir.ParamValue)
			pb, okPB := step.Right.(*ir.ParamValue)
			if len(fn.Params) != 2 || !okPA || pa != fn.Params[0] || pb != fn.Params[1] || !okPB || pa == nil || pb == nil || pa.Index != 0 || pb.Index != 1 || pa.Type().Kind != ir.TypeKindI64 || pb.Type().Kind != ir.TypeKindI64 {
				return false, nil
			}
			op = ir.Opcode("param_" + string(step.Op))
			left, right = int64(pa.Index), int64(pb.Index)
		}
	default:
		return false, nil
	}
	image, selected, err := leaf.Lookup(target.Arch, string(op), left, right)
	if !selected || err != nil {
		return selected, err
	}
	if _, err = fmt.Fprintf(trace, "; Joss leaf v1 %s %s i64 %d %d (%d bytes)\n", fn.Name, op, left, right, len(image)); err != nil {
		return true, err
	}
	n, err := io.WriteString(text, image)
	if err == nil && n != len(image) {
		err = io.ErrShortWrite
	}
	return true, err
}
