package core

import (
	"strings"
	"testing"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

func TestSelfHostedFrontendExecutesThroughJossRuntime(t *testing.T) {
	source := `
public func compileDemo(): string {
    CompilerFrontend $frontend = new CompilerFrontend()
    IRProgram $program = $frontend->compile("int $x = 1", "demo")
    NativeCodegen $codegen = new NativeCodegen()
    NativeImage $image = $codegen->emit($program)
    NativeImage $armImage = $codegen->emitForArchitecture($program, "aarch64")
    return $program->dump() . "|" . $image->architecture . ":" . strval($image->size()) . "|" . $armImage->architecture . ":" . strval($armImage->size())
}
`
	p := parser.NewParser(parser.NewLexer(source))
	program := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("test source parser errors: %v", p.Errors())
	}
	units := append(std.GetStdlibUnits(), semanticanalyzer.SourceUnit{Path: "selfhost_compiler_test.joss", Program: program})
	report := AnalyzeSourceUnits(units)
	if report.HasErrors() {
		report.PrintReport()
		t.Fatalf("self-hosted compiler source failed semantic analysis")
	}
	runtime := NewRuntime()
	defer runtime.Free()
	runtime.ExecutePrepared(report.Prepared)
	fn := runtime.Functions["compileDemo"]
	if fn == nil {
		t.Fatal("compileDemo was not registered")
	}
	result, ok := runtime.CallMethodEvaluated(fn, nil, nil).(string)
	if !ok || !strings.Contains(result, "; Joss Native IR: demo") || !strings.Contains(result, "return 0") || !strings.Contains(result, "x86_64:6") || !strings.Contains(result, "aarch64:8") {
		t.Fatalf("self-hosted frontend produced unexpected IR: %v", result)
	}
}
