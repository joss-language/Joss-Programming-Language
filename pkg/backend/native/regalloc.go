package native

import (
	"sort"

	"github.com/jossecurity/joss/pkg/ir"
)

// Callee-saved register pools for x86_64 and AArch64.
var (
	X86_64CalleeSavedPool = []int{3, 12, 13, 14, 15}                      // RBX, R12, R13, R14, R15
	ARM64CalleeSavedPool  = []int{19, 20, 21, 22, 23, 24, 25, 26, 27, 28} // X19..X28
)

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
			for _, op := range inst.Operands() {
				touchUse(op, pos)
			}
			if def := inst.Result(); def != nil {
				touchDef(def, pos)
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
