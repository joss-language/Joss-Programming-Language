package ir

import (
	"maps"

	"github.com/jossecurity/joss/pkg/parser"
)

type deferSite struct {
	body   parser.Statement
	locals map[string]Value
}

type deferState struct {
	stack   Value
	sites   []deferSite
	owners  map[Value]bool
	lexical bool
}

func (l *Lowerer) lowerDefer(body parser.Statement) {
	if body == nil {
		return
	}
	fn := l.currentFn
	stackType := ArrayType(TypeI64)
	if l.deferred.stack == nil {
		slot := fn.NewTemp(PtrType(stackType), "defer_stack_ptr")
		fn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: stackType})
		fn.EntryBlock.AddInstruction(&StoreInst{Val: NewConstNull(stackType), Ptr: slot})
		l.deferred.stack = slot
	}
	slot := l.deferred.stack
	index := NewConstInt(int64(len(l.deferred.sites)), TypeI64)
	l.deferred.sites = append(l.deferred.sites, deferSite{body: body, locals: maps.Clone(l.varLocals)})

	stack := fn.NewTemp(stackType, "defer_stack")
	allocated := fn.NewTemp(TypeBool, "defer_allocated")
	create := fn.NewBlock("defer_create")
	push := fn.NewBlock("defer_push")
	l.currBlock.AddInstruction(&LoadInst{Dest: stack, Ptr: slot})
	l.currBlock.AddInstruction(&CompareInst{Op: OpCmpNe, Dest: allocated, Left: stack, Right: NewConstNull(stackType)})
	l.currBlock.SetTerminator(&BranchTerminator{Cond: allocated, TrueBlock: push, FalseBlock: create})
	created := fn.NewTemp(stackType, "defer_created")
	create.AddInstruction(&NewArrayInst{Dest: created, ElemType: TypeI64})
	create.AddInstruction(&StoreInst{Val: created, Ptr: slot})
	create.SetTerminator(&JumpTerminator{Target: push})
	current := fn.NewTemp(stackType, "defer_current")
	push.AddInstruction(&LoadInst{Dest: current, Ptr: slot})
	push.AddInstruction(&CallBuiltinInst{BuiltinID: "array_push", Args: []Value{current, index}})
	l.currBlock = push
}

