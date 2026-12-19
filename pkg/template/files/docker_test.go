package files

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestDockerReleaseOrder(t *testing.T) {
	jq, err := exec.LookPath("jq")
	if err != nil {
		t.Skip("jq is required to execute the Dockerfile selector")
	}
	_, tail, ok := strings.Cut(dockerBuilder, "jq -esr '")
	filter, _, end := strings.Cut(tail, "' \"$pages\"")
	if !ok || !end {
		t.Fatal("missing Dockerfile release selector")
	}
	filter = strings.ReplaceAll(filter, "\\\n", "")
	for _, pair := range [][2]string{
		{"v3.6.8.6", "v3.6.8.6-beta.15"},
		{"v3.6.8.7-beta.1", "v3.6.8.6"},
		{"v3.6.8.6-beta.10", "v3.6.8.6-beta.9"},
		{"v3.6.10", "v3.6.9"},
		{"v3.6.8.6-rc.1", "v3.6.8.6-beta.15"},
	} {
		var input strings.Builder
		enc := json.NewEncoder(&input)
		for i, tag := range []string{pair[0], pair[1], "v99", "not-a-version"} {
			if err := enc.Encode([]map[string]any{{"tag_name": tag, "prerelease": strings.Contains(tag, "-"), "draft": i == 2, "published_at": i + 1}}); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(jq, "-esr", filter)
		cmd.Stdin = strings.NewReader(input.String())
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != pair[0] {
			t.Errorf("order %v: %s (%v)", pair, out, err)
		}
	}
}
