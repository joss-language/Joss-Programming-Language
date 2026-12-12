package native_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential_TLS13Record(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tls13_record.joss")
	const source = `
array<int> $secret = []
int $i = 0
while ($i < 32) {
    $secret[] = $i
    $i++
}
JossTLS13RecordCipher $writer = new JossTLS13RecordCipher($secret)
JossTLS13RecordCipher $reader = new JossTLS13RecordCipher($secret)
array<int> $first = $writer->seal(23, [11, 0, 22])
JossTLS13Plaintext $read = $reader->open($first)
guard ($read->type == 23 && count($read->content) == 3 && $read->content[0] == 11 && $read->content[1] == 0 && $read->content[2] == 22) : {
    throw "TLS 1.3 record payload mismatch"
}
array<int> $second = $writer->seal(22, [20])
$read = $reader->open($second)
guard ($read->type == 22 && count($read->content) == 1 && $read->content[0] == 20) : {
    throw "TLS 1.3 handshake record payload mismatch"
}
bool $rejected = false
try {
    $reader->open($first)
} catch ($error) {
    $rejected = strval($error) == "ChaCha20-Poly1305 authentication failed"
}
guard ($rejected) : {
    throw "TLS 1.3 record authenticated with a stale sequence"
}
$rejected = false
try {
    $reader->open($writer->seal(23, []))
} catch ($error) {
    $rejected = strval($error) == "TLS 1.3 record cipher failed"
}
guard ($rejected) : {
    throw "TLS 1.3 record cipher reused after authentication failed"
}
print("TLS_RECORD_OK")
`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "tls13_record", "native")
	if err != nil {
		t.Fatalf("build TLS13Record: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "TLS_RECORD_OK" {
		t.Fatalf("JIT TLS13Record: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "TLS_RECORD_OK" {
		t.Fatalf("AOT TLS13Record: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