// Normal returns preserve the evaluated result and share the same LIFO cleanup.
// Only executed defer statements push a site, including repeated loop iterations.
func (l *Lowerer) finishDefers() error {
	if len(l.deferred.sites) == 0 {
		return nil
	}
	fn := l.currentFn
	originalBlocks := append([]*BasicBlock(nil), fn.Blocks...)
	entry := fn.NewBlock("defer_exit")
	count := fn.NewBlock("defer_count")
	check := fn.NewBlock("defer_check")
	next := fn.NewBlock("defer_next")
	done := fn.NewBlock("defer_done")
	var result Value
	if fn.ReturnType.Kind != TypeKindVoid {
		slot := fn.NewTemp(PtrType(fn.ReturnType), "defer_result_ptr")
		fn.EntryBlock.AddInstruction(&AllocaInst{Dest: slot, AllocType: fn.ReturnType})
		result = slot
	}
	reachable := make(map[*BasicBlock]bool)
	var visit func(*BasicBlock)
	visit = func(block *BasicBlock) {
		if block == nil || reachable[block] {
			return
		}
		reachable[block] = true
		for _, inst := range block.Instructions {
			if tc, ok := inst.(*TryCatchInst); ok {
				if len(tc.TryBlocks) > 0 {
					visit(tc.TryBlocks[0])
				}
				if len(tc.CatchBlocks) > 0 {
					visit(tc.CatchBlocks[0])
				}
			}
		}
		for _, successor := range block.Successors() {
			visit(successor)
		}
	}
	visit(fn.EntryBlock)

	// A deferred body can refer to a local declared on a conditional path.
	// Its slot has function lifetime. Its value is read only for a pushed site.
	var hoisted []Instruction
	var rewriteReturns func([]*BasicBlock)
	rewriteReturns = func(blocks []*BasicBlock) {
		for _, block := range blocks {
			instructions := block.Instructions[:0]
			for _, inst := range block.Instructions {
				switch i := inst.(type) {
				case *AllocaInst:
					if block != fn.EntryBlock {
						hoisted = append(hoisted, inst)
						continue
					}
				case *TryCatchInst:
					rewriteReturns(i.TryBlocks)
					rewriteReturns(i.CatchBlocks)
				}
				instructions = append(instructions, inst)
			}
			block.Instructions = instructions
			if ret, ok := block.Terminator.(*ReturnTerminator); ok && reachable[block] {
				if result != nil {
					block.AddInstruction(&StoreInst{Val: ret.Val, Ptr: result})
				}
				block.SetTerminator(&JumpTerminator{Target: entry})
			}
		}
	}
	rewriteReturns(originalBlocks)
	fn.EntryBlock.Instructions = append(hoisted, fn.EntryBlock.Instructions...)

	stackType := ArrayType(TypeI64)
	stack := fn.NewTemp(stackType, "defer_items")
	allocated := fn.NewTemp(TypeBool, "defer_has_items")
	indexPtr := fn.NewTemp(PtrType(TypeI64), "defer_index_ptr")
	entry.AddInstruction(&AllocaInst{Dest: indexPtr, AllocType: TypeI64})
	entry.AddInstruction(&LoadInst{Dest: stack, Ptr: l.deferred.stack})
	entry.AddInstruction(&CompareInst{Op: OpCmpNe, Dest: allocated, Left: stack, Right: NewConstNull(stackType)})
	entry.SetTerminator(&BranchTerminator{Cond: allocated, TrueBlock: count, FalseBlock: done})
	n := fn.NewTemp(TypeI64, "defer_count")
	count.AddInstruction(&CallBuiltinInst{Dest: n, BuiltinID: "count", Args: []Value{stack}})
	count.AddInstruction(&StoreInst{Val: n, Ptr: indexPtr})
	count.SetTerminator(&JumpTerminator{Target: check})
	i := fn.NewTemp(TypeI64, "defer_index")
	hasNext := fn.NewTemp(TypeBool, "defer_pending")
	check.AddInstruction(&LoadInst{Dest: i, Ptr: indexPtr})
	check.AddInstruction(&CompareInst{Op: OpCmpGt, Dest: hasNext, Left: i, Right: NewConstInt(0, TypeI64)})
	check.SetTerminator(&BranchTerminator{Cond: hasNext, TrueBlock: next, FalseBlock: done})
	previous := fn.NewTemp(TypeI64, "defer_previous")
	siteID := fn.NewTemp(TypeI64, "defer_site")
	next.AddInstruction(&BinaryInst{Op: OpSub, Dest: previous, Left: i, Right: NewConstInt(1, TypeI64)})
	next.AddInstruction(&StoreInst{Val: previous, Ptr: indexPtr})
	next.AddInstruction(&ArrayGetInst{Dest: siteID, Array: stack, Index: previous})

	locals, current := l.varLocals, l.currBlock
	defer func() { l.varLocals, l.currBlock = locals, current }()
	dispatch := next
	for index, site := range l.deferred.sites {
		body := fn.NewBlock("defer_body")
		following := fn.NewBlock("defer_dispatch")
		matches := fn.NewTemp(TypeBool, "defer_site_matches")
		dispatch.AddInstruction(&CompareInst{Op: OpCmpEq, Dest: matches, Left: siteID, Right: NewConstInt(int64(index), TypeI64)})
		dispatch.SetTerminator(&BranchTerminator{Cond: matches, TrueBlock: body, FalseBlock: following})
		l.varLocals, l.currBlock = site.locals, body
		if err := l.lowerStatement(site.body); err != nil {
			return err
		}
		if l.currBlock.Terminator == nil {
			l.currBlock.SetTerminator(&JumpTerminator{Target: check})
		}
		dispatch = following
	}
	dispatch.SetTerminator(&JumpTerminator{Target: check})
	var returnValue Value
	if result != nil {
		value := fn.NewTemp(fn.ReturnType, "defer_result")
		done.AddInstruction(&LoadInst{Dest: value, Ptr: result})
		returnValue = value
	}
	done.SetTerminator(&ReturnTerminator{Val: returnValue})
	return nil
}
