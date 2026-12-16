package ir

import (
	"maps"
	"slices"
)

// BoundsProofKey identifies a proved 0 <= index < len(container) relation at a
// basic block entry or instruction site.
type BoundsProofKey struct {
	Container Value
	Index     Value
}

type boundsFact struct {
	HasLower bool
	HasUpper bool
}

// BoundsProofTable records bounds predicates proved along dominating CFG
// edges and invalidated whenever container contents or capacity can mutate.
type BoundsProofTable struct {
	queries     map[int]Value
	lengths     map[*BasicBlock]map[int]Value
	defCounts   map[int]int
	blockProofs map[*BasicBlock]map[BoundsProofKey]boundsFact
}

// HasProof returns true if both lower (0 <= index) and upper (index < len)
// bounds are guaranteed for (container, index) on entry to block without an
// intervening container mutation.
func (t *BoundsProofTable) HasProof(block *BasicBlock, container, index Value) bool {
	if t == nil || block == nil || nilIR(container) || nilIR(index) {
		return false
	}
	facts := t.blockProofs[block]
	if facts == nil {
		return false
	}
	fact, ok := facts[BoundsProofKey{Container: container, Index: index}]
	return ok && fact.HasLower && fact.HasUpper
}

// VerifyBoundsDominance validates whether (container, index) has a dominating,
// uninvalidated bounds check proof before target in fn.
func (v *IRVerifier) VerifyBoundsDominance(fn *Function, target *BasicBlock, container, index Value) bool {
	if fn == nil || target == nil {
		return false
	}
	return ComputeBoundsProofs(fn).HasProof(target, container, index)
}

type boundsBlock struct {
	block   *BasicBlock
	pred    []*boundsBlock
	succ    []*boundsBlock
	visited bool
}

// ComputeBoundsProofs computes conservative bounds predicates across fn's CFG,
// enforcing dominating check placement and invalidating affected containers on
// mutating instructions or calls.
func ComputeBoundsProofs(fn *Function) *BoundsProofTable {
	table := &BoundsProofTable{
		blockProofs: make(map[*BasicBlock]map[BoundsProofKey]boundsFact),
	}
	if fn == nil || fn.EntryBlock == nil || len(fn.Blocks) == 0 {
		return table
	}

	defCmp := make(map[int]*CompareInst)
	table.queries = make(map[int]Value)
	measure := make(map[Value]string)
	table.defCounts = make(map[int]int)
	countTempDefsInBlocks(fn.Blocks, table.defCounts)
	for _, blk := range fn.Blocks {
		if blk == nil {
			continue
		}
		for _, inst := range blk.Instructions {
			if i, ok := inst.(*CompareInst); ok && i.Dest != nil && singleDefTemp(i.Dest, table.defCounts) &&
				singleDefTemp(i.Left, table.defCounts) && singleDefTemp(i.Right, table.defCounts) {
				defCmp[i.Dest.ID] = i
			}
			if name, container, ok := table.lengthQuery(inst); ok {
				// A byte length, a character count and a binary header lookup
				// need not agree, even for the very same SSA value.
				if prev, seen := measure[container]; seen && prev != name {
					measure[container] = ""
				} else {
					measure[container] = name
				}
				table.queries[inst.Result().ID] = container
			}
		}
	}
	for id, container := range table.queries {
		if measure[container] == "" {
			delete(table.queries, id)
		}
	}
	if len(table.queries) == 0 {
		return table
	}

	nodesByBlock := make(map[*BasicBlock]*boundsBlock, len(fn.Blocks))
	for _, blk := range fn.Blocks {
		if blk != nil {
			nodesByBlock[blk] = &boundsBlock{block: blk}
		}
	}
	for _, blk := range fn.Blocks {
		if blk == nil {
			continue
		}
		n := nodesByBlock[blk]
		for _, s := range blk.Successors() {
			if sn := nodesByBlock[s]; sn != nil {
				n.succ = append(n.succ, sn)
				sn.pred = append(sn.pred, n)
			}
		}
	}

	root := nodesByBlock[fn.EntryBlock]
	if root == nil {
		return table
	}
	var rpo []*boundsBlock
	var visit func(*boundsBlock)
	visit = func(n *boundsBlock) {
		if n.visited {
			return
		}
		n.visited = true
		for _, s := range n.succ {
			visit(s)
		}
		rpo = append(rpo, n)
	}
	visit(root)
	slices.Reverse(rpo)
	// A length result is usable only if every incoming path preserves it.
	table.lengths = make(map[*BasicBlock]map[int]Value)
	outLengths := make(map[*BasicBlock]map[int]Value)
	inFacts := make(map[*BasicBlock]map[BoundsProofKey]boundsFact, len(rpo))
	outFacts := make(map[*BasicBlock]map[BoundsProofKey]boundsFact, len(rpo))
	for _, n := range rpo {
		inFacts[n.block] = make(map[BoundsProofKey]boundsFact)
		outFacts[n.block] = make(map[BoundsProofKey]boundsFact)
	}

	for changed := true; changed; {
		changed = false
		for _, n := range rpo {
			blk := n.block
			var merged map[BoundsProofKey]boundsFact
			lengths := make(map[int]Value)
			if n == root || len(n.pred) == 0 {
				merged = make(map[BoundsProofKey]boundsFact)
			} else {
				for idx, pred := range n.pred {
					pFacts := edgeOutFacts(pred.block, blk, outFacts[pred.block], defCmp, table.queries, outLengths[pred.block])
					if idx == 0 {
						merged = pFacts
						maps.Copy(lengths, outLengths[pred.block])
						continue
					}
					for id := range lengths {
						if outLengths[pred.block][id] == nil {
							delete(lengths, id)
						}
					}
					for key, mf := range merged {
						pf, ok := pFacts[key]
						if !ok {
							delete(merged, key)
							continue
						}
						combined := boundsFact{
							HasLower: mf.HasLower && pf.HasLower,
							HasUpper: mf.HasUpper && pf.HasUpper,
						}
						if !combined.HasLower && !combined.HasUpper {
							delete(merged, key)
						} else {
							merged[key] = combined
						}
					}
				}
			}
			table.lengths[blk] = lengths
			live := maps.Clone(lengths)
			out := maps.Clone(merged)
			for _, inst := range blk.Instructions {
				if invalidatesBounds(inst) {
					clear(out)
					clear(live)
				} else {
					table.recordLength(inst, live)
				}
			}
			if !maps.Equal(outLengths[blk], live) {
				outLengths[blk] = live
				changed = true
			}
			if !maps.Equal(inFacts[blk], merged) {
				inFacts[blk] = merged
				changed = true
			}
			if !maps.Equal(outFacts[blk], out) {
				outFacts[blk] = out
				changed = true
			}
		}
	}

	table.blockProofs = inFacts
	return table
}

