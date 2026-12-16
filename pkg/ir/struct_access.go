package ir

import "maps"

// Only layout-backed structs have this representation on both targets.
// A dynamic object or a map must continue through its own lookup policy.
func structReceiver(p *Program, inst Instruction) Value {
	var obj Value
	switch field := inst.(type) {
	case *LoadFieldInst:
		obj = field.Obj
	case *StoreFieldInst:
		obj = field.Obj
	default:
		return nil
	}
	if obj.Type().Elem == nil {
		return nil
	}
	layout := p.ClassLayouts[obj.Type().Elem.Name]
	if layout == nil || !layout.IsStruct {
		return nil
	}
	return obj
}

// GuardStructAccesses runs on verified IR after optimization and linking.
// Share immutable operands but keep all new control-flow edges local to the
// compilation. A load from a slot, parameter or call can carry a null address.
func GuardStructAccesses(p *Program) (*Program, error) {
	var out *Program
	for name, fn := range p.Functions {
		guarded := *fn
		allocated := map[int]bool{}
		var checks []Instruction
		var scan func([]*BasicBlock)
		scan = func(blocks []*BasicBlock) {
			for _, b := range blocks {
				guarded.NextBlockID = max(guarded.NextBlockID, b.ID+1)
				for _, inst := range b.Instructions {
					if dest := inst.Result(); dest != nil {
						guarded.NextTempID = max(guarded.NextTempID, dest.ID+1)
					}
					switch i := inst.(type) {
					case *NewObjectInst:
						allocated[i.Dest.ID] = true
					case *TryCatchInst:
						if ex, ok := i.CatchVarPtr.(*TempValue); ok {
							guarded.NextTempID = max(guarded.NextTempID, ex.ID+1)
						}
						scan(i.TryBlocks)
						scan(i.CatchBlocks)
					case *LoadFieldInst, *StoreFieldInst:
						if structReceiver(p, inst) != nil {
							checks = append(checks, inst)
						}
					}
				}
			}
		}
		scan(fn.Blocks)
		required := make(map[Instruction]Value)
		for _, inst := range checks {
			obj := structReceiver(p, inst)
			if temp, ok := obj.(*TempValue); ok && allocated[temp.ID] {
				continue
			}
			required[inst] = obj
		}
		if len(required) == 0 {
			continue
		}
		if out == nil {
			copy := *p
			copy.Functions = maps.Clone(p.Functions)
			out = &copy
		}
		rewriteStructAccesses(p, &guarded, required)
		out.Functions[name] = &guarded
	}
	if out == nil {
		return p, nil
	}
	if err := NewVerifier().Verify(out); err != nil {
		return nil, err
	}
	return out, nil
}

// A nested try/catch can branch to an enclosing block, including a forward
// target. Allocate all heads before splitting the region at each access.
func rewriteStructAccesses(p *Program, fn *Function, required map[Instruction]Value) {
	heads := map[*BasicBlock]*BasicBlock{}
	var region func([]*BasicBlock) []*BasicBlock
	region = func(blocks []*BasicBlock) []*BasicBlock {
		for _, b := range blocks {
			heads[b] = NewBasicBlock(b.ID, b.Label)
		}
		saved := fn.Blocks
		fn.Blocks = nil
		for _, b := range blocks {
			l := Lowerer{currentFn: fn, currBlock: heads[b]}
			fn.Blocks = append(fn.Blocks, l.currBlock)
			for _, inst := range b.Instructions {
				if obj := required[inst]; obj != nil {
					l.guardAddressRange(obj, fn.SourceLine, p.ClassLayouts[obj.Type().Elem.Name].AllocSize)
				}
				if tc, ok := inst.(*TryCatchInst); ok {
					copy := *tc
					copy.TryBlocks = region(tc.TryBlocks)
					copy.CatchBlocks = region(tc.CatchBlocks)
					inst = &copy
				}
				l.currBlock.AddInstruction(inst)
			}
			switch t := b.Terminator.(type) {
			case *JumpTerminator:
				l.currBlock.SetTerminator(&JumpTerminator{Target: heads[t.Target]})
			case *BranchTerminator:
				l.currBlock.SetTerminator(&BranchTerminator{Cond: t.Cond, TrueBlock: heads[t.TrueBlock], FalseBlock: heads[t.FalseBlock]})
			default:
				l.currBlock.SetTerminator(t)
			}
		}
		result := fn.Blocks
		fn.Blocks = saved
		return result
	}
	fn.Blocks = region(fn.Blocks)
	fn.EntryBlock = heads[fn.EntryBlock]
}
