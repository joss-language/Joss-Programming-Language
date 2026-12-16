package native

import (
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestValueWordsResolveLocally(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, os := range []string{"linux", "windows", "darwin"} {
			t.Run(os+"-"+arch, func(t *testing.T) {
				p := ir.NewProgram("words")
				main := ir.NewFunction("main", ir.TypeI64)
				val := main.NewTemp(ir.TypeI64, "payload")
				main.EntryBlock.AddInstruction(&ir.UnboxValueInst{Dest: val, Val: ir.NewConstInt(1, ir.TypeI64)})
				present := main.NewTemp(ir.TypeBool, "present")
				main.EntryBlock.AddInstruction(&ir.CallRuntimeInst{Dest: present, Func: "joss_is_not_null", Args: []ir.Value{ir.NewConstString("s")}})
				truth := main.NewTemp(ir.TypeBool, "truth")
				main.EntryBlock.AddInstruction(&ir.CallRuntimeInst{Dest: truth, Func: "is_truthy", Args: []ir.Value{ir.NewConstString("s")}})
				for _, name := range []string{"is_int", "is_float", "is_null", "is_string", "is_array", "is_map"} {
					result := main.NewTemp(ir.TypeBool, name)
					main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{Dest: result, BuiltinID: name, Args: []ir.Value{ir.NewConstString("kind")}})
				}
				main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: val})
				p.AddFunction(main)
				target := Target{OS: os, Arch: arch}
				var image *nativeImage
				var err error
				if arch == "arm64" {
					b := NewARM64Builder(target, false)
					_, _, err = b.Compile(p)
					image = &b.nativeImage
				} else {
					b := NewMachineCodeBuilder(target, false)
					_, _, err = b.Compile(p)
					image = &b.nativeImage
				}
				if err != nil {
					t.Fatal(err)
				}
				for alias, owner := range map[string]string{
					"fn_is_float": "__joss_word_is_float", "fn_is_double": "__joss_word_is_float", "fn_is_null": "__joss_word_is_null", "fn_is_integer": "__joss_word_is_int",
					"fn___joss_value_kind": "__joss_word_kind",
					"fn_is_int":            "__joss_word_is_int",
					"fn_is_string":         "__joss_word_is_string",
					"fn_is_array":          "__joss_word_is_array",
					"fn_is_map":            "__joss_word_is_map",
					"joss_is_truthy":       "__joss_word_truthy", "fn_is_truthy": "__joss_word_truthy", "fn_boolval": "__joss_word_truthy", "fn___joss_decimal_truthy": "__joss_word_missing_decimal", "joss_unbox_value": "__joss_word_payload", "joss_is_not_null": "__joss_word_present", "fn_is_not_null": "__joss_word_present"} {
					addr, ok := image.labels[alias]
					entry, found := image.labels["fn_"+owner]
					if !ok || !found || addr != entry {
						t.Fatalf("%s is not bound to %s", alias, owner)
					}
					for _, imp := range image.dynamicImports {
						if imp.Symbol == alias {
							t.Fatalf("%s imported externally", alias)
						}
					}
				}
			})
		}
	}
}