func edgeOutFacts(
	from, to *BasicBlock,
	base map[BoundsProofKey]boundsFact,
	defCmp map[int]*CompareInst,
	lenCallContainer, live map[int]Value,
) map[BoundsProofKey]boundsFact {
	res := make(map[BoundsProofKey]boundsFact)
	maps.Copy(res, base)
	br, ok := from.Terminator.(*BranchTerminator)
	if !ok || br.TrueBlock == br.FalseBlock || (to != br.TrueBlock && to != br.FalseBlock) {
		return res
	}
	condTemp, ok := br.Cond.(*TempValue)
	if !ok {
		return res
	}
	cmp := defCmp[condTemp.ID]
	if cmp == nil {
		return res
	}
	takenTrue := to == br.TrueBlock

	// Lower bound check against constant zero.
	if idx, kind, ok := matchZeroComparison(cmp, takenTrue); ok && kind == lowerNonNeg {
		// Lower proof applies across any container once upper bound is established,
		// or strengthens an existing upper-only entry; store wildcard-free updates
		// for known containers and any length-matched container.
		for k, f := range res {
			if k.Index == idx {
				f.HasLower = true
				res[k] = f
			}
		}
		for _, c := range lenCallContainer {
			key := BoundsProofKey{Container: c, Index: idx}
			f := res[key]
			f.HasLower = true
			res[key] = f
		}
	}

	// Upper bound check against container length value.
	if container, idx, ok := matchUpperBoundComparison(cmp, takenTrue, live); ok {
		key := BoundsProofKey{Container: container, Index: idx}
		f := res[key]
		f.HasUpper = true
		res[key] = f
	}
	return res
}

type boundCmpKind int

const (
	lowerNone boundCmpKind = iota
	lowerNonNeg
)

