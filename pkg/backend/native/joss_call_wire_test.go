package native

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestPhase52ExecutableOnlyMatchesTrace(t *testing.T) {
	program := ir.NewProgram("wire_output")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(42, ir.TypeI64)})
	program.AddFunction(main)
	for _, target := range []Target{
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.DashString(), func(t *testing.T) {
			full, listing, err := emitterForBuild(BuildOptions{Target: target, Trace: true}).Compile(program)
			if err != nil || len(full) == 0 || !strings.Contains(listing, "fn_main:") {
				t.Fatalf("traced build: %v, length %d, listing %.240s", err, len(full), listing)
			}
			compact, listing, err := emitterForBuild(BuildOptions{Target: target}).Compile(program)
			if err != nil || listing != "" || !bytes.Equal(compact, full) {
				t.Fatalf("executable-only build: %v, got %d bytes, expected %d", err, len(compact), len(full))
			}
		})
	}
}

// Feed malformed JNB1 directly, bypassing the Go IR verifier, to check the
// Joss selector's trust boundary. A parameter must not alias a temporary.
func TestPhase52RejectsInvalidParameterIndex(t *testing.T) {
	for _, tc := range []struct {
		name             string
		declaration, use int
		diagnostic       string
	}{
		{"noncontiguous declaration", 1, 0, "JOSS-WIRE-004"},
		{"undeclared parameter", 0, 1, "JOSS-SEL-002"},
		{"wrapped index", 0, -1, "JOSS-SEL-002"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("bad_param")
			main := ir.NewFunction("main", ir.TypeI64)
			main.Params = []*ir.ParamValue{{Index: tc.declaration, Name: "n", ValueType: ir.TypeI64}}
			main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: &ir.ParamValue{Index: tc.use, Name: "n", ValueType: ir.TypeI64}})
			p.AddFunction(main)
			target := HostTarget()
			req, err := EncodeJossBackendRequest(p, target, "jit", false)
			if err != nil {
				t.Fatal(err)
			}
			response, err := NewJossNativeBackend(target, false).CompileWireRaw(req)
			if err != nil {
				t.Fatal(err)
			}
			image, err := DecodeJossBackendResponse(response)
			if image != nil || err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("invalid parameter accepted or wrong error: image=%v err=%v", image != nil, err)
			}
		})
	}
}

func TestWireDirectCallNames(t *testing.T) {
	p := ir.NewProgram("direct")
	main := ir.NewFunction("main", ir.TypeVoid)
	p.AddFunction(main)
	for _, name := range []string{"Model_registerClass", "fn_user", "user"} {
		p.AddFunction(ir.NewFunction(name, ir.TypeVoid))
	}
	aliases := map[string]string{"fn_user": "user", "fn_alias": "user"}
	for input, want := range map[string]string{
		"fn_Model_registerClass": "Model_registerClass",
		"fn_user":                "fn_user",
		"fn_alias":               "user",
		"fn_missing":             "fn_missing",
	} {
		items, err := lowerOneWireInst(p, main, &ir.CallInst{Callee: input}, "", false, aliases)
		if err != nil || len(items) != 1 || items[0].op != "call" || items[0].callee != want {
			t.Errorf("call %q, want %q, got %+v, err %v", input, want, items, err)
		}
	}
}
