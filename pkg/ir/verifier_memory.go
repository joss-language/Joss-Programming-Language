package ir

import (
	"math"

	"github.com/jossecurity/joss/pkg/typesystem"
)

// Each parameter or SSA definition is a distinct identity. The verifier follows
// immutable copies and loads with an unambiguous reaching value.
type bufferOwner struct {
	id        int
	parameter bool
}

// Only non-escaping slots can be tracked without interprocedural alias
// information. Keep a value at a join only when every predecessor agrees.
// A back edge or an exception can carry an unobserved write.
func (g *verificationGraph) reachingLoads(nodes []*verificationNode) map[int]Value {
	if g.localLoads != nil {
		return g.localLoads
	}
	loads := make(map[int]Value)
	g.localLoads = loads
	slots := LocalOnlySlots(g.fn)
	if len(slots) == 0 {
		return loads
	}
	outgoing := map[*verificationNode]map[int]Value{}
	for _, n := range nodes {
		available := map[int]Value{}
		if !n.catchEntry && len(n.pred) > 0 {
			for id, value := range outgoing[n.pred[0]] {
				available[id] = value
			}
			for _, pred := range n.pred[1:] {
				for id, value := range available {
					if outgoing[pred][id] != value {
						delete(available, id)
					}
				}
			}
		}
		for _, use := range n.uses {
			id := use.value.ID
			if !slots[id] || use.index >= len(n.block.Instructions) {
				continue
			}
			switch i := n.block.Instructions[use.index].(type) {
			case *StoreInst:
				available[id] = i.Val
			case *LoadInst:
				if prior := available[id]; prior != nil && prior.Type().Equal(i.Dest.Type()) {
					loads[i.Dest.ID] = prior
				} else {
					available[id] = i.Dest
				}
			}
		}
		outgoing[n] = available
	}
	return loads
}

func (g *verificationGraph) bufferIdentity(value Value, loads map[int]Value) (bufferOwner, bool) {
	for depth := 0; depth <= g.defCount; depth++ {
		switch x := value.(type) {
		case *ParamValue:
			return bufferOwner{id: x.Index, parameter: true}, true
		case *TempValue:
			if prior := loads[x.ID]; prior != nil {
				value = prior
				continue
			}
			def, ok := g.definition(x.ID)
			if !ok || def.index < 0 {
				return bufferOwner{}, false
			}
			if mv, ok := def.node.block.Instructions[def.index].(*MoveInst); ok {
				value = mv.Src
				continue
			}
			return bufferOwner{id: x.ID}, true
		default:
			return bufferOwner{}, false
		}
	}
	return bufferOwner{}, false
}

// A use is invalid when all incoming paths have released this owner.
// A conditional release still needs the runtime checks in std/mem/buffer.joss.
func (g *verificationGraph) verifyBufferLifetime(nodes []*verificationNode) {
	loads := g.reachingLoads(nodes)
	histories := map[bufferOwner]map[*verificationNode][]*CallInst{}
	released := map[bufferOwner]bool{}
	for _, n := range nodes {
		for _, c := range n.bufferCalls {
			owner, ok := g.bufferIdentity(c.Args[0], loads)
			if !ok {
				continue
			}
			if c.Callee == "JossBuffer_free" {
				released[owner] = true
			}
			if histories[owner] == nil {
				histories[owner] = make(map[*verificationNode][]*CallInst)
			}
			histories[owner][n] = append(histories[owner][n], c)
		}
	}
	for owner, events := range histories {
		if !released[owner] {
			continue
		}
		start := nodes[0]
		if !owner.parameter {
			def, _ := g.definition(owner.id)
			start = def.node
		}
		// A fresh definition or a completed Init starts a new lifetime. Mark every
		// incoming edge that can carry a live value, including loop back edges.
		liveIn := map[*verificationNode]bool{start: true}
		queue := []*verificationNode{start}
		for n, calls := range events {
			for _, c := range calls {
				if c.Callee == "JossBuffer_Init" {
					queue = append(queue, n)
					break
				}
			}
		}
		transfer := func(n *verificationNode, report bool) bool {
			live := liveIn[n]
			for _, c := range events[n] {
				switch c.Callee {
				case "JossBuffer_free":
					live = false
				case "JossBuffer_Init":
					live = true
				default:
					// Checked JossBuffer methods throw JOSS-MEM-007 before accessing storage.
					// Preserve that observable exception inside an active try.
					if report && !live && !n.protected {
						g.v.addError("uso de buffer liberado %s en @%s", c.Args[0], g.fn.Name)
					}
				}
			}
			return live
		}
		for len(queue) > 0 {
			n := queue[0]
			queue = queue[1:]
			if !transfer(n, false) {
				continue
			}
			for _, next := range n.succ {
				if !liveIn[next] {
					liveIn[next] = true
					queue = append(queue, next)
				}
			}
		}
		for _, n := range nodes {
			if len(events[n]) != 0 {
				transfer(n, true)
			}
		}
	}
}

