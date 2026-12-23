package native_test

import (
	"runtime"
	"sort"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestPhase52g_SelfCompileProbe(t *testing.T) {
	const entrySource = `public func main(): int {
    return __joss_backend_mailbox_run()
}
`
	p := parser.NewParser(parser.NewLexer(entrySource))
	progAST := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parse main: %v", p.Errors())
	}
	host := backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	units := []analyzer.SourceUnit{{Path: "backend_seed_entry.joss", Program: progAST}}
	res := core.AnalyzeSourceUnitsForTarget(units, host.OS, host.Arch)
	if res.Prepared.HasErrors() {
		t.Fatalf("analyze: %v", res.Prepared.Diagnostics)
	}
	graph := analyzer.BuildReachabilityGraph(res.Prepared, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
	irProg, err := ir.LowerAndVerify(res.Prepared, "joss_backend_seed", graph)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	backend.StripMailboxStaticInit(irProg)
	if err := ir.NewVerifier().Verify(irProg); err != nil {
		t.Fatalf("verify: %v", err)
	}

	// Collect all distinct builtins, extern_calls (empty lib), and call_runtime targets
	builtins := map[string]bool{}
	externs := map[string]bool{}
	runtimes := map[string]bool{}
	var walk func([]*ir.BasicBlock)
	walk = func(blocks []*ir.BasicBlock) {
		for _, b := range blocks {
			for _, inst := range b.Instructions {
				switch c := inst.(type) {
				case *ir.TryCatchInst:
					walk(c.TryBlocks)
					walk(c.CatchBlocks)
				case *ir.CallBuiltinInst:
					builtins[c.BuiltinID] = true
				case *ir.ExternCallInst:
					if c.LibraryPath == "" {
						externs[c.Symbol] = true
					}
				case *ir.CallRuntimeInst:
					runtimes[c.Func] = true
				}
			}
		}
	}
	for _, fn := range irProg.Functions {
		walk(fn.Blocks)
	}
	printSet := func(label string, m map[string]bool) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		t.Logf("%s (%d): %v", label, len(keys), keys)
	}
	printSet("builtins", builtins)
	printSet("empty-lib externs", externs)
	printSet("call_runtime", runtimes)
	t.Logf("total IR functions: %d, globals: %d", len(irProg.Functions), len(irProg.Globals))

	joss := backend.NewJossNativeBackend(host, false)
	img, err := joss.CompileJITWireImage(irProg)
	if err != nil {
		t.Fatalf("self-compile backend on %s: %v", host, err)
	}
	if img.Format != "jit" || len(img.Text) == 0 || len(img.Relocs) != 0 || len(img.ExecutableBytes) != 0 {
		t.Fatalf("expected a fully linked position-independent JIT image for %s", host)
	}
	t.Logf("SELF-COMPILE SUCCEEDED: text=%d rodata=%d data=%d relocs=%d imports=%d",
		len(img.Text), len(img.ROData), img.DataSize, len(img.Relocs), len(img.Imports))
}
