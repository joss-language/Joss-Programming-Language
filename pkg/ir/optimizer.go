package ir

import (
	"fmt"
	"os"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

// OptimizeProgram aplica pasadas de optimización sobre el programa IR:
// 1. Inlining de funciones pequeñas (hoja) de un solo bloque básico.
// 2. Eliminación de cargas redundantes (forwarding de store a load en un mismo bloque básico).
func OptimizeProgram(prog *Program) error {
	return verifyAndOptimize(prog, true, true)
}

func optimizeProgram(prog *Program, optimizeComplexity bool) error {
	if prog == nil {
		return nil
	}
	verifyEachPass := os.Getenv("JOSS_VERIFY_IR_PASSES") == "1"
	checkpoint := func(pass string) error {
		if !verifyEachPass {
			return nil
		}
		if err := NewVerifier().Verify(prog); err != nil {
			return fmt.Errorf("verificación posterior a %s: %w", pass, err)
		}
		return nil
	}
	finalCheckpoint := func(pass string) error {
		if err := NewVerifier().Verify(prog); err != nil {
			return fmt.Errorf("verificación posterior a %s: %w", pass, err)
		}
		return nil
	}

	// Lowering continues in a disconnected block after an explicit return.
	// Only expose additional private leaves. Public and plugin entry points
	// must retain their canonical symbols even when their bodies are tiny.
	for _, fn := range prog.Functions {
		if fn.Attributes["visibility"] == "private" {
			pruneUnreachableBlocks(fn)
		}
	}
	if err := checkpoint("bloques inalcanzables"); err != nil {
		return err
	}

	// Pase 1: Inlining de funciones hoja simples (ej. swap, getters/setters elementales)
	InlineLeafFunctions(prog)
	if err := checkpoint("inline"); err != nil {
		return err
	}

	// Pase 2: Forwarding de cargas locales y limpieza de escrituras sobrescritas
	for _, fn := range prog.Functions {
		ForwardLocalLoads(fn)
		EliminateRedundantBoxing(fn)
		EliminateOverwrittenStores(fn)
		EliminateDeadAllocasAndStores(fn)
	}
	if err := checkpoint("memoria local"); err != nil {
		return err
	}

	// Pase 2b: Reemplazo escalar de structs sin escape (SROA) y propagación de sus slots
	for _, fn := range prog.Functions {
		if sroaSlots := ScalarReplaceNonEscapingStructs(prog, fn); len(sroaSlots) > 0 {
			forwardBlocksLocalLoads(fn.Blocks, sroaSlots)
			EliminateOverwrittenStores(fn)
			EliminateDeadAllocasAndStores(fn)
		}
	}
	if err := checkpoint("reemplazo escalar"); err != nil {
		return err
	}

	// Pase 3: Elevación de cargas de memoria invariantes en bucles (LICM)
	for _, fn := range prog.Functions {
		HoistLoopInvariantLoads(fn)
	}
	if err := checkpoint("LICM"); err != nil {
		return err
	}

	// Pase 4: Eliminación de lecturas redundantes de arrays y memoria local muerta
	for _, fn := range prog.Functions {
		EliminateRedundantArrayGets(fn)
		EliminateDeadAllocasAndStores(fn)
	}
	if err := checkpoint("eliminación de memoria muerta"); err != nil {
		return err
	}

	// Pase 5: Plegado, reducción de fuerza, límites dominados y propagación de constantes
	for _, fn := range prog.Functions {
		FoldConstants(fn)
		ReduceArithmeticStrength(fn)
		EliminateRedundantBoundsChecks(fn)
		if optimizeComplexity {
			reuseScalarComparisons(fn)
		}
		PropagateCopies(fn)
		FoldConstants(fn)
		ReduceArithmeticStrength(fn)
		if optimizeComplexity {
			simplifyConstantBranches(fn)
		}
		EliminateDeadInstructions(fn)
		EliminateOverwrittenStores(fn)
		EliminateDeadAllocasAndStores(fn)
	}
	if err := checkpoint("plegado y control"); err != nil {
		return err
	}

	// Pase 6: Eliminación de funciones y variables globales inalcanzables (Dead Function Elimination)
	EliminateDeadFunctions(prog)
	return finalCheckpoint("poda de funciones")
}

type inlineCandidate struct {
	fn     *Function
	bb     *BasicBlock
	retVal Value
}

// InlineLeafFunctions identifica funciones que tienen un solo bloque básico, terminan en Return,
// no son recursivas y tienen <= 40 instrucciones, e inyecta su cuerpo directamente en las llamadas @fn.
func InlineLeafFunctions(prog *Program) {
	candidates := make(map[string]*inlineCandidate)

	for name, fn := range prog.Functions {
		if name == "main" {
			continue
		}
		if len(fn.Blocks) != 1 {
			continue
		}
		bb := fn.Blocks[0]
		retTerm, ok := bb.Terminator.(*ReturnTerminator)
		if !ok {
			continue
		}

		// Solo inlinear funciones con instrucciones computacionales/memoria puras
		hasDisallowedInst := false
		for _, inst := range bb.Instructions {
			switch inst.(type) {
			case *AllocaInst, *StoreInst, *LoadInst, *MoveInst, *BinaryInst, *CompareInst, *UnaryInst, *ArrayGetInst, *ArraySetInst, *LoadFieldInst, *StoreFieldInst, *BoxValueInst, *UnboxValueInst:
				// Permitidas para inlining ultrarrápido
			default:
				hasDisallowedInst = true
			}
		}
		if hasDisallowedInst {
			continue
		}

		if len(bb.Instructions) <= 40 {
			candidates[name] = &inlineCandidate{
				fn:     fn,
				bb:     bb,
				retVal: retTerm.Val,
			}
		}
	}

	if len(candidates) == 0 {
		return
	}

	// Inlinear en todas las funciones que llamen a estos candidatos
	for _, caller := range prog.Functions {
		inlineInFunction(caller, candidates)
	}
}

func inlineInFunction(caller *Function, candidates map[string]*inlineCandidate) {
	for _, blk := range caller.Blocks {
		newInsts := make([]Instruction, 0, len(blk.Instructions))
		changed := false

		for _, inst := range blk.Instructions {
			call, ok := inst.(*CallInst)
			if !ok {
				newInsts = append(newInsts, inst)
				continue
			}

			cand, isCand := candidates[call.Callee]
			if !isCand || len(call.Args) != len(cand.fn.Params) {
				newInsts = append(newInsts, inst)
				continue
			}

			// Inlinear el cuerpo de cand
			changed = true
			valMap := make(map[Value]Value)

			// Mapear parámetros a argumentos de la llamada
			for idx, p := range cand.fn.Params {
				if idx < len(call.Args) {
					valMap[p] = call.Args[idx]
				}
			}

			// Clonar instrucciones sustituyendo valores
			for _, cInst := range cand.bb.Instructions {
				cloned := cloneInstructionWithRemap(caller, cInst, valMap)
				if cloned != nil {
					newInsts = append(newInsts, cloned)
				}
			}

			// Si la llamada esperaba un resultado, asignarlo del retorno del callee
			if call.Dest != nil && cand.retVal != nil {
				retV := remapVal(cand.retVal, valMap)
				newInsts = append(newInsts, &MoveInst{
					Dest: call.Dest,
					Src:  retV,
				})
			}
		}

		if changed {
			blk.Instructions = newInsts
		}
	}
}

func remapVal(v Value, valMap map[Value]Value) Value {
	if v == nil {
		return nil
	}
	if mapped, exists := valMap[v]; exists {
		return mapped
	}
	return v
}

func cloneInstructionWithRemap(caller *Function, inst Instruction, valMap map[Value]Value) Instruction {
	remap := func(v Value) Value {
		return remapVal(v, valMap)
	}

	switch i := inst.(type) {
	case *AllocaInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &AllocaInst{
			Dest:      newDest,
			AllocType: i.AllocType,
		}

	case *StoreInst:
		return &StoreInst{
			Val: remap(i.Val),
			Ptr: remap(i.Ptr),
		}

	case *LoadInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &LoadInst{
			Dest: newDest,
			Ptr:  remap(i.Ptr),
		}

	case *MoveInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &MoveInst{
			Dest: newDest,
			Src:  remap(i.Src),
		}

	case *BinaryInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &BinaryInst{
			Dest:  newDest,
			Op:    i.Op,
			Left:  remap(i.Left),
			Right: remap(i.Right),
		}

	case *CompareInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &CompareInst{
			Dest:  newDest,
			Op:    i.Op,
			Left:  remap(i.Left),
			Right: remap(i.Right),
		}

	case *UnaryInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &UnaryInst{
			Dest: newDest,
			Op:   i.Op,
			Val:  remap(i.Val),
		}

	case *BoxValueInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &BoxValueInst{
			Dest: newDest,
			Val:  remap(i.Val),
		}

	case *UnboxValueInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &UnboxValueInst{
			Dest: newDest,
			Val:  remap(i.Val),
		}

	case *ExternCallInst:
		var newDest *TempValue
		if i.Dest != nil {
			newDest = caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
			valMap[i.Dest] = newDest
		}
		newArgs := make([]Value, len(i.Args))
		for idx, a := range i.Args {
			newArgs[idx] = remap(a)
		}
		return &ExternCallInst{Dest: newDest, Symbol: i.Symbol, LibraryPath: i.LibraryPath, CallingConv: i.CallingConv, Args: newArgs, RetType: i.RetType, ArgTypes: i.ArgTypes}

	case *LoadFieldInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &LoadFieldInst{
			Dest:      newDest,
			Obj:       remap(i.Obj),
			FieldName: i.FieldName,
		}

	case *StoreFieldInst:
		return &StoreFieldInst{
			Val:       remap(i.Val),
			Obj:       remap(i.Obj),
			FieldName: i.FieldName,
		}

	case *ArrayGetInst:
		newDest := caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
		valMap[i.Dest] = newDest
		return &ArrayGetInst{
			Dest:  newDest,
			Array: remap(i.Array),
			Index: remap(i.Index),
		}

	case *ArraySetInst:
		return &ArraySetInst{
			Val:   remap(i.Val),
			Array: remap(i.Array),
			Index: remap(i.Index),
		}

	case *CallInst:
		var newDest *TempValue
		if i.Dest != nil {
			newDest = caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
			valMap[i.Dest] = newDest
		}
		newArgs := make([]Value, len(i.Args))
		for idx, a := range i.Args {
			newArgs[idx] = remap(a)
		}
		return &CallInst{
			Dest:   newDest,
			Callee: i.Callee,
			Args:   newArgs,
		}

	case *CallPrimitiveMethodInst:
		var newDest *TempValue
		if i.Dest != nil {
			newDest = caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
			valMap[i.Dest] = newDest
		}
		newArgs := make([]Value, len(i.Args))
		for idx, a := range i.Args {
			newArgs[idx] = remap(a)
		}
		return &CallPrimitiveMethodInst{
			Dest:       newDest,
			TypeKind:   i.TypeKind,
			MethodName: i.MethodName,
			Recv:       remap(i.Recv),
			Args:       newArgs,
		}

	case *CallBuiltinInst:
		var newDest *TempValue
		if i.Dest != nil {
			newDest = caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
			valMap[i.Dest] = newDest
		}
		newArgs := make([]Value, len(i.Args))
		for idx, a := range i.Args {
			newArgs[idx] = remap(a)
		}
		return &CallBuiltinInst{
			Dest:      newDest,
			BuiltinID: i.BuiltinID,
			Args:      newArgs,
		}

	case *CallRuntimeInst:
		var newDest *TempValue
		if i.Dest != nil {
			newDest = caller.NewTemp(i.Dest.Type(), i.Dest.Hint)
			valMap[i.Dest] = newDest
		}
		newArgs := make([]Value, len(i.Args))
		for idx, a := range i.Args {
			newArgs[idx] = remap(a)
		}
		return &CallRuntimeInst{
			Dest: newDest,
			Func: i.Func,
			Args: newArgs,
		}
	}

	return inst
}

// ForwardLocalLoads rastrea los valores disponibles (almacenados o cargados) en punteros locales
// de tipo AllocaInst dentro del mismo bloque básico, reemplazando cargas redundantes consecutivas
// por un MoveInst o reuso del valor existente.
func collectAllocaIDs(blocks []*BasicBlock, ids map[int]bool) {
	for _, blk := range blocks {
		for _, inst := range blk.Instructions {
			switch i := inst.(type) {
			case *AllocaInst:
				if i.Dest != nil {
					ids[i.Dest.ID] = true
				}
			case *TryCatchInst:
				collectAllocaIDs(i.TryBlocks, ids)
				collectAllocaIDs(i.CatchBlocks, ids)
			}
		}
	}
}

// LocalOnlySlots returns allocas referenced exclusively by direct loads and
// stores. Once a slot address is copied or passed elsewhere, even an indirect
// store through an unrelated temporary can change its value.
func LocalOnlySlots(fn *Function) map[int]bool {
	ids := make(map[int]bool)
	collectAllocaIDs(fn.Blocks, ids)
	escape := func(value Value) {
		if temp, ok := value.(*TempValue); ok {
			delete(ids, temp.ID)
		}
	}
	var scan func([]*BasicBlock)
	scan = func(blocks []*BasicBlock) {
		for _, block := range blocks {
			for _, inst := range block.Instructions {
				switch i := inst.(type) {
				case *LoadInst:
				case *StoreInst:
					escape(i.Val)
				case *TryCatchInst:
					escape(i.CatchVarPtr)
					scan(i.TryBlocks)
					scan(i.CatchBlocks)
				default:
					for _, operand := range inst.Operands() {
						escape(operand)
					}
				}
			}
			if block.Terminator != nil {
				for _, operand := range block.Terminator.Operands() {
					escape(operand)
				}
			}
		}
	}
	scan(fn.Blocks)
	return ids
}

func forwardBlocksLocalLoads(blocks []*BasicBlock, allocaIDs map[int]bool) {
	for _, blk := range blocks {
		availMap := make(map[int]Value) // allocaTempID -> latest Value available in this basic block

		newInsts := make([]Instruction, 0, len(blk.Instructions))
		for _, inst := range blk.Instructions {
			switch i := inst.(type) {
			case *StoreInst:
				if ptrTemp, ok := i.Ptr.(*TempValue); ok && allocaIDs[ptrTemp.ID] {
					availMap[ptrTemp.ID] = i.Val
				}
				newInsts = append(newInsts, inst)

			case *LoadInst:
				if ptrTemp, ok := i.Ptr.(*TempValue); ok && allocaIDs[ptrTemp.ID] {
					if existingVal, exists := availMap[ptrTemp.ID]; exists && i.Dest != nil && existingVal != nil && i.Dest.Type().Equal(existingVal.Type()) {
						// Transformar en MoveInst directo: %dest = move %existingVal
						newInsts = append(newInsts, &MoveInst{
							Dest: i.Dest,
							Src:  existingVal,
						})
						continue
					}
					// Registrar este valor como disponible para cargas posteriores del mismo puntero
					availMap[ptrTemp.ID] = i.Dest
				}
				newInsts = append(newInsts, inst)

			case *TryCatchInst:
				forwardBlocksLocalLoads(i.TryBlocks, allocaIDs)
				forwardBlocksLocalLoads(i.CatchBlocks, allocaIDs)
				// Un bloque try/catch puede reasignar locales antes de lanzar o dentro del try/catch
				availMap = make(map[int]Value)
				newInsts = append(newInsts, inst)

			case *CallInst, *CallIndirectInst, *CallPrimitiveMethodInst, *CallHostServiceInst, *CallBuiltinInst, *CallRuntimeInst:
				for _, op := range inst.Operands() {
					if opTemp, ok := op.(*TempValue); ok {
						delete(availMap, opTemp.ID)
					}
				}
				newInsts = append(newInsts, inst)

			default:
				newInsts = append(newInsts, inst)
			}
		}
		blk.Instructions = newInsts
	}
}

func ForwardLocalLoads(fn *Function) {
	forwardBlocksLocalLoads(fn.Blocks, LocalOnlySlots(fn))
}

// reachableWithout computes all external paths in a single traversal.
func reachableWithout(entry, excluded *BasicBlock) map[*BasicBlock]bool {
	seen := map[*BasicBlock]bool{entry: true}
	work := []*BasicBlock{entry}
	for len(work) > 0 {
		b := work[len(work)-1]
		work = work[:len(work)-1]
		for _, next := range b.Successors() {
			if next != nil && next != excluded && !seen[next] {
				seen[next] = true
				work = append(work, next)
			}
		}
	}
	return seen
}

// HoistLoopInvariantLoads identifica cargas de memoria (*ir.LoadInst) dentro de bucles
// que leen punteros locales que NUNCA son modificados dentro del bucle, y las eleva
// al bloque preheader para ejecutarlas una sola vez antes de entrar al bucle.
func HoistLoopInvariantLoads(fn *Function) {
	local := LocalOnlySlots(fn)
	eligible := make(map[int]bool)
	for _, inst := range fn.EntryBlock.Instructions {
		if slot, ok := inst.(*AllocaInst); ok && local[slot.Dest.ID] {
			eligible[slot.Dest.ID] = true
		}
	}
	if len(eligible) == 0 {
		return
	}
	live := reachableWithout(fn.EntryBlock, nil)
	preds := make(map[*BasicBlock][]*BasicBlock)
	for _, b := range fn.Blocks {
		if !live[b] {
			continue
		}
		for _, succ := range b.Successors() {
			preds[succ] = append(preds[succ], b)
		}
	}
	for _, hdr := range fn.Blocks {
		if hdr == fn.EntryBlock || len(preds[hdr]) < 2 {
			continue
		}
		outside := reachableWithout(fn.EntryBlock, hdr)
		var preheader *BasicBlock
		var pending []*BasicBlock
		for _, pred := range preds[hdr] {
			if !outside[pred] {
				pending = append(pending, pred)
			} else if preheader == nil {
				preheader = pred
			} else if preheader != pred {
				// No single incoming edge dominates this header.
				preheader = nil
				break
			}
		}
		if preheader == nil || len(pending) == 0 || len(preheader.Successors()) != 1 {
			continue
		}
		// Walk back from all latches, stopping at the dominating header.
		loopBlocksMap := map[*BasicBlock]bool{hdr: true}
		for len(pending) > 0 {
			b := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if loopBlocksMap[b] {
				continue
			}
			loopBlocksMap[b] = true
			pending = append(pending, preds[b]...)
		}

		// Identificar todos los punteros destino modificados por StoreInst en el bucle (incluyendo try/catch)
		storedPtrs := make(map[int]bool)
		var collectStoredPtrs func(blocks []*BasicBlock)
		collectStoredPtrs = func(blocks []*BasicBlock) {
			for _, blk := range blocks {
				for _, inst := range blk.Instructions {
					switch s := inst.(type) {
					case *StoreInst:
						if ptrTemp, isTemp := s.Ptr.(*TempValue); isTemp {
							storedPtrs[ptrTemp.ID] = true
						}
					case *TryCatchInst:
						collectStoredPtrs(s.TryBlocks)
						collectStoredPtrs(s.CatchBlocks)
					}
				}
			}
		}
		for blk := range loopBlocksMap {
			collectStoredPtrs([]*BasicBlock{blk})
		}

		// Elevar cargas invariantes al preheader
		hoistedMap := make(map[int]*TempValue) // ptrTempID -> hoisted Dest TempValue
		// Preserve source order when selecting the canonical SSA definition.
		for _, blk := range fn.Blocks {
			if !loopBlocksMap[blk] {
				continue
			}
			remainingInsts := make([]Instruction, 0, len(blk.Instructions))
			for _, inst := range blk.Instructions {
				if load, ok := inst.(*LoadInst); ok {
					if ptrTemp, isTemp := load.Ptr.(*TempValue); isTemp {
						if eligible[ptrTemp.ID] && !storedPtrs[ptrTemp.ID] {
							if alreadyHoistedVal, exists := hoistedMap[ptrTemp.ID]; exists && load.Dest != nil && alreadyHoistedVal != nil && load.Dest.Type().Kind == alreadyHoistedVal.Type().Kind {
								// Ya fue elevado para este mismo puntero: reemplazar por un Move directo
								remainingInsts = append(remainingInsts, &MoveInst{
									Dest: load.Dest,
									Src:  alreadyHoistedVal,
								})
								continue
							}
							// Elevar carga al preheader
							hoistedMap[ptrTemp.ID] = load.Dest
							preheader.AddInstruction(load)
							continue
						}
					}
				}
				remainingInsts = append(remainingInsts, inst)
			}
			blk.Instructions = remainingInsts
		}
	}
}

type arrayAccessKey struct {
	arrVal string
	idxVal string
}

// EliminateRedundantArrayGets rastrea lecturas de array (array_get) dentro de un bloque básico
// y entre bloques con predecesor único, reutilizando el valor previamente cargado siempre que
// el array no haya sido modificado por un array_set o una llamada a función.
func EliminateRedundantArrayGets(fn *Function) {
	if fn == nil {
		return
	}
	localOnly := LocalOnlySlots(fn)
	predsMap := make(map[*BasicBlock][]*BasicBlock, len(fn.Blocks))
	for _, blk := range fn.Blocks {
		for _, succ := range blk.Successors() {
			predsMap[succ] = append(predsMap[succ], blk)
		}
	}

	blockOutMap := make(map[*BasicBlock]map[arrayAccessKey]Value, len(fn.Blocks))
	moveMap := make(map[int]Value)

	canonicalVal := func(v Value) Value {
		for {
			if temp, ok := v.(*TempValue); ok {
				if src, exists := moveMap[temp.ID]; exists {
					v = src
					continue
				}
			}
			break
		}
		return v
	}

	for _, blk := range fn.Blocks {
		availMap := make(map[arrayAccessKey]Value)

		preds := predsMap[blk]
		if len(preds) == 1 && preds[0] != blk {
			if predOut, exists := blockOutMap[preds[0]]; exists {
				for k, v := range predOut {
					availMap[k] = v
				}
			}
		}

		newInsts := make([]Instruction, 0, len(blk.Instructions))
		for _, inst := range blk.Instructions {
			switch i := inst.(type) {
			case *MoveInst:
				if i.Dest != nil {
					moveMap[i.Dest.ID] = i.Src
				}
				newInsts = append(newInsts, inst)

			case *ArrayGetInst:
				cArr := canonicalVal(i.Array)
				cIdx := canonicalVal(i.Index)
				if cArr != nil && cIdx != nil {
					key := arrayAccessKey{
						arrVal: cArr.String(),
						idxVal: cIdx.String(),
					}
					if existingVal, exists := availMap[key]; exists && i.Dest != nil && existingVal != nil && i.Dest.Type().Equal(existingVal.Type()) {
						newInsts = append(newInsts, &MoveInst{
							Dest: i.Dest,
							Src:  existingVal,
						})
						moveMap[i.Dest.ID] = existingVal
						continue
					}
					availMap[key] = i.Dest
				}
				newInsts = append(newInsts, inst)

			case *ArraySetInst:
				cArr := canonicalVal(i.Array)
				if cArr != nil {
					arrKey := cArr.String()
					for k := range availMap {
						if k.arrVal == arrKey {
							delete(availMap, k)
						}
					}
				} else {
					availMap = make(map[arrayAccessKey]Value)
				}
				newInsts = append(newInsts, inst)

			case *StoreInst:
				ptr, ok := i.Ptr.(*TempValue)
				if !ok || !localOnly[ptr.ID] {
					availMap = make(map[arrayAccessKey]Value)
				}
				newInsts = append(newInsts, inst)

			case *CallInst, *CallIndirectInst, *CallPrimitiveMethodInst, *CallHostServiceInst, *CallRuntimeInst, *CallBuiltinInst, *ExternCallInst, *TryCatchInst:
				availMap = make(map[arrayAccessKey]Value)
				newInsts = append(newInsts, inst)

			default:
				newInsts = append(newInsts, inst)
			}
		}
		blk.Instructions = newInsts
		blockOutMap[blk] = availMap
	}
}

// EliminateDeadAllocasAndStores elimina variables locales (alloca) y sus escrituras (store)
// cuando el puntero asignado nunca es leído por ninguna instrucción LoadInst de la función.
func EliminateDeadAllocasAndStores(fn *Function) {
	allocaIDs := LocalOnlySlots(fn)
	loadCount := make(map[int]int)
	var scanLoads func(blocks []*BasicBlock)
	scanLoads = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *LoadInst:
					if ptrTemp, okPtr := i.Ptr.(*TempValue); okPtr {
						loadCount[ptrTemp.ID]++
					}
				case *TryCatchInst:
					if ptrTemp, okPtr := i.CatchVarPtr.(*TempValue); okPtr {
						loadCount[ptrTemp.ID]++
					}
					scanLoads(i.TryBlocks)
					scanLoads(i.CatchBlocks)
				}
			}
		}
	}
	scanLoads(fn.Blocks)

	var pruneBlocks func(blocks []*BasicBlock)
	pruneBlocks = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			newInsts := make([]Instruction, 0, len(blk.Instructions))
			for _, inst := range blk.Instructions {
				switch i := inst.(type) {
				case *AllocaInst:
					if i.Dest != nil && allocaIDs[i.Dest.ID] && loadCount[i.Dest.ID] == 0 {
						continue
					}
				case *StoreInst:
					if ptrTemp, okPtr := i.Ptr.(*TempValue); okPtr && allocaIDs[ptrTemp.ID] && loadCount[ptrTemp.ID] == 0 {
						continue
					}
				case *TryCatchInst:
					pruneBlocks(i.TryBlocks)
					pruneBlocks(i.CatchBlocks)
				}
				newInsts = append(newInsts, inst)
			}
			blk.Instructions = newInsts
		}
	}
	pruneBlocks(fn.Blocks)
}

