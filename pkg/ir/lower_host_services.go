package ir

// lowerJossHostServiceCalls binds host-shaped API calls to their canonical
// Joss implementation when a module provides one. The platform-facing
// CallHostService instruction remains only for services without a Joss owner.
func (l *Lowerer) lowerJossHostServiceCalls() {
	if l.prog == nil {
		return
	}
	var rewrite func(*Function, []*BasicBlock)
	rewrite = func(fn *Function, blocks []*BasicBlock) {
		for _, block := range blocks {
			instructions := make([]Instruction, 0, len(block.Instructions))
			for _, instruction := range block.Instructions {
				var owner *Function
				var ownerCall CallHostServiceInst
				var classMethod string
				switch call := instruction.(type) {
				case *CallInst:
					if (call.Callee == "withCookie" || call.Callee == "WebResponse_withCookie") && l.prog.Functions[call.Callee] == nil {
						owner = l.prog.Functions["__joss_host_WebResponse_withCookie"]
						ownerCall = CallHostServiceInst{Dest: call.Dest, Args: call.Args}
					}
					if (call.Callee == "with" || call.Callee == "WebResponse_with") && l.prog.Functions[call.Callee] == nil {
						owner = l.prog.Functions["__joss_host_WebResponse_with"]
						ownerCall = CallHostServiceInst{Dest: call.Dest, Args: call.Args}
					}
				case *CallRuntimeInst:
					owner = l.prog.Functions["__joss_host_"+call.Func]
					ownerCall = CallHostServiceInst{Dest: call.Dest, Args: call.Args}
				case *CallBuiltinInst:
					switch call.BuiltinID {
					case "len":
						call.BuiltinID = "count"
					case "append":
						call.BuiltinID = "array_push"
					case "end":
						call.BuiltinID = "array_pop"
					}
					if call.BuiltinID == "__joss_http_check_middleware" {
						// Provide the native helper with a compiler-owned callback.
						// Source arguments cannot supply the function address.
						null := NewConstNull(PtrType(TypeVoid))
						args := []Value{null, null, null, null}
						if len(call.Args) >= 3 {
							copy(args[:3], call.Args[:3])
							if l.prog.Functions["__joss_http_redirect"] != nil {
								args[3] = NewConstFnPtr("__joss_http_redirect", PtrType(TypeVoid))
							}
						}
						call.Args = args
					}
					owner = l.prog.Functions["__joss_builtin_"+call.BuiltinID]
					if call.BuiltinID == "array_fill" && owner != nil {
						switch len(call.Args) {
						case 2:
							call.Args = append([]Value{NewConstInt(0, TypeI64)}, call.Args...)
						case 3:
							// Already in canonical order.
						default:
							// Invalid forms produce an empty array after argument evaluation.
							zero := NewConstInt(0, TypeI64)
							call.Args = []Value{zero, zero, zero}
						}
					}
					if call.BuiltinID == "json" && owner != nil && len(call.Args) == 2 {
						statusType := call.Args[1].Type().Kind
						if statusType == TypeKindMixed || statusType == TypeKindUnknown {
							status := fn.NewTemp(TypeI64, "json_status")
							instructions = append(instructions, &CallBuiltinInst{Dest: status, BuiltinID: "intval", Args: []Value{call.Args[1]}})
							call.Args = []Value{call.Args[0], status}
						}
					}
					if call.BuiltinID == "in_array" && len(call.Args) == 2 {
						array := call.Args[1].Type()
						if array.Kind == TypeKindArray && array.Elem != nil {
							var typedOwner string
							switch array.Elem.Kind {
							case TypeKindBool:
								typedOwner = "__joss_in_array_bool"
							case TypeKindF64:
								typedOwner = "__joss_in_array_float"
							}
							if typed := l.prog.Functions[typedOwner]; typed != nil {
								owner = typed
							}
						}
					}
					ownerCall = CallHostServiceInst{Dest: call.Dest, Args: call.Args}
				case *CallHostServiceInst:
					classMethod = call.ClassName + "_" + call.MethodName
					owner = l.prog.Functions["__joss_host_"+classMethod]
					if owner == nil {
						owner = l.prog.Functions["__joss_native_"+classMethod]
					}
					ownerCall = *call
					if call.ClassName == "Request" || (call.ClassName == "Window" && call.MethodName == "open") {
						// Static facade calls do not pass a receiver object.
						ownerCall.Recv = nil
					}
					if ownerCall.Recv != nil && len(ownerCall.Args) > 0 && ownerCall.Args[0] == ownerCall.Recv {
						ownerCall.Recv = nil
					}
				}
				if replacement, ok := hostServiceOwnerCall(fn, owner, &ownerCall); ok {
					instructions = append(instructions, replacement...)
					continue
				}
				if method := l.prog.Functions[classMethod]; method != nil {
					if args, ok := hostServiceOwnerArguments(method, &ownerCall); ok {
						instructions = append(instructions, &CallInst{Dest: ownerCall.Dest, Callee: classMethod, Args: args})
						continue
					}
				}
				if nested, ok := instruction.(*TryCatchInst); ok {
					rewrite(fn, nested.TryBlocks)
					rewrite(fn, nested.CatchBlocks)
				}
				instructions = append(instructions, instruction)
			}
			block.Instructions = instructions
		}
	}
	for _, fn := range l.prog.Functions {
		rewrite(fn, fn.Blocks)
	}
}

