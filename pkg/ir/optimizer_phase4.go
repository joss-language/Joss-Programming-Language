package ir

import (
	"fmt"
	"math/bits"
	"sort"
)

func isPureScalarIRType(t Type) bool {
	return t.IsInteger() || t.Kind == TypeKindBool || t.Kind == TypeKindF32 || t.Kind == TypeKindF64
}

func zeroScalarConst(t Type) Value {
	if t.Kind == TypeKindBool {
		return NewConstBool(false)
	}
	if t.Kind == TypeKindF32 || t.Kind == TypeKindF64 {
		return NewConstFloat(0, t)
	}
	return NewConstInt(0, t)
}

func countTempDefsInBlocks(blocks []*BasicBlock, counts map[int]int) {
	for _, blk := range blocks {
		if blk == nil {
			continue
		}
		for _, inst := range blk.Instructions {
			if tc, ok := inst.(*TryCatchInst); ok {
				countTempDefsInBlocks(tc.TryBlocks, counts)
				countTempDefsInBlocks(tc.CatchBlocks, counts)
				continue
			}
			if d := inst.Result(); d != nil {
				counts[d.ID]++
			}
		}
	}
}

func singleDefTemp(v Value, defCounts map[int]int) bool {
	t, ok := v.(*TempValue)
	if !ok {
		return true
	}
	return defCounts[t.ID] <= 1
}

// EliminateOverwrittenStores removes intra-block stores to non-escaping local
// slots that are overwritten before any intervening load or exception boundary.
func EliminateOverwrittenStores(fn *Function) {
	if fn == nil {
		return
	}
	localOnly := LocalOnlySlots(fn)
	if len(localOnly) == 0 {
		return
	}
	for _, blk := range fn.Blocks {
		if blk == nil || len(blk.Instructions) < 2 {
			continue
		}
		pendingStoreIdx := make(map[int]int)
		dead := make(map[int]bool)
		for idx, inst := range blk.Instructions {
			switch i := inst.(type) {
			case *TryCatchInst:
				clear(pendingStoreIdx)
			case *LoadInst:
				if ptr, ok := i.Ptr.(*TempValue); ok && localOnly[ptr.ID] {
					delete(pendingStoreIdx, ptr.ID)
				}
			case *StoreInst:
				if ptr, ok := i.Ptr.(*TempValue); ok && localOnly[ptr.ID] {
					if prevIdx, exists := pendingStoreIdx[ptr.ID]; exists {
						dead[prevIdx] = true
					}
					pendingStoreIdx[ptr.ID] = idx
				}
			}
		}
		if len(dead) == 0 {
			continue
		}
		kept := make([]Instruction, 0, len(blk.Instructions)-len(dead))
		for idx, inst := range blk.Instructions {
			if !dead[idx] {
				kept = append(kept, inst)
			}
		}
		blk.Instructions = kept
	}
}

func markUsedTempsInBlocks(blocks []*BasicBlock, used map[int]int) {
	for _, blk := range blocks {
		if blk == nil {
			continue
		}
		for _, inst := range blk.Instructions {
			if tc, ok := inst.(*TryCatchInst); ok {
				if ptr, isTmp := tc.CatchVarPtr.(*TempValue); isTmp {
					used[ptr.ID]++
				}
				markUsedTempsInBlocks(tc.TryBlocks, used)
				markUsedTempsInBlocks(tc.CatchBlocks, used)
				continue
			}
			for _, op := range inst.Operands() {
				if tmp, ok := op.(*TempValue); ok {
					used[tmp.ID]++
				}
			}
		}
		if blk.Terminator != nil {
			for _, op := range blk.Terminator.Operands() {
				if tmp, ok := op.(*TempValue); ok {
					used[tmp.ID]++
				}
			}
		}
	}
}

