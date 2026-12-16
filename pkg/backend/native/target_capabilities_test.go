package native

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestTargetCapabilitiesDoNotEquateEmissionWithVerification(t *testing.T) {
	for _, name := range []string{"windows-arm64", "linux-arm64", "darwin-amd64", "darwin-arm64", "android-arm64"} {
		target, err := ParseTarget(name)
		if err != nil {
			t.Fatal(err)
		}
		capability, ok := LookupTargetCapabilities(target)
		if !ok || !capability.AOT {
			t.Fatalf("%s must remain an emit-capable target", name)
		}
		if name == "windows-arm64" && !capability.JIT {
			t.Fatal("Windows ARM64 must expose its in-memory import and relocation path")
		}
		if capability.Level != SupportEmitOnly {
			t.Fatalf("%s level = %s, want %s until real-hardware execution passes", name, capability.Level, SupportEmitOnly)
		}
	}
}

func TestParseTargetNormalizesDocumentedArchitectureSpellings(t *testing.T) {
	for input, want := range map[string]string{
		"linux-aarch64":  "linux-arm64",
		"linux-arm69":    "linux-arm64",
		"windows-x86_64": "windows-amd64",
		"windows-amd69":  "windows-amd64",
	} {
		got, err := ParseTarget(input)
		if err != nil {
			t.Fatalf("ParseTarget(%q): %v", input, err)
		}
		if got.DashString() != want {
			t.Fatalf("ParseTarget(%q) = %s, want %s", input, got.DashString(), want)
		}
	}
}

func TestKnownTargetCapabilitiesAreStableAndComplete(t *testing.T) {
	got := KnownTargetCapabilities()
	if len(got) != 7 {
		t.Fatalf("known target count = %d, want 7", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].Target.DashString() >= got[i].Target.DashString() {
			t.Fatalf("target registry is not sorted: %s before %s", got[i-1].Target, got[i].Target)
		}
	}
}

func TestResolveBuildTargetUsesCanonicalAliasesAndFailsClosed(t *testing.T) {
	resolved, capability, err := ResolveBuildTarget(Target{OS: "macos", Arch: "arm69"})
	if err != nil {
		t.Fatal(err)
	}
	if got := resolved.DashString(); got != "darwin-arm64" {
		t.Fatalf("resolved target = %s, want darwin-arm64", got)
	}
	if !capability.AOT || capability.Level != SupportEmitOnly {
		t.Fatalf("unexpected resolved capability: %#v", capability)
	}

	_, _, err = ResolveBuildTarget(Target{OS: "freebsd", Arch: "riscv64"})
	if err == nil || !strings.Contains(err.Error(), "JOSS-NATIVE-001") || !strings.Contains(err.Error(), "freebsd/riscv64") {
		t.Fatalf("unsupported target diagnostic = %v", err)
	}
}

func TestExecutableOnHostRequiresRealHardwareVerification(t *testing.T) {
	capability, ok := LookupTargetCapabilities(HostTarget())
	if !ok {
		return
	}
	if capability.ExecutableOnHost != capability.CoreVerified() {
		t.Fatalf("host execution flag = %v, verified = %v", capability.ExecutableOnHost, capability.CoreVerified())
	}
}

func TestBuildRejectsUnknownTargetBeforeWritingArtifacts(t *testing.T) {
	program := ir.NewProgram("invalid_target")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(main)

	output := filepath.Join(t.TempDir(), "must-not-exist")
	_, err := BuildProgram(program, BuildOptions{
		Target:     Target{OS: "freebsd", Arch: "riscv64"},
		OutputPath: output,
		Trace:      true,
	})
	if err == nil || !strings.Contains(err.Error(), "JOSS-NATIVE-001") {
		t.Fatalf("invalid target error = %v", err)
	}
	if _, statErr := os.Stat(output); !os.IsNotExist(statErr) {
		t.Fatalf("invalid target wrote output artifact %s", output)
	}
	if _, statErr := os.Stat(filepath.Join(filepath.Dir(output), "invalid_target.ir")); !os.IsNotExist(statErr) {
		t.Fatalf("invalid target wrote trace artifact")
	}
}
