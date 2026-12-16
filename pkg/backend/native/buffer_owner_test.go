package native_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestNativeByteBuffer_MultiArchAndJIT(t *testing.T) {
	const source = `
public func main(): int {
    var $buf = new ByteBuffer(32)
    $buf->appendByte(0)
    $buf->appendByte(0)
    $buf->set(0, 65)
    $buf->set(1, 7)
    int $result = $buf->get(0) + $buf->get(1) + $buf->len()
    $buf->free()
    return $result
}`
	p := parser.NewParser(parser.NewLexer(source))
	units := []analyzer.SourceUnit{{Path: "bytebuf_test.joss", Program: p.ParseProgram()}}
	if len(p.Errors()) != 0 {
		t.Fatal(p.Errors())
	}
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.DashString(), func(t *testing.T) {
			prepared := core.AnalyzeSourceUnitsForTarget(units, target.OS, target.Arch).Prepared
			if prepared.HasErrors() {
				t.Fatal(prepared.Diagnostics)
			}
			reach := analyzer.BuildReachabilityGraph(prepared, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
			prog, err := ir.LowerAndVerify(prepared, "bytebuf_test", reach)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := backend.SelectCodeEmitter(target, false).Compile(prog); err != nil {
				t.Fatalf("ByteBuffer compile failed: %v", err)
			}
			if target != backend.HostTarget() {
				return
			}
			jit, err := backend.SelectCodeEmitter(target, true).CompileInMemory(prog)
			if err != nil {
				t.Fatal(err)
			}
			defer jit.Free()
			if code, err := jit.Execute(); err != nil || code != 74 {
				t.Fatalf("ByteBuffer JIT result = %d, error %v, want 74", code, err)
			}
		})
	}
}
