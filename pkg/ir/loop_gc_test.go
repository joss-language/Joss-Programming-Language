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
			l.prog = NewProgram("poll")
			exit := fn.NewBlock("exit")
			l.recordLoopGC(header, exit, 0)
			exit.AddInstruction(&CallInst{Callee: "unrelated"})
			l.insertLoopGCPolls()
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

func TestLoopGCDirectCalls(t *testing.T) {
	for _, tc := range []struct {
		name string
		leaf Instruction
		want bool
	}{
		{"arithmetic", &BinaryInst{Dest: NewFunction("add", TypeI64).NewTemp(TypeI64, "sum"), Op: OpAdd}, false},
		{"allocates", &NewArrayInst{}, true},
		{"recursive", &CallInst{Callee: "wrapper"}, true},
		{"unresolved", &CallInst{Callee: "unknown"}, true},
		{"indirect", &CallIndirectInst{}, true},
		{"boxes", &BoxValueInst{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := NewFunction("main", TypeVoid)
			l := Lowerer{currentFn: main, prog: NewProgram("test"), hasLoopGC: true, currentUnitPath: "main.joss"}
			header := main.NewBlock("cond")
			exit := main.NewBlock("exit")
			body := main.NewBlock("body")
			body.AddInstruction(&CallInst{Callee: "wrapper"})
			l.recordLoopGC(header, exit, 1)
			// Lowering a later catch can reuse this slice. The saved block must survive.
			main.Blocks[3] = exit
			wrapper := NewFunction("wrapper", TypeI64)
			wrapper.EntryBlock.AddInstruction(&CallInst{Callee: "leaf"})
			leaf := NewFunction("leaf", TypeI64)
			leaf.EntryBlock.AddInstruction(tc.leaf)
			l.prog.AddFunction(wrapper)
			l.prog.AddFunction(leaf)
			l.insertLoopGCPolls()
			if got := len(header.Instructions) != 0; got != tc.want {
				t.Fatalf("poll = %v, want %v", got, tc.want)
			}
		})
	}
}
