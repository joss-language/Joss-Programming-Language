package native_test

import (
	"fmt"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

func TestLLVM_EmptyMain(t *testing.T) {
	prog := ir.NewProgram("empty_main")
	fn := ir.NewFunction("main", ir.TypeI64)
	retVal := ir.NewConstInt(0, ir.TypeI64)
	fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: retVal})
	prog.AddFunction(fn)

	emitter := backend.NewLLVMEmitter()
	ll, err := emitter.Emit(prog)
	if err != nil {
		t.Fatalf("failed to emit LLVM IR: %v", err)
	}

	if !strings.Contains(ll, "define i64 @main()") {
		t.Errorf("expected define i64 @main(), got:\n%s", ll)
	}
	if !strings.Contains(ll, "ret i64 0") {
		t.Errorf("expected ret i64 0, got:\n%s", ll)
	}
}

func TestLLVM_MainRegistersPureJossMemoryPolicies(t *testing.T) {
	prog := ir.NewProgram("gc_policies")

	threshold := ir.NewFunction("__joss_gc_next_threshold", ir.TypeI64)
	threshold.AddParam("liveBytes", ir.TypeI64)
	threshold.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(33554432, ir.TypeI64)})
	prog.AddFunction(threshold)

	manage := ir.NewFunction("__joss_gc_should_manage", ir.TypeI64)
	manage.AddParam("stackBottom", ir.TypeI64)
	manage.AddParam("multithreaded", ir.TypeI64)
	manage.AddParam("collecting", ir.TypeI64)
	manage.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(1, ir.TypeI64)})
	prog.AddFunction(manage)

	sweep := ir.NewFunction("__joss_gc_sweep", ir.TypeI64)
	for _, name := range []string{"head", "objects", "bytes", "freed"} {
		sweep.AddParam(name, ir.TypeI64)
	}
	sweep.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(sweep)

	trace := ir.NewFunction("__joss_gc_trace", ir.TypeI64)
	trace.AddParam("head", ir.TypeI64)
	trace.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(trace)

	allocate := ir.NewFunction("__joss_gc_allocate", ir.TypeI64)
	for _, name := range []string{"kind", "size", "head", "objects", "bytes", "allocs"} {
		allocate.AddParam(name, ir.TypeI64)
	}
	allocate.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(allocate)

	collect := ir.NewFunction("__joss_gc_should_collect", ir.TypeI64)
	for _, name := range []string{"bytes", "threshold", "collecting", "multithreaded", "stack"} {
		collect.AddParam(name, ir.TypeI64)
	}
	collect.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(collect)

	mark := ir.NewFunction("__joss_gc_mark_candidate", ir.TypeI64)
	mark.AddParam("head", ir.TypeI64)
	mark.AddParam("candidate", ir.TypeI64)
	mark.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(mark)

	scan := ir.NewFunction("__joss_gc_scan_range", ir.TypeI64)
	scan.AddParam("head", ir.TypeI64)
	scan.AddParam("start", ir.TypeI64)
	scan.AddParam("end", ir.TypeI64)
	scan.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(scan)

	roots := ir.NewFunction("__joss_gc_scan_roots", ir.TypeI64)
	for _, name := range []string{"head", "roots", "rootCount", "tlsEnvs", "tlsCount", "globalEnvs", "globalCount"} {
		roots.AddParam(name, ir.TypeI64)
	}
	roots.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(roots)

	for _, spec := range []struct {
		name   string
		params int
		ret    ir.Type
	}{
		{name: "__joss_arena_create", params: 1, ret: ir.TypeI64},
		{name: "__joss_arena_alloc", params: 2, ret: ir.TypeI64},
		{name: "__joss_arena_reset", params: 1, ret: ir.TypeI64},
		{name: "__joss_arena_bytes_used", params: 1, ret: ir.TypeI64},
		{name: "__joss_arena_destroy", params: 1, ret: ir.TypeVoid},
		{name: "__joss_owned_scope_create", params: 2, ret: ir.TypeI64},
		{name: "__joss_owned_scope_destroy", params: 1, ret: ir.TypeVoid},
		{name: "__joss_buffer_create", params: 1, ret: ir.TypeI64},
		{name: "__joss_buffer_grow", params: 2, ret: ir.TypeI64},
		{name: "__joss_buffer_destroy", params: 1, ret: ir.TypeVoid},
		{name: "__joss_map_new", params: 0, ret: ir.TypeI64},
		{name: "__joss_map_set_i64", params: 3, ret: ir.TypeVoid},
		{name: "__joss_map_get_i64", params: 2, ret: ir.TypeI64},
		{name: "__joss_map_delete_i64", params: 2, ret: ir.TypeVoid},
		{name: "__joss_map_len", params: 1, ret: ir.TypeI64},
		{name: "__joss_arr_new", params: 1, ret: ir.TypeI64},
		{name: "__joss_arr_push_i64", params: 2, ret: ir.TypeVoid},
		{name: "__joss_arr_get_i64", params: 2, ret: ir.TypeI64},
		{name: "__joss_arr_set_i64", params: 3, ret: ir.TypeVoid},
		{name: "__joss_arr_len", params: 1, ret: ir.TypeI64},
		{name: "__joss_arr_pop", params: 1, ret: ir.TypeI64},
		{name: "__joss_box_value", params: 2, ret: ir.TypeI64},
		{name: "__joss_unbox_value", params: 1, ret: ir.TypeI64},
		{name: "__joss_value_kind", params: 1, ret: ir.TypeI64},
		{name: "__joss_nominal_obj_new", params: 3, ret: ir.TypeI64},
		{name: "__joss_nominal_get_slot", params: 2, ret: ir.TypeI64},
		{name: "__joss_nominal_set_slot", params: 3, ret: ir.TypeVoid},
		{name: "__joss_is_nominal_ptr", params: 1, ret: ir.TypeBool},
		{name: "__joss_raw_allocate", params: 2, ret: ir.TypeI64},
		{name: "__joss_raw_resize", params: 3, ret: ir.TypeI64},
		{name: "__joss_raw_reallocate", params: 2, ret: ir.TypeI64},
		{name: "__joss_raw_release", params: 1, ret: ir.TypeVoid},
	} {
		fn := ir.NewFunction(spec.name, spec.ret)
		for idx := 0; idx < spec.params; idx++ {
			fn.AddParam(fmt.Sprintf("p%d", idx), ir.TypeI64)
		}
		if spec.ret.Kind == ir.TypeKindVoid {
			fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{})
		} else {
			fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
		}
		prog.AddFunction(fn)
	}

	mainFn := ir.NewFunction("main", ir.TypeI64)
	mainFn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(mainFn)

	ll, err := backend.NewLLVMEmitter().Emit(prog)
	if err != nil {
		t.Fatalf("failed to emit LLVM IR: %v", err)
	}
	for _, want := range []string{
		"call void @joss_gc_set_policy(i64 (i64)* @__joss_gc_next_threshold)",
		"call void @joss_gc_set_manage_policy(i64 (i64, i64, i64)* @__joss_gc_should_manage)",
		"call void @joss_gc_set_sweep_policy(i64 (i64, i64, i64, i64)* @__joss_gc_sweep)",
		"call void @joss_gc_set_trace_policy(i64 (i64)* @__joss_gc_trace)",
		"call void @joss_gc_set_alloc_policy(i64 (i64, i64, i64, i64, i64, i64)* @__joss_gc_allocate)",
		"call void @joss_gc_set_collect_policy(i64 (i64, i64, i64, i64, i64)* @__joss_gc_should_collect)",
		"call void @joss_gc_set_mark_policy(i64 (i64, i64)* @__joss_gc_mark_candidate)",
		"call void @joss_gc_set_scan_policy(i64 (i64, i64, i64)* @__joss_gc_scan_range)",
		"call void @joss_gc_set_roots_policy(i64 (i64, i64, i64, i64, i64, i64, i64)* @__joss_gc_scan_roots)",
		"call void @joss_arena_set_policy(i64 (i64)* @__joss_arena_create, i64 (i64, i64)* @__joss_arena_alloc, i64 (i64)* @__joss_arena_reset, i64 (i64)* @__joss_arena_bytes_used, void (i64)* @__joss_arena_destroy)",
		"call void @joss_owned_scope_set_policy(i64 (i64, i64)* @__joss_owned_scope_create, void (i64)* @__joss_owned_scope_destroy)",
		"call void @joss_buffer_set_policy(i64 (i64)* @__joss_buffer_create, i64 (i64, i64)* @__joss_buffer_grow, void (i64)* @__joss_buffer_destroy)",
		"call void @joss_map_set_policy(i64 ()* @__joss_map_new, void (i64, i64, i64)* @__joss_map_set_i64, i64 (i64, i64)* @__joss_map_get_i64, void (i64, i64)* @__joss_map_delete_i64, i64 (i64)* @__joss_map_len)",
		"call void @joss_array_set_policy(i64 (i64)* @__joss_arr_new, void (i64, i64)* @__joss_arr_push_i64, i64 (i64, i64)* @__joss_arr_get_i64, void (i64, i64, i64)* @__joss_arr_set_i64, i64 (i64)* @__joss_arr_len, i64 (i64)* @__joss_arr_pop)",
		"call void @joss_box_set_policy(i64 (i64, i64)* @__joss_box_value, i64 (i64)* @__joss_unbox_value, i64 (i64)* @__joss_value_kind)",
		"call void @joss_nominal_set_policy(i64 (i64, i64, i64)* @__joss_nominal_obj_new, i64 (i64, i64)* @__joss_nominal_get_slot, void (i64, i64, i64)* @__joss_nominal_set_slot, i1 (i64)* @__joss_is_nominal_ptr)",
		"call void @joss_raw_memory_set_policy(i64 (i64, i64)* @__joss_raw_allocate, i64 (i64, i64, i64)* @__joss_raw_resize, i64 (i64, i64)* @__joss_raw_reallocate, void (i64)* @__joss_raw_release)",
	} {
		if !strings.Contains(ll, want) {
			t.Fatalf("missing pure-Joss GC registration %q in:\n%s", want, ll)
		}
	}
}

