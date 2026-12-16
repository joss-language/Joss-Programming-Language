package native

import (
	"sort"

	"github.com/jossecurity/joss/pkg/ir"
	leaf "github.com/jossecurity/joss/std/compiler/native"
)

// Compatibility snapshots for clients of AllocateRegisters. Production
// frames use their own immutable ABI, independent of mutations to these slices.
var (
	X86_64CalleeSavedPool = leaf.AMD64Preserved()
	ARM64CalleeSavedPool  = leaf.ARM64Preserved()
)

// Keep only registers that still carry live values after addressable and
// aliased temporaries have been assigned to their backing slots.
func allocateFrameRegisters(fn *ir.Function, abi leaf.StackABI, excluded map[int]bool, first int) *RegAllocResult {
	alloc := AllocateRegisters(fn, abi.Preserved())
	alloc.firstSaveSlot = first
	var live uint32
	for id, iv := range alloc.Intervals {
		if excluded[id] {
			iv.Spilled = true
			iv.Reg = -1
		}
		if !iv.Spilled && iv.Reg >= 0 {
			live |= 1 << iv.Reg
		}
	}
	saved := alloc.UsedCalleeSaved[:0]
	for _, reg := range alloc.UsedCalleeSaved {
		if live&(1<<reg) != 0 {
			saved = append(saved, reg)
		}
	}
	alloc.UsedCalleeSaved = saved
	return alloc
}

// LiveInterval tracks the lifetime of an SSA TempValue across linearized IR positions.
type LiveInterval struct {
	TempID  int
	Start   int
	End     int
	Reg     int
	Spilled bool
}

// RegAllocResult holds register assignments for a single IR function.
type RegAllocResult struct {
	Intervals       map[int]*LiveInterval
	UsedCalleeSaved []int
	firstSaveSlot   int
}

// AssignedReg returns the allocated physical register for tempID, or (0, false) if spilled/unallocated.
func (r *RegAllocResult) AssignedReg(tempID int) (int, bool) {
	if r == nil {
		return 0, false
	}
	iv, ok := r.Intervals[tempID]
	if !ok || iv.Spilled || iv.Reg < 0 {
		return 0, false
	}
	return iv.Reg, true
}

// Pointers, strings and tagged values can be the only reference keeping an
// allocation alive. Keep the backing stack slot visible to the conservative
// collector when a call may allocate, suspend the task or enter native code.
// Scalars that cannot carry a managed reference remain register candidates.
func mayHoldRoot(t ir.Type) bool {
	return !t.IsNumeric() && t.Kind != ir.TypeKindBool && t.Kind != ir.TypeKindVoid
}

func maySafepoint(inst ir.Instruction) bool {
	switch i := inst.(type) {
	case *ir.CallInst, *ir.CallIndirectInst, *ir.CallBuiltinInst, *ir.CallPrimitiveMethodInst,
		*ir.CallHostServiceInst, *ir.CallRuntimeInst, *ir.ExternCallInst, *ir.TryCatchInst,
		*ir.NewArrayInst, *ir.NewMapInst, *ir.NewObjectInst, *ir.BoxValueInst, *ir.UnboxValueInst,
		*ir.MapSetInst, *ir.ArraySetInst, *ir.StoreFieldInst:
		return true
	case *ir.BinaryInst:
		return i.Dest != nil && mayHoldRoot(i.Dest.Type())
	}
	return false
}

