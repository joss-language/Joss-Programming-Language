package native_test

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential_DNSMessage(t *testing.T) {
	path := filepath.Join(wbRepoRoot(t), "tests", "grandb", "dns-codec.joss")
	work := t.TempDir()
	binary, out, err := wbBuildWithCLI(t, work, path, "dns-codec", "native")
	if err != nil {
		t.Fatalf("compile DNS codec: %v\n%s", err, out)
	}
	got, exit, err := wbRunBinary(t, binary, work, nil)
	if err != nil || exit != 0 || got != "DNS_CODEC_OK" {
		t.Fatalf("AOT DNS codec: exit %d (%v)\n%s", exit, err, got)
	}
	runDNSMessageJIT(t, work, path)
}
func runDNSMessageJIT(t *testing.T, work, path string) {
	t.Helper()
	cmd := exec.Command(wbBuildJossCLI(t), "run", path)
	cmd.Dir = work
	out, err := cmd.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(out)) != "DNS_CODEC_OK" {
		t.Fatalf("JIT DNS codec: %v\n%s", err, out)
	}
}
