package ir

// StorageClass identifies the compiler's chosen storage tier for an IR value
// based on escape analysis and ownership/region provenance.
type StorageClass string

const (
	StorageRegister StorageClass = "register"
	StorageStack    StorageClass = "stack"
	StorageArena    StorageClass = "arena"
	StorageOwned    StorageClass = "owned"
	StorageGC       StorageClass = "gc"
)

// EscapeReport captures value escape status and automatic storage assignments
// for a single IR function.
type EscapeReport struct {
	FunctionName string
	Values       map[Value]StorageClass
	Escaped      map[int]bool
}

// ClassOf returns the assigned StorageClass for v (defaulting to StorageRegister
// for unmapped non-pointer scalars or StorageGC for unknown heap references).
func (r *EscapeReport) ClassOf(v Value) StorageClass {
	if r != nil && v != nil {
		if cls, ok := r.Values[v]; ok {
			return cls
		}
		if isRegisterScalar(v.Type()) {
			return StorageRegister
		}
	}
	return StorageGC
}

// AnalyzeStorage performs intraprocedural escape analysis with sound alias
// propagation across moves, casts, and local slots, then selects a storage
// tier for each SSA value.
func AnalyzeStorage(prog *Program, fn *Function) *EscapeReport {
	report := &EscapeReport{
		Values:  make(map[Value]StorageClass),
		Escaped: make(map[int]bool),
	}
	if fn == nil {
		return report
	}
	report.FunctionName = fn.Name

	localSlots := LocalOnlySlots(fn)
	defs := make(map[int]Instruction)
	reverseAliases := make(map[int][]int) // targetTempID -> sourceTempIDs flowing into target
	markEscaped := func(v Value) {
		if t, ok := v.(*TempValue); ok {
			report.Escaped[t.ID] = true
		}
	}
	addAlias := func(dst, src Value) {
		dt, dok := dst.(*TempValue)
		st, sok := src.(*TempValue)
		if dok && sok {
			reverseAliases[dt.ID] = append(reverseAliases[dt.ID], st.ID)
		}
	}

	var scan func([]*BasicBlock)
	scan = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			if blk == nil {
				continue
			}
			for _, inst := range blk.Instructions {
				if res := inst.Result(); res != nil {
					defs[res.ID] = inst
				}
				switch i := inst.(type) {
				case *MoveInst:
					addAlias(i.Dest, i.Src)
				case *CastInst:
					addAlias(i.Dest, i.Val)
				case *BoxValueInst:
					addAlias(i.Dest, i.Val)
				case *UnboxValueInst:
					addAlias(i.Dest, i.Val)
				case *LoadInst:
					if pt, ok := i.Ptr.(*TempValue); ok && localSlots[pt.ID] {
						addAlias(i.Dest, i.Ptr)
					} else {
						markEscaped(i.Ptr)
					}
				case *StoreInst:
					if pt, ok := i.Ptr.(*TempValue); ok && localSlots[pt.ID] {
						addAlias(i.Ptr, i.Val)
					} else {
						markEscaped(i.Val)
						markEscaped(i.Ptr)
					}
				case *StoreFieldInst:
					markEscaped(i.Val)
				case *GlobalStoreInst:
					markEscaped(i.Val)
				case *ThrowInst:
					markEscaped(i.Val)
				case *NewArrayInst:
					for _, elem := range i.Elements {
						markEscaped(elem)
					}
				case *ArraySetInst:
					markEscaped(i.Val)
				case *NewMapInst:
					for _, p := range i.Pairs {
						markEscaped(p[0])
						markEscaped(p[1])
					}
				case *MapSetInst:
					markEscaped(i.Key)
					markEscaped(i.Val)
				case *CallInst:
					if !isNonEscapingEscapeCall(i.Callee) && !isEmptyStorageCall(prog, i.Callee) {
						for _, arg := range i.Args {
							markEscaped(arg)
						}
					}
				case *CallBuiltinInst:
					if !isPureBoundsReadCall(i.BuiltinID) {
						for _, arg := range i.Args {
							markEscaped(arg)
						}
					}
				case *CallRuntimeInst:
					if !isNonEscapingEscapeCall(i.Func) {
						for _, arg := range i.Args {
							markEscaped(arg)
						}
					}
				case *CallIndirectInst:
					markEscaped(i.CalleeVal)
					for _, arg := range i.Args {
						markEscaped(arg)
					}
				case *CallHostServiceInst:
					markEscaped(i.Recv)
					for _, arg := range i.Args {
						markEscaped(arg)
					}
				case *CallPrimitiveMethodInst:
					if !isNonEscapingEscapeCall(i.MethodName) {
						markEscaped(i.Recv)
						for _, arg := range i.Args {
							markEscaped(arg)
						}
					}
				case *ExternCallInst:
					for _, arg := range i.Args {
						markEscaped(arg)
					}
				case *TryCatchInst:
					scan(i.TryBlocks)
					scan(i.CatchBlocks)
				}
			}
			if ret, ok := blk.Terminator.(*ReturnTerminator); ok && ret.Val != nil {
				markEscaped(ret.Val)
			}
		}
	}
	scan(fn.Blocks)

	// Propagate escape backward across aliases and local-only slot stores.
	var queue []int
	for id := range report.Escaped {
		queue = append(queue, id)
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, src := range reverseAliases[id] {
			if !report.Escaped[src] {
				report.Escaped[src] = true
				queue = append(queue, src)
			}
		}
	}

	classifyInst := func(dest *TempValue, inst Instruction) StorageClass {
		escaped := report.Escaped[dest.ID]
		switch i := inst.(type) {
		case *AllocaInst:
			if !escaped && localSlots[dest.ID] {
				return StorageStack
			}
			return StorageGC
		case *NewObjectInst:
			if isOwnedObjectClass(prog, i.ClassName) && !escaped {
				return StorageOwned
			}
			if !escaped {
				return StorageStack
			}
			return StorageGC
		case *CallInst:
			if isRegionAllocCall(i.Callee) && !escaped {
				return StorageArena
			}
			if isOwnedInitCall(i.Callee) && !escaped {
				return StorageOwned
			}
		case *NewArrayInst, *NewMapInst, *CallRuntimeInst:
			return StorageGC
		}
		if isRegisterScalar(dest.Type()) {
			return StorageRegister
		}
		if escaped {
			return StorageGC
		}
		if dest.Type().Kind == TypeKindPtr && dest.Type().Elem != nil && dest.Type().Elem.Kind == TypeKindStruct {
			return StorageStack
		}
		return StorageGC
	}

	for id, inst := range defs {
		res := inst.Result()
		if res != nil && res.ID == id {
			report.Values[res] = classifyInst(res, inst)
		}
	}
	for _, p := range fn.Params {
		if p != nil {
			if isRegisterScalar(p.Type()) {
				report.Values[p] = StorageRegister
			} else {
				report.Values[p] = StorageGC
			}
		}
	}
	return report
}

