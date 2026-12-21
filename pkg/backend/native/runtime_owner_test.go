package native

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestNativeOwnersRejectPartialIR(t *testing.T) {
	for _, tc := range []struct {
		name, missing string
		builtin       bool
	}{
		{"joss_memory_gc_collect_raw", "__joss_gc_mark_native", false},
		{"__joss_get_embedded_asset", "__joss_get_embedded_asset", true},
	} {
		for _, arch := range []string{"amd64", "arm64"} {
			p := ir.NewProgram("owners")
			fn := ir.NewFunction("main", ir.TypeI64)
			if tc.builtin {
				fn.EntryBlock.AddInstruction(&ir.CallBuiltinInst{Dest: fn.NewTemp(ir.TypeString, "asset"), BuiltinID: tc.name, Args: []ir.Value{ir.NewConstString("/x.txt")}})
			} else {
				fn.EntryBlock.AddInstruction(&ir.CallRuntimeInst{Dest: fn.NewTemp(ir.TypeI64, "count"), Func: tc.name})
			}
			fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
			p.AddFunction(fn)
			emitter := SelectCodeEmitter(Target{OS: "linux", Arch: arch}, false)
			if binary, _, err := emitter.Compile(p); err == nil || !strings.Contains(err.Error(), tc.missing) || len(binary) > 0 {
				t.Fatalf("%s/%s: accepted missing owner: %v", arch, tc.name, err)
			}
		}
	}
}

func TestNativeUnusedCollectorOmitted(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		p := ir.NewProgram("unused")
		fn := ir.NewFunction("main", ir.TypeI64)
		fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
		p.AddFunction(fn)
		_, listing, err := SelectCodeEmitter(Target{OS: "linux", Arch: arch}, false).Compile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"__joss_gc_mark_ptr", "joss_memory_gc_collect_raw", "fn___joss_managed_heap_sweep", "joss_memory_gc_stat_raw"} {
			if strings.Contains(listing, name+":") {
				t.Fatalf("%s linked unused %s", arch, name)
			}
		}
	}
}
