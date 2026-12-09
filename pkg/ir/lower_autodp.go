package ir

import (
	"strings"

	"github.com/jossecurity/joss/pkg/parser"
)

const (
	autoDPModule = "<std/compiler/autodp.joss>"
	autoDPPrefix = "__joss_autodp_impl_"
)

func (l *Lowerer) lowerAutoDP() {
	available := false
	for _, unit := range l.prep.Units {
		if unit.Path == autoDPModule && unit.Program != nil {
			available = true
			break
		}
	}
	if !available {
		return
	}
	for _, unit := range l.prep.Units {
		if unit.Program == nil || strings.HasPrefix(unit.Path, "<std/") || strings.HasPrefix(unit.Path, "<plugin:") {
			continue
		}
		for _, statement := range unit.Program.Statements {
			method, ok := statement.(*parser.MethodStatement)
			if !ok || method.Name == nil || method.Name.Value == "main" {
				continue
			}
			name := method.Name.Value
			fn := l.prog.Functions[name]
			if fn != nil && fn.SourceFile == unit.Path && l.prog.Functions[autoDPPrefix+name] == nil && autoDPEligible(fn) {
				l.lowerMemoizedFunction(fn)
			}
		}
	}
}

func (l *Lowerer) lowerMemoizedFunction(body *Function) {
	name := body.Name
	cacheType := PtrType(StructType("map", nil))
	wrapper := NewFunction(name, TypeI64)
	wrapper.SourceFile, wrapper.SourceLine = body.SourceFile, body.SourceLine
	wrapper.Attributes["autodp_wrapper"] = "true"
	args := make([]Value, 0, len(body.Params)+1)
	for _, param := range body.Params {
		args = append(args, wrapper.AddParam(param.Name, param.Type()))
	}
	cache := wrapper.NewTemp(cacheType, "memo")
	result := wrapper.NewTemp(TypeI64, "result")
	body.Name = autoDPPrefix + name
	body.Attributes["source_function"] = name
	wrapper.EntryBlock.AddInstruction(&CallInst{Dest: cache, Callee: "__joss_autodp_begin"})
	wrapper.EntryBlock.AddInstruction(&CallInst{Dest: result, Callee: body.Name, Args: append(args, cache)})
	wrapper.EntryBlock.SetTerminator(&ReturnTerminator{Val: result})
	l.prog.AddFunction(wrapper)
	l.prog.AddFunction(body)

	first := body.Params[0]
	var second Value = NewConstInt(0, TypeI64)
	if len(body.Params) == 2 {
		second = body.Params[1]
	}
	// The hidden parameter uses a name that the source lexer cannot produce.
	context := body.AddParam("autodp.context", cacheType)
	original := body.Blocks
	activePtr := body.NewTemp(PtrType(cacheType), "memo_ptr")
	active := body.NewTemp(cacheType, "memo_active")
	enabled := body.NewTemp(TypeBool, "memo_enabled")
	for _, block := range original {
		for _, inst := range block.Instructions {
			if call, ok := inst.(*CallInst); ok && call.Callee == name {
				call.Callee = body.Name
				call.Args = append(call.Args, active)
			}
		}
		if ret, ok := block.Terminator.(*ReturnTerminator); ok && ret.Val != nil {
			store := body.NewBlock("memo_store")
			exit := body.NewBlock("memo_return")
			block.SetTerminator(&BranchTerminator{Cond: enabled, TrueBlock: store, FalseBlock: exit})
			store.AddInstruction(&CallInst{Callee: "__joss_autodp_store", Args: []Value{active, first, second, ret.Val}})
			store.SetTerminator(&JumpTerminator{Target: exit})
			exit.SetTerminator(ret)
		}
	}

	bodyBlocks := body.Blocks
	null := NewConstNull(cacheType)
	zero := NewConstInt(0, TypeI64)
	callableBody := body.NewBlock("memo_body")
	callableBody.AddInstruction(&LoadInst{Dest: active, Ptr: activePtr})
	callableBody.AddInstruction(&CompareInst{Op: OpCmpNe, Dest: enabled, Left: active, Right: null})
	callableBody.SetTerminator(&JumpTerminator{Target: body.EntryBlock})
	stop := body.NewBlock("memo_stop")
	stop.AddInstruction(&StoreInst{Val: null, Ptr: activePtr})
	stop.SetTerminator(&JumpTerminator{Target: callableBody})

	status := body.NewTemp(TypeI64, "memo_status")
	hit := body.NewTemp(TypeBool, "memo_hit")
	stopped := body.NewTemp(TypeBool, "memo_stopped")
	memoResult := body.NewTemp(TypeI64, "memo_value")
	fast := body.NewBlock("memo_hit")
	fast.AddInstruction(&CallInst{Dest: memoResult, Callee: "__joss_autodp_value", Args: []Value{context}})
	fast.SetTerminator(&ReturnTerminator{Val: memoResult})
	miss := body.NewBlock("memo_miss")
	miss.AddInstruction(&CompareInst{Op: OpCmpLt, Dest: stopped, Left: status, Right: zero})
	miss.SetTerminator(&BranchTerminator{Cond: stopped, TrueBlock: stop, FalseBlock: callableBody})
	probe := body.NewBlock("memo_probe")
	probe.AddInstruction(&CallInst{Dest: status, Callee: "__joss_autodp_probe", Args: []Value{context, first, second}})
	probe.AddInstruction(&CompareInst{Op: OpCmpGt, Dest: hit, Left: status, Right: zero})
	probe.SetTerminator(&BranchTerminator{Cond: hit, TrueBlock: fast, FalseBlock: miss})

	entry := NewBasicBlock(body.NextBlockID, "memo_entry")
	body.NextBlockID++
	hasContext := body.NewTemp(TypeBool, "memo_available")
	entry.AddInstruction(&AllocaInst{Dest: activePtr, AllocType: cacheType})
	entry.AddInstruction(&StoreInst{Val: context, Ptr: activePtr})
	entry.AddInstruction(&CompareInst{Op: OpCmpNe, Dest: hasContext, Left: context, Right: null})
	entry.SetTerminator(&BranchTerminator{Cond: hasContext, TrueBlock: probe, FalseBlock: callableBody})
	body.EntryBlock = entry
	// The native register allocator scans blocks in emission order. Keep the
	// probe and cache definitions ahead of the body that consumes them.
	body.Blocks = append([]*BasicBlock{entry, probe, fast, miss, stop, callableBody}, bodyBlocks...)
}
