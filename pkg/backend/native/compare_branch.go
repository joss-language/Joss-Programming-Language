package native

import "github.com/jossecurity/joss/pkg/ir"

// A fused branch consumes the flags directly. A second SSA use must still
// see the materialized boolean. Dynamic ordering requires coercion first.
func fusedComparison(block *ir.BasicBlock, depth int, uses map[int]int) (*ir.CompareInst, *ir.BranchTerminator) {
	branch, ok := block.Terminator.(*ir.BranchTerminator)
	if !ok || depth != 0 || len(block.Instructions) == 0 {
		return nil, nil
	}
	cmp, ok := block.Instructions[len(block.Instructions)-1].(*ir.CompareInst)
	if !ok || cmp.Op == ir.OpSpaceship || cmp.Dest == nil || uses[cmp.Dest.ID] != 1 {
		return nil, nil
	}
	cond, ok := branch.Cond.(*ir.TempValue)
	if !ok || cond.ID != cmp.Dest.ID {
		return nil, nil
	}
	for _, arg := range []ir.Value{cmp.Left, cmp.Right} {
		switch arg.Type().Kind {
		case ir.TypeKindF64, ir.TypeKindMixed, ir.TypeKindUnknown:
			return nil, nil
		}
	}
	return cmp, branch
}

func compareStrings(c *ir.CompareInst) bool {
	if c.Op != ir.OpCmpEq && c.Op != ir.OpCmpNe {
		return false
	}
	_, ln := c.Left.(*ir.ConstNull)
	_, rn := c.Right.(*ir.ConstNull)
	return !ln && !rn && (c.Left.Type().Kind == ir.TypeKindString || c.Right.Type().Kind == ir.TypeKindString)
}

func countTempOperands(uses map[int]int, operands []ir.Value) {
	for _, arg := range operands {
		if temp, ok := arg.(*ir.TempValue); ok {
			uses[temp.ID]++
		}
	}
}
