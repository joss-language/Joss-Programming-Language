package ir

import "testing"

func TestPruneUnreachableFunctionsKeepsABIPrefixedRouteHandler(t *testing.T) {
	program := NewProgram("route_handler")
	mainFn := NewFunction("main", TypeI64)
	mainFn.EntryBlock.AddInstruction(&CallInst{Callee: "fn_HomeController_index"})
	mainFn.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	program.AddFunction(mainFn)

	handler := NewFunction("HomeController_index", TypeVoid)
	handler.EntryBlock.SetTerminator(&ReturnTerminator{})
	program.AddFunction(handler)

	(&Lowerer{prog: program}).PruneUnreachableFunctions()
	if program.Functions["HomeController_index"] == nil {
		t.Fatal("DFE removed the canonical route handler referenced through fn_ ABI name")
	}
}

func TestRuntimeShutdownIsInjectedBeforeEveryMainReturn(t *testing.T) {
	program := NewProgram("shutdown")
	shutdown := NewFunction("__joss_runtime_shutdown", TypeVoid)
	shutdown.EntryBlock.SetTerminator(&ReturnTerminator{})
	program.AddFunction(shutdown)

	mainFn := NewFunction("main", TypeI64)
	mainFn.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	second := mainFn.NewBlock("early_return")
	second.SetTerminator(&ReturnTerminator{Val: NewConstInt(1, TypeI64)})
	program.AddFunction(mainFn)

	lowerer := &Lowerer{prog: program}
	lowerer.injectRuntimeShutdownCalls()
	lowerer.injectRuntimeShutdownCalls()
	lowerer.PruneUnreachableFunctions()
	if program.Functions["__joss_runtime_shutdown"] == nil {
		t.Fatal("IR reachability pruning removed the shutdown hook after main was wired to it")
	}
	for _, block := range mainFn.Blocks {
		if len(block.Instructions) != 1 {
			t.Fatalf("shutdown hook must be inserted exactly once in %s: %#v", block.Label, block.Instructions)
		}
		call, ok := block.Instructions[0].(*CallInst)
		if !ok || call.Callee != "__joss_runtime_shutdown" {
			t.Fatalf("main return in %s is not preceded by shutdown: %#v", block.Label, block.Instructions[0])
		}
	}
}

func TestHostServiceOwnerBindingRequiresMatchingCallContract(t *testing.T) {
	program := NewProgram("owner_contract")
	owner := NewFunction("__joss_host_System_log", TypeVoid)
	owner.AddParam("value", TypeMixed)
	program.Functions[owner.Name] = owner

	main := NewFunction("main", TypeI64)
	main.EntryBlock.AddInstruction(&CallHostServiceInst{
		ClassName: "System", MethodName: "log", Args: []Value{NewConstString("ok")},
	})
	main.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	program.Functions[main.Name] = main

	(&Lowerer{prog: program}).lowerJossHostServiceCalls()
	call, ok := main.EntryBlock.Instructions[0].(*CallInst)
	if !ok || call.Callee != owner.Name || len(call.Args) != 1 || call.Args[0].Type().Kind != TypeKindString {
		t.Fatalf("compatible service owner was not bound with the source argument: %#v", main.EntryBlock.Instructions[0])
	}

	wrongArity := NewFunction("__joss_host_Test_ping", TypeVoid)
	wrongArity.AddParam("value", TypeI64)
	program.Functions[wrongArity.Name] = wrongArity
	arityCall := &CallHostServiceInst{ClassName: "Test", MethodName: "ping"}
	if hostServiceOwnerMatches(wrongArity, arityCall) {
		t.Fatal("owner with a mismatched argument count must not replace a host service")
	}

	wrongResult := NewFunction("__joss_host_Test_count", TypeI64)
	resultCall := &CallHostServiceInst{
		Dest: &TempValue{ID: 0, ValueType: TypeBool}, ClassName: "Test", MethodName: "count",
	}
	if hostServiceOwnerMatches(wrongResult, resultCall) {
		t.Fatal("owner with a mismatched return type must not replace a host service")
	}
}