func isDeadPureInstruction(inst Instruction, localOnly map[int]bool) bool {
	switch i := inst.(type) {
	case *MoveInst:
		return i.Dest != nil
	case *BinaryInst:
		if i.Dest == nil || i.Op == OpDiv || i.Op == OpMod || nilIR(i.Left) || nilIR(i.Right) {
			return false
		}
		return isPureScalarIRType(i.Dest.Type()) && isPureScalarIRType(i.Left.Type()) && isPureScalarIRType(i.Right.Type())
	case *UnaryInst:
		if i.Dest == nil || nilIR(i.Val) {
			return false
		}
		return isPureScalarIRType(i.Dest.Type()) && isPureScalarIRType(i.Val.Type())
	case *CompareInst:
		if i.Dest == nil || nilIR(i.Left) || nilIR(i.Right) {
			return false
		}
		return isPureScalarIRType(i.Left.Type()) && isPureScalarIRType(i.Right.Type())
	case *CastInst:
		if i.Dest == nil || nilIR(i.Val) {
			return false
		}
		return isPureScalarIRType(i.Dest.Type()) && isPureScalarIRType(i.Val.Type())
	case *LoadInst:
		if i.Dest == nil {
			return false
		}
		ptr, ok := i.Ptr.(*TempValue)
		return ok && localOnly[ptr.ID]
	default:
		return false
	}
}

// EliminateDeadInstructions iteratively removes unused pure scalar
// instructions and dead loads from non-escaping local slots.
func EliminateDeadInstructions(fn *Function) {
	if fn == nil {
		return
	}
	for {
		localOnly := LocalOnlySlots(fn)
		used := make(map[int]int)
		markUsedTempsInBlocks(fn.Blocks, used)

		removed := false
		for _, blk := range fn.Blocks {
			if blk == nil || len(blk.Instructions) == 0 {
				continue
			}
			kept := make([]Instruction, 0, len(blk.Instructions))
			for _, inst := range blk.Instructions {
				dest := inst.Result()
				if dest != nil && used[dest.ID] == 0 && isDeadPureInstruction(inst, localOnly) {
					removed = true
					continue
				}
				kept = append(kept, inst)
			}
			blk.Instructions = kept
		}
		if !removed {
			return
		}
	}
}

func sameScalarIdentity(a, b Value) bool {
	if a == nil || b == nil {
		return false
	}
	if a == b {
		return true
	}
	switch va := a.(type) {
	case *TempValue:
		vb, ok := b.(*TempValue)
		return ok && va.ID == vb.ID
	case *ParamValue:
		vb, ok := b.(*ParamValue)
		return ok && va.Index == vb.Index
	case *ConstInt:
		vb, ok := b.(*ConstInt)
		return ok && va.Val == vb.Val && va.Type().Equal(vb.Type())
	default:
		return false
	}
}

func constI64Val(v Value) (int64, bool) {
	c, ok := v.(*ConstInt)
	if !ok || c.Type().Kind != TypeKindI64 {
		return 0, false
	}
	return c.Val, true
}

