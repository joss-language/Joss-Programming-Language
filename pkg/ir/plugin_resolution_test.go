package ir_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func TestPluginCallSignatures(t *testing.T) {
	p := parser.NewParser(parser.NewLexer(`
public func substr(): bool { return true; }
public func intval(int $n): bool { return $n > 0; }
public func send(): string { return "global"; }
public class Sender {
    public static func send(): bool { return false; }
}
public func forward() { return substr(); }
var $a = forward();
var $b = send();
var $c = Sender::send();
var $d = intval(1);
`))
	ast := p.ParseProgram()
	if errs := p.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
	prepared := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "plugin.joss", Program: ast}}, analyzer.NewEnvironment())
	if prepared.HasErrors() {
		t.Fatal(prepared.Diagnostics)
	}
	for _, mode := range []string{"analyzed", "plugin"} {
		t.Run(mode, func(t *testing.T) {
			prep := *prepared
			if mode == "plugin" {
				prep.Facts = analyzer.NewAnalysisFacts()
				prep.Environment.Builtins = map[string]analyzer.Callable{
					"substr": {Name: "substr", ReturnType: typesystem.Parse("string")},
				}
			}
			lowerer := ir.NewLowerer(&prep, nil)
			lowerer.OptLevel = 0
			prog, err := lowerer.LowerProgram("plugin")
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]ir.Type{
				"substr":      ir.TypeBool,
				"intval":      ir.TypeBool,
				"send":        ir.TypeString,
				"Sender_send": ir.TypeBool,
				"forward":     ir.TypeBool,
			}
			for _, fn := range prog.Functions {
				for _, block := range fn.Blocks {
					for _, inst := range block.Instructions {
						if call, ok := inst.(*ir.CallInst); ok {
							if typ, ok := want[call.Callee]; ok {
								if call.Dest == nil || !call.Dest.Type().Equal(typ) {
									t.Errorf("call %s should return %s\n%s", call.Callee, typ, prog.Dump())
								}
								delete(want, call.Callee)
							}
						}
					}
				}
			}
			if len(want) > 0 {
				t.Fatalf("missing calls %v\n%s", want, prog.Dump())
			}
		})
	}
}
