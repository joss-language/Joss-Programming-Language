package ir

import "slices"

// A try/catch splits the enclosing block. Neither arm dominates the
// continuation, and definitions after the split are invisible to both arms.
type verificationNode struct {
	protected   bool
	catchEntry  bool
	bufferCalls []*CallInst
	block       *BasicBlock
	succ, pred  []*verificationNode
	uses        []verificationUse
	idom        *verificationNode
	order       int
	terminates  bool
}

type verificationUse struct {
	value *TempValue
	index int
}

type verificationDef struct {
	node  *verificationNode
	index int
	value *TempValue
}

type verificationGraph struct {
	v          *IRVerifier
	prog       *Program
	fn         *Function
	active     map[*BasicBlock]*verificationNode
	labels     map[string]bool
	defs       []verificationDef
	sparse     map[int]verificationDef
	defCount   int
	hasRelease bool
	localLoads map[int]Value
}

func newVerificationGraph(v *IRVerifier, prog *Program, fn *Function) *verificationGraph {
	// Lowering assigns dense temporary IDs. Bound the allocation by the
	// actual input, since hand-built IR may use arbitrary (even huge) IDs.
	count := 0
	for _, b := range fn.Blocks {
		if b != nil {
			count += len(b.Instructions)
		}
	}
	return &verificationGraph{
		v: v, prog: prog, fn: fn,
		active: make(map[*BasicBlock]*verificationNode, len(fn.Blocks)),
		labels: make(map[string]bool, len(fn.Blocks)),
		defs:   make([]verificationDef, min(max(fn.NextTempID, 0), count*2)),
	}
}

func (g *verificationGraph) definition(id int) (verificationDef, bool) {
	if uint(id) < uint(len(g.defs)) {
		d := g.defs[id]
		return d, d.node != nil
	}
	d, ok := g.sparse[id]
	return d, ok
}

func (n *verificationNode) edge(to *verificationNode) {
	if to == nil {
		return
	}
	n.succ = append(n.succ, to)
	to.pred = append(to.pred, n)
}

func (g *verificationGraph) define(n *verificationNode, idx int, t *TempValue) {
	if t == nil {
		return
	}
	if _, found := g.definition(t.ID); found || t.ID < 0 || !validIRType(t.Type()) {
		g.v.addError("definición SSA duplicada o inválida de %s en @%s", t, g.fn.Name)
		return
	}
	d := verificationDef{n, idx, t}
	if t.ID < len(g.defs) {
		g.defs[t.ID] = d
	} else {
		if g.sparse == nil {
			g.sparse = make(map[int]verificationDef)
		}
		g.sparse[t.ID] = d
	}
	g.defCount++
}

func (g *verificationGraph) use(n *verificationNode, idx int, val Value) {
	if nilIR(val) || !validIRType(val.Type()) {
		g.v.addError("operando inválido en %s de @%s", n.block.Label, g.fn.Name)
		return
	}
	switch x := val.(type) {
	case *TempValue:
		n.uses = append(n.uses, verificationUse{x, idx})
	case *ParamValue:
		if x.Index < 0 || x.Index >= len(g.fn.Params) || !x.Type().Equal(g.fn.Params[x.Index].Type()) {
			g.v.addError("parámetro sin declarar o incompatible en @%s", g.fn.Name)
		}
	}
}

