package native

import (
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestWireListenerLinksTransitiveOwners(t *testing.T) {
	p := ir.NewProgram("listener")
	main := ir.NewFunction("main", ir.TypeVoid)
	p.AddFunction(main)
	call := &ir.CallHostServiceInst{ClassName: "Socket", MethodName: "listen", Args: []ir.Value{ir.NewConstString("localhost"), ir.NewConstString("8080")}}
	main.EntryBlock.AddInstruction(call)
	for _, osName := range []string{"windows", "linux", "darwin"} {
		t.Run(osName, func(t *testing.T) {
			functions, aliases, err := attachManagedRuntimeForWire(p, Target{OS: osName, Arch: "amd64"})
			if err != nil {
				t.Fatal(err)
			}
			linked := map[string]bool{}
			for _, f := range functions {
				linked[f.Name] = true
			}
			for _, owner := range []string{"__joss_listen_socket", "__joss_managed_leaf_bytes", "__joss_managed_arena_allocate", "__joss_managed_arena_reset"} {
				if !linked[owner] {
					t.Errorf("missing %s", owner)
				}
			}
			items, err := lowerOneWireInst(p, main, call, "", false, aliases)
			if err != nil || len(items) != 1 || items[0].callee != "__joss_listen_socket" {
				t.Fatalf("listener call = %+v, %v", items, err)
			}
		})
	}
}
