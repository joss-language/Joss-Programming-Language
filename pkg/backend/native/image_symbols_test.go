package native

import (
	"github.com/jossecurity/joss/pkg/ir"
	"testing"
)

func TestBranchSymbolIndex(t *testing.T) {
	blocks := func(inst ...ir.Instruction) []*ir.BasicBlock { return []*ir.BasicBlock{{Instructions: inst}} }
	b := newNativeImage()
	if b.hasRelocTarget("entry") {
		t.Fatal("spurious initial symbol")
	}
	b.prog = &ir.Program{Functions: map[string]*ir.Function{"entry": {Blocks: blocks(
		&ir.TryCatchInst{
			TryBlocks:   blocks(&ir.CallInst{Callee: "invoke"}, &ir.CallRuntimeInst{Func: "runtime"}),
			CatchBlocks: blocks(&ir.CallBuiltinInst{BuiltinID: "builtin"}, &ir.CallHostServiceInst{ClassName: "Service", MethodName: "open"}),
		},
		&ir.ExternCallInst{Symbol: "external"}, &ir.CallIndirectInst{},
	)}}}
	for _, name := range []string{"invoke", "fn_invoke", "runtime", "fn_Service_open", "builtin", "external", "fn_external", "absent", "joss_invoke", "joss_closure_prepare_call"} {
		if b.programUsesAny(name) != programUsesAny(b.prog, name) {
			t.Errorf("inconsistent call lookup %s", name)
		}
	}
	for _, name := range []string{"fn_invoke", "runtime", "fn_Service_open", "builtin", "joss_invoke", "joss_closure_prepare_call"} {
		if !b.hasRelocTarget(name) {
			t.Errorf("missing %s", name)
		}
	}
	if b.hasRelocTarget("external", "entry", "next") || !b.programUsesAny("external") {
		t.Fatal("import and local references must stay separate")
	}
	b.emitPlannedBranch("amd64.jump", 0, "next")
	if !b.hasRelocTarget("next") {
		t.Fatal("missed new branch")
	}
	b.relocs = append(b.relocs, machineReloc{kind: relocTextLabel, targetLabel: "ptr"}, machineReloc{kind: relocROData, targetLabel: "str"})
	if !b.hasRelocTarget("ptr") || b.hasRelocTarget("str") {
		t.Fatal("incorrect label index")
	}
}

func TestNativeStackFrameSource(t *testing.T) {
	fn := ir.NewFunction("write", ir.TypeVoid)
	for path, want := range map[string]string{"<std/mem/word_format.joss>": "word_format.joss", "src/probe.joss": "probe.joss", "src/keep>": "keep>", "": "main.joss"} {
		fn.SourceFile = path
		if got := nativeStackFrameText(fn, 17); got != "  at write ("+want+":17)\n" {
			t.Errorf("%q: %q", path, got)
		}
	}
}