// Only current and enclosing regions are legal branch targets. Register
// all heads first to allow forward edges without allowing entry into handlers.
func (g *verificationGraph) region(blocks []*BasicBlock, continuation *verificationNode, exception *TempValue, protected bool) *verificationNode {
	if len(blocks) == 0 {
		g.v.addError("región vacía en @%s", g.fn.Name)
		return nil
	}
	heads := make([]verificationNode, len(blocks))
	for i, b := range blocks {
		if b == nil || b.Label == "" || g.labels[b.Label] {
			g.v.addError("bloque nil o con etiqueta inválida o duplicada en @%s", g.fn.Name)
			return nil
		}
		g.labels[b.Label] = true
		heads[i] = verificationNode{block: b, protected: protected}
		g.active[b] = &heads[i]
	}
	entry := g.active[blocks[0]]
	g.define(entry, -1, exception)
	for k, b := range blocks {
		n := g.active[b]
		for idx, inst := range b.Instructions {
			g.v.verifyInstruction(g.prog, g.fn, b, inst)
			if nilIR(inst) {
				continue
			}
			for _, op := range inst.Operands() {
				g.use(n, idx, op)
			}
			g.define(n, idx, inst.Result())
			if call, ok := inst.(*CallInst); ok && len(call.Args) > 0 {
				switch call.Callee {
				case "JossBuffer_free", "JossBuffer_Init", "JossBuffer_get", "JossBuffer_set", "JossBuffer_appendByte", "JossBuffer_appendString", "JossBuffer_appendInt", "JossBuffer_append":
					n.bufferCalls = append(n.bufferCalls, call)
					if call.Callee == "JossBuffer_free" {
						g.hasRelease = true
					}
				}
			}
			if tc, ok := inst.(*TryCatchInst); ok {
				var ex *TempValue
				if temp, ok := tc.CatchVarPtr.(*TempValue); ok && temp != nil && temp.Type().Kind == TypeKindString {
					// Some frontends bind the exception directly instead of allocating a slot.
					ex = temp
				} else if tc.CatchVarPtr != nil {
					g.use(n, idx, tc.CatchVarPtr)
				}
				next := &verificationNode{block: b, protected: protected}
				n.edge(g.region(tc.TryBlocks, next, nil, protected || len(tc.CatchBlocks) > 0))
				handler := g.region(tc.CatchBlocks, next, ex, protected)
				if handler != nil {
					handler.catchEntry = true
				}
				n.edge(handler)
				n = next
			}
		}
		if continuation != nil && k == len(blocks)-1 && b.Terminator == nil {
			n.edge(continuation)
			continue
		}
		g.v.verifyTerminator(g.fn, b)
		n.terminates = true
		if nilIR(b.Terminator) {
			continue
		}
		for _, op := range b.Terminator.Operands() {
			g.use(n, len(b.Instructions), op)
		}
		for _, succ := range b.Successors() {
			if g.active[succ] == nil {
				g.v.addError("sucesor nil o fuera de región en %s de @%s", b.Label, g.fn.Name)
				continue
			}
			n.edge(g.active[succ])
		}
	}
	if continuation != nil {
		for _, b := range blocks {
			delete(g.active, b)
		}
	}
	return entry
}

// Compute immediate dominators in reverse postorder. Memory is linear in
// the CFG instead of keeping a full set of dominators per block.
func (g *verificationGraph) verifyDominance() {
	root := g.active[g.fn.EntryBlock]
	nodes := make([]*verificationNode, 0, len(g.fn.Blocks))
	var visit func(*verificationNode)
	visit = func(n *verificationNode) {
		if n.order != 0 {
			return
		}
		n.order = -1
		for _, s := range n.succ {
			visit(s)
		}
		nodes = append(nodes, n)
	}
	visit(root)
	slices.Reverse(nodes)
	for idx, n := range nodes {
		n.order = idx + 1
	}
	root.idom = root
	for changed := true; changed; {
		changed = false
		for _, n := range nodes[1:] {
			var dom *verificationNode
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
	for _, n := range nodes {
		if ret, ok := n.block.Terminator.(*ReturnTerminator); n.terminates && ok && ret.Val != nil && !compatibleResult(g.fn.ReturnType, ret.Val) {
			g.v.addError("función @%s tiene retorno inválido en %s (%s frente a %s)", g.fn.Name, n.block.Label, g.fn.ReturnType.Kind, ret.Val.Type().Kind)
		}
		for _, use := range n.uses {
			def, ok := g.definition(use.value.ID)
			if !ok || !def.value.Type().Equal(use.value.Type()) {
				g.v.addError("temporal %s sin definición compatible en %s de @%s", use.value, n.block.Label, g.fn.Name)
				continue
			}
			if use.value.Type().Kind == TypeKindPtr && use.value.Type().Elem.Kind == TypeKindStruct {
				g.verifyFieldOrigin(nodes, n, use)
			}
			g.verifyAccessOrigin(nodes, n, use)
			if !def.precedes(n, use.index) {
				g.v.addError("la definición de %s no domina su uso en %s de @%s", use.value, n.block.Label, g.fn.Name)
			}
		}
	}
	g.verifyLocalSlotInit(nodes)
	if g.hasRelease {
		g.verifyBufferLifetime(nodes)
	}
}

func (d verificationDef) precedes(n *verificationNode, index int) bool {
	if d.node == n {
		return d.index < index
	}
	for n.order > d.node.order && n.idom != n {
		n = n.idom
	}
	return n == d.node
}
