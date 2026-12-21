package ir

import (
	"fmt"
	"math"
	"reflect"
	"strings"
)

// IRVerifier valida la consistencia estructural del programa en IR.
type IRVerifier struct {
	errors []string
}

func NewVerifier() *IRVerifier {
	return &IRVerifier{errors: make([]string, 0)}
}

func (v *IRVerifier) Verify(prog *Program) error {
	v.errors = nil
	if prog == nil {
		return fmt.Errorf("verifier: programa nil")
	}

	v.verifyLayouts(prog)
	for fnName, fn := range prog.Functions {
		if fn == nil {
			v.addError("función %q es nil", fnName)
			continue
		}
		v.verifyFunction(prog, fn)
	}

	if len(v.errors) > 0 {
		return fmt.Errorf("verifier: errores detectados:\n  - %s", strings.Join(v.errors, "\n  - "))
	}
	return nil
}

// An IR interface can contain a typed nil. Never call its methods before
// checking both forms of nil, including inside a nested exception region.
func nilIR(x any) bool {
	return x == nil || (reflect.ValueOf(x).Kind() == reflect.Pointer && reflect.ValueOf(x).IsNil())
}

func (v *IRVerifier) verifyFunction(prog *Program, fn *Function) {
	if fn.EntryBlock == nil {
		v.addError("función @%s no tiene entry block", fn.Name)
		return
	}
	if len(fn.Blocks) == 0 || fn.Blocks[0] != fn.EntryBlock {
		v.addError("función @%s no empieza en su entry block", fn.Name)
		return
	}
	if !validIRType(fn.ReturnType) {
		v.addError("tipo de retorno inválido en @%s", fn.Name)
		return
	}
	for idx, param := range fn.Params {
		if param == nil || param.Index != idx || !validIRType(param.Type()) {
			v.addError("parámetro %d inválido en @%s", idx, fn.Name)
			return
		}
	}
	g := newVerificationGraph(v, prog, fn)
	startErrors := len(v.errors)
	g.region(fn.Blocks, nil, nil, false)
	if len(v.errors) == startErrors {
		g.verifyDominance()
	}
}

func (v *IRVerifier) verifyTerminator(fn *Function, block *BasicBlock) {
	term := block.Terminator
	if nilIR(term) {
		v.addError("bloque %s en @%s carece de terminador", block.Label, fn.Name)
		return
	}
	switch t := term.(type) {
	case *ReturnTerminator:
		if t.Val == nil {
			if fn.ReturnType.Kind != TypeKindVoid {
				v.addError("función @%s declara retorno %s pero tiene return void en %s", fn.Name, fn.ReturnType.Kind, block.Label)
			}
		} else if nilIR(t.Val) || fn.ReturnType.Kind == TypeKindVoid {
			v.addError("función @%s tiene retorno inválido en %s", fn.Name, block.Label)
		}
	case *BranchTerminator:
		if nilIR(t.Cond) || t.Cond.Type().Kind != TypeKindBool {
			v.addError("branch en bloque %s de @%s requiere condición bool", block.Label, fn.Name)
		}
	case *JumpTerminator, *UnreachableTerminator:
	default:
		v.addError("terminador desconocido %T en @%s", term, fn.Name)
	}
}

func validCallArgValue(val Value) bool {
	return !nilIR(val) && validIRType(val.Type()) && val.Type().Kind != TypeKindVoid
}

