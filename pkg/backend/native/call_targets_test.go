package native

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestNativeCallTargets(t *testing.T) {
	b := newNativeImage()
	b.prog = ir.NewProgram("symbols")
	check := func(scope, name, want string, args ...ir.Value) {
		t.Helper()
		got, err := b.callTarget(scope, name, args)
		if err != nil || got.Label != want || got.Inline != "" {
			t.Fatalf("%s/%s: %q %v want %q", scope, name, got, err, want)
		}
	}
	for _, scope := range []string{"direct", "builtin", "runtime"} {
		for _, name := range []string{"strval", "to_string"} {
			check(scope, name, "joss_to_string")
			check(scope, name, "joss_bool_to_str", ir.NewConstBool(true))
			check(scope, name, "joss_i64_to_str", ir.NewConstInt(2, ir.TypeI64))
			check(scope, name, "joss_f64_to_string", ir.NewConstFloat(2.5, ir.TypeF64))
			check(scope, name, "joss_to_string", ir.NewConstString("text"))
			check(scope, name, "joss_to_string", ir.NewConstInt(2, ir.TypeI64), ir.NewConstInt(3, ir.TypeI64))
		}
		check(scope, "is_not_null", "joss_is_not_null")
		check(scope, "fn_existing", "fn_existing")
	}
	for _, tc := range []struct {
		name, owner string
		scopes      []string
	}{
		{"json_encode", "__joss_host_JSON_encode", []string{"builtin"}},
		{"json_decode", "__joss_host_JSON_decode", []string{"builtin"}},
		{"__joss_host_Plugin_call", "__joss_plugin_dispatch", []string{"direct"}},
		{"base64_decode", "__joss_base64url_decode_str", []string{"direct", "builtin"}},
		{"strtotime", "__joss_strtotime", []string{"direct", "builtin"}},
		{"md5", "__joss_md5", []string{"direct", "builtin"}},
		{"unlink", "__joss_unlink", []string{"direct", "builtin"}},
		{"file_put_contents", "__joss_file_put_contents", []string{"direct", "builtin"}},
	} {
		for _, scope := range tc.scopes {
			check(scope, tc.name, "fn_"+tc.name)
		}
		b.prog.AddFunction(ir.NewFunction(tc.owner, ir.TypeI64))
		for _, scope := range tc.scopes {
			check(scope, tc.name, "fn_"+tc.owner)
		}
	}
	for _, name := range []string{"print", "println", "echo"} {
		check("direct", name, "joss_print_string", ir.NewConstString("text"))
		check("direct", name, "joss_print_bool", ir.NewConstBool(false))
		check("direct", name, "joss_print_i64", ir.NewConstInt(33, ir.TypeI64))
		check("direct", name, "joss_print_f64", ir.NewConstFloat(-1.25, ir.TypeF64))
		check("direct", name, "joss_print_mixed", &ir.TempValue{ValueType: ir.TypeMixed})
		if _, err := b.callTarget("direct", name, []ir.Value{ir.NewConstBool(true), ir.NewConstBool(false)}); err == nil {
			t.Fatal("ignored extra console operand")
		}
	}
	check("builtin", "cerr", "fn_Console_error")
	check("runtime", "str_concat", "joss_str_concat")
	check("direct", "joss_user", "joss_user")
	b.prog.AddFunction(ir.NewFunction("joss_user", ir.TypeI64))
	check("direct", "joss_user", "fn_joss_user")
	check("runtime", "joss_user", "fn_joss_user")
	if _, err := b.callTarget("runtime", "", nil); err == nil {
		t.Fatal("accepted missing target")
	}
}

func TestMissingDevViewChunkFailsOnBothCPUs(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		prog := ir.NewProgram("missing_view")
		fn := ir.NewFunction("main", ir.TypeI64)
		fn.EntryBlock.AddInstruction(&ir.CallRuntimeInst{Func: "joss_dev_view_chunk", Args: []ir.Value{ir.NewConstString("view"), ir.NewConstInt(0, ir.TypeI64)}, Dest: fn.NewTemp(ir.TypeString, "chunk")})
		fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
		prog.AddFunction(fn)
		_, _, err := SelectCodeEmitter(Target{OS: "linux", Arch: arch}, false).Compile(prog)
		if err == nil || !strings.Contains(err.Error(), "__joss_dev_view_chunk") {
			t.Errorf("%s: expected missing view owner, got %v", arch, err)
		}
	}
}

func TestScalarCallTargets(t *testing.T) {
	b := newNativeImage()
	b.prog = ir.NewProgram("conversions")
	integer := ir.NewConstInt(-42, ir.TypeI64)
	real := ir.NewConstFloat(-2.75, ir.TypeF64)
	for _, scope := range []string{"direct", "builtin"} {
		for _, tc := range []struct {
			name          string
			args          []ir.Value
			inline, label string
		}{
			{"intval", []ir.Value{integer}, "copy", ""},
			{"intval", []ir.Value{integer, integer}, "copy", ""},
			{"intval", []ir.Value{ir.NewConstBool(true)}, "copy", ""},
			{"intval", []ir.Value{real}, "float.truncate", ""},
			{"intval", []ir.Value{ir.NewConstString("-2")}, "", "fn_intval"},
			{"floatval", []ir.Value{integer}, "integer.toFloat", ""},
			{"doubleval", []ir.Value{real}, "copy", ""},
			{"doubleval", []ir.Value{ir.NewConstString("-2.5")}, "", "fn___joss_parse_float"},
		} {
			got, err := b.callTarget(scope, tc.name, tc.args)
			if err != nil || got.Inline != tc.inline || got.Label != tc.label {
				t.Errorf("%s/%+v: %+v %v", scope, tc, got, err)
			}
		}
	}
}
