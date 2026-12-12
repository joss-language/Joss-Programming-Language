package native_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential_ChaCha20(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chacha20.joss")
	const source = `
array<int> $key = []
array<int> $input = []
int $i = 0
while ($i < 65) {
    ($i < 32) ? {
        $key[] = $i
    }
    $input[] = 0
    $i++
}
array<int> $nonce = [0, 0, 0, 9, 0, 0, 0, 74, 0, 0, 0, 0]
array<int> $expected = [16, 241, 231, 228, 209, 59, 89, 21, 80, 15, 221, 31, 163, 32, 113, 196, 199, 209, 244, 199, 51, 192, 104, 3, 4, 34, 170, 154, 195, 212, 108, 78, 210, 130, 100, 70, 7, 159, 170, 9, 20, 194, 215, 5, 217, 139, 2, 162, 181, 18, 156, 209, 222, 22, 78, 185, 203, 208, 131, 232, 162, 80, 60, 78]
array<int> $encrypted = JossChaCha20::apply($key, $nonce, 1, $input)
array<int> $decoded = JossChaCha20::apply($key, $nonce, 1, $encrypted)
guard (count($encrypted) == 65 && count($decoded) == 65) : {
    throw "ChaCha20 length mismatch"
}
$i = 0
while ($i < 65) {
    guard ($decoded[$i] == 0) : {
        throw "ChaCha20 round trip mismatch"
    }
    ($i < 64) ? {
        guard ($encrypted[$i] == $expected[$i]) : {
            throw "RFC 8439 ChaCha20 mismatch at byte " . strval($i)
        }
    }
    $i++
}
bool $rejected = false
try {
    JossChaCha20::apply($key, $nonce, 4294967295, $input)
} catch ($error) {
    $rejected = strval($error) == "ChaCha20 block counter exhausted"
}
guard ($rejected) : {
    throw "ChaCha20 accepted a counter wrap"
}
print("CHACHA20_OK")
`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "chacha20", "native")
	if err != nil {
		t.Fatalf("build ChaCha20: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "CHACHA20_OK" {
		t.Fatalf("JIT ChaCha20: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "CHACHA20_OK" {
		t.Fatalf("AOT ChaCha20: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