// PropagateCopies rastrea MoveInsts redundantes (%dest = move %src) en la función
// y propaga el valor original %src en todos los usos de %dest (incluyendo a través de
// bloques básicos cuando %dest tiene una única definición SSA), eliminando la instrucción move.
func PropagateCopies(fn *Function) {
	defCount := make(map[Value]int)
	var countDefs func(blocks []*BasicBlock)
	countDefs = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				if tc, ok := inst.(*TryCatchInst); ok {
					countDefs(tc.TryBlocks)
					countDefs(tc.CatchBlocks)
					continue
				}
				if d := getInstDest(inst); d != nil {
					defCount[d]++
				}
			}
		}
	}
	countDefs(fn.Blocks)

	globalMap := make(map[Value]Value)
	resolveGlobal := func(v Value) Value {
		for {
			if mapped, exists := globalMap[v]; exists && mapped != v {
				v = mapped
				continue
			}
			break
		}
		return v
	}

	var propBlocks func(blocks []*BasicBlock)
	propBlocks = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			localMap := make(map[Value]Value)
			combinedMap := make(map[Value]Value)
			for k, v := range globalMap {
				combinedMap[k] = resolveGlobal(v)
			}
			newInsts := make([]Instruction, 0, len(blk.Instructions))
			for _, inst := range blk.Instructions {
				if tc, ok := inst.(*TryCatchInst); ok {
					propBlocks(tc.TryBlocks)
					propBlocks(tc.CatchBlocks)
					newInsts = append(newInsts, inst)
					continue
				}
				// Si esta instrucción redefine un destino con múltiples definiciones, invalidar mapeo local previo
				if d := getInstDest(inst); d != nil && defCount[d] > 1 {
					delete(localMap, d)
					delete(combinedMap, d)
				}
				remapInstructionValues(inst, combinedMap)
				if mv, ok := inst.(*MoveInst); ok && mv.Dest != nil {
					src := mv.Src
					for {
						if mapped, exists := combinedMap[src]; exists && mapped != src {
							src = mapped
							continue
						}
						break
					}
					// Solo eliminar MoveInst si Dest tiene una única definición en toda la función,
					// Src también es inmutable (constante o temp de única definición), y los tipos coinciden.
					srcSingleDef := true
					if _, isTemp := src.(*TempValue); isTemp && defCount[src] > 1 {
						srcSingleDef = false
					}
					if defCount[mv.Dest] == 1 && srcSingleDef && mv.Dest.Type().Equal(src.Type()) {
						globalMap[mv.Dest] = src
						combinedMap[mv.Dest] = src
						continue
					}
					if mv.Dest.Type().Equal(src.Type()) {
						localMap[mv.Dest] = src
						combinedMap[mv.Dest] = src
					}
				}
				newInsts = append(newInsts, inst)
			}
			blk.Instructions = newInsts
			if blk.Terminator != nil {
				remapTerminatorValues(blk.Terminator, combinedMap)
			}
		}
	}
	propBlocks(fn.Blocks)

	// Segunda pasada para remapeo de usos en bloques posteriores (ej. tras ternary_merge / coal_merge)
	if len(globalMap) > 0 {
		resolvedGlobal := make(map[Value]Value, len(globalMap))
		for k, v := range globalMap {
			resolvedGlobal[k] = resolveGlobal(v)
		}
		var remapAll func(blocks []*BasicBlock)
		remapAll = func(blocks []*BasicBlock) {
			for _, blk := range blocks {
				for _, inst := range blk.Instructions {
					if tc, ok := inst.(*TryCatchInst); ok {
						remapAll(tc.TryBlocks)
						remapAll(tc.CatchBlocks)
						continue
					}
					remapInstructionValues(inst, resolvedGlobal)
				}
				if blk.Terminator != nil {
					remapTerminatorValues(blk.Terminator, resolvedGlobal)
				}
			}
		}
		remapAll(fn.Blocks)
	}
}

