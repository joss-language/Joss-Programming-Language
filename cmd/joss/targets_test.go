package main

import (
	"encoding/json"
	"os/exec"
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
