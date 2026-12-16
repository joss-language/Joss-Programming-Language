package ir

import "slices"

type scalarComparisonOperand struct {
	value   Value
	literal int64
}

func comparisonOperand(value Value) (scalarComparisonOperand, bool) {
	switch value.Type().Kind {
	case TypeKindI64, TypeKindBool:
	default:
		return scalarComparisonOperand{}, false
	}
	switch operand := value.(type) {
	case *ConstInt:
		return scalarComparisonOperand{literal: operand.Val}, true
	case *ConstBool:
		if operand.Val {
			return scalarComparisonOperand{literal: 1}, true
		}
		return scalarComparisonOperand{}, true
	case *TempValue, *ParamValue:
		return scalarComparisonOperand{value: value}, true
	default:
		return scalarComparisonOperand{}, false
	}
}

type scalarComparison struct {
	op          Opcode
	kind        TypeKind
	left, right scalarComparisonOperand
}

// Compare captured scalar values only. Reloads, calls, dynamic comparisons and
// operations that could throw stay in their original positions.
func reuseScalarComparisons(fn *Function) {
	var definitions map[Value]int
	var countDefinitions func([]*BasicBlock)
	countDefinitions = func(blocks []*BasicBlock) {
		for _, block := range blocks {
			for _, inst := range block.Instructions {
				if result := inst.Result(); result != nil {
					definitions[result]++
				}
				if nested, ok := inst.(*TryCatchInst); ok {
					countDefinitions(nested.TryBlocks)
					countDefinitions(nested.CatchBlocks)
				}
			}
		}
	}
	for _, block := range fn.Blocks {
		var previous map[scalarComparison]*TempValue
		for index, inst := range block.Instructions {
			comparison, ok := inst.(*CompareInst)
			if !ok || comparison.Left == nil || comparison.Right == nil || comparison.Dest == nil ||
				comparison.Left.Type().Kind != comparison.Right.Type().Kind || comparison.Dest.Type().Kind != TypeKindBool {
				continue
			}
			left, leftOK := comparisonOperand(comparison.Left)
			right, rightOK := comparisonOperand(comparison.Right)
			if !leftOK || !rightOK {
				continue
			}
			key := scalarComparison{op: comparison.Op, kind: comparison.Left.Type().Kind, left: left, right: right}
			if result := previous[key]; result != nil {
				if definitions == nil {
					definitions = make(map[Value]int)
					countDefinitions(fn.Blocks)
				}
				if definitions[result] == 1 && definitions[left.value] <= 1 && definitions[right.value] <= 1 {
					block.Instructions[index] = &MoveInst{Dest: comparison.Dest, Src: result}
					continue
				}
			}
			if previous == nil {
				previous = make(map[scalarComparison]*TempValue)
			}
			previous[key] = comparison.Dest
		}
	}
}

// A constant terminator can become a jump because all instructions evaluating
// its condition remain in place. Try/catch programs can branch back into the
// enclosing CFG, so retain the targets referenced by their reachable host.
func simplifyConstantBranches(fn *Function) {
	changed := false
	for _, block := range fn.Blocks {
		branch, ok := block.Terminator.(*BranchTerminator)
		if !ok {
			continue
		}
		if condition, constant := branch.Cond.(*ConstBool); constant {
			target := branch.FalseBlock
			if condition.Val {
				target = branch.TrueBlock
			}
			block.SetTerminator(&JumpTerminator{Target: target})
			changed = true
		}
	}
	if !changed {
		return
	}
	skipEmptyJumpBlocks(fn.Blocks)
	pruneUnreachableBlocks(fn)
}

// Run only on verified CFGs. Exception handlers are separate roots of
// their protected instructions and may jump back into the outer graph.
func pruneUnreachableBlocks(fn *Function) {
	if len(fn.Blocks) < 2 {
		return
	}
	reachable := make(map[*BasicBlock]bool, len(fn.Blocks))
	var visit func(*BasicBlock)
	visit = func(block *BasicBlock) {
		if block == nil || reachable[block] {
			return
		}
		reachable[block] = true
		for _, next := range block.Successors() {
			visit(next)
		}
		for _, inst := range block.Instructions {
			if nested, ok := inst.(*TryCatchInst); ok {
				for _, tryBlock := range nested.TryBlocks {
					visit(tryBlock)
				}
				for _, catchBlock := range nested.CatchBlocks {
					visit(catchBlock)
				}
			}
		}
	}
	visit(fn.EntryBlock)
	fn.Blocks = slices.DeleteFunc(fn.Blocks, func(block *BasicBlock) bool { return !reachable[block] })
}

// Constant decisions can leave chains of unconditional jumps. Keep lookup
// within this CFG and preserve cycles of empty blocks.
func skipEmptyJumpBlocks(blocks []*BasicBlock) {
	emptyJumps := make(map[*BasicBlock]*BasicBlock)
	for _, block := range blocks {
		if jump, ok := block.Terminator.(*JumpTerminator); ok && len(block.Instructions) == 0 {
			emptyJumps[block] = jump.Target
		}
	}
	resolved := make(map[*BasicBlock]*BasicBlock, len(emptyJumps))
	var path []*BasicBlock
	resolve := func(start *BasicBlock) *BasicBlock {
		path = path[:0]
		end := start
		for end != nil {
			if result, visited := resolved[end]; visited {
				end = result
				break
			}
			next, empty := emptyJumps[end]
			if !empty {
				break
			}
			resolved[end] = nil
			path = append(path, end)
			end = next
		}
		for _, block := range path {
			resolved[block] = end
		}
		if end == nil {
			return start
		}
		return end
	}
	for _, block := range blocks {
		switch term := block.Terminator.(type) {
		case *JumpTerminator:
			term.Target = resolve(term.Target)
		case *BranchTerminator:
			term.TrueBlock = resolve(term.TrueBlock)
			term.FalseBlock = resolve(term.FalseBlock)
		}
	}
}