// Bound malformed recursive descriptors before calling Type.Equal or String.
func validIRType(t Type) bool {
	return validTypeAt(&t, 0)
}

func validTypeAt(t *Type, depth int) bool {
	if t == nil || depth > 128 {
		return false
	}
	switch t.Kind {
	case TypeKindVoid, TypeKindBool, TypeKindI8, TypeKindI16, TypeKindI32, TypeKindI64,
		TypeKindU8, TypeKindU16, TypeKindU32, TypeKindU64, TypeKindF32, TypeKindF64, TypeKindDecimal, TypeKindString, TypeKindMixed, TypeKindUnion, TypeKindUnknown:
		return true
	case TypeKindPtr, TypeKindArray:
		return validTypeAt(t.Elem, depth+1)
	case TypeKindStruct:
		for j := range t.Fields {
			if !validTypeAt(&t.Fields[j], depth+1) {
				return false
			}
		}
		return true
	case TypeKindFunc:
		for j := range t.Params {
			if !validTypeAt(&t.Params[j], depth+1) {
				return false
			}
		}
		return validTypeAt(t.Return, depth+1)
	}
	return false
}

func (v *IRVerifier) verifyLayouts(prog *Program) {
	for name, g := range prog.Globals {
		if g == nil || !validIRType(g.Type) || (g.InitVal != nil && nilIR(g.InitVal)) {
			v.addError("global inválido @%s", name)
		}
	}
	for name, l := range prog.ClassLayouts {
		if l == nil || l.AllocSize == 0 || l.AllocSize > math.MaxInt32 || l.AllocSize%8 != 0 {
			v.addError("tamaño inválido del objeto %s", name)
			continue
		}
		slots := make(map[int32]bool)
		const wordSize = int64(typesystem.ObjectWord)
		if wordSize <= 0 {
			v.addError("tamaño de palabra inválido en %s", name)
			continue
		}
		if l.IsStruct {
			header, ok := l.FieldOffsets["__joss_cls"]
			maxFields := (math.MaxInt32 - 15) / wordSize
			if !ok || header != 0 || l.Name != name || len(l.FieldOffsets) <= 0 || int64(len(l.FieldOffsets)) > maxFields ||
				len(l.FieldTypes)+1 != len(l.FieldOffsets) || l.AllocSize != typesystem.ObjectAllocationBytes(len(l.FieldOffsets)) {
				v.addError("descriptor de struct inválido en %s", name)
			}
		}
		for field, off := range l.FieldOffsets {
			if !l.IsStruct && field != "__joss_cls" && off < 2*typesystem.ObjectWord {
				v.addError("campo solapa cabecera de clase en %s.%s", name, field)
			}
			if l.IsStruct && field != "__joss_cls" {
				_, typed := l.FieldTypes[field]
				if !typed || off < typesystem.ObjectWord || int64(len(l.FieldOffsets)) > math.MaxInt64/wordSize || int64(off) >= int64(len(l.FieldOffsets))*wordSize {
					v.addError("campo de struct inválido en %s.%s", name, field)
				}
			}
			if off < 0 || off%8 != 0 || int64(off) > math.MaxInt32-wordSize || int64(off)+wordSize > int64(l.AllocSize) || slots[off] {
				v.addError("offset de campo inválido en %s.%s", name, field)
			}
			slots[off] = true
		}
	}
}

