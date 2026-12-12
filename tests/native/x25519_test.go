package native_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential_X25519(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "x25519.joss")
	const source = `
array<int> $key = [119, 7, 109, 10, 115, 24, 165, 125, 60, 22, 193, 114, 81, 178, 102, 69, 223, 76, 47, 135, 235, 192, 153, 42, 177, 119, 251, 165, 29, 185, 44, 42]
array<int> $peer = [222, 158, 219, 125, 123, 125, 193, 180, 211, 91, 97, 194, 236, 228, 53, 55, 63, 131, 67, 200, 91, 120, 103, 77, 173, 252, 126, 20, 111, 136, 43, 79]
array<int> $publicExpected = [133, 32, 240, 9, 137, 48, 167, 84, 116, 139, 125, 220, 180, 62, 247, 90, 13, 191, 58, 13, 38, 56, 26, 244, 235, 164, 169, 142, 170, 155, 78, 106]
array<int> $secretExpected = [74, 93, 157, 91, 164, 206, 45, 225, 114, 142, 59, 244, 128, 53, 15, 37, 224, 126, 33, 201, 71, 209, 158, 51, 118, 240, 155, 60, 30, 22, 23, 66]
array<int> $public = JossX25519::publicKey($key)
array<int> $secret = JossX25519::sharedSecret($key, $peer)
int $i = 0
while ($i < 32) {
    guard ($public[$i] == $publicExpected[$i] && $secret[$i] == $secretExpected[$i]) : {
        throw "RFC 7748 X25519 mismatch at byte " . strval($i)
    }
    $i++
}
array<int> $zero = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
bool $rejected = false
try {
    JossX25519::sharedSecret($key, $zero)
} catch ($error) {
    $rejected = strval($error) == "X25519 rejected an all-zero shared secret"
}
guard ($rejected) : {
    throw "X25519 accepted an all-zero shared secret"
}
print("X25519_OK")
`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "x25519", "native")
	if err != nil {
		t.Fatalf("build X25519: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "X25519_OK" {
		t.Fatalf("JIT X25519: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "X25519_OK" {
		t.Fatalf("AOT X25519: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