func (v *IRVerifier) verifyInstruction(prog *Program, fn *Function, block *BasicBlock, inst Instruction) {
	if nilIR(inst) {
		v.addError("instrucción nil en bloque %s de @%s", block.Label, fn.Name)
		return
	}

	if _, term := inst.(Terminator); term {
		v.addError("terminador interno en bloque %s de @%s", block.Label, fn.Name)
		return
	}
	for _, op := range inst.Operands() {
		if nilIR(op) {
			v.addError("operando nil en %T en bloque %s de @%s", inst, block.Label, fn.Name)
			return
		}
	}
	switch inst.(type) {
	case *MoveInst, *AllocaInst, *LoadInst, *BinaryInst, *UnaryInst, *CompareInst, *CastInst,
		*BoxValueInst, *UnboxValueInst, *NewArrayInst, *ArrayGetInst, *NewMapInst, *MapGetInst:
		if inst.Result() == nil {
			v.addError("destino nil en %T en bloque %s de @%s", inst, block.Label, fn.Name)
			return
		}
	}
	switch i := inst.(type) {
	case *ThrowInst:
	// Their complete structural contract is covered by the generic checks.
	case *MoveInst:
		v.verifyMove(prog, fn, i)
	case *BoxValueInst:
		if i.Dest == nil || nilIR(i.Val) || !validIRType(i.Dest.Type()) || !validIRType(i.Val.Type()) ||
			i.Dest.Type().Kind == TypeKindVoid || i.Val.Type().Kind == TypeKindVoid {
			v.addError("box_value con operandos o tipos inválidos en @%s", fn.Name)
		}
	case *UnboxValueInst:
		if i.Dest == nil || nilIR(i.Val) || !validIRType(i.Dest.Type()) || !validIRType(i.Val.Type()) ||
			i.Dest.Type().Kind == TypeKindVoid || i.Val.Type().Kind == TypeKindVoid {
			v.addError("unbox_value con operandos o tipos inválidos en @%s", fn.Name)
		}
	case *NewArrayInst:
		if i.Dest == nil || !validIRType(i.Dest.Type()) || i.Dest.Type().Kind == TypeKindVoid || !validIRType(i.ElemType) {
			v.addError("new_array con destino o tipo de elemento inválido en @%s", fn.Name)
			return
		}
		if int64(len(i.Elements)) > math.MaxInt32/8 {
			v.addError("new_array excede límite de elementos en @%s", fn.Name)
			return
		}
		for _, elem := range i.Elements {
			if nilIR(elem) || !validIRType(elem.Type()) || elem.Type().Kind == TypeKindVoid {
				v.addError("new_array con elemento inválido en @%s", fn.Name)
				return
			}
		}
	case *ArrayGetInst:
		if i.Dest == nil || nilIR(i.Array) || nilIR(i.Index) ||
			!validIRType(i.Dest.Type()) || !validIRType(i.Array.Type()) || !validIRType(i.Index.Type()) ||
			i.Dest.Type().Kind == TypeKindVoid || i.Array.Type().Kind == TypeKindVoid || i.Index.Type().Kind == TypeKindVoid {
			v.addError("array_get con operandos o tipos inválidos en @%s", fn.Name)
		}
	case *ArraySetInst:
		if nilIR(i.Val) || nilIR(i.Array) || nilIR(i.Index) ||
			!validIRType(i.Val.Type()) || !validIRType(i.Array.Type()) || !validIRType(i.Index.Type()) ||
			i.Val.Type().Kind == TypeKindVoid || i.Array.Type().Kind == TypeKindVoid || i.Index.Type().Kind == TypeKindVoid {
			v.addError("array_set con operandos o tipos inválidos en @%s", fn.Name)
		}
	case *NewMapInst:
		if i.Dest == nil || !validIRType(i.Dest.Type()) || i.Dest.Type().Kind == TypeKindVoid {
			v.addError("new_map con destino inválido en @%s", fn.Name)
			return
		}
		if int64(len(i.Pairs)) > math.MaxInt32/16 {
			v.addError("new_map excede límite de pares en @%s", fn.Name)
			return
		}
		for _, pair := range i.Pairs {
			if nilIR(pair[0]) || nilIR(pair[1]) || !validIRType(pair[0].Type()) || !validIRType(pair[1].Type()) ||
				pair[0].Type().Kind == TypeKindVoid || pair[1].Type().Kind == TypeKindVoid {
				v.addError("new_map con par clave/valor inválido en @%s", fn.Name)
				return
			}
		}
	case *MapGetInst:
		if i.Dest == nil || nilIR(i.Map) || nilIR(i.Key) ||
			!validIRType(i.Dest.Type()) || !validIRType(i.Map.Type()) || !validIRType(i.Key.Type()) ||
			i.Dest.Type().Kind == TypeKindVoid || i.Map.Type().Kind == TypeKindVoid || i.Key.Type().Kind == TypeKindVoid {
			v.addError("map_get con operandos o tipos inválidos en @%s", fn.Name)
		}
	case *MapSetInst:
		if nilIR(i.Val) || nilIR(i.Map) || nilIR(i.Key) ||
			!validIRType(i.Val.Type()) || !validIRType(i.Map.Type()) || !validIRType(i.Key.Type()) ||
			i.Val.Type().Kind == TypeKindVoid || i.Map.Type().Kind == TypeKindVoid || i.Key.Type().Kind == TypeKindVoid {
			v.addError("map_set con operandos o tipos inválidos en @%s", fn.Name)
		}
	case *MapDeleteInst:
		if nilIR(i.Map) || nilIR(i.Key) ||
			!validIRType(i.Map.Type()) || !validIRType(i.Key.Type()) ||
			i.Map.Type().Kind == TypeKindVoid || i.Key.Type().Kind == TypeKindVoid {
			v.addError("map_delete con operandos o tipos inválidos en @%s", fn.Name)
		}
	case *CallInst:
		v.verifyCall(prog, fn, i)
	case *CallRuntimeInst:
		if i.Func == "" {
			v.addError("call_runtime sin nombre en @%s", fn.Name)
		}
		if i.Dest != nil && !validIRType(i.Dest.Type()) {
			v.addError("call_runtime con destino inválido en @%s", fn.Name)
		}
		for _, arg := range i.Args {
			if !validCallArgValue(arg) {
				v.addError("call_runtime %q con argumento inválido en @%s", i.Func, fn.Name)
				break
			}
		}
	case *CastInst:
		if nilIR(i.Val) || !validIRType(i.Val.Type()) || !validIRType(i.TargetType) || !validIRType(i.Dest.Type()) || !i.Dest.Type().Equal(i.TargetType) {
			v.addError("cast con tipo de destino incompatible en @%s", fn.Name)
			return
		}
		srcKind, dstKind := i.Val.Type().Kind, i.TargetType.Kind
		if srcKind == TypeKindVoid || dstKind == TypeKindVoid {
			v.addError("cast desde o hacia void en @%s", fn.Name)
		} else if (srcKind == TypeKindStruct) != (dstKind == TypeKindStruct) {
			v.addError("cast inválido entre struct y escalar/puntero en @%s (%s -> %s)", fn.Name, srcKind, dstKind)
		}
	case *AllocaInst:
		if !validIRType(i.AllocType) || i.AllocType.Kind == TypeKindVoid || !validIRType(i.Dest.Type()) || !i.Dest.Type().Equal(PtrType(i.AllocType)) {
			v.addError("alloca incompatible con su destino en @%s", fn.Name)
		}
	case *BinaryInst:
		v.verifyBinary(fn, i)
	case *UnaryInst:
		if i.Dest == nil || nilIR(i.Val) || !validIRType(i.Dest.Type()) || !validIRType(i.Val.Type()) {
			v.addError("operación unaria %q con operandos inválidos en @%s", i.Op, fn.Name)
			return
		}
		switch i.Op {
		case OpNot:
			if i.Val.Type().Kind != TypeKindBool || i.Dest.Type().Kind != TypeKindBool {
				v.addError("negación lógica requiere entrada y resultado bool en @%s", fn.Name)
			}
		case OpNeg:
			switch i.Val.Type().Kind {
			case TypeKindVoid, TypeKindBool, TypeKindString, TypeKindPtr, TypeKindStruct, TypeKindArray, TypeKindFunc:
				v.addError("negación aritmética con tipo inválido %s en @%s", i.Val.Type().Kind, fn.Name)
			}
		default:
			v.addError("operación unaria inválida %q en @%s", i.Op, fn.Name)
		}
	case *CompareInst:
		if i.Dest == nil || nilIR(i.Left) || nilIR(i.Right) || !validIRType(i.Left.Type()) || !validIRType(i.Right.Type()) ||
			i.Left.Type().Kind == TypeKindVoid || i.Right.Type().Kind == TypeKindVoid {
			v.addError("comparación %q con operandos inválidos en @%s", i.Op, fn.Name)
			return
		}
		switch i.Op {
		case OpCmpEq, OpCmpNe, OpCmpLt, OpCmpLe, OpCmpGt, OpCmpGe:
			if i.Dest.Type().Kind != TypeKindBool {
				v.addError("comparación sin resultado bool en @%s", fn.Name)
			}
		case OpSpaceship:
			if !i.Dest.Type().IsInteger() {
				v.addError("comparación sin resultado entero en @%s", fn.Name)
			}
		default:
			v.addError("comparación inválida %q en @%s", i.Op, fn.Name)
		}
	case *StoreInst:
		v.verifyAccess(prog, fn, i.Ptr, i.Val.Type(), true)
	case *LoadInst:
		v.verifyAccess(prog, fn, i.Ptr, i.Dest.Type(), false)
	case *GlobalLoadInst:
		if i.Dest == nil || i.GlobalName == "" || prog.Globals[i.GlobalName] == nil {
			v.addError("global_load en %s tiene destino o global inválido %q", block.Label, i.GlobalName)
			return
		}
		g := prog.Globals[i.GlobalName]
		if !validIRType(i.Dest.Type()) || (!compatibleWord(g.Type, i.Dest.Type()) && !inheritedObject(prog, g.Type, i.Dest.Type())) {
			v.addError("global_load @%s con tipo incompatible (%s vs %s) en @%s", i.GlobalName, g.Type.Kind, i.Dest.Type().Kind, fn.Name)
		}
	case *GlobalStoreInst:
		if i.GlobalName == "" || prog.Globals[i.GlobalName] == nil || nilIR(i.Val) || !validIRType(i.Val.Type()) || i.Val.Type().Kind == TypeKindVoid {
			v.addError("global_store en %s tiene global inválido %q", block.Label, i.GlobalName)
			return
		}
		g := prog.Globals[i.GlobalName]
		if !compatibleWord(g.Type, i.Val.Type()) && !inheritedObject(prog, g.Type, i.Val.Type()) {
			v.addError("global_store @%s con tipo incompatible (%s vs %s) en @%s", i.GlobalName, g.Type.Kind, i.Val.Type().Kind, fn.Name)
		}
	case *ExternCallInst:
		v.verifyExtern(fn, i)
		if i.Symbol == "" {
			v.addError("extern_call en %s tiene símbolo vacío", block.Label)
		}
	case *NewObjectInst:
		if i.Dest == nil || i.ClassName == "" {
			v.addError("new_object en %s tiene destino o nombre de clase inválido", block.Label)
		}
	case *LoadFieldInst:
		if i.Dest == nil || i.FieldName == "" {
			v.addError("load_field en %s tiene operandos inválidos", block.Label)
		} else {
			v.verifyStructField(prog, i.Obj, i.FieldName, false)
		}
	case *StoreFieldInst:
		if i.FieldName == "__joss_cls" {
			v.addError("cabecera de objeto inmutable en %s", block.Label)
		} else if i.FieldName == "" || nilIR(i.Val) || !validIRType(i.Val.Type()) || i.Val.Type().Kind == TypeKindVoid {
			v.addError("store_field en %s tiene operandos inválidos", block.Label)
		} else {
			v.verifyStructField(prog, i.Obj, i.FieldName, true)
		}
	case *TryCatchInst:
		if i.CatchVar == "" {
			v.addError("try_catch en %s tiene nombre de variable catch vacío", block.Label)
		}
	case *CallBuiltinInst:
		// The native wait routine dereferences its argument. Dynamic values
		// must pass through the checked Future lookup during lowering.
		if i.BuiltinID == "await" && (len(i.Args) != 1 || !validCallArgValue(i.Args[0]) ||
			!i.Args[0].Type().Equal(PtrType(StructType("Future", nil)))) {
			v.addError("await requiere un Future en @%s", fn.Name)
		}
		if i.BuiltinID == "" {
			v.addError("call_builtin en %s tiene ID vacío", block.Label)
		}
		for _, arg := range i.Args {
			if !validCallArgValue(arg) {
				v.addError("call_builtin %q con argumento inválido en @%s", i.BuiltinID, fn.Name)
				break
			}
		}
	case *CallPrimitiveMethodInst:
		if i.TypeKind == "" || i.MethodName == "" || nilIR(i.Recv) || !validIRType(i.Recv.Type()) || i.Recv.Type().Kind == TypeKindVoid {
			v.addError("call_primitive en %s tiene operandos inválidos", block.Label)
		}
		for _, arg := range i.Args {
			if !validCallArgValue(arg) {
				v.addError("call_primitive %s.%s con argumento inválido en @%s", i.TypeKind, i.MethodName, fn.Name)
				break
			}
		}
	case *CallHostServiceInst:
		if i.ClassName == "" || i.MethodName == "" {
			v.addError("call_host en %s tiene operandos inválidos", block.Label)
		}
		if i.Recv != nil && (!validIRType(i.Recv.Type()) || i.Recv.Type().Kind == TypeKindVoid) {
			v.addError("call_host %s::%s con receptor inválido en @%s", i.ClassName, i.MethodName, fn.Name)
		}
		for _, arg := range i.Args {
			if !validCallArgValue(arg) {
				v.addError("call_host %s::%s con argumento inválido en @%s", i.ClassName, i.MethodName, fn.Name)
				break
			}
		}
	case *CallIndirectInst:
		if nilIR(i.CalleeVal) || !validIRType(i.CalleeVal.Type()) {
			v.addError("call_indirect en %s tiene callee nulo", block.Label)
			return
		}
		switch i.CalleeVal.Type().Kind {
		case TypeKindVoid, TypeKindBool, TypeKindF32, TypeKindF64, TypeKindDecimal:
			v.addError("call_indirect con callee inválido %s en @%s", i.CalleeVal.Type().Kind, fn.Name)
		}
		for _, arg := range i.Args {
			if !validCallArgValue(arg) {
				v.addError("call_indirect con argumento inválido en @%s", fn.Name)
				break
			}
		}
	default:
		v.addError("instrucción desconocida %T en @%s", inst, fn.Name)
	}
}