// A managed struct has no dynamic field table. Passing a missing field to
// the table helpers would reinterpret the first data slot as a list head.
func (v *IRVerifier) verifyStructField(prog *Program, obj Value, field string, write bool) {
	if nilIR(obj) || obj.Type().Elem == nil {
		return
	}
	layout := prog.ClassLayouts[obj.Type().Elem.Name]
	if layout == nil || !layout.IsStruct {
		return
	}
	if obj.ValueKind() == ValueKindConst || obj.Type().Kind != TypeKindPtr {
		v.addError("receptor inválido de struct %s.%s", layout.Name, field)
	}
	if _, ok := layout.FieldOffsets[field]; !ok || write && field == "__joss_cls" {
		v.addError("acceso inválido a campo de struct %s.%s", layout.Name, field)
	}
}

func compatibleWord(a, b Type) bool {
	if !validIRType(a) || !validIRType(b) {
		return false
	}
	if a.Equal(b) {
		return true
	}
	if a.Kind == TypeKindArray && b.Kind == TypeKindArray {
		return compatibleWord(*a.Elem, *b.Elem)
	}
	switch a.Kind {
	case TypeKindMixed, TypeKindUnknown, TypeKindUnion:
		return true
	}
	switch b.Kind {
	case TypeKindMixed, TypeKindUnknown, TypeKindUnion:
		return true
	}
	if a.Kind == TypeKindPtr && a.Elem.Kind == TypeKindVoid || b.Kind == TypeKindPtr && b.Elem.Kind == TypeKindVoid {
		return true
	}
	return (a.IsInteger() || a.Kind == TypeKindBool) && (b.IsInteger() || b.Kind == TypeKindBool)
}

// Some native services still return opaque words (including an encoded
// response body or a closure result). A temporary in this representation
// is not a proof of a valid address and cannot authorize a dereference.
func compatibleResult(expected Type, value Value) bool {
	actual := value.Type()
	if compatibleWord(expected, actual) {
		return true
	}
	if _, ok := value.(*TempValue); !ok {
		return false
	}
	return (expected.Kind == TypeKindI64 || expected.Kind == TypeKindPtr) && actual.Kind == TypeKindString
}

func (v *IRVerifier) verifyAccess(prog *Program, fn *Function, ptr Value, valueType Type, store bool) {
	op := "load"
	if store {
		op = "store"
	}
	if nilIR(ptr) || !validIRType(ptr.Type()) || !validIRType(valueType) || valueType.Kind == TypeKindVoid {
		v.addError("%s requiere puntero y tipo válidos en @%s", op, fn.Name)
		return
	}
	t := ptr.Type()
	if t.Kind != TypeKindPtr || t.Elem == nil || ptr.ValueKind() == ValueKindConst {
		v.addError("%s requiere puntero válido en @%s, recibido %s", op, fn.Name, t.Kind)
		return
	}
	if store && t.Elem.Kind == TypeKindI64 && valueType.Kind == TypeKindPtr && valueType.Elem != nil && valueType.Elem.Kind == TypeKindStruct {
		// Untagged object references in heterogeneous conditional expressions.
		return
	}
	if t.Elem.Kind != TypeKindVoid && !compatibleWord(*t.Elem, valueType) && !inheritedObject(prog, *t.Elem, valueType) {
		v.addError("%s incompatible en @%s (%s frente a %s, %s)", op, fn.Name, t.Elem.Kind, valueType.Kind, ptr)
	}
}

// A subclass receiver can be passed to a base method only when the
// declared parent chain preserves the inherited field offsets.
func inheritedObject(prog *Program, expected, actual Type) bool {
	if expected.Kind != TypeKindPtr || actual.Kind != TypeKindPtr || expected.Elem == nil || actual.Elem == nil || expected.Elem.Kind != TypeKindStruct || actual.Elem.Kind != TypeKindStruct {
		return false
	}
	child := prog.ClassLayouts[actual.Elem.Name]
	for depth := 0; depth < len(prog.ClassLayouts) && child != nil && child.Parent != ""; depth++ {
		parent := prog.ClassLayouts[child.Parent]
		if parent == nil || child.IsStruct || parent.IsStruct || child.AllocSize < parent.AllocSize {
			return false
		}
		for field, offset := range parent.FieldOffsets {
			if got, ok := child.FieldOffsets[field]; !ok || got != offset {
				return false
			}
		}
		if parent.Name == expected.Elem.Name {
			return true
		}
		child = parent
	}
	return false
}

