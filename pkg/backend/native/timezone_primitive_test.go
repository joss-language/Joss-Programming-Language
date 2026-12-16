package native_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestPureJossNowCompilesForSupportedTargets(t *testing.T) {
	parsed := parser.NewParser(parser.NewLexer(`echo now("Y-m-d H:i:s T");`))
	program := parsed.ParseProgram()
	if errs := parsed.Errors(); len(errs) != 0 {
		t.Fatalf("parse now() fixture: %v", errs)
	}
	units := []analyzer.SourceUnit{{Path: "now_target_test.joss", Program: program}}
	targets := []backend.Target{
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	}
	for _, target := range targets {
		t.Run(target.DashString(), func(t *testing.T) {
			prepared := core.AnalyzeSourceUnitsForTarget(units, target.OS, target.Arch).Prepared
			if prepared.HasErrors() {
				t.Fatal(prepared.Diagnostics)
			}
			reach := analyzer.BuildReachabilityGraph(prepared, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
			lowered, err := ir.LowerAndVerify(prepared, "pure_joss_now_targets", reach)
			if err != nil {
				t.Fatal(err)
			}
			binary, _, err := backend.SelectCodeEmitter(target, false).Compile(lowered)
			if err != nil {
				t.Fatalf("compile %s: %v", target, err)
			}
			if len(binary) == 0 {
				t.Fatalf("compile %s emitted an empty binary", target)
			}
		})
	}
}
