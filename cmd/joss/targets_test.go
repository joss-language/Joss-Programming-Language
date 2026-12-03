package main

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestTargetsJSONUsesCanonicalCapabilityRegistry(t *testing.T) {
	cmd := exec.Command("go", "run", ".", "targets", "--json", "--target=linux-arm64")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("joss targets: %v", err)
	}
	var payload struct {
		Targets []struct {
			Level string `json:"level"`
		} `json:"targets"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		t.Fatalf("invalid targets JSON: %v\n%s", err, out)
	}
	if len(payload.Targets) != 1 || payload.Targets[0].Level != "emit-only" {
		t.Fatalf("unexpected targets payload: %s", out)
	}
}

func TestTargetsInvalidFilterReturnsFailureForCI(t *testing.T) {
	cmd := exec.Command("go", "run", ".", "targets", "--json", "--target=freebsd-riscv64")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("invalid target unexpectedly succeeded: %s", out)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() == 0 {
		t.Fatalf("invalid target error = %v", err)
	}
	if text := string(out); !strings.Contains(text, "JOSS-NATIVE-001") || !strings.Contains(text, "freebsd") {
		t.Fatalf("invalid target diagnostic = %q", text)
	}
}