func getInstDest(inst Instruction) Value {
	if inst == nil {
		return nil
	}
	if res := inst.Result(); res != nil {
		return res
	}
	return nil
}

func remapInstructionValues(inst Instruction, valMap map[Value]Value) {
	remap := func(v Value) Value {
		if mapped, exists := valMap[v]; exists {
			return mapped
		}
		return v
	}

	switch i := inst.(type) {
	case *StoreInst:
		i.Val = remap(i.Val)
		i.Ptr = remap(i.Ptr)
	case *GlobalStoreInst:
		i.Val = remap(i.Val)
	case *LoadInst:
		i.Ptr = remap(i.Ptr)
	case *MoveInst:
		i.Src = remap(i.Src)
	case *BinaryInst:
		i.Left = remap(i.Left)
		i.Right = remap(i.Right)
	case *CompareInst:
		i.Left = remap(i.Left)
		i.Right = remap(i.Right)
	case *UnaryInst:
		i.Val = remap(i.Val)
	case *ArrayGetInst:
		i.Array = remap(i.Array)
		i.Index = remap(i.Index)
	case *ArraySetInst:
		i.Val = remap(i.Val)
		i.Array = remap(i.Array)
		i.Index = remap(i.Index)
	case *CallInst:
		for idx := range i.Args {
			i.Args[idx] = remap(i.Args[idx])
		}
	case *CallPrimitiveMethodInst:
		i.Recv = remap(i.Recv)
		for idx := range i.Args {
			i.Args[idx] = remap(i.Args[idx])
		}
	case *CallBuiltinInst:
		for idx := range i.Args {
			i.Args[idx] = remap(i.Args[idx])
		}
	case *CallHostServiceInst:
		if i.Recv != nil {
			i.Recv = remap(i.Recv)
		}
		for idx := range i.Args {
			i.Args[idx] = remap(i.Args[idx])
		}
	case *CastInst:
		i.Val = remap(i.Val)
	case *CallRuntimeInst:
		for idx := range i.Args {
			i.Args[idx] = remap(i.Args[idx])
		}
	case *LoadFieldInst:
		i.Obj = remap(i.Obj)
	case *StoreFieldInst:
		i.Val = remap(i.Val)
		i.Obj = remap(i.Obj)
	case *MapGetInst:
		i.Map = remap(i.Map)
		i.Key = remap(i.Key)
	case *MapSetInst:
		i.Val = remap(i.Val)
		i.Map = remap(i.Map)
		i.Key = remap(i.Key)
	case *MapDeleteInst:
		i.Map = remap(i.Map)
		i.Key = remap(i.Key)
	case *NewArrayInst:
		for idx := range i.Elements {
			i.Elements[idx] = remap(i.Elements[idx])
		}
	case *NewMapInst:
		for idx := range i.Pairs {
			i.Pairs[idx][0] = remap(i.Pairs[idx][0])
			i.Pairs[idx][1] = remap(i.Pairs[idx][1])
		}
	case *CallIndirectInst:
		i.CalleeVal = remap(i.CalleeVal)
		for idx := range i.Args {
			i.Args[idx] = remap(i.Args[idx])
		}
	case *ThrowInst:
		i.Val = remap(i.Val)
	case *BoxValueInst:
		i.Val = remap(i.Val)
	case *UnboxValueInst:
		i.Val = remap(i.Val)
	case *ExternCallInst:
		for idx := range i.Args {
			i.Args[idx] = remap(i.Args[idx])
		}
	}
}

