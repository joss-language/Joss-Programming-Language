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
				if osName == "darwin" && f.Name == "__joss_darwin_socket_open" {
					for _, block := range f.Blocks {
						for _, inst := range block.Instructions {
							if call, ok := inst.(*ir.ExternCallInst); ok && call.LibraryPath == "c" && call.Symbol == "socket" {
								linked["libSystem.socket"] = true
							}
						}
					}
				}
			}
			if osName == "darwin" && !linked["libSystem.socket"] {
				t.Error("listener did not resolve the Darwin socket import")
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

func TestPhase52POSIXStreamDescriptor(t *testing.T) {
	for _, target := range []Target{{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}, {OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"}, {OS: "android", Arch: "arm64"}} {
		t.Run(target.DashString(), func(t *testing.T) {
			p, err := ir.LinkPOSIXStreams(ir.NewProgram("streams"), target.OS, target.Arch)
			if err != nil {
				t.Fatal(err)
			}
			main := ir.NewFunction("main", ir.TypeVoid)
			for symbol, owner := range posixStreamOwners {
				call := &ir.ExternCallInst{Symbol: symbol, RetType: ir.TypeI64}
				items, err := lowerOneWireInst(p, main, call, "", false, nil)
				if err != nil || len(items) != 1 || items[0].op != "call" || items[0].callee != owner {
					t.Fatalf("%s: %v %v", symbol, items, err)
				}
				f := p.Functions[owner]
				seen := 0
				for _, b := range f.Blocks {
					for _, inst := range b.Instructions {
						if raw, ok := inst.(*ir.ExternCallInst); ok {
							ops, err := lowerOneWireInst(p, f, raw, "", false, nil)
							if err != nil || len(ops) != 1 || ops[0].op != "extern_call" || ops[0].callee != raw.Symbol {
								t.Fatalf("recursive descriptor conversion in %s", owner)
							}
							seen++
						}
					}
				}
				if seen != 1 {
					t.Fatalf("%s: %d descriptor calls", owner, seen)
				}
			}
		})
	}
}
