package native

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func makeExternProgram(lib string) *ir.Program {
	prog := ir.NewProgram("extern_manifest_test")
	prog.AddExternLibrary(lib)
	fn := ir.NewFunction("main", ir.TypeI64)
	bb := fn.EntryBlock
	res := fn.NewTemp(ir.TypeI64, "r")
	bb.AddInstruction(&ir.ExternCallInst{
		Dest:        res,
		Symbol:      "custom_fn",
		LibraryPath: lib,
		CallingConv: "C",
		RetType:     ir.TypeI64,
	})
	bb.SetTerminator(&ir.ReturnTerminator{Val: res})
	prog.AddFunction(fn)
	return prog
}

func TestLLVMManifest_CoreOSLibrariesStayNative(t *testing.T) {
	for _, lib := range []string{"KERNEL32.dll", "ws2_32.dll", "bcrypt.dll", "c", "libSystem.B.dylib"} {
		prog := makeExternProgram(lib)
		needsLLVM, err := ValidateAndResolveLLVMBridge(prog, LLVMManifestConfig{})
		if err != nil {
			t.Fatalf("core OS lib %q unexpectedly failed validation: %v", lib, err)
		}
		if needsLLVM {
			t.Fatalf("core OS lib %q should stay on Joss Native, not activate LLVM", lib)
		}
	}
}

func TestLLVMManifest_UndeclaredExternalLibraryBlockedWithJOSSLLVM001(t *testing.T) {
	prog := makeExternProgram("libcustom_codec.a")
	needsLLVM, err := ValidateAndResolveLLVMBridge(prog, LLVMManifestConfig{})
	if err == nil {
		t.Fatalf("expected JOSS-LLVM-001 error when llvm is not declared in joss.yaml")
	}
	if !strings.Contains(err.Error(), "JOSS-LLVM-001") {
		t.Fatalf("expected JOSS-LLVM-001 in error, got: %v", err)
	}
	if needsLLVM {
		t.Fatalf("expected needsLLVM=false on error")
	}
}

func TestLLVMManifest_MissingLibraryEntryBlockedWithJOSSEXTERN001(t *testing.T) {
	prog := makeExternProgram("libcustom_codec.a")
	manifest := ParseLLVMManifest("name: my_app\nllvm: true\nlibraries:\n  - libother.a\n")
	needsLLVM, err := ValidateAndResolveLLVMBridge(prog, manifest)
	if err == nil {
		t.Fatalf("expected JOSS-EXTERN-001 error when library is missing from joss.yaml")
	}
	if !strings.Contains(err.Error(), "JOSS-EXTERN-001") {
		t.Fatalf("expected JOSS-EXTERN-001 in error, got: %v", err)
	}
	if needsLLVM {
		t.Fatalf("expected needsLLVM=false on error")
	}
}

func TestLLVMManifest_DeclaredExternalLibraryAutoActivatesLLVMBridge(t *testing.T) {
	prog := makeExternProgram("libcustom_codec.a")
	manifest := ParseLLVMManifest("name: my_app\nllvm: true\nlibraries:\n  - libcustom_codec.a\n")
	needsLLVM, err := ValidateAndResolveLLVMBridge(prog, manifest)
	if err != nil {
		t.Fatalf("expected declared external library to pass validation, got: %v", err)
	}
	if !needsLLVM {
		t.Fatalf("expected needsLLVM=true when external library is declared with llvm: true")
	}
}
