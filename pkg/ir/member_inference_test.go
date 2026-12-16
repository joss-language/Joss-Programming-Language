package ir_test

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func lowerMemberInferenceSource(t *testing.T, source string) *ir.Program {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(source))
	ast := p.ParseProgram()
	if errs := p.Errors(); len(errs) != 0 {
		t.Fatalf("parser errors: %v", errs)
	}
	prep := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "member_inference.joss", Program: ast}}, analyzer.NewEnvironment())
	if prep.HasErrors() {
		t.Fatalf("semantic errors: %v", prep.Diagnostics)
	}
	lowerer := ir.NewLowerer(prep, nil)
	lowerer.OptLevel = 0
	program, err := lowerer.LowerProgram("member_inference")
	if err != nil {
		t.Fatalf("lowering failed: %v", err)
	}
	return program
}

func TestMemberInferenceIsolatesGlobalAndMethodReturnTypes(t *testing.T) {
	program := lowerMemberInferenceSource(t, `
public func send(): string { return "global"; }
public class Sender {
    public func send(): int { return 7; }
}
var $sender = new Sender();
string $global = send();
int $method = $sender->send();
`)
	if got := program.Functions["send"].ReturnType; !got.Equal(ir.TypeString) {
		t.Fatalf("global send return type = %s, want string", got)
	}
	if got := program.Functions["Sender_send"].ReturnType; !got.Equal(ir.TypeI64) {
		t.Fatalf("method send return type = %s, want int", got)
	}
	if dump := program.Dump(); !strings.Contains(dump, "@send") || !strings.Contains(dump, "@Sender_send") {
		t.Fatalf("lowered program lost one of the homonymous call targets:\n%s", dump)
	}
}

func TestPluginFacadeInstanceMethodKeepsReceiver(t *testing.T) {
	program := lowerMemberInferenceSource(t, `
public class PluginFacade {
    public string $value = "ok";
    public func run(): string { return $this->value; }
    public static func invoke(): string {
        return PluginFacade::run();
    }
}
PluginFacade::invoke();
`)
	fn := program.Functions["PluginFacade_invoke"]
	if fn == nil {
		t.Fatal("plugin facade method was not lowered")
	}
	for _, block := range fn.Blocks {
		for _, instruction := range block.Instructions {
			call, ok := instruction.(*ir.CallInst)
			if !ok || call.Callee != "PluginFacade_run" {
				continue
			}
			if len(call.Args) != 1 || call.Args[0].Type().Kind != ir.TypeKindPtr {
				t.Fatalf("expected a single instance receiver, got %v", call.Args)
			}
			return
		}
	}
	t.Fatalf("missing instance call in facade:\n%s", program.Dump())
}