// AllocateRegisters runs Poletto & Sarkar Linear-Scan Register Allocation over fn's SSA temps.
func AllocateRegisters(fn *ir.Function, pool []int) *RegAllocResult {
	res := &RegAllocResult{
		Intervals: make(map[int]*LiveInterval),
	}
	if fn == nil || len(fn.Blocks) == 0 || len(pool) == 0 {
		return res
	}

	blockIndex := make(map[*ir.BasicBlock]int, len(fn.Blocks))
	for i, bb := range fn.Blocks {
		blockIndex[bb] = i
	}

	type bbRange struct {
		start int
		end   int
	}
	bbRanges := make([]bbRange, len(fn.Blocks))
	roots := make(map[int]bool)
	var safepoints []int
	pos := 0

	touchDef := func(v *ir.TempValue, at int) {
		if v == nil {
			return
		}
		iv, ok := res.Intervals[v.ID]
		if !ok {
			res.Intervals[v.ID] = &LiveInterval{TempID: v.ID, Start: at, End: at, Reg: -1}
		} else {
			if at < iv.Start {
				iv.Start = at
			}
			if at > iv.End {
				iv.End = at
			}
		}
	}
	touchUse := func(val ir.Value, at int) {
		if tv, ok := val.(*ir.TempValue); ok && tv != nil {
			iv, exists := res.Intervals[tv.ID]
			if !exists {
				res.Intervals[tv.ID] = &LiveInterval{TempID: tv.ID, Start: at, End: at, Reg: -1}
			} else if at > iv.End {
				iv.End = at
			}
		}
	}

	for bi, bb := range fn.Blocks {
		bbStart := pos
		for _, inst := range bb.Instructions {
			if maySafepoint(inst) {
				safepoints = append(safepoints, pos)
			}
			for _, op := range inst.Operands() {
				touchUse(op, pos)
			}
			if def := inst.Result(); def != nil {
				touchDef(def, pos)
				if mayHoldRoot(def.Type()) {
					roots[def.ID] = true
				}
			}
			pos++
		}
		switch t := bb.Terminator.(type) {
		case *ir.ReturnTerminator:
			if t.Val != nil {
				touchUse(t.Val, pos)
			}
		case *ir.BranchTerminator:
			touchUse(t.Cond, pos)
		}
		bbEnd := pos
		pos++
		bbRanges[bi] = bbRange{start: bbStart, end: bbEnd}
	}

	// Extend live intervals across loop back-edges so loop-carried values stay valid.
	for bi, bb := range fn.Blocks {
		var targets []*ir.BasicBlock
		switch t := bb.Terminator.(type) {
		case *ir.JumpTerminator:
			if t.Target != nil {
				targets = append(targets, t.Target)
			}
		case *ir.BranchTerminator:
			if t.TrueBlock != nil {
				targets = append(targets, t.TrueBlock)
			}
			if t.FalseBlock != nil {
				targets = append(targets, t.FalseBlock)
			}
		}
		for _, target := range targets {
			ti, ok := blockIndex[target]
			if !ok || ti > bi {
				continue
			}
			loopStart := bbRanges[ti].start
			loopEnd := bbRanges[bi].end
			for _, iv := range res.Intervals {
				if iv.Start <= loopStart && iv.End >= loopStart && iv.End < loopEnd {
					iv.End = loopEnd
				}
			}
		}
	}

	sorted := make([]*LiveInterval, 0, len(res.Intervals))
	for _, iv := range res.Intervals {
		// Process after extending loop-carried lifetimes. A result does not
		// exist during its own producing call, but an argument is still live
		// while the consuming call is in progress.
		if roots[iv.TempID] {
			next := sort.SearchInts(safepoints, iv.Start+1)
			if next < len(safepoints) && safepoints[next] <= iv.End {
				iv.Spilled = true
				continue
			}
		}
		sorted = append(sorted, iv)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].TempID < sorted[j].TempID
	})

	freeRegs := make([]int, len(pool))
	copy(freeRegs, pool)
	usedSet := make(map[int]bool, len(pool))
	var active []*LiveInterval

	expireOld := func(curStart int) {
		sort.Slice(active, func(i, j int) bool {
			return active[i].End < active[j].End
		})
		keep := active[:0]
		for _, act := range active {
			if act.End < curStart {
				freeRegs = append(freeRegs, act.Reg)
			} else {
				keep = append(keep, act)
			}
		}
		active = keep
	}

	for _, iv := range sorted {
		expireOld(iv.Start)
		if len(freeRegs) == 0 {
			// Spill the active interval with the farthest end point (or current if farther).
			sort.Slice(active, func(i, j int) bool {
				return active[i].End < active[j].End
			})
			last := active[len(active)-1]
			if last.End > iv.End {
				iv.Reg = last.Reg
				last.Spilled = true
				last.Reg = -1
				active[len(active)-1] = iv
			} else {
				iv.Spilled = true
				iv.Reg = -1
			}
			continue
		}
		reg := freeRegs[0]
		freeRegs = freeRegs[1:]
		iv.Reg = reg
		usedSet[reg] = true
		active = append(active, iv)
	}

	for _, r := range pool {
		if usedSet[r] {
			res.UsedCalleeSaved = append(res.UsedCalleeSaved, r)
		}
	}
	return res
}
