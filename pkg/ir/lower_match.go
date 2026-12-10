package ir

import (
	"math/bits"
	"slices"

	"github.com/jossecurity/joss/pkg/parser"
)

type integerMatchKey struct {
	value int64
	arm   int
}

type integerMatchPlan struct {
	keys       []integerMatchKey
	defaultArm int
}

// Only literal keys can be reordered without changing effects or failures.
// The first arm owning a key wins, and a default ends the original scan.
func planIntegerMatch(arms []parser.MatchArm) (integerMatchPlan, bool) {
	plan := integerMatchPlan{defaultArm: -1}
	if len(arms) < 2 {
		return plan, false
	}
	seen := make(map[int64]bool)
	for index, arm := range arms {
		if arm.IsDefault || len(arm.Keys) == 0 {
			plan.defaultArm = index
			break
		}
		for _, expression := range arm.Keys {
			key, ok := matchIntegerLiteral(expression)
			if !ok {
				return plan, false
			}
			if !seen[key] {
				seen[key] = true
				plan.keys = append(plan.keys, integerMatchKey{value: key, arm: index})
			}
		}
	}
	if plan.defaultArm < 0 || len(plan.keys) == 0 {
		return plan, false
	}
	// Require the tree's worst depth (including leaf equality) to beat the
	// mean number of branches in a sequential scan with equally likely arms.
	if 2*(bits.Len(uint(len(plan.keys)-1))+1) >= plan.defaultArm+1 {
		return plan, false
	}
	slices.SortFunc(plan.keys, func(left, right integerMatchKey) int {
		switch {
		case left.value < right.value:
			return -1
		case left.value > right.value:
			return 1
		default:
			return 0
		}
	})
	return plan, true
}

func matchIntegerLiteral(expression parser.Expression) (int64, bool) {
	switch literal := expression.(type) {
	case *parser.IntegerLiteral:
		return literal.Value, true
	case *parser.PrefixExpression:
		if magnitude, ok := literal.Right.(*parser.IntegerLiteral); literal.Operator == "-" && ok && magnitude.Value >= 0 {
			return -magnitude.Value, true
		}
	}
	return 0, false
}

func (l *Lowerer) lowerIntegerMatch(arms []parser.MatchArm, subject, result Value, merge *BasicBlock, plan integerMatchPlan) error {
	blocks := make([]*BasicBlock, plan.defaultArm+1)
	selected := make([]bool, len(blocks))
	selected[plan.defaultArm] = true
	for _, key := range plan.keys {
		selected[key.arm] = true
	}
	entry := l.currBlock
	for index, live := range selected {
		if live {
			blocks[index] = l.newDetachedBlock("match_arm")
		}
	}
	l.emitIntegerMatchTree(entry, subject, plan.keys, blocks, blocks[plan.defaultArm])
	for index, block := range blocks {
		if block != nil {
			l.currentFn.Blocks = append(l.currentFn.Blocks, block)
			l.currBlock = block
			if err := l.lowerMatchArm(arms[index].Value, result, merge); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *Lowerer) emitIntegerMatchTree(block *BasicBlock, subject Value, keys []integerMatchKey, arms []*BasicBlock, fallback *BasicBlock) {
	pivot := len(keys) / 2
	condition := l.currentFn.NewTemp(TypeBool, "match_dispatch")
	key := NewConstInt(keys[pivot].value, TypeI64)
	if len(keys) == 1 {
		block.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: condition, Left: subject, Right: key})
		block.SetTerminator(&BranchTerminator{Cond: condition, TrueBlock: arms[keys[0].arm], FalseBlock: fallback})
		return
	}
	left := l.currentFn.NewBlock("match_search_left")
	right := l.currentFn.NewBlock("match_search_right")
	block.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: condition, Left: subject, Right: key})
	block.SetTerminator(&BranchTerminator{Cond: condition, TrueBlock: left, FalseBlock: right})
	l.emitIntegerMatchTree(left, subject, keys[:pivot], arms, fallback)
	l.emitIntegerMatchTree(right, subject, keys[pivot:], arms, fallback)
}