func TestRuntimeProductShimBindsMatchingJossOwner(t *testing.T) {
	program := NewProgram("auth_owner")
	owner := NewFunction("__joss_host_Auth_enabledSocialProviders", ArrayType(TypeString))
	program.Functions[owner.Name] = owner

	main := NewFunction("main", TypeI64)
	dest := main.NewTemp(ArrayType(TypeString), "providers")
	main.EntryBlock.AddInstruction(&CallRuntimeInst{
		Dest: dest, Func: "Auth_enabledSocialProviders",
	})
	main.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	program.Functions[main.Name] = main

	(&Lowerer{prog: program}).lowerJossHostServiceCalls()
	call, ok := main.EntryBlock.Instructions[0].(*CallInst)
	if !ok || call.Callee != owner.Name || len(call.Args) != 0 {
		t.Fatalf("runtime product shim was not rebound to its Joss owner: %#v", main.EntryBlock.Instructions[0])
	}
}

func TestLowererPreservesExplicitMixedType(t *testing.T) {
	lowerer := NewLowerer(nil, nil)
	if got := lowerer.mapType("mixed"); !got.Equal(TypeMixed) {
		t.Fatalf("source mixed type lowered to %s, want %s", got, TypeMixed)
	}
	if got := lowerer.mapType("unknown"); !got.Equal(TypeUnknown) {
		t.Fatalf("unknown source type lowered to %s, want %s", got, TypeUnknown)
	}
	if got, want := lowerer.mapType("array<string>"), ArrayType(TypeString); !got.Equal(want) {
		t.Fatalf("typed string array lowered to %s, want %s", got, want)
	}
	if got, want := lowerer.mapType("array<array<int>>"), ArrayType(ArrayType(TypeI64)); !got.Equal(want) {
		t.Fatalf("nested typed array lowered to %s, want %s", got, want)
	}
}

func TestHostServiceOwnerBindingPassesInstanceReceiver(t *testing.T) {
	program := NewProgram("owner_receiver")
	owner := NewFunction("__joss_host_Session_get", TypeMixed)
	owner.AddParam("session", TypeI64)
	owner.AddParam("key", TypeString)
	program.Functions[owner.Name] = owner

	receiver := NewConstInt(7, TypeI64)
	call := &CallHostServiceInst{
		Dest: &TempValue{ID: 0, ValueType: TypeMixed}, ClassName: "Session", MethodName: "get",
		Recv: receiver, Args: []Value{NewConstString("user_id")},
	}
	main := NewFunction("main", TypeI64)
	main.EntryBlock.AddInstruction(call)
	main.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	program.Functions[main.Name] = main

	(&Lowerer{prog: program}).lowerJossHostServiceCalls()
	rewritten, ok := main.EntryBlock.Instructions[0].(*CallInst)
	if !ok || rewritten.Callee != owner.Name || len(rewritten.Args) != 2 || rewritten.Args[0] != receiver {
		t.Fatalf("receiver was not preserved as the first Joss owner argument: %#v", main.EntryBlock.Instructions[0])
	}
}

func TestRequestFacadeOwnerDropsCompatibilityReceiver(t *testing.T) {
	program := NewProgram("request_owner_receiver")
	mapType := PtrType(StructType("map", nil))
	arrayType := Type{Kind: TypeKindArray}
	owner := NewFunction("__joss_host_Request_except", mapType)
	owner.AddParam("excluded", TypeMixed)
	program.Functions[owner.Name] = owner

	receiver := NewConstInt(7, TypeI64)
	main := NewFunction("main", TypeI64)
	arrayArg := main.AddParam("excluded", arrayType)
	call := &CallHostServiceInst{
		Dest: &TempValue{ID: 0, ValueType: mapType}, ClassName: "Request", MethodName: "except",
		Recv: receiver, Args: []Value{arrayArg},
	}
	main.EntryBlock.AddInstruction(call)
	main.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	program.Functions[main.Name] = main

	(&Lowerer{prog: program}).lowerJossHostServiceCalls()
	rewritten, ok := main.EntryBlock.Instructions[0].(*CallInst)
	if !ok || rewritten.Callee != owner.Name || len(rewritten.Args) != 1 || rewritten.Args[0] != call.Args[0] {
		t.Fatalf("request compatibility receiver was not omitted for its context-backed owner: %#v", main.EntryBlock.Instructions[0])
	}
}