func remapTerminatorValues(term Terminator, valMap map[Value]Value) {
	remap := func(v Value) Value {
		if mapped, exists := valMap[v]; exists {
			return mapped
		}
		return v
	}
	switch t := term.(type) {
	case *ReturnTerminator:
		if t.Val != nil {
			t.Val = remap(t.Val)
		}
	case *BranchTerminator:
		mapped := remap(t.Cond)
		if mapped != nil && mapped.Type().Kind == TypeKindBool {
			t.Cond = mapped
		}
	}
}

// FoldConstants evalúa en tiempo de compilación operaciones aritméticas, lógicas, comparaciones
// y concatenación de strings entre constantes literales inmediatas, sustituyéndolas por MoveInst
// de la constante calculada y propagándolas inmediatamente dentro del mismo bloque básico.
func FoldConstants(fn *Function) {
	var foldBlocks func(blocks []*BasicBlock)
	foldBlocks = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			constMap := make(map[Value]Value)
			newInsts := make([]Instruction, 0, len(blk.Instructions))
			for _, inst := range blk.Instructions {
				if tc, ok := inst.(*TryCatchInst); ok {
					foldBlocks(tc.TryBlocks)
					foldBlocks(tc.CatchBlocks)
					newInsts = append(newInsts, inst)
					continue
				}
				remapInstructionValues(inst, constMap)
				if mv, ok := inst.(*MoveInst); ok && mv.Dest != nil {
					// Moves between ABI classes reinterpret bits. Replacing an
					// f64 result by its i64 source changes register selection.
					if mv.Dest.Type().Equal(mv.Src.Type()) {
						constMap[mv.Dest] = mv.Src
					}
					newInsts = append(newInsts, inst)
					continue
				}
				switch i := inst.(type) {
				case *BinaryInst:
					cLeft, okLeft := i.Left.(*ConstInt)
					cRight, okRight := i.Right.(*ConstInt)
					if okLeft && okRight && i.Dest != nil {
						var res int64
						valid := true
						switch i.Op {
						case OpAdd:
							res = cLeft.Val + cRight.Val
						case OpSub:
							res = cLeft.Val - cRight.Val
						case OpMul:
							res = cLeft.Val * cRight.Val
						case OpDiv, OpMod:
							op := "/"
							if i.Op == OpMod {
								op = "%"
							}
							var fault typesystem.ArithmeticFault
							res, fault = typesystem.CheckedIntBinary(op, cLeft.Val, cRight.Val)
							valid = fault == typesystem.ArithmeticOK
						case OpAnd:
							res = cLeft.Val & cRight.Val
						case OpOr:
							res = cLeft.Val | cRight.Val
						case OpXor:
							res = cLeft.Val ^ cRight.Val
						case OpShl:
							res = cLeft.Val << (uint64(cRight.Val) & 63)
						case OpShr:
							res = cLeft.Val >> (uint64(cRight.Val) & 63)
						default:
							valid = false
						}
						if valid {
							folded := NewConstInt(res, i.Dest.Type())
							constMap[i.Dest] = folded
							newInsts = append(newInsts, &MoveInst{
								Dest: i.Dest,
								Src:  folded,
							})
							continue
						}
					}

				case *CompareInst:
					cLeft, okLeft := i.Left.(*ConstInt)
					cRight, okRight := i.Right.(*ConstInt)
					if okLeft && okRight && i.Dest != nil {
						var res bool
						switch i.Op {
						case OpCmpEq:
							res = cLeft.Val == cRight.Val
						case OpCmpNe:
							res = cLeft.Val != cRight.Val
						case OpCmpLt:
							res = cLeft.Val < cRight.Val
						case OpCmpLe:
							res = cLeft.Val <= cRight.Val
						case OpCmpGt:
							res = cLeft.Val > cRight.Val
						case OpCmpGe:
							res = cLeft.Val >= cRight.Val
						default:
							newInsts = append(newInsts, inst)
							continue
						}
						folded := NewConstBool(res)
						constMap[i.Dest] = folded
						newInsts = append(newInsts, &MoveInst{
							Dest: i.Dest,
							Src:  folded,
						})
						continue
					}

				case *UnaryInst:
					if i.Op == OpNeg {
						if cVal, ok := i.Val.(*ConstInt); ok && i.Dest != nil {
							folded := NewConstInt(-cVal.Val, i.Dest.Type())
							constMap[i.Dest] = folded
							newInsts = append(newInsts, &MoveInst{
								Dest: i.Dest,
								Src:  folded,
							})
							continue
						}
					} else if i.Op == OpNot {
						if cVal, ok := i.Val.(*ConstBool); ok && i.Dest != nil {
							folded := NewConstBool(!cVal.Val)
							constMap[i.Dest] = folded
							newInsts = append(newInsts, &MoveInst{
								Dest: i.Dest,
								Src:  folded,
							})
							continue
						}
					}
				case *CallRuntimeInst:
					if i.Func == "str_concat" && len(i.Args) == 2 && i.Dest != nil {
						sLeft, okLeft := i.Args[0].(*ConstString)
						sRight, okRight := i.Args[1].(*ConstString)
						if okLeft && okRight {
							folded := NewConstString(sLeft.Val + sRight.Val)
							constMap[i.Dest] = folded
							newInsts = append(newInsts, &MoveInst{
								Dest: i.Dest,
								Src:  folded,
							})
							continue
						}
						if okLeft && sLeft.Val == "" && i.Args[1].Type().Kind == TypeKindString {
							constMap[i.Dest] = i.Args[1]
							newInsts = append(newInsts, &MoveInst{
								Dest: i.Dest,
								Src:  i.Args[1],
							})
							continue
						}
						if okRight && sRight.Val == "" && i.Args[0].Type().Kind == TypeKindString {
							constMap[i.Dest] = i.Args[0]
							newInsts = append(newInsts, &MoveInst{
								Dest: i.Dest,
								Src:  i.Args[0],
							})
							continue
						}
					}
				}
				newInsts = append(newInsts, inst)
			}
			blk.Instructions = newInsts
			if blk.Terminator != nil {
				remapTerminatorValues(blk.Terminator, constMap)
			}
		}
	}
	foldBlocks(fn.Blocks)
}

