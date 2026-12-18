package ir

import "testing"

func TestLoopGCSafepoint(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		user, owner, allocate, want bool
	}{
		{"numeric", true, true, false, false},
		{"application", true, true, true, true},
		{"collector", false, true, true, false},
		{"missing owner", true, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fn := NewFunction("test", TypeVoid)
			header := fn.NewBlock("cond")
			body := fn.NewBlock("body")
			marker := &BinaryInst{Dest: fn.NewTemp(TypeI64, "sum"), Op: OpAdd}
			header.AddInstruction(marker)
			if tc.allocate {
				inner := &BasicBlock{Instructions: []Instruction{&CallInst{Callee: "churn"}}}
				body.AddInstruction(&TryCatchInst{CatchBlocks: []*BasicBlock{inner}})
			}
			l := Lowerer{currentFn: fn, currentUnitPath: "main.joss", hasLoopGC: tc.owner}
			if !tc.user {
				l.currentUnitPath = "<std/mem/gc.joss>"
			}
			l.pollLoopGC(header, 0)
			if !tc.want {
				if len(header.Instructions) != 1 || header.Instructions[0] != marker {
					t.Fatal("unexpected poll")
				}
				return
			}
			call, ok := header.Instructions[0].(*CallInst)
			if !ok || call.Callee != "__joss_memory_loop_poll" || len(header.Instructions) != 2 || header.Instructions[1] != marker {
				t.Fatalf("unexpected condition: %v", header.Instructions)
			}
		})
	}
}
