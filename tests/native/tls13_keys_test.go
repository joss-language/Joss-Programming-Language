package native_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential_TLS13Keys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tls13_keys.joss")
	const source = `
array<int> $shared = [139, 212, 5, 79, 181, 91, 157, 99, 253, 251, 172, 249, 240, 75, 159, 13, 53, 230, 214, 63, 83, 117, 99, 239, 212, 98, 114, 144, 15, 137, 73, 45]
array<int> $hello = [134, 12, 6, 237, 192, 120, 88, 238, 142, 120, 240, 231, 66, 140, 88, 237, 214, 180, 63, 44, 163, 230, 233, 95, 2, 237, 6, 60, 240, 225, 202, 216]
array<int> $transcript = [150, 8, 16, 42, 15, 28, 204, 109, 182, 37, 11, 123, 126, 65, 123, 26, 0, 14, 170, 218, 61, 170, 228, 119, 122, 118, 134, 201, 255, 131, 223, 19]
array<int> $clientHandshake = [179, 237, 219, 18, 110, 6, 127, 53, 167, 128, 179, 171, 244, 94, 45, 143, 59, 26, 149, 7, 56, 245, 46, 150, 0, 116, 106, 14, 39, 165, 90, 33]
array<int> $serverHandshake = [182, 123, 125, 105, 12, 193, 108, 78, 117, 229, 66, 19, 203, 45, 55, 180, 233, 201, 18, 188, 222, 217, 16, 93, 66, 190, 253, 89, 211, 145, 173, 56]
array<int> $clientApplication = [158, 64, 100, 108, 231, 154, 127, 157, 192, 90, 248, 136, 155, 206, 101, 82, 135, 90, 250, 11, 6, 223, 0, 135, 247, 146, 235, 183, 193, 117, 4, 165]
array<int> $serverApplication = [161, 26, 249, 240, 85, 49, 248, 86, 173, 71, 17, 107, 69, 169, 80, 50, 130, 4, 180, 244, 75, 251, 107, 58, 75, 79, 31, 63, 203, 99, 22, 67]
JossTLS13KeySchedule $schedule = new JossTLS13KeySchedule($shared)
JossTLS13TrafficSecrets $handshake = $schedule->handshakeTraffic($hello)
JossTLS13TrafficSecrets $application = $schedule->applicationTraffic($transcript)
int $i = 0
while ($i < 32) {
    guard ($handshake->client[$i] == $clientHandshake[$i] && $handshake->server[$i] == $serverHandshake[$i]) : {
        throw "RFC 8448 handshake traffic secret mismatch"
    }
    guard ($application->client[$i] == $clientApplication[$i] && $application->server[$i] == $serverApplication[$i]) : {
        throw "RFC 8448 application traffic secret mismatch"
    }
    $i++
}
array<int> $verify = JossTLS13KeySchedule::finished($handshake->server, $hello)
JossTLS13KeySchedule::verifyFinished($handshake->server, $hello, $verify)
bool $rejected = false
try {
    JossTLS13KeySchedule::verifyFinished($handshake->client, $hello, $verify)
} catch ($error) {
    $rejected = strval($error) == "TLS 1.3 Finished verification failed"
}
guard ($rejected) : {
    throw "TLS 1.3 Finished accepted a different traffic secret"
}
print("TLS_KEYS_OK")
`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "tls13_keys", "native")
	if err != nil {
		t.Fatalf("build TLS13Keys: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "TLS_KEYS_OK" {
		t.Fatalf("JIT TLS13Keys: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "TLS_KEYS_OK" {
		t.Fatalf("AOT TLS13Keys: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