// EliminateDeadFunctions realiza un recorrido BFS desde los puntos de entrada (main/Main/__joss_init)
// y elimina del módulo IR todas las funciones y variables globales inalcanzables (incluyendo métodos
// no utilizados de la stdlib y funciones hoja completamente inlineadas).
// Si el programa no define main ni Main (p. ej. módulos sintéticos de tests unitarios), no poda nada.
func EliminateDeadFunctions(prog *Program) {
	if prog == nil || len(prog.Functions) == 0 {
		return
	}
	if prog.Functions["main"] == nil && prog.Functions["Main"] == nil {
		return
	}

	reachable := make(map[string]bool)
	queue := make([]string, 0, 16)
	enqueue := func(name string) {
		if name == "" || reachable[name] {
			return
		}
		if prog.Functions[name] != nil {
			reachable[name] = true
			queue = append(queue, name)
		}
	}

	enqueue("main")
	enqueue("Main")
	enqueue("__joss_init")
	enqueue("__joss_init_static_globals")
	enqueue("__joss_http_dispatch")
	for _, name := range analyzer.SchedulerRuntimeRoots() {
		enqueue(name)
	}
	// These functions are invoked through callbacks registered by the LLVM
	// prologue, so their edges are not represented by ordinary IR CallInsts.
	for _, name := range []string{
		"__joss_gc_should_manage",
		"__joss_gc_should_collect",
		"__joss_gc_sweep",
		"__joss_gc_trace",
		"__joss_gc_allocate",
		"__joss_gc_mark_candidate",
		"__joss_gc_scan_range",
		"__joss_gc_scan_roots",
		"__joss_arena_create",
		"__joss_arena_alloc",
		"__joss_arena_reset",
		"__joss_arena_bytes_used",
		"__joss_arena_destroy",
		"__joss_owned_scope_create",
		"__joss_owned_scope_destroy",
		"__joss_memory_watchdog_tick",
	} {
		enqueue(name)
	}
	for name := range prog.Functions {
		if len(name) >= 12 && name[:12] == "joss_export_" {
			enqueue(name)
		}
	}
	for _, g := range prog.Globals {
		if g != nil {
			if fp, ok := g.InitVal.(*ConstFnPtr); ok {
				enqueue(fp.FnName)
			}
		}
	}

	liveGlobals := make(map[string]bool)

	var scanBlocks func(blocks []*BasicBlock)
	scanBlocks = func(blocks []*BasicBlock) {
		for _, blk := range blocks {
			for _, inst := range blk.Instructions {
				if callsListener(inst) {
					enqueue(listenerEndpoint)
				}
				switch i := inst.(type) {
				case *BoxValueInst:
					if i.Dest.Type().Kind == TypeKindDecimal {
						for _, fn := range decimalBoxRuntime {
							enqueue(fn)
						}
					}
				case *CallInst:
					enqueue(i.Callee)
					if len(i.Callee) > 3 && i.Callee[:3] == "fn_" {
						enqueue(i.Callee[3:])
					}
					if i.Callee == "strtotime" {
						enqueue("__joss_strtotime")
					} else if i.Callee == "base64_decode" {
						enqueue("__joss_base64url_decode_str")
					} else if i.Callee == "file_put_contents" {
						enqueue("__joss_file_put_contents")
					} else if i.Callee == "unlink" {
						enqueue("__joss_unlink")
					} else if i.Callee == "md5" {
						enqueue("__joss_md5")
					} else if i.Callee == "whereLike" {
						enqueue("whereLike")
					} else if i.Callee == "orWhereLike" {
						enqueue("orWhereLike")
					} else if i.Callee == "orderByDesc" {
						enqueue("orderByDesc")
					} else if i.Callee == "paginate" {
						enqueue("paginate")
					}
				case *CallRuntimeInst:
					enqueue(i.Func)
					for _, hook := range nativeCollectorHooks(i.Func) {
						enqueue(hook)
					}
					if len(i.Func) < 5 || i.Func[:5] != "joss_" {
						enqueue("joss_" + i.Func)
					}
				case *CallBuiltinInst:
					enqueue(i.BuiltinID)
					if i.BuiltinID == "strtotime" {
						enqueue("__joss_strtotime")
					} else if i.BuiltinID == "base64_decode" {
						enqueue("__joss_base64url_decode_str")
					} else if i.BuiltinID == "file_put_contents" {
						enqueue("__joss_file_put_contents")
					} else if i.BuiltinID == "unlink" {
						enqueue("__joss_unlink")
					} else if i.BuiltinID == "md5" {
						enqueue("__joss_md5")
					}
				case *ExternCallInst:
					if i.LibraryPath == "" {
						for _, hook := range nativeCollectorHooks(i.Symbol) {
							enqueue(hook)
						}
					}
				case *CallHostServiceInst:
					enqueue(i.ClassName + "_" + i.MethodName)
					enqueue("__joss_host_" + i.ClassName + "_" + i.MethodName)
					enqueue("__joss_native_" + i.ClassName + "_" + i.MethodName)
					if i.ClassName == "View" && i.MethodName == "render" {
						enqueue("view")
					}
				case *GlobalLoadInst:
					liveGlobals[i.GlobalName] = true
				case *GlobalStoreInst:
					liveGlobals[i.GlobalName] = true
				case *TryCatchInst:
					scanBlocks(i.TryBlocks)
					scanBlocks(i.CatchBlocks)
				}
				for _, op := range inst.Operands() {
					if fp, ok := op.(*ConstFnPtr); ok {
						enqueue(fp.FnName)
					}
				}
			}
			if blk.Terminator != nil {
				if ret, ok := blk.Terminator.(*ReturnTerminator); ok && ret.Val != nil {
					if fp, okFp := ret.Val.(*ConstFnPtr); okFp {
						enqueue(fp.FnName)
					}
				}
			}
		}
	}

	for len(queue) > 0 {
		fnName := queue[0]
		queue = queue[1:]
		if fn := prog.Functions[fnName]; fn != nil {
			scanBlocks(fn.Blocks)
		}
	}

	for name := range prog.Functions {
		if !reachable[name] {
			delete(prog.Functions, name)
		}
	}
	for name := range prog.Globals {
		if !liveGlobals[name] {
			delete(prog.Globals, name)
		}
	}
}

