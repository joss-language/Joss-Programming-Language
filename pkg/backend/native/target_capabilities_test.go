package native

import "testing"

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
