package native

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func capabilityProbe(className, methodName string) *ir.Program {
	program := ir.NewProgram("capability_probe")
	function := ir.NewFunction("main", ir.TypeI64)
	function.EntryBlock.AddInstruction(&ir.CallHostServiceInst{
		ClassName:  className,
		MethodName: methodName,
	})
	program.AddFunction(function)
	return program
}

func TestValidateAOTCapabilitiesUsesNativeEmitterPolicy(t *testing.T) {
	for _, target := range []Target{
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		if err := ValidateAOTCapabilities(capabilityProbe("Request", "input"), target); err == nil || !strings.Contains(err.Error(), "Request::input") {
			t.Errorf("Request::input without a Joss owner must fail AOT preflight for %s: %v", target.DashString(), err)
		}
		if err := ValidateAOTCapabilities(capabilityProbe("Auth", "login"), target); err == nil || !strings.Contains(err.Error(), "Auth::login") {
			t.Errorf("Auth::login without a Joss owner must fail AOT preflight for %s; got %v", target.DashString(), err)
		}
	}
}

func TestResponseOwnersRequiredAcrossTargets(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		target := Target{OS: "linux", Arch: arch}
		for _, id := range []string{"json", "response", "redirect", "session"} {
			for _, call := range []ir.Instruction{&ir.CallBuiltinInst{BuiltinID: id}, &ir.CallInst{Callee: id}, &ir.CallRuntimeInst{Func: "fn_" + id}} {
				p := ir.NewProgram("missing_response_owner")
				main := ir.NewFunction("main", ir.TypeI64)
				main.EntryBlock.AddInstruction(call)
				main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
				p.AddFunction(main)
				for _, jit := range []bool{false, true} {
					if err := validateSharedBackendCapabilities(p, target, jit); err == nil || !strings.Contains(err.Error(), "HTTP helper "+id) {
						t.Errorf("%s %T %s jit=%v: %v", arch, call, id, jit, err)
					}
				}
			}
		}
	}
}

func TestDirectoryOwnersRequiredAcrossTargets(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, id := range []string{"mkdir", "is_dir", "is_file", "file_exists", "file_get_contents", "__joss_file_get_bytes"} {
			p := ir.NewProgram("missing_file_owner")
			main := ir.NewFunction("main", ir.TypeI64)
			main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{BuiltinID: id})
			main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
			p.AddFunction(main)
			for _, jit := range []bool{false, true} {
				if err := validateSharedBackendCapabilities(p, Target{OS: "linux", Arch: arch}, jit); err == nil || !strings.Contains(err.Error(), id+" (missing Joss implementation)") {
					t.Errorf("%s %s jit=%v: %v", arch, id, jit, err)
				}
			}
		}
	}
}

func TestUnimplementedArchivePrimitiveNeverReturnsFalseSilently(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, call := range []ir.Instruction{
			&ir.CallBuiltinInst{BuiltinID: "__joss_zip_extract"},
			&ir.CallRuntimeInst{Func: "joss_zip_extract"},
			&ir.CallInst{Callee: "fn___joss_zip_extract"},
		} {
			p := ir.NewProgram("archive")
			main := ir.NewFunction("main", ir.TypeI64)
			main.EntryBlock.AddInstruction(call)
			main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
			p.AddFunction(main)
			for _, jit := range []bool{false, true} {
				if err := validateSharedBackendCapabilities(p, Target{OS: "linux", Arch: arch}, jit); err == nil || !strings.Contains(err.Error(), "Zip::extract") {
					t.Errorf("%s %T jit=%v: %v", arch, call, jit, err)
				}
			}
		}
	}
}

func TestFileReaderPreflightLinksBeforeValidation(t *testing.T) {
	for _, id := range []string{"file_get_contents", "__joss_file_get_bytes"} {
		p := ir.NewProgram("preflight")
		main := ir.NewFunction("main", ir.TypeI64)
		main.EntryBlock.AddInstruction(&ir.CallBuiltinInst{BuiltinID: id, Args: []ir.Value{ir.NewConstString("test.bin")}})
		main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
		p.AddFunction(main)
		target := Target{OS: "linux", Arch: "amd64"}
		if err := ValidateAOTCapabilities(p, target); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if len(p.Functions) != 1 {
			t.Fatal("preflight modified the caller")
		}
		p.AddFunction(ir.NewFunction(id, ir.TypeI64))
		if err := ValidateAOTCapabilities(p, target); err == nil {
			t.Fatal("accepted a reserved file owner")
		}
	}
}