func reduceStrengthInBlocks(blocks []*BasicBlock) {
	for _, blk := range blocks {
		if blk == nil {
			continue
		}
		for idx, inst := range blk.Instructions {
			if tc, ok := inst.(*TryCatchInst); ok {
				reduceStrengthInBlocks(tc.TryBlocks)
				reduceStrengthInBlocks(tc.CatchBlocks)
				continue
			}
			b, ok := inst.(*BinaryInst)
			if !ok || b.Dest == nil || nilIR(b.Left) || nilIR(b.Right) {
				continue
			}
			if b.Dest.Type().Kind != TypeKindI64 || b.Left.Type().Kind != TypeKindI64 || b.Right.Type().Kind != TypeKindI64 {
				continue
			}
			lVal, lConst := constI64Val(b.Left)
			rVal, rConst := constI64Val(b.Right)

			switch b.Op {
			case OpAdd:
				if rConst && rVal == 0 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Left}
				} else if lConst && lVal == 0 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Right}
				}
			case OpSub:
				if rConst && rVal == 0 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Left}
				} else if sameScalarIdentity(b.Left, b.Right) {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: NewConstInt(0, TypeI64)}
				}
			case OpMul:
				switch {
				case (rConst && rVal == 0) || (lConst && lVal == 0):
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: NewConstInt(0, TypeI64)}
				case rConst && rVal == 1:
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Left}
				case lConst && lVal == 1:
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Right}
				case rConst && rVal > 1 && (rVal&(rVal-1)) == 0:
					shift := int64(bits.TrailingZeros64(uint64(rVal)))
					blk.Instructions[idx] = &BinaryInst{
						Op:    OpShl,
						Dest:  b.Dest,
						Left:  b.Left,
						Right: NewConstInt(shift, TypeI64),
					}
				case lConst && lVal > 1 && (lVal&(lVal-1)) == 0:
					shift := int64(bits.TrailingZeros64(uint64(lVal)))
					blk.Instructions[idx] = &BinaryInst{
						Op:    OpShl,
						Dest:  b.Dest,
						Left:  b.Right,
						Right: NewConstInt(shift, TypeI64),
					}
				}
			case OpAnd:
				if (rConst && rVal == 0) || (lConst && lVal == 0) {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: NewConstInt(0, TypeI64)}
				} else if rConst && rVal == -1 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Left}
				} else if lConst && lVal == -1 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Right}
				} else if sameScalarIdentity(b.Left, b.Right) {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Left}
				}
			case OpOr:
				if rConst && rVal == 0 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Left}
				} else if lConst && lVal == 0 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Right}
				} else if sameScalarIdentity(b.Left, b.Right) {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Left}
				}
			case OpXor:
				if rConst && rVal == 0 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Left}
				} else if lConst && lVal == 0 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Right}
				} else if sameScalarIdentity(b.Left, b.Right) {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: NewConstInt(0, TypeI64)}
				}
			case OpShl, OpShr:
				if rConst && rVal == 0 {
					blk.Instructions[idx] = &MoveInst{Dest: b.Dest, Src: b.Left}
				}
			}
		}
	}
}

// ReduceArithmeticStrength applies algebraic identities and power-of-two shift
// strength reduction strictly on 64-bit signed integers, leaving floats,
// decimals, and potentially trapping div/mod operations untouched.
func ReduceArithmeticStrength(fn *Function) {
	if fn == nil {
		return
	}
	reduceStrengthInBlocks(fn.Blocks)
}

