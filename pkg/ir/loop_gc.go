package ir

import (
	"slices"
	"strings"
)

type loopGCCheck struct {
	header *BasicBlock
	blocks []*BasicBlock
}

// The loop condition is also the target of continue (via the step for foreach).
// The collector itself and other standard library owners have their own
// safepoints. Never recurse into them by instrumenting their implementation.
func (l *Lowerer) recordLoopGC(header, exit *BasicBlock, start int) {
	if !l.hasLoopGC || strings.HasPrefix(l.currentUnitPath, "<std/") {
		return
	}
	// try/catch lowering reuses the backing array for the next region.
	// A while exit block is created early, then filled by subsequent statements.
	blocks := slices.DeleteFunc(slices.Clone(l.currentFn.Blocks[start:]), func(b *BasicBlock) bool { return b == exit })
	l.pendingLoopGC = append(l.pendingLoopGC, loopGCCheck{header, blocks})
}

// Defer the decision until forward references and Auto-DP wrappers are bound.
// Only omit a direct call when all its reachable instructions are known safe.
// Recursive, indirect, external and unresolved calls keep the poll.
func (l *Lowerer) insertLoopGCPolls() {
	cache := map[*Function]bool{}
	for _, loop := range l.pendingLoopGC {
		if l.blocksMayAllocate(loop.blocks, cache) {
			loop.header.Instructions = append([]Instruction{&CallInst{Callee: "__joss_memory_loop_poll"}}, loop.header.Instructions...)
		}
	}
	l.pendingLoopGC = nil
}

func (l *Lowerer) blocksMayAllocate(blocks []*BasicBlock, cache map[*Function]bool) bool {
	for _, block := range blocks {
		for _, inst := range block.Instructions {
			switch op := inst.(type) {
			case *TryCatchInst:
				if l.blocksMayAllocate(op.TryBlocks, cache) || l.blocksMayAllocate(op.CatchBlocks, cache) {
					return true
				}
			case *CallInst:
				fn := l.prog.Functions[op.Callee]
				if fn == nil || len(fn.Blocks) == 0 || strings.HasPrefix(fn.SourceFile, "<std/") {
					return true
				}
				if _, known := cache[fn]; !known {
					cache[fn] = true
					cache[fn] = l.blocksMayAllocate(fn.Blocks, cache)
				}
				if cache[fn] {
					return true
				}
			case *BinaryInst, *UnaryInst, *CastInst:
				if t := inst.Result(); t == nil || !(t.Type().IsInteger() || t.Type().Equal(TypeBool) || t.Type().Equal(TypeF64)) {
					return true
				}
			case *MoveInst, *AllocaInst, *LoadInst, *StoreInst, *GlobalLoadInst, *GlobalStoreInst, *CompareInst, *LoadFieldInst, *StoreFieldInst:
				continue // Stack slots and transfers of existing values do not allocate.
			default:
				return true
			}
		}
	}
	return false
}