func isRegisterScalar(t Type) bool {
	if t.IsInteger() || t.IsFloat() {
		return true
	}
	return t.Kind == TypeKindBool || t.Kind == TypeKindDecimal
}

func isNonEscapingEscapeCall(name string) bool {
	if isPureBoundsReadCall(name) {
		return true
	}
	switch name {
	case "JossRegion_readWord", "JossRegion_writeWord", "JossRegion_bytesUsed", "JossRegion_isHandleValid",
		"JossRegion_free", "JossArena_free", "JossBuffer_free", "JossBuffer_len":
		return true
	}
	return false
}

// A user destructor may publish its receiver. Only a proven empty body
// guarantees that a user call neither retains nor returns its arguments.
func isEmptyStorageCall(prog *Program, name string) bool {
	if prog == nil {
		return false
	}
	fn := prog.Functions[name]
	if fn == nil || fn.EntryBlock == nil || len(fn.Blocks) != 1 ||
		fn.Blocks[0] != fn.EntryBlock || len(fn.EntryBlock.Instructions) != 0 {
		return false
	}
	ret, ok := fn.EntryBlock.Terminator.(*ReturnTerminator)
	return ok && ret != nil && ret.Val == nil && fn.ReturnType.Kind == TypeKindVoid
}

func isRegionAllocCall(name string) bool {
	return name == "JossRegion_allocChecked" || name == "__joss_arena_alloc" || name == "JossArena_alloc"
}

func isOwnedInitCall(name string) bool {
	return name == "JossBuffer_Init" || name == "__joss_buffer_create"
}

func isOwnedObjectClass(prog *Program, className string) bool {
	if className == "JossBuffer" || className == "JossRegion" || className == "JossArena" {
		return true
	}
	if prog == nil {
		return false
	}
	return prog.Functions[className+"_free"] != nil
}