// EliminateRedundantBoundsChecks folds bounds comparisons that are already
// proven valid on all dominating CFG entry paths and uninvalidated prior to
// the comparison site.
func EliminateRedundantBoundsChecks(fn *Function) {
	if fn == nil || len(fn.Blocks) == 0 {
		return
	}
	proofs := ComputeBoundsProofs(fn)
	defCounts := make(map[int]int)
	countTempDefsInBlocks(fn.Blocks, defCounts)

	lenCallContainer := make(map[int]Value)
	var collectLenQueries func([]*BasicBlock)
	collectLenQueries = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			if blk == nil {
				continue
			}
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *CallInst:
					if i.Dest != nil && len(i.Args) >= 1 && isLengthQueryName(i.Callee) {
						lenCallContainer[i.Dest.ID] = i.Args[0]
					}
				case *CallBuiltinInst:
					if i.Dest != nil && len(i.Args) >= 1 && isLengthQueryName(i.BuiltinID) {
						lenCallContainer[i.Dest.ID] = i.Args[0]
					}
				case *CallRuntimeInst:
					if i.Dest != nil && len(i.Args) >= 1 && isLengthQueryName(i.Func) {
						lenCallContainer[i.Dest.ID] = i.Args[0]
					}
				case *TryCatchInst:
					collectLenQueries(i.TryBlocks)
					collectLenQueries(i.CatchBlocks)
				}
			}
		}
	}
	collectLenQueries(fn.Blocks)

	for _, blk := range fn.Blocks {
		if blk == nil || len(proofs.blockProofs[blk]) == 0 {
			continue
		}
		mutatedAll := false
		mutatedContainer := make(map[Value]bool)

		for idx, inst := range blk.Instructions {
			if mutatedAll {
				break
			}
			if cmp, ok := inst.(*CompareInst); ok && cmp.Dest != nil {
				if folded, matched := foldProvenBoundsCompare(cmp, blk, proofs, lenCallContainer, defCounts, mutatedContainer); matched {
					blk.Instructions[idx] = &MoveInst{Dest: cmp.Dest, Src: NewConstBool(folded)}
					continue
				}
			}

			switch i := inst.(type) {
			case *CallInst:
				if isMutatingContainerCall(i.Callee) {
					if len(i.Args) >= 1 && !nilIR(i.Args[0]) {
						mutatedContainer[i.Args[0]] = true
					} else {
						mutatedAll = true
					}
				} else if !isPureBoundsReadCall(i.Callee) {
					mutatedAll = true
				}
			case *CallBuiltinInst:
				if i.BuiltinID == "array_pop" && len(i.Args) >= 1 && !nilIR(i.Args[0]) {
					mutatedContainer[i.Args[0]] = true
				} else if i.BuiltinID != "count" && i.BuiltinID != "strlen" && i.BuiltinID != "byte_at" {
					mutatedAll = true
				}
			case *CallRuntimeInst:
				if !isPureBoundsReadCall(i.Func) {
					mutatedAll = true
				}
			case *ArraySetInst:
				if !nilIR(i.Array) {
					mutatedContainer[i.Array] = true
				}
			case *MapSetInst, *MapDeleteInst, *StoreInst, *CallIndirectInst, *ExternCallInst, *TryCatchInst:
				mutatedAll = true
			}
		}
	}
}

func foldProvenBoundsCompare(
	cmp *CompareInst,
	blk *BasicBlock,
	proofs *BoundsProofTable,
	lenCallContainer map[int]Value,
	defCounts map[int]int,
	mutatedContainer map[Value]bool,
) (bool, bool) {
	// Upper bound checks: idx < len(c) / len(c) > idx -> true; idx >= len(c) / len(c) <= idx -> false.
	if rt, ok := cmp.Right.(*TempValue); ok && singleDefTemp(rt, defCounts) {
		if c := lenCallContainer[rt.ID]; c != nil && !mutatedContainer[c] && singleDefTemp(c, defCounts) && singleDefTemp(cmp.Left, defCounts) {
			if proofs.HasProof(blk, c, cmp.Left) {
				if cmp.Op == OpCmpLt {
					return true, true
				}
				if cmp.Op == OpCmpGe {
					return false, true
				}
			}
		}
	}
	if lt, ok := cmp.Left.(*TempValue); ok && singleDefTemp(lt, defCounts) {
		if c := lenCallContainer[lt.ID]; c != nil && !mutatedContainer[c] && singleDefTemp(c, defCounts) && singleDefTemp(cmp.Right, defCounts) {
			if proofs.HasProof(blk, c, cmp.Right) {
				if cmp.Op == OpCmpGt {
					return true, true
				}
				if cmp.Op == OpCmpLe {
					return false, true
				}
			}
		}
	}

	// Lower bound checks: idx >= 0 / 0 <= idx -> true; idx < 0 / 0 > idx -> false.
	hasUnmutatedProof := func(idx Value) bool {
		if idx == nil || !idx.Type().IsInteger() || !singleDefTemp(idx, defCounts) {
			return false
		}
		for key, fact := range proofs.blockProofs[blk] {
			if key.Index == idx && fact.HasLower && fact.HasUpper && !mutatedContainer[key.Container] {
				return true
			}
		}
		return false
	}
	if isZeroConst(cmp.Right) && hasUnmutatedProof(cmp.Left) {
		if cmp.Op == OpCmpGe {
			return true, true
		}
		if cmp.Op == OpCmpLt {
			return false, true
		}
	}
	if isZeroConst(cmp.Left) && hasUnmutatedProof(cmp.Right) {
		if cmp.Op == OpCmpLe {
			return true, true
		}
		if cmp.Op == OpCmpGt {
			return false, true
		}
	}
	return false, false
}