func (v *IRVerifier) verifyCall(prog *Program, fn *Function, i *CallInst) {
	if i.Callee == "" {
		v.addError("call sin destino en @%s", fn.Name)
		return
	}
	target := prog.Functions[i.Callee]
	if target == nil {
		return
	}
	if len(i.Args) > len(target.Params) {
		v.addError("demasiados argumentos de @%s en @%s", target.Name, fn.Name)
		return
	}
	for j, p := range target.Params {
		if j >= len(i.Args) {
			if j >= len(target.DefaultArgs) || nilIR(target.DefaultArgs[j]) {
				v.addError("falta argumento %d de @%s en @%s", j, target.Name, fn.Name)
			}
		} else if p != nil && !compatibleWord(p.Type(), i.Args[j].Type()) && !inheritedObject(prog, p.Type(), i.Args[j].Type()) {
			v.addError("argumento %d incompatible de @%s en @%s (%s frente a %s)", j, target.Name, fn.Name, p.Type().Kind, i.Args[j].Type().Kind)
		}
	}
	if i.Dest != nil && !compatibleWord(target.ReturnType, i.Dest.Type()) {
		v.addError("resultado incompatible de @%s en @%s (%s frente a %s)", target.Name, fn.Name, target.ReturnType.Kind, i.Dest.Type().Kind)
	}
}

func (v *IRVerifier) verifyExtern(fn *Function, i *ExternCallInst) {
	if i.ArgTypes != nil {
		if len(i.ArgTypes) != len(i.Args) {
			v.addError("firma extern incompatible de %s en @%s", i.Symbol, fn.Name)
			return
		}
		for j, t := range i.ArgTypes {
			if !validIRType(t) || t.IsFloat() != i.Args[j].Type().IsFloat() {
				v.addError("argumento extern %d incompatible de %s en @%s", j, i.Symbol, fn.Name)
			}
		}
	}
	if i.Dest != nil && i.RetType.Kind != "" && !compatibleWord(i.RetType, i.Dest.Type()) {
		v.addError("resultado extern incompatible de %s en @%s", i.Symbol, fn.Name)
	}
}

// Follow copies and unambiguous loads from non-escaping local slots.
// An unresolved store, escaping address or call result ends the proof.
func (g *verificationGraph) verifyFieldOrigin(nodes []*verificationNode, n *verificationNode, use verificationUse) {
	if use.index >= len(n.block.Instructions) {
		return
	}
	obj := structReceiver(g.prog, n.block.Instructions[use.index])
	if obj != use.value {
		return
	}
	var origin Value = use.value
	for depth := 0; depth <= g.defCount; depth++ {
		temp, ok := origin.(*TempValue)
		if !ok {
			if origin.ValueKind() == ValueKindConst {
				g.v.addError("receptor inválido de struct en @%s", g.fn.Name)
			}
			return
		}
		def, found := g.definition(temp.ID)
		if !found || def.index < 0 {
			return
		}
		switch inst := def.node.block.Instructions[def.index].(type) {
		case *LoadInst:
			prior := g.reachingLoads(nodes)[temp.ID]
			if prior == nil {
				return
			}
			origin = prior
		case *MoveInst:
			origin = inst.Src
		case *CastInst:
			origin = inst.Val
		case *NewObjectInst:
			if inst.ClassName != obj.Type().Elem.Name {
				g.v.addError("receptor de struct incompatible en @%s", g.fn.Name)
			}
			return
		default:
			return
		}
	}
}

func validPointerOriginType(t Type) bool {
	if t.Kind == TypeKindPtr || t.IsInteger() {
		return true
	}
	switch t.Kind {
	case TypeKindMixed, TypeKindUnknown, TypeKindUnion:
		return true
	default:
		return false
	}
}