func matchZeroComparison(cmp *CompareInst, truth bool) (Value, boundCmpKind, bool) {
	if isZeroConst(cmp.Right) {
		switch effectiveOp(cmp.Op, truth) {
		case OpCmpGe:
			return cmp.Left, lowerNonNeg, true
		}
	}
	if isZeroConst(cmp.Left) {
		switch effectiveOp(cmp.Op, truth) {
		case OpCmpLe:
			return cmp.Right, lowerNonNeg, true
		}
	}
	return nil, lowerNone, false
}

func matchUpperBoundComparison(cmp *CompareInst, truth bool, lenCallContainer map[int]Value) (Value, Value, bool) {
	op := effectiveOp(cmp.Op, truth)
	if rt, ok := cmp.Right.(*TempValue); ok {
		if c := lenCallContainer[rt.ID]; c != nil && op == OpCmpLt {
			return c, cmp.Left, true
		}
	}
	if lt, ok := cmp.Left.(*TempValue); ok {
		if c := lenCallContainer[lt.ID]; c != nil && op == OpCmpGt {
			return c, cmp.Right, true
		}
	}
	return nil, nil, false
}

func effectiveOp(op Opcode, truth bool) Opcode {
	if truth {
		return op
	}
	switch op {
	case OpCmpLt:
		return OpCmpGe
	case OpCmpLe:
		return OpCmpGt
	case OpCmpGt:
		return OpCmpLe
	case OpCmpGe:
		return OpCmpLt
	case OpCmpEq:
		return OpCmpNe
	case OpCmpNe:
		return OpCmpEq
	default:
		return op
	}
}

func isZeroConst(v Value) bool {
	c, ok := v.(*ConstInt)
	if !ok {
		return false
	}
	return c.Val == 0 && (c.Type().IsInteger() || c.Type().Kind == TypeKindMixed || c.Type().Kind == TypeKindUnknown)
}

func isLengthQueryName(name string) bool {
	switch name {
	case "JossByteView_len", "JossIntView_len", "JossBuffer_len",
		"__joss_arr_len", "__joss_managed_string_length", "__joss_managed_string_binary_length",
		"count", "strlen":
		return true
	default:
		return false
	}
}

func isPureBoundsReadCall(name string) bool {
	if isLengthQueryName(name) {
		return true
	}
	switch name {
	case "JossByteView_get", "JossIntView_get", "JossBuffer_get", "__joss_arr_get_i64", "__joss_managed_array_read_int", "__joss_managed_string_byte":
		return true
	default:
		return false
	}
}

func (t *BoundsProofTable) recordLength(inst Instruction, lengths map[int]Value) {
	if d := inst.Result(); d != nil {
		if c, ok := t.queries[d.ID]; ok {
			lengths[d.ID] = c
		}
	}
}

func (t *BoundsProofTable) lengthQuery(inst Instruction) (string, Value, bool) {
	var name string
	var args []Value
	switch i := inst.(type) {
	case *CallInst:
		name, args = i.Callee, i.Args
	case *CallBuiltinInst:
		name, args = i.BuiltinID, i.Args
	case *CallRuntimeInst:
		name, args = i.Func, i.Args
	default:
		return "", nil, false
	}
	if d := inst.Result(); d != nil && len(args) == 1 && isLengthQueryName(name) &&
		!nilIR(args[0]) && singleDefTemp(d, t.defCounts) && singleDefTemp(args[0], t.defCounts) {
		return name, args[0], true
	}
	return "", nil, false
}

// Distinct SSA values can refer to the same storage. Until disjointness
// is proved, a write through any alias invalidates all length observations.
func invalidatesBounds(inst Instruction) bool {
	switch i := inst.(type) {
	case *CallInst:
		return !isPureBoundsReadCall(i.Callee)
	case *CallBuiltinInst:
		return i.BuiltinID != "count" && i.BuiltinID != "strlen" && i.BuiltinID != "byte_at"
	case *CallRuntimeInst:
		return !isPureBoundsReadCall(i.Func)
	case *ArraySetInst, *MapSetInst, *MapDeleteInst, *StoreInst, *StoreFieldInst, *GlobalStoreInst,
		*CallIndirectInst, *ExternCallInst, *TryCatchInst, *CallPrimitiveMethodInst, *CallHostServiceInst:
		return true
	}
	return false
}