// ScalarReplaceNonEscapingStructs promotes non-escaping declared structs
// (identified by AnalyzeStorage as StorageStack) whose fields are only read or
// written via uniform pure-scalar LoadFieldInst/StoreFieldInst into per-field
// stack allocas in the function entry block, avoiding heap allocations while
// preserving per-site zero-initialization semantics inside loops. It returns
// the newly created alloca slot TempValue IDs.
func ScalarReplaceNonEscapingStructs(prog *Program, fn *Function) map[int]bool {
	if prog == nil || fn == nil || fn.EntryBlock == nil || len(fn.Blocks) == 0 {
		return nil
	}
	report := AnalyzeStorage(prog, fn)
	defCounts := make(map[int]int)
	countTempDefsInBlocks(fn.Blocks, defCounts)

	type sroaCandidate struct {
		objID   int
		layout  *ClassLayout
		fields  map[string]Type
		ok      bool
		allocas map[string]*TempValue
	}

	candidates := make(map[int]*sroaCandidate)
	aliasToCand := make(map[int]int)
	for _, blk := range fn.Blocks {
		if blk == nil {
			continue
		}
		for _, inst := range blk.Instructions {
			obj, ok := inst.(*NewObjectInst)
			if !ok || obj.Dest == nil || defCounts[obj.Dest.ID] != 1 {
				continue
			}
			layout := prog.ClassLayouts[obj.ClassName]
			if layout == nil || !layout.IsStruct || len(layout.FieldOffsets) == 0 {
				continue
			}
			if report.ClassOf(obj.Dest) != StorageStack {
				continue
			}
			candidates[obj.Dest.ID] = &sroaCandidate{
				objID:  obj.Dest.ID,
				layout: layout,
				fields: make(map[string]Type),
				ok:     true,
			}
			aliasToCand[obj.Dest.ID] = obj.Dest.ID
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	for changed := true; changed; {
		changed = false
		for _, blk := range fn.Blocks {
			if blk == nil {
				continue
			}
			for _, inst := range blk.Instructions {
				mv, ok := inst.(*MoveInst)
				if !ok || mv.Dest == nil || defCounts[mv.Dest.ID] != 1 {
					continue
				}
				if srcTmp, ok := mv.Src.(*TempValue); ok {
					if rootID, found := aliasToCand[srcTmp.ID]; found {
						if _, already := aliasToCand[mv.Dest.ID]; !already {
							aliasToCand[mv.Dest.ID] = rootID
							changed = true
						}
					}
				}
			}
		}
	}

	resolveCand := func(v Value) *sroaCandidate {
		tmp, ok := v.(*TempValue)
		if !ok {
			return nil
		}
		rootID, found := aliasToCand[tmp.ID]
		if !found {
			return nil
		}
		return candidates[rootID]
	}

	disqualify := func(v Value) {
		if c := resolveCand(v); c != nil {
			c.ok = false
		}
	}
	recordField := func(c *sroaCandidate, field string, t Type) {
		if field == "" || field == "__joss_cls" || !isPureScalarIRType(t) {
			c.ok = false
			return
		}
		if _, exists := c.layout.FieldOffsets[field]; !exists {
			c.ok = false
			return
		}
		if prev, seen := c.fields[field]; seen {
			if !prev.Equal(t) {
				c.ok = false
			}
			return
		}
		c.fields[field] = t
	}

	var scanUses func([]*BasicBlock, bool)
	scanUses = func(blocks []*BasicBlock, inTryCatch bool) {
		for _, blk := range blocks {
			if blk == nil {
				continue
			}
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *NewObjectInst:
					// Defining instruction.
				case *MoveInst:
					if i.Dest != nil {
						if _, tracked := aliasToCand[i.Dest.ID]; tracked && !inTryCatch {
							// Verified candidate copy chain.
							continue
						}
					}
					disqualify(i.Src)
				case *LoadFieldInst:
					if inTryCatch {
						disqualify(i.Obj)
						continue
					}
					if c := resolveCand(i.Obj); c != nil {
						if i.Dest == nil {
							c.ok = false
						} else {
							recordField(c, i.FieldName, i.Dest.Type())
						}
					}
				case *StoreFieldInst:
					disqualify(i.Val)
					if inTryCatch {
						disqualify(i.Obj)
						continue
					}
					if c := resolveCand(i.Obj); c != nil {
						if nilIR(i.Val) {
							c.ok = false
						} else {
							recordField(c, i.FieldName, i.Val.Type())
						}
					}
				case *TryCatchInst:
					disqualify(i.CatchVarPtr)
					scanUses(i.TryBlocks, true)
					scanUses(i.CatchBlocks, true)
				default:
					for _, op := range inst.Operands() {
						disqualify(op)
					}
				}
			}
			if blk.Terminator != nil {
				for _, op := range blk.Terminator.Operands() {
					disqualify(op)
				}
			}
		}
	}
	scanUses(fn.Blocks, false)

	survivingIDs := make([]int, 0, len(candidates))
	for id, c := range candidates {
		if c.ok {
			survivingIDs = append(survivingIDs, id)
		} else {
			delete(candidates, id)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.Ints(survivingIDs)

	var entryAllocas []Instruction
	sroaSlots := make(map[int]bool)
	sortedFieldsByCand := make(map[int][]string, len(candidates))
	for _, id := range survivingIDs {
		c := candidates[id]
		fields := make([]string, 0, len(c.fields))
		for f := range c.fields {
			fields = append(fields, f)
		}
		sort.Strings(fields)
		sortedFieldsByCand[id] = fields
		c.allocas = make(map[string]*TempValue, len(fields))
		for _, f := range fields {
			ft := c.fields[f]
			slot := fn.NewTemp(PtrType(ft), fmt.Sprintf("sroa_%d_%s", id, f))
			c.allocas[f] = slot
			sroaSlots[slot.ID] = true
			entryAllocas = append(entryAllocas, &AllocaInst{Dest: slot, AllocType: ft})
		}
	}
	if len(entryAllocas) > 0 {
		fn.EntryBlock.Instructions = append(entryAllocas, fn.EntryBlock.Instructions...)
	}

	for _, blk := range fn.Blocks {
		if blk == nil || len(blk.Instructions) == 0 {
			continue
		}
		rewritten := make([]Instruction, 0, len(blk.Instructions))
		for _, inst := range blk.Instructions {
			switch i := inst.(type) {
			case *NewObjectInst:
				if i.Dest != nil {
					if c := candidates[i.Dest.ID]; c != nil {
						for _, f := range sortedFieldsByCand[c.objID] {
							ft := c.fields[f]
							rewritten = append(rewritten, &StoreInst{
								Val: zeroScalarConst(ft),
								Ptr: c.allocas[f],
							})
						}
						continue
					}
				}
				rewritten = append(rewritten, inst)
			case *MoveInst:
				if i.Dest != nil {
					if rootID, found := aliasToCand[i.Dest.ID]; found && candidates[rootID] != nil {
						continue
					}
				}
				rewritten = append(rewritten, inst)
			case *StoreFieldInst:
				if c := resolveCand(i.Obj); c != nil {
					rewritten = append(rewritten, &StoreInst{
						Val: i.Val,
						Ptr: c.allocas[i.FieldName],
					})
					continue
				}
				rewritten = append(rewritten, inst)
			case *LoadFieldInst:
				if c := resolveCand(i.Obj); c != nil {
					rewritten = append(rewritten, &LoadInst{
						Dest: i.Dest,
						Ptr:  c.allocas[i.FieldName],
					})
					continue
				}
				rewritten = append(rewritten, inst)
			default:
				rewritten = append(rewritten, inst)
			}
		}
		blk.Instructions = rewritten
	}
	return sroaSlots
}
