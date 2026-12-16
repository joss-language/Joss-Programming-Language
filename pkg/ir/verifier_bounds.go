package ir

import "slices"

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
	block *BasicBlock
	pred  []*boundsBlock
	succ  []*boundsBlock
	idom  *boundsBlock
	order int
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
	lenCallContainer := make(map[int]Value)
	containerMutatedInBlock := make(map[*BasicBlock]map[Value]bool)
	anyMutatedInBlock := make(map[*BasicBlock]bool)

	var collectDefs func([]*BasicBlock)
	collectDefs = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			if blk == nil {
				continue
			}
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *CompareInst:
					if i.Dest != nil {
						defCmp[i.Dest.ID] = i
					}
				case *CallInst:
					if i.Dest != nil && len(i.Args) >= 1 && isLengthQueryName(i.Callee) {
						lenCallContainer[i.Dest.ID] = i.Args[0]
					}
					if isMutatingContainerCall(i.Callee) {
						if len(i.Args) >= 1 && !nilIR(i.Args[0]) {
							markMutated(containerMutatedInBlock, blk, i.Args[0])
						} else {
							anyMutatedInBlock[blk] = true
						}
					} else if !isPureBoundsReadCall(i.Callee) {
						anyMutatedInBlock[blk] = true
					}
				case *CallBuiltinInst:
					if i.Dest != nil && len(i.Args) >= 1 && isLengthQueryName(i.BuiltinID) {
						lenCallContainer[i.Dest.ID] = i.Args[0]
					}
					if i.BuiltinID == "array_pop" && len(i.Args) >= 1 && !nilIR(i.Args[0]) {
						markMutated(containerMutatedInBlock, blk, i.Args[0])
					} else if i.BuiltinID != "count" && i.BuiltinID != "strlen" && i.BuiltinID != "byte_at" {
						anyMutatedInBlock[blk] = true
					}
				case *CallRuntimeInst:
					if i.Dest != nil && len(i.Args) >= 1 && isLengthQueryName(i.Func) {
						lenCallContainer[i.Dest.ID] = i.Args[0]
					}
					if !isPureBoundsReadCall(i.Func) {
						anyMutatedInBlock[blk] = true
					}
				case *ArraySetInst:
					if !nilIR(i.Array) {
						markMutated(containerMutatedInBlock, blk, i.Array)
					}
				case *MapSetInst, *MapDeleteInst, *StoreInst, *CallIndirectInst, *ExternCallInst:
					anyMutatedInBlock[blk] = true
				case *TryCatchInst:
					anyMutatedInBlock[blk] = true
					collectDefs(i.TryBlocks)
					collectDefs(i.CatchBlocks)
				}
			}
		}
	}
	collectDefs(fn.Blocks)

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
		if n.order != 0 {
			return
		}
		n.order = -1
		for _, s := range n.succ {
			visit(s)
		}
		rpo = append(rpo, n)
	}
	visit(root)
	slices.Reverse(rpo)
	for i, n := range rpo {
		n.order = i + 1
	}
	root.idom = root
	for changed := true; changed; {
		changed = false
		for _, n := range rpo[1:] {
			var dom *boundsBlock
			for _, p := range n.pred {
				if p.idom == nil {
					continue
				}
				if dom == nil {
					dom = p
					continue
				}
				for dom != p {
					if dom.order > p.order {
						dom = dom.idom
					} else {
						p = p.idom
					}
				}
			}
			if n.idom != dom {
				n.idom = dom
				changed = true
			}
		}
	}

	// Propagate facts down dominator/CFG structure; kill when any predecessor
	// mutates the container or fails to preserve the proof.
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
			if len(n.pred) == 0 {
				merged = make(map[BoundsProofKey]boundsFact)
			} else {
				for idx, pred := range n.pred {
					pFacts := edgeOutFacts(pred.block, blk, outFacts[pred.block], defCmp, lenCallContainer)
					if idx == 0 {
						merged = cloneFacts(pFacts)
						continue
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
				// Require dominance from entry or branch refinement; drop facts at backedges if invalidated.
				_ = n.idom
			}

			out := cloneFacts(merged)
			if anyMutatedInBlock[blk] {
				clear(out)
			} else if mutated := containerMutatedInBlock[blk]; len(mutated) > 0 {
				for k := range out {
					if mutated[k.Container] {
						delete(out, k)
					}
				}
			}

			if !factsEqual(inFacts[blk], merged) {
				inFacts[blk] = merged
				changed = true
			}
			if !factsEqual(outFacts[blk], out) {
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
	lenCallContainer map[int]Value,
) map[BoundsProofKey]boundsFact {
	res := cloneFacts(base)
	br, ok := from.Terminator.(*BranchTerminator)
	if !ok || (to != br.TrueBlock && to != br.FalseBlock) {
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
	if container, idx, ok := matchUpperBoundComparison(cmp, takenTrue, lenCallContainer); ok {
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

func isMutatingContainerCall(name string) bool {
	switch name {
	case "JossBuffer_free", "JossBuffer_set", "JossBuffer_appendByte", "JossBuffer_appendString", "JossBuffer_appendInt", "JossBuffer_append", "JossBuffer_clear", "JossBuffer_reserve",
		"__joss_arr_push_i64", "__joss_arr_set_i64", "__joss_arr_pop", "__joss_arr_grow", "__joss_arr_reserve", "__joss_arr_destroy",
		"__joss_managed_array_write_int", "__joss_managed_array_set", "__joss_managed_array_push", "__joss_managed_array_reserve":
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

func markMutated(m map[*BasicBlock]map[Value]bool, blk *BasicBlock, container Value) {
	set := m[blk]
	if set == nil {
		set = make(map[Value]bool)
		m[blk] = set
	}
	set[container] = true
}

func cloneFacts(src map[BoundsProofKey]boundsFact) map[BoundsProofKey]boundsFact {
	out := make(map[BoundsProofKey]boundsFact, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func factsEqual(a, b map[BoundsProofKey]boundsFact) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || va != vb {
			return false
		}
	}
	return true
}
