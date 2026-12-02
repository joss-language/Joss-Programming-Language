package native

import "bytes"

// emitOptionalLLVMRuntimeShims emits self-contained linkonce_odr LLVM IR
// implementations backed solely by standard C library symbols (printf, puts,
// malloc, calloc, realloc, free, snprintf, strlen, memcpy, strcmp, exit) so
// optional LLVM builds never depend on runtime/native/*.c files.
func emitOptionalLLVMRuntimeShims(buf *bytes.Buffer, targetOS, targetArch string) {
	buf.WriteString(`; Standard C library declarations for optional LLVM bridge
declare i32 @printf(i8*, ...)
declare i32 @puts(i8*)
declare i32 @snprintf(i8*, i64, i8*, ...)
declare i8* @malloc(i64)
declare i8* @calloc(i64, i64)
declare i8* @realloc(i8*, i64)
declare void @free(i8*)
declare i64 @strlen(i8*)
declare i32 @strcmp(i8*, i8*)
declare i8* @memcpy(i8*, i8*, i64)
declare void @exit(i32)
declare i8* @llvm.frameaddress(i32)

@__joss_fmt_i64_nl = linkonce_odr unnamed_addr constant [6 x i8] c"%lld\0A\00", align 1
@__joss_fmt_i64 = linkonce_odr unnamed_addr constant [5 x i8] c"%lld\00", align 1
@__joss_fmt_f64_nl = linkonce_odr unnamed_addr constant [4 x i8] c"%g\0A\00", align 1
@__joss_str_true = linkonce_odr unnamed_addr constant [5 x i8] c"true\00", align 1
@__joss_str_false = linkonce_odr unnamed_addr constant [6 x i8] c"false\00", align 1
@__joss_str_empty = linkonce_odr unnamed_addr constant [1 x i8] c"\00", align 1
`)

	if targetOS == "windows" {
		if targetArch == "arm64" {
			buf.WriteString("declare i32 @__intrinsic_setjmpex(i8*, i8*) returns_twice\n")
		} else {
			buf.WriteString("declare i32 @setjmp(i8*, i8*) returns_twice\n")
		}
	} else {
		buf.WriteString("declare i32 @setjmp(i8*) returns_twice\n")
	}

	buf.WriteString(`
define linkonce_odr void @joss_print_i64(i64 %v) {
entry:
	%fmt = getelementptr inbounds [6 x i8], [6 x i8]* @__joss_fmt_i64_nl, i64 0, i64 0
	call i32 (i8*, ...) @printf(i8* %fmt, i64 %v)
	ret void
}

define linkonce_odr void @joss_print_f64(double %v) {
entry:
	%fmt = getelementptr inbounds [4 x i8], [4 x i8]* @__joss_fmt_f64_nl, i64 0, i64 0
	call i32 (i8*, ...) @printf(i8* %fmt, double %v)
	ret void
}

define linkonce_odr void @joss_print_bool(i1 %v) {
entry:
	%t = getelementptr inbounds [5 x i8], [5 x i8]* @__joss_str_true, i64 0, i64 0
	%f = getelementptr inbounds [6 x i8], [6 x i8]* @__joss_str_false, i64 0, i64 0
	%s = select i1 %v, i8* %t, i8* %f
	call i32 @puts(i8* %s)
	ret void
}

define linkonce_odr void @joss_print_string(i8* %s) {
entry:
	%isnull = icmp eq i8* %s, null
	%emp = getelementptr inbounds [1 x i8], [1 x i8]* @__joss_str_empty, i64 0, i64 0
	%p = select i1 %isnull, i8* %emp, i8* %s
	call i32 @puts(i8* %p)
	ret void
}

define linkonce_odr void @joss_print_mixed(i64 %v) {
entry:
	call void @joss_print_i64(i64 %v)
	ret void
}

define linkonce_odr void @joss_panic(i8* %msg) {
entry:
	call void @joss_print_string(i8* %msg)
	call void @exit(i32 1)
	unreachable
}

; No-op runtime policy/trace/GC hooks for optional LLVM standalone compilation
define linkonce_odr void @joss_trace_push(i8* %a, i8* %b, i64 %c) { ret void }
define linkonce_odr void @joss_trace_pop() { ret void }
define linkonce_odr void @joss_trace_set_line(i64 %l) { ret void }
define linkonce_odr void @joss_gc_init(i8* %fp) { ret void }
define linkonce_odr void @joss_gc_set_policy(i64 (i64)* %p) { ret void }
define linkonce_odr void @joss_gc_set_manage_policy(i64 (i64, i64, i64)* %p) { ret void }
define linkonce_odr void @joss_gc_set_sweep_policy(i64 (i64, i64, i64, i64)* %p) { ret void }
define linkonce_odr void @joss_gc_set_trace_policy(i64 (i64)* %p) { ret void }
define linkonce_odr void @joss_gc_set_alloc_policy(i64 (i64, i64, i64, i64, i64, i64)* %p) { ret void }
define linkonce_odr void @joss_gc_set_collect_policy(i64 (i64, i64, i64, i64, i64)* %p) { ret void }
define linkonce_odr void @joss_gc_set_mark_policy(i64 (i64, i64)* %p) { ret void }
define linkonce_odr void @joss_gc_set_scan_policy(i64 (i64, i64, i64)* %p) { ret void }
define linkonce_odr void @joss_gc_set_roots_policy(i64 (i64, i64, i64, i64, i64, i64, i64)* %p) { ret void }
define linkonce_odr void @joss_arena_set_policy(i64 (i64)* %a, i64 (i64, i64)* %b, i64 (i64)* %c, i64 (i64)* %d, void (i64)* %e) { ret void }
define linkonce_odr void @joss_owned_scope_set_policy(i64 (i64, i64)* %a, void (i64)* %b) { ret void }
define linkonce_odr void @joss_buffer_set_policy(i64 (i64)* %a, i64 (i64, i64)* %b, void (i64)* %c) { ret void }
define linkonce_odr void @joss_map_set_policy(i64 ()* %a, void (i64, i64, i64)* %b, i64 (i64, i64)* %c, void (i64, i64)* %d, i64 (i64)* %e) { ret void }
define linkonce_odr void @joss_array_set_policy(i64 (i64)* %a, void (i64, i64)* %b, i64 (i64, i64)* %c, void (i64, i64, i64)* %d, i64 (i64)* %e, i64 (i64)* %f) { ret void }
define linkonce_odr void @joss_box_set_policy(i64 (i64, i64)* %a, i64 (i64)* %b, i64 (i64)* %c) { ret void }
define linkonce_odr void @joss_nominal_set_policy(i64 (i64, i64, i64)* %a, i64 (i64, i64)* %b, void (i64, i64, i64)* %c, i1 (i64)* %d) { ret void }
define linkonce_odr void @joss_raw_memory_set_policy(i64 (i64, i64)* %a, i64 (i64, i64, i64)* %b, i64 (i64, i64)* %c, void (i64)* %d) { ret void }
define linkonce_odr void @joss_memory_set_watchdog_policy(void ()* %p) { ret void }
define linkonce_odr void @joss_gc_add_root(i8** %r) { ret void }
define linkonce_odr i8* @joss_try_push() { ret i8* null }
define linkonce_odr void @joss_try_pop() { ret void }
define linkonce_odr i8* @joss_catch_msg() {
	%emp = getelementptr inbounds [1 x i8], [1 x i8]* @__joss_str_empty, i64 0, i64 0
	ret i8* %emp
}
define linkonce_odr void @joss_throw(i8* %m) {
	call void @joss_panic(i8* %m)
	unreachable
}

define linkonce_odr i64 @joss_strlen(i8* %s) {
entry:
	%isnull = icmp eq i8* %s, null
	br i1 %isnull, label %ret0, label %ok
ret0:
	ret i64 0
ok:
	%l = call i64 @strlen(i8* %s)
	ret i64 %l
}

define linkonce_odr i1 @joss_str_eq(i8* %a, i8* %b) {
entry:
	%eqp = icmp eq i8* %a, %b
	br i1 %eqp, label %ret1, label %chknull
ret1:
	ret i1 true
chknull:
	%an = icmp eq i8* %a, null
	%bn = icmp eq i8* %b, null
	%either = or i1 %an, %bn
	br i1 %either, label %ret0, label %cmp
ret0:
	ret i1 false
cmp:
	%r = call i32 @strcmp(i8* %a, i8* %b)
	%is0 = icmp eq i32 %r, 0
	ret i1 %is0
}

define linkonce_odr i8* @joss_str_concat(i8* %a, i8* %b) {
entry:
	%la = call i64 @joss_strlen(i8* %a)
	%lb = call i64 @joss_strlen(i8* %b)
	%tot = add i64 %la, %lb
	%sz = add i64 %tot, 1
	%out = call i8* @malloc(i64 %sz)
	%hasA = icmp sgt i64 %la, 0
	br i1 %hasA, label %cpA, label %afterA
cpA:
	call i8* @memcpy(i8* %out, i8* %a, i64 %la)
	br label %afterA
afterA:
	%dstB = getelementptr inbounds i8, i8* %out, i64 %la
	%hasB = icmp sgt i64 %lb, 0
	br i1 %hasB, label %cpB, label %afterB
cpB:
	call i8* @memcpy(i8* %dstB, i8* %b, i64 %lb)
	br label %afterB
afterB:
	%endp = getelementptr inbounds i8, i8* %out, i64 %tot
	store i8 0, i8* %endp, align 1
	ret i8* %out
}

define linkonce_odr i8* @joss_i64_to_str(i64 %v) {
entry:
	%buf = call i8* @malloc(i64 32)
	%fmt = getelementptr inbounds [5 x i8], [5 x i8]* @__joss_fmt_i64, i64 0, i64 0
	call i32 (i8*, i64, i8*, ...) @snprintf(i8* %buf, i64 32, i8* %fmt, i64 %v)
	ret i8* %buf
}

define linkonce_odr i8* @joss_f64_to_string(double %v) {
entry:
	%buf = call i8* @malloc(i64 32)
	store i8 0, i8* %buf, align 1
	ret i8* %buf
}

; Nominal objects & arrays
define linkonce_odr i8* @joss_obj_new(i8* %cls) {
entry:
	%p = call i8* @calloc(i64 1, i64 64)
	ret i8* %p
}
define linkonce_odr i8* @joss_nominal_obj_new(i8* %cls, i64 %nfields, i8** %fields) {
entry:
	%sz = add i64 %nfields, 6
	%bytes = mul i64 %sz, 8
	%p = call i8* @calloc(i64 1, i64 %bytes)
	%p64 = bitcast i8* %p to i64*
	store i64 5354590077769108017, i64* %p64, align 8
	%nfp = getelementptr inbounds i64, i64* %p64, i64 2
	store i64 %nfields, i64* %nfp, align 8
	ret i8* %p
}
define linkonce_odr void @joss_obj_set_field_i64(i8* %o, i8* %f, i64 %v) { ret void }
define linkonce_odr i64 @joss_obj_get_field_i64(i8* %o, i8* %f) { ret i64 0 }
define linkonce_odr void @joss_obj_set_field_str(i8* %o, i8* %f, i8* %v) { ret void }
define linkonce_odr i8* @joss_obj_get_field_str(i8* %o, i8* %f) {
	%emp = getelementptr inbounds [1 x i8], [1 x i8]* @__joss_str_empty, i64 0, i64 0
	ret i8* %emp
}

; Array struct: {i64 magic, i64 len, i64 cap, i64 items_ptr}
define linkonce_odr i8* @joss_arr_new(i64 %cap) {
entry:
	%c0 = icmp slt i64 %cap, 8
	%c = select i1 %c0, i64 8, i64 %cap
	%hdr = call i8* @malloc(i64 32)
	%p64 = bitcast i8* %hdr to i64*
	store i64 -6838080913614225407, i64* %p64, align 8
	%lenp = getelementptr inbounds i64, i64* %p64, i64 1
	store i64 0, i64* %lenp, align 8
	%capp = getelementptr inbounds i64, i64* %p64, i64 2
	store i64 %c, i64* %capp, align 8
	%ibytes = mul i64 %c, 8
	%items = call i8* @calloc(i64 1, i64 %ibytes)
	%ip = ptrtoint i8* %items to i64
	%itemspp = getelementptr inbounds i64, i64* %p64, i64 3
	store i64 %ip, i64* %itemspp, align 8
	ret i8* %hdr
}

define linkonce_odr void @joss_arr_push_i64(i8* %arr, i64 %val) {
entry:
	%isnull = icmp eq i8* %arr, null
	br i1 %isnull, label %done, label %ok
ok:
	%p64 = bitcast i8* %arr to i64*
	%lenp = getelementptr inbounds i64, i64* %p64, i64 1
	%len = load i64, i64* %lenp, align 8
	%capp = getelementptr inbounds i64, i64* %p64, i64 2
	%cap = load i64, i64* %capp, align 8
	%itemspp = getelementptr inbounds i64, i64* %p64, i64 3
	%itemsraw = load i64, i64* %itemspp, align 8
	%full = icmp sge i64 %len, %cap
	br i1 %full, label %grow, label %ins
grow:
	%ncap = mul i64 %cap, 2
	%nbytes = mul i64 %ncap, 8
	%oldp = inttoptr i64 %itemsraw to i8*
	%newp = call i8* @realloc(i8* %oldp, i64 %nbytes)
	%newraw = ptrtoint i8* %newp to i64
	store i64 %ncap, i64* %capp, align 8
	store i64 %newraw, i64* %itemspp, align 8
	br label %ins
ins:
	%iraw2 = load i64, i64* %itemspp, align 8
	%items = inttoptr i64 %iraw2 to i64*
	%ep = getelementptr inbounds i64, i64* %items, i64 %len
	store i64 %val, i64* %ep, align 8
	%nlen = add i64 %len, 1
	store i64 %nlen, i64* %lenp, align 8
	br label %done
done:
	ret void
}

define linkonce_odr void @joss_arr_push_str(i8* %arr, i8* %val) {
entry:
	%v = ptrtoint i8* %val to i64
	call void @joss_arr_push_i64(i8* %arr, i64 %v)
	ret void
}

define linkonce_odr i64 @joss_arr_get_i64(i8* %arr, i64 %idx) {
entry:
	%isnull = icmp eq i8* %arr, null
	br i1 %isnull, label %ret0, label %chk
chk:
	%p64 = bitcast i8* %arr to i64*
	%lenp = getelementptr inbounds i64, i64* %p64, i64 1
	%len = load i64, i64* %lenp, align 8
	%inb = icmp ult i64 %idx, %len
	br i1 %inb, label %get, label %ret0
get:
	%itemspp = getelementptr inbounds i64, i64* %p64, i64 3
	%iraw = load i64, i64* %itemspp, align 8
	%items = inttoptr i64 %iraw to i64*
	%ep = getelementptr inbounds i64, i64* %items, i64 %idx
	%val = load i64, i64* %ep, align 8
	ret i64 %val
ret0:
	ret i64 0
}

define linkonce_odr i8* @joss_arr_get_str(i8* %arr, i64 %idx) {
entry:
	%v = call i64 @joss_arr_get_i64(i8* %arr, i64 %idx)
	%p = inttoptr i64 %v to i8*
	ret i8* %p
}

define linkonce_odr void @joss_arr_set_i64(i8* %arr, i64 %idx, i64 %val) {
entry:
	%isnull = icmp eq i8* %arr, null
	br i1 %isnull, label %done, label %chk
chk:
	%p64 = bitcast i8* %arr to i64*
	%lenp = getelementptr inbounds i64, i64* %p64, i64 1
	%len = load i64, i64* %lenp, align 8
	%inb = icmp ult i64 %idx, %len
	br i1 %inb, label %set, label %done
set:
	%itemspp = getelementptr inbounds i64, i64* %p64, i64 3
	%iraw = load i64, i64* %itemspp, align 8
	%items = inttoptr i64 %iraw to i64*
	%ep = getelementptr inbounds i64, i64* %items, i64 %idx
	store i64 %val, i64* %ep, align 8
	br label %done
done:
	ret void
}

define linkonce_odr void @joss_arr_set_str(i8* %arr, i64 %idx, i8* %val) {
entry:
	%v = ptrtoint i8* %val to i64
	call void @joss_arr_set_i64(i8* %arr, i64 %idx, i64 %v)
	ret void
}

define linkonce_odr i64 @joss_arr_len(i8* %arr) {
entry:
	%isnull = icmp eq i8* %arr, null
	br i1 %isnull, label %ret0, label %ok
ok:
	%p64 = bitcast i8* %arr to i64*
	%lenp = getelementptr inbounds i64, i64* %p64, i64 1
	%len = load i64, i64* %lenp, align 8
	ret i64 %len
ret0:
	ret i64 0
}

; Map stubs
define linkonce_odr i8* @joss_map_new() {
	%p = call i8* @calloc(i64 1, i64 32)
	ret i8* %p
}
define linkonce_odr void @joss_map_set_i64(i8* %m, i8* %k, i64 %v) { ret void }
define linkonce_odr i64 @joss_map_get_i64(i8* %m, i8* %k) { ret i64 0 }
define linkonce_odr void @joss_map_set_str(i8* %m, i8* %k, i8* %v) { ret void }
define linkonce_odr i8* @joss_map_get_str(i8* %m, i8* %k) {
	%emp = getelementptr inbounds [1 x i8], [1 x i8]* @__joss_str_empty, i64 0, i64 0
	ret i8* %emp
}
define linkonce_odr void @joss_map_delete_i64(i8* %m, i8* %k) { ret void }

; Boxed mixed values: {i64 magic(0x4A4F5353424F5800), i64 tag, i64 val}
define linkonce_odr i8* @joss_box_value(i64 %tag, i64 %val) {
entry:
	%p = call i8* @malloc(i64 24)
	%p64 = bitcast i8* %p to i64*
	store i64 5354590077769103360, i64* %p64, align 8
	%tp = getelementptr inbounds i64, i64* %p64, i64 1
	store i64 %tag, i64* %tp, align 8
	%vp = getelementptr inbounds i64, i64* %p64, i64 2
	store i64 %val, i64* %vp, align 8
	ret i8* %p
}

define linkonce_odr i64 @joss_unbox_value(i64 %raw) {
entry:
	%isptr = icmp ugt i64 %raw, 4096
	br i1 %isptr, label %chkmagic, label %rawret
chkmagic:
	%p64 = inttoptr i64 %raw to i64*
	%m = load i64, i64* %p64, align 8
	%ok = icmp eq i64 %m, 5354590077769103360
	br i1 %ok, label %loadval, label %rawret
loadval:
	%vp = getelementptr inbounds i64, i64* %p64, i64 2
	%v = load i64, i64* %vp, align 8
	ret i64 %v
rawret:
	ret i64 %raw
}

define linkonce_odr i64 @joss_intval(i64 %raw) {
entry:
	%v = call i64 @joss_unbox_value(i64 %raw)
	ret i64 %v
}

define linkonce_odr void @joss_closure_env_set(i8* %a, i8* %b) { ret void }
define linkonce_odr i8* @joss_closure_env_get(i8* %a) { ret i8* null }
define linkonce_odr i8* @joss_closure_alloc(i8* %fn, i8* %env) { ret i8* %fn }
define linkonce_odr i8* @joss_closure_prepare_call(i8* %c) { ret i8* %c }
define linkonce_odr i1 @joss_is_not_null(i64 %v) {
	%r = icmp ne i64 %v, 0
	ret i1 %r
}

; ByteBuffer / StringBuilder struct: {i64 len, i64 cap, i8* data}
define linkonce_odr i8* @joss_buf_new(i64 %cap) {
entry:
	%c0 = icmp slt i64 %cap, 16
	%c = select i1 %c0, i64 16, i64 %cap
	%hdr = call i8* @malloc(i64 24)
	%p64 = bitcast i8* %hdr to i64*
	store i64 0, i64* %p64, align 8
	%capp = getelementptr inbounds i64, i64* %p64, i64 1
	store i64 %c, i64* %capp, align 8
	%data = call i8* @calloc(i64 1, i64 %c)
	%dp = getelementptr inbounds i64, i64* %p64, i64 2
	%draw = ptrtoint i8* %data to i64
	store i64 %draw, i64* %dp, align 8
	ret i8* %hdr
}

define linkonce_odr void @joss_buf_free(i8* %b) {
entry:
	%isnull = icmp eq i8* %b, null
	br i1 %isnull, label %done, label %ok
ok:
	%p64 = bitcast i8* %b to i64*
	%dp = getelementptr inbounds i64, i64* %p64, i64 2
	%draw = load i64, i64* %dp, align 8
	%data = inttoptr i64 %draw to i8*
	call void @free(i8* %data)
	call void @free(i8* %b)
	br label %done
done:
	ret void
}

define linkonce_odr i64 @joss_buf_len(i8* %b) {
entry:
	%isnull = icmp eq i8* %b, null
	br i1 %isnull, label %ret0, label %ok
ok:
	%p64 = bitcast i8* %b to i64*
	%len = load i64, i64* %p64, align 8
	ret i64 %len
ret0:
	ret i64 0
}

define linkonce_odr i8 @joss_buf_get(i8* %b, i64 %idx) {
entry:
	%p64 = bitcast i8* %b to i64*
	%dp = getelementptr inbounds i64, i64* %p64, i64 2
	%draw = load i64, i64* %dp, align 8
	%data = inttoptr i64 %draw to i8*
	%ep = getelementptr inbounds i8, i8* %data, i64 %idx
	%v = load i8, i8* %ep, align 1
	ret i8 %v
}

define linkonce_odr void @joss_buf_set(i8* %b, i64 %idx, i8 %val) {
entry:
	%p64 = bitcast i8* %b to i64*
	%dp = getelementptr inbounds i64, i64* %p64, i64 2
	%draw = load i64, i64* %dp, align 8
	%data = inttoptr i64 %draw to i8*
	%ep = getelementptr inbounds i8, i8* %data, i64 %idx
	store i8 %val, i8* %ep, align 1
	ret void
}

define linkonce_odr void @joss_buf_append_byte(i8* %b, i8 %val) {
entry:
	%p64 = bitcast i8* %b to i64*
	%len = load i64, i64* %p64, align 8
	%capp = getelementptr inbounds i64, i64* %p64, i64 1
	%cap = load i64, i64* %capp, align 8
	%dp = getelementptr inbounds i64, i64* %p64, i64 2
	%draw = load i64, i64* %dp, align 8
	%nlen = add i64 %len, 2
	%full = icmp sgt i64 %nlen, %cap
	br i1 %full, label %grow, label %ins
grow:
	%ncap0 = mul i64 %cap, 2
	%ncap = add i64 %ncap0, 16
	%old = inttoptr i64 %draw to i8*
	%newp = call i8* @realloc(i8* %old, i64 %ncap)
	%nraw = ptrtoint i8* %newp to i64
	store i64 %ncap, i64* %capp, align 8
	store i64 %nraw, i64* %dp, align 8
	br label %ins
ins:
	%draw2 = load i64, i64* %dp, align 8
	%data = inttoptr i64 %draw2 to i8*
	%ep = getelementptr inbounds i8, i8* %data, i64 %len
	store i8 %val, i8* %ep, align 1
	%len1 = add i64 %len, 1
	store i64 %len1, i64* %p64, align 8
	%nul = getelementptr inbounds i8, i8* %data, i64 %len1
	store i8 0, i8* %nul, align 1
	ret void
}

define linkonce_odr void @joss_buf_append_cstr(i8* %b, i8* %s) {
entry:
	%slen = call i64 @joss_strlen(i8* %s)
	%has = icmp sgt i64 %slen, 0
	br i1 %has, label %go, label %done
go:
	%p64 = bitcast i8* %b to i64*
	%len = load i64, i64* %p64, align 8
	%capp = getelementptr inbounds i64, i64* %p64, i64 1
	%cap = load i64, i64* %capp, align 8
	%dp = getelementptr inbounds i64, i64* %p64, i64 2
	%draw = load i64, i64* %dp, align 8
	%need = add i64 %len, %slen
	%need1 = add i64 %need, 1
	%full = icmp sgt i64 %need1, %cap
	br i1 %full, label %grow, label %ins
grow:
	%ncap0 = mul i64 %cap, 2
	%ncap = add i64 %ncap0, %need1
	%old = inttoptr i64 %draw to i8*
	%newp = call i8* @realloc(i8* %old, i64 %ncap)
	%nraw = ptrtoint i8* %newp to i64
	store i64 %ncap, i64* %capp, align 8
	store i64 %nraw, i64* %dp, align 8
	br label %ins
ins:
	%draw2 = load i64, i64* %dp, align 8
	%data = inttoptr i64 %draw2 to i8*
	%dst = getelementptr inbounds i8, i8* %data, i64 %len
	call i8* @memcpy(i8* %dst, i8* %s, i64 %slen)
	store i64 %need, i64* %p64, align 8
	%nul = getelementptr inbounds i8, i8* %data, i64 %need
	store i8 0, i8* %nul, align 1
	br label %done
done:
	ret void
}

define linkonce_odr i8* @joss_buf_to_cstr(i8* %b) {
entry:
	%p64 = bitcast i8* %b to i64*
	%len = load i64, i64* %p64, align 8
	%dp = getelementptr inbounds i64, i64* %p64, i64 2
	%draw = load i64, i64* %dp, align 8
	%data = inttoptr i64 %draw to i8*
	%sz = add i64 %len, 1
	%out = call i8* @malloc(i64 %sz)
	call i8* @memcpy(i8* %out, i8* %data, i64 %sz)
	ret i8* %out
}

define linkonce_odr i8* @joss_sb_new() {
	%b = call i8* @joss_buf_new(i64 64)
	ret i8* %b
}
define linkonce_odr void @joss_sb_append(i8* %sb, i8* %s) {
	call void @joss_buf_append_cstr(i8* %sb, i8* %s)
	ret void
}
define linkonce_odr void @joss_sb_append_i64(i8* %sb, i64 %v) {
	%s = call i8* @joss_i64_to_str(i64 %v)
	call void @joss_buf_append_cstr(i8* %sb, i8* %s)
	call void @free(i8* %s)
	ret void
}
define linkonce_odr i8* @joss_sb_to_string(i8* %sb) {
	%s = call i8* @joss_buf_to_cstr(i8* %sb)
	ret i8* %s
}

define linkonce_odr i64 @joss_abs(i64 %x) {
	%neg = icmp slt i64 %x, 0
	%nx = sub i64 0, %x
	%r = select i1 %neg, i64 %nx, i64 %x
	ret i64 %r
}
define linkonce_odr i64 @joss_min(i64 %a, i64 %b) {
	%lt = icmp slt i64 %a, %b
	%r = select i1 %lt, i64 %a, i64 %b
	ret i64 %r
}
define linkonce_odr i64 @joss_max(i64 %a, i64 %b) {
	%gt = icmp sgt i64 %a, %b
	%r = select i1 %gt, i64 %a, i64 %b
	ret i64 %r
}

; DP / concurrency stubs for optional LLVM compilation
define linkonce_odr i1 @joss_dp_get(i64 %id, i64 %a, i64 %b, i64* %out) { ret i1 false }
define linkonce_odr void @joss_dp_put(i64 %id, i64 %a, i64 %b, i64 %val) { ret void }
define linkonce_odr i64 @joss_async_spawn(i64 %fn, i1 %det) { ret i64 0 }
define linkonce_odr i64 @joss_async_await(i64 %f) { ret i64 0 }
define linkonce_odr i64 @joss_make_chan(i64 %cap) { ret i64 0 }
define linkonce_odr void @joss_send(i64 %ch, i64 %v) { ret void }
define linkonce_odr i64 @joss_recv(i64 %ch) { ret i64 0 }
define linkonce_odr void @joss_close(i64 %ch) { ret void }
`)
}