// The backend calls these Joss functions from its collection primitive.
func nativeCollectorHooks(symbol string) []string {
	switch symbol {
	case "joss_memory_gc_collect_raw":
		return []string{"__joss_gc_mark_native", "__joss_gc_pace_native", "__joss_gc_record_pause", "__joss_gc_sample"}
	default:
		return nil
	}
}

// EliminateRedundantBoxing replaces unbox(box(x)) with a direct move when
// the unboxed destination type matches the original unboxed value's type.
func EliminateRedundantBoxing(fn *Function) {
	if fn == nil {
		return
	}
	for _, bb := range fn.Blocks {
		boxedFrom := make(map[int]Value)
		for idx, inst := range bb.Instructions {
			switch i := inst.(type) {
			case *BoxValueInst:
				if i.Dest != nil && i.Val != nil {
					boxedFrom[i.Dest.ID] = i.Val
				}
			case *UnboxValueInst:
				if i.Dest == nil || i.Val == nil {
					continue
				}
				if tv, ok := i.Val.(*TempValue); ok {
					if orig, found := boxedFrom[tv.ID]; found && orig.Type().Kind == i.Dest.Type().Kind {
						bb.Instructions[idx] = &MoveInst{Dest: i.Dest, Src: orig}
					}
				}
			}
		}
	}
}