func TestHostServiceOwnerBindingUsesConstantOptionalDefault(t *testing.T) {
	owner := NewFunction("__joss_host_System_now", TypeString)
	owner.AddParam("days", TypeI64)
	owner.DefaultArgs = []Value{NewConstInt(0, TypeI64)}

	call := &CallHostServiceInst{
		Dest: &TempValue{ID: 0, ValueType: TypeString}, ClassName: "System", MethodName: "now",
	}
	args, ok := hostServiceOwnerArguments(owner, call)
	if !ok || len(args) != 1 {
		t.Fatalf("optional Joss owner default was not accepted: args=%v, ok=%v", args, ok)
	}
	if got, ok := args[0].(*ConstInt); !ok || got.Val != 0 {
		t.Fatalf("owner default argument = %v, want integer zero", args[0])
	}
}

func TestBuiltinOwnerAdaptsOnlyCompatibleArguments(t *testing.T) {
	program := NewProgram("builtin_owner")
	owner := NewFunction("__joss_builtin_probe", TypeI64)
	owner.AddParam("items", Type{Kind: TypeKindArray})
	owner.AddParam("value", TypeMixed)
	program.Functions[owner.Name] = owner

	main := NewFunction("main", TypeI64)
	items := main.AddParam("items", ArrayType(TypeI64))
	valid := &CallBuiltinInst{
		BuiltinID: "probe", Dest: main.NewTemp(TypeI64, "result"),
		Args: []Value{items, NewConstInt(42, TypeI64)},
	}
	invalid := &CallBuiltinInst{
		BuiltinID: "probe", Dest: main.NewTemp(TypeI64, "invalid"),
		Args: []Value{NewConstString("not an array"), items},
	}
	main.EntryBlock.AddInstruction(valid)
	main.EntryBlock.AddInstruction(invalid)
	main.EntryBlock.SetTerminator(&ReturnTerminator{Val: valid.Dest})
	program.Functions[main.Name] = main

	(&Lowerer{prog: program}).lowerJossHostServiceCalls()
	instructions := main.EntryBlock.Instructions
	if len(instructions) != 4 || instructions[3] != invalid {
		t.Fatalf("expected two adaptations, a Joss call and the incompatible builtin: %v", instructions)
	}
	cast, castOK := instructions[0].(*CastInst)
	box, boxOK := instructions[1].(*BoxValueInst)
	call, callOK := instructions[2].(*CallInst)
	if !castOK || !boxOK || !callOK || cast.Val != items || !cast.TargetType.Equal(owner.Params[0].Type()) ||
		box.Val != valid.Args[1] || call.Callee != owner.Name || call.Dest != valid.Dest ||
		call.Args[0] != cast.Dest || call.Args[1] != box.Dest {
		t.Fatalf("wrong owner call adaptations: %v", instructions)
	}
}

func TestBuiltinJSONBindsWithDynamicStatus(t *testing.T) {
	program := NewProgram("json_owner")
	owner := NewFunction("__joss_builtin_json", TypeString)
	owner.AddParam("data", TypeMixed)
	owner.AddParam("status", TypeI64)
	program.Functions[owner.Name] = owner
	main := NewFunction("main", TypeString)
	data := main.AddParam("data", TypeMixed)
	status := main.AddParam("status", TypeMixed)
	result := main.NewTemp(TypeString, "response")
	main.EntryBlock.AddInstruction(&CallBuiltinInst{Dest: result, BuiltinID: "json", Args: []Value{data, status}})
	program.Functions[main.Name] = main
	(&Lowerer{prog: program}).lowerJossHostServiceCalls()
	instructions := main.EntryBlock.Instructions
	if len(instructions) != 2 {
		t.Fatalf("expected a status conversion followed by the Joss owner: %v", instructions)
	}
	convert, converts := instructions[0].(*CallBuiltinInst)
	call, callsOwner := instructions[1].(*CallInst)
	if !converts || !callsOwner || convert.BuiltinID != "intval" || convert.Args[0] != status ||
		call.Callee != owner.Name || call.Dest != result || call.Args[0] != data || call.Args[1] != convert.Dest {
		t.Fatalf("incorrect native JSON binding: %v", instructions)
	}
}