func (v *IRVerifier) verifyMove(prog *Program, fn *Function, i *MoveInst) {
	if i.Dest == nil || nilIR(i.Src) {
		v.addError("move con operando nil en @%s", fn.Name)
		return
	}
	dstType := i.Dest.Type()
	srcType := i.Src.Type()
	if !validIRType(dstType) || !validIRType(srcType) || dstType.Kind == TypeKindVoid || srcType.Kind == TypeKindVoid {
		v.addError("move con tipo inválido en @%s (%s <- %s)", fn.Name, dstType.Kind, srcType.Kind)
		return
	}
	if !compatibleMove(prog, dstType, srcType) {
		v.addError("move incompatible en @%s (%s <- %s)", fn.Name, dstType.Kind, srcType.Kind)
	}
}

func compatibleMove(prog *Program, dst, src Type) bool {
	if compatibleWord(dst, src) || inheritedObject(prog, dst, src) {
		return true
	}
	// ABI bit reinterpretation between float and integer slots.
	if (dst.IsFloat() && src.IsInteger()) || (dst.IsInteger() && src.IsFloat()) {
		return true
	}
	return false
}

func (v *IRVerifier) verifyBinary(fn *Function, i *BinaryInst) {
	if i.Dest == nil || nilIR(i.Left) || nilIR(i.Right) {
		v.addError("operación binaria %q con operando nil en @%s", i.Op, fn.Name)
		return
	}
	if !validIRType(i.Dest.Type()) || !validIRType(i.Left.Type()) || !validIRType(i.Right.Type()) {
		v.addError("operación binaria %q con tipo inválido en @%s", i.Op, fn.Name)
		return
	}
	switch i.Op {
	case OpAdd, OpSub, OpMul, OpDiv, OpMod, OpAnd, OpOr, OpXor, OpShl, OpShr:
	default:
		v.addError("operación binaria inválida %q en @%s", i.Op, fn.Name)
		return
	}
	if !validBinaryType(i.Op, i.Left.Type()) || !validBinaryType(i.Op, i.Right.Type()) || !validBinaryType(i.Op, i.Dest.Type()) {
		v.addError("operación binaria %q con tipo incompatible en @%s (%s, %s -> %s)", i.Op, fn.Name, i.Left.Type().Kind, i.Right.Type().Kind, i.Dest.Type().Kind)
	}
}

func validBinaryType(op Opcode, t Type) bool {
	if t.IsInteger() {
		return true
	}
	switch t.Kind {
	case TypeKindMixed, TypeKindUnknown, TypeKindUnion:
		return true
	case TypeKindF32, TypeKindF64, TypeKindDecimal:
		return op == OpAdd || op == OpSub || op == OpMul || op == OpDiv || op == OpMod
	case TypeKindBool:
		return op == OpAnd || op == OpOr || op == OpXor
	case TypeKindString:
		return op == OpAdd
	case TypeKindPtr:
		return op == OpAdd || op == OpSub || op == OpAnd || op == OpOr || op == OpXor
	default:
		return false
	}
}

func (v *IRVerifier) addError(format string, args ...interface{}) {
	v.errors = append(v.errors, fmt.Sprintf(format, args...))
}