func (g *verificationGraph) verifyAccessOrigin(nodes []*verificationNode, n *verificationNode, use verificationUse) {
	if use.index >= len(n.block.Instructions) {
		return
	}
	var ptr Value
	op := "load"
	switch inst := n.block.Instructions[use.index].(type) {
	case *LoadInst:
		ptr = inst.Ptr
	case *StoreInst:
		ptr = inst.Ptr
		op = "store"
	default:
		return
	}
	if ptr != use.value {
		return
	}
	var origin Value = use.value
	for depth := 0; depth <= g.defCount; depth++ {
		if nilIR(origin) || !validIRType(origin.Type()) {
			g.v.addError("%s desde origen de puntero inválido en @%s", op, g.fn.Name)
			return
		}
		if origin.ValueKind() == ValueKindConst || !validPointerOriginType(origin.Type()) {
			g.v.addError("%s desde origen constante o no-puntero en @%s", op, g.fn.Name)
			return
		}
		temp, ok := origin.(*TempValue)
		if !ok {
			return
		}
		def, found := g.definition(temp.ID)
		if !found || def.index < 0 {
			return
		}
		switch inst := def.node.block.Instructions[def.index].(type) {
		case *LoadInst:
			prior := g.reachingLoads(nodes)[temp.ID]
			if prior == nil {
				return
			}
			origin = prior
		case *MoveInst:
			origin = inst.Src
		case *CastInst:
			origin = inst.Val
		case *CompareInst:
			g.v.addError("%s desde resultado de comparación en @%s", op, g.fn.Name)
			return
		case *UnaryInst:
			if inst.Op == OpNot || inst.Val.Type().IsFloat() {
				g.v.addError("%s desde operación unaria inválida en @%s", op, g.fn.Name)
				return
			}
			return
		case *BoxValueInst:
			g.v.addError("%s desde valor encapsulado en @%s", op, g.fn.Name)
			return
		case *BinaryInst:
			if inst.Left.Type().IsFloat() || inst.Right.Type().IsFloat() {
				g.v.addError("%s desde aritmética flotante en @%s", op, g.fn.Name)
				return
			}
			return
		default:
			return
		}
	}
}

// Conservative may-init dataflow check for non-escaping local alloca slots.
// Escaping slots (including TryCatchInst.CatchVarPtr and address-taken locals)
// are already excluded by LocalOnlySlots.
func (g *verificationGraph) verifyLocalSlotInit(nodes []*verificationNode) {
	slots := LocalOnlySlots(g.fn)
	if len(slots) == 0 {
		return
	}
	// Slot IDs may be sparse. Compact them once and propagate stores by
	// union. There are no kills in this may-init analysis, so each outgoing
	// set only grows. Reconstruct entry sets separately for instruction order.
	index := make(map[int]int, len(slots))
	for id := range slots {
		index[id] = len(index)
	}
	words := (len(slots) + 63) / 64
	out := make(map[*verificationNode][]uint64, len(nodes))
	bits := make([]uint64, words*len(nodes))
	for i, n := range nodes {
		row := bits[i*words : (i+1)*words]
		out[n] = row
		for _, use := range n.uses {
			pos, ok := index[use.value.ID]
			if !ok || use.index >= len(n.block.Instructions) {
				continue
			}
			if st, ok := n.block.Instructions[use.index].(*StoreInst); ok {
				if ptr, ok := st.Ptr.(*TempValue); ok && ptr.ID == use.value.ID {
					row[pos/64] |= uint64(1) << (pos % 64)
				}
			}
		}
	}
	merge := func(dst []uint64, n *verificationNode) bool {
		changed := false
		for _, pred := range n.pred {
			for w, value := range out[pred] {
				if value&^dst[w] != 0 {
					dst[w] |= value
					changed = true
				}
			}
		}
		return changed
	}
	for changed := true; changed; {
		changed = false
		for _, n := range nodes {
			if merge(out[n], n) {
				changed = true
			}
		}
	}
	reported := make(map[int]bool)
	cur := make([]uint64, words)
	for _, n := range nodes {
		clear(cur)
		merge(cur, n)
		for _, use := range n.uses {
			id := use.value.ID
			pos, tracked := index[id]
			if !tracked || use.index >= len(n.block.Instructions) {
				continue
			}
			switch inst := n.block.Instructions[use.index].(type) {
			case *StoreInst:
				if ptr, ok := inst.Ptr.(*TempValue); ok && ptr.ID == id {
					cur[pos/64] |= uint64(1) << (pos % 64)
				}
			case *LoadInst:
				if ptr, ok := inst.Ptr.(*TempValue); ok && ptr.ID == id && cur[pos/64]&(uint64(1)<<(pos%64)) == 0 && !reported[id] {
					reported[id] = true
					g.v.addError("lectura de slot local %s sin inicializar en %s de @%s", ptr, n.block.Label, g.fn.Name)
				}
			}
		}
	}
}