func TestBuiltinOrdBindsToCanonicalJossOwner(t *testing.T) {
	program := NewProgram("ord_owner")
	owner := NewFunction("__joss_builtin_ord", TypeI64)
	owner.AddParam("value", TypeString)
	program.Functions[owner.Name] = owner

	main := NewFunction("main", TypeI64)
	result := main.NewTemp(TypeI64, "ord")
	main.EntryBlock.AddInstruction(&CallBuiltinInst{
		BuiltinID: "ord",
		Dest:      result,
		Args:      []Value{NewConstString("J")},
	})
	main.EntryBlock.SetTerminator(&ReturnTerminator{Val: result})
	program.Functions[main.Name] = main

	(&Lowerer{prog: program}).lowerJossHostServiceCalls()
	call, ok := main.EntryBlock.Instructions[0].(*CallInst)
	if !ok || call.Callee != owner.Name || call.Dest != result {
		t.Fatalf("ord did not bind to its pure-Joss owner: %#v", main.EntryBlock.Instructions[0])
	}
}

func TestMiddlewareRedirectCallbackIsCompilerOwned(t *testing.T) {
	program := NewProgram("middleware_callback")
	owner := NewFunction("__joss_http_redirect", TypeString)
	owner.AddParam("location", TypeString)
	owner.AddParam("status", TypeI64)
	program.Functions[owner.Name] = owner

	main := NewFunction("main", TypeI64)
	program.Functions[main.Name] = main
	spec := NewConstString("auth")
	arg := NewConstNull(PtrType(TypeVoid))
	call := &CallBuiltinInst{
		Dest:      main.NewTemp(TypeString, "middleware"),
		BuiltinID: "__joss_http_check_middleware",
		Args:      []Value{spec, arg, arg, NewConstInt(7, TypeI64)},
	}
	main.EntryBlock.AddInstruction(call)
	(&Lowerer{prog: program}).lowerJossHostServiceCalls()
	if len(call.Args) != 4 || call.Args[0] != spec {
		t.Fatalf("incorrect middleware call arguments: %v", call.Args)
	}
	callback, ok := call.Args[3].(*ConstFnPtr)
	if !ok || callback.FnName != owner.Name {
		t.Fatalf("middleware callback = %v, want %s", call.Args[3], owner.Name)
	}
}

func TestHostServiceScalarResultToMixed(t *testing.T) {
	for _, typ := range []Type{TypeI64, TypeBool, TypeF64, TypeDecimal} {
		t.Run(typ.String(), func(t *testing.T) {
			caller := NewFunction("main", TypeMixed)
			owner := NewFunction("__joss_host_Sample_read", typ)
			dst := caller.NewTemp(TypeMixed, "result")
			ins, ok := hostServiceOwnerCall(caller, owner, &CallHostServiceInst{Dest: dst})
			if !ok || len(ins) != 2 {
				t.Fatalf("missing typed call: %v", ins)
			}
			call, ok := ins[0].(*CallInst)
			if !ok || call.Callee != owner.Name || !call.Dest.Type().Equal(typ) {
				t.Fatalf("wrong result: %v", ins[0])
			}
			if typ.Equal(TypeDecimal) {
				if m, ok := ins[1].(*MoveInst); !ok || m.Src != call.Dest || m.Dest != dst {
					t.Fatal("decimal must retain its original box")
				}
			} else if b, ok := ins[1].(*BoxValueInst); !ok || b.Val != call.Dest || b.Dest != dst {
				t.Fatalf("missing scalar box: %v", ins[1])
			}
			wrong := caller.NewTemp(TypeString, "wrong")
			if _, ok := hostServiceOwnerCall(caller, owner, &CallHostServiceInst{Dest: wrong}); ok {
				t.Fatal("accepted a scalar result as a string")
			}
		})
	}
}