func TestLLVM_HelloWorld(t *testing.T) {
	prog := ir.NewProgram("hello_world")
	fn := ir.NewFunction("main", ir.TypeI64)
	cs := ir.NewConstString("Hello World")
	fn.EntryBlock.AddInstruction(&ir.CallRuntimeInst{Func: "print_string", Args: []ir.Value{cs}})
	fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	prog.AddFunction(fn)

	emitter := backend.NewLLVMEmitter()
	ll, err := emitter.Emit(prog)
	if err != nil {
		t.Fatalf("failed to emit LLVM IR: %v", err)
	}

	if !strings.Contains(ll, "c\"Hello World\\00\"") {
		t.Errorf("expected global string constant, got:\n%s", ll)
	}
	if !strings.Contains(ll, "call void @joss_print_string") {
		t.Errorf("expected call to @joss_print_string, got:\n%s", ll)
	}
}

func TestLLVM_ArithmeticAndFunctionCall(t *testing.T) {
	prog := ir.NewProgram("calc")
	addFn := ir.NewFunction("add", ir.TypeI64)
	pA := addFn.AddParam("a", ir.TypeI64)
	pB := addFn.AddParam("b", ir.TypeI64)
	res := addFn.NewTemp(ir.TypeI64, "res")
	addFn.EntryBlock.AddInstruction(&ir.BinaryInst{Op: ir.OpAdd, Dest: res, Left: pA, Right: pB})
	addFn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: res})
	prog.AddFunction(addFn)

	mainFn := ir.NewFunction("main", ir.TypeI64)
	c10 := ir.NewConstInt(10, ir.TypeI64)
	c20 := ir.NewConstInt(20, ir.TypeI64)
	callRes := mainFn.NewTemp(ir.TypeI64, "call_res")
	mainFn.EntryBlock.AddInstruction(&ir.CallInst{Dest: callRes, Callee: "add", Args: []ir.Value{c10, c20}})
	mainFn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: callRes})
	prog.AddFunction(mainFn)

	emitter := backend.NewLLVMEmitter()
	ll, err := emitter.Emit(prog)
	if err != nil {
		t.Fatalf("failed to emit LLVM IR: %v", err)
	}

	if !strings.Contains(ll, "define internal i64 @add(i64 %a, i64 %b)") {
		t.Errorf("expected internal @add definition, got:\n%s", ll)
	}
	if !strings.Contains(ll, "add i64 %a, %b") {
		t.Errorf("expected add instruction, got:\n%s", ll)
	}
	if !strings.Contains(ll, "call i64 @add(i64 10, i64 20)") {
		t.Errorf("expected call @add instruction, got:\n%s", ll)
	}
}