// hostServiceOwnerMatches prevents a same-named Joss function from silently
// changing a platform service's ABI or value semantics. Instance receivers
// are passed as the first source argument; static services have no receiver.
func hostServiceOwnerMatches(owner *Function, call *CallHostServiceInst) bool {
	_, ok := hostServiceOwnerArguments(owner, call)
	return ok
}

func hostServiceOwnerArguments(owner *Function, call *CallHostServiceInst) ([]Value, bool) {
	if owner == nil || call == nil {
		return nil, false
	}
	args := make([]Value, 0, len(call.Args)+1)
	if call.Recv != nil {
		args = append(args, call.Recv)
	}
	args = append(args, call.Args...)
	if len(args) > len(owner.Params) {
		return nil, false
	}
	for index, arg := range args {
		if arg == nil || !hostServiceArgumentMatches(owner.Params[index].Type(), arg.Type()) {
			return nil, false
		}
	}
	for index := len(args); index < len(owner.Params); index++ {
		if index >= len(owner.DefaultArgs) || owner.DefaultArgs[index] == nil {
			return nil, false
		}
		defaultValue := owner.DefaultArgs[index]
		if !hostServiceArgumentMatches(owner.Params[index].Type(), defaultValue.Type()) {
			return nil, false
		}
		args = append(args, defaultValue)
	}
	if call.Dest == nil {
		return args, owner.ReturnType.Kind == TypeKindVoid
	}
	return args, owner.ReturnType.Equal(call.Dest.Type())
}

func hostServiceArgumentMatches(parameter, argument Type) bool {
	return parameter.Kind == TypeKindMixed || parameter.Equal(argument)
}

// hostServiceOwnerCall adapts arguments and results at the call boundary when
// a pure-Joss owner has compatible but non-identical static types.
func hostServiceOwnerCall(fn *Function, owner *Function, call *CallHostServiceInst) ([]Instruction, bool) {
	if owner == nil || call == nil {
		return nil, false
	}
	rawArgs := make([]Value, 0, len(call.Args)+1)
	if call.Recv != nil {
		rawArgs = append(rawArgs, call.Recv)
	}
	rawArgs = append(rawArgs, call.Args...)
	if len(rawArgs) > len(owner.Params) {
		return nil, false
	}
	args := make([]Value, 0, len(owner.Params))
	var preInsts []Instruction
	for index, arg := range rawArgs {
		if arg == nil {
			return nil, false
		}
		paramType := owner.Params[index].Type()
		if paramType.Kind == TypeKindMixed && isScalarBoxedKind(arg.Type().Kind) {
			boxed := fn.NewTemp(TypeMixed, "host_arg")
			preInsts = append(preInsts, scalarToMixed(boxed, arg))
			args = append(args, boxed)
			continue
		}
		if hostServiceArgumentMatches(paramType, arg.Type()) {
			args = append(args, arg)
			continue
		}
		if !hostServiceArrayErasure(paramType, arg.Type()) {
			return nil, false
		}
		casted := fn.NewTemp(paramType, "host_arg")
		preInsts = append(preInsts, &CastInst{Dest: casted, Val: arg, TargetType: paramType})
		args = append(args, casted)
	}
	for index := len(rawArgs); index < len(owner.Params); index++ {
		if index >= len(owner.DefaultArgs) || owner.DefaultArgs[index] == nil {
			return nil, false
		}
		defaultValue := owner.DefaultArgs[index]
		paramType := owner.Params[index].Type()
		if !hostServiceArgumentMatches(paramType, defaultValue.Type()) {
			return nil, false
		}
		args = append(args, defaultValue)
	}
	callDest := call.Dest
	var adaptResult Instruction
	switch {
	case callDest == nil && owner.ReturnType.Kind != TypeKindVoid:
		callDest = fn.NewTemp(owner.ReturnType, "host_discard")
	case callDest != nil && callDest.Type().Kind == TypeKindMixed && isScalarBoxedKind(owner.ReturnType.Kind):
		// An untagged zero returned by a typed owner would appear as null.
		// Preserve the declared ABI, then tag the result exactly once.
		callDest = fn.NewTemp(owner.ReturnType, "host_ret")
		adaptResult = scalarToMixed(call.Dest, callDest)
	case callDest != nil && !owner.ReturnType.Equal(callDest.Type()):
		if !hostServiceArrayErasure(callDest.Type(), owner.ReturnType) && !hostServicePointerCompat(callDest.Type(), owner.ReturnType) {
			return nil, false
		}
		callDest = fn.NewTemp(owner.ReturnType, "host_ret")
		adaptResult = &CastInst{Dest: call.Dest, Val: callDest, TargetType: call.Dest.Type()}
	}
	replacement := append(preInsts, &CallInst{Dest: callDest, Callee: owner.Name, Args: args})
	if adaptResult != nil {
		replacement = append(replacement, adaptResult)
	}
	return replacement, true
}

// Erasing an array's element type preserves the runtime pointer and layout.
func hostServiceArrayErasure(destination, source Type) bool {
	return destination.Kind == TypeKindArray && destination.Elem == nil && source.Kind == TypeKindArray
}

// Pointer-backed host facade types (e.g. WebResponse) share i8* representation with string/mixed.
func hostServicePointerCompat(destination, source Type) bool {
	isPtrLike := func(t Type) bool {
		return t.Kind == TypeKindString || t.Kind == TypeKindMixed || t.Kind == TypeKindPtr || t.Kind == TypeKindStruct
	}
	return isPtrLike(destination) && isPtrLike(source)
}
