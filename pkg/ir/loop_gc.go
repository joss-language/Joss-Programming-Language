package ir

import "strings"

// The loop condition is also the target of continue (via the step for foreach).
// The collector itself and other standard library owners have their own
// safepoints. Never recurse into them by instrumenting their implementation.
func (l *Lowerer) pollLoopGC(header *BasicBlock, start int) {
	if !l.hasLoopGC || strings.HasPrefix(l.currentUnitPath, "<std/") || !loopMayAllocate(l.currentFn.Blocks[start:]) {
		return
	}
	header.Instructions = append([]Instruction{&CallInst{Callee: "__joss_memory_loop_poll"}}, header.Instructions...)
}

func loopMayAllocate(blocks []*BasicBlock) bool {
	for _, block := range blocks {
		for _, inst := range block.Instructions {
			switch op := inst.(type) {
			case *TryCatchInst:
				if loopMayAllocate(op.TryBlocks) || loopMayAllocate(op.CatchBlocks) {
					return true
				}
			case *NewObjectInst, *NewArrayInst, *NewMapInst, *BoxValueInst, *ArraySetInst, *MapSetInst,
				*CallInst, *CallBuiltinInst, *CallIndirectInst, *CallHostServiceInst, *CallRuntimeInst, *CallPrimitiveMethodInst, *ExternCallInst:
				return true
			case *BinaryInst, *CastInst:
				if t := inst.Result(); t != nil && t.Type().Equal(TypeString) {
					return true
				}
			}
		}
	}
	return false
}
