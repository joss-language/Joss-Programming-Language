package native_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential_P256(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "p256.joss")
	const source = `
array<int> $scalar = [200, 143, 1, 245, 16, 217, 172, 63, 112, 162, 146, 218, 162, 49, 109, 229, 68, 233, 170, 184, 175, 232, 64, 73, 198, 42, 156, 87, 134, 45, 20, 51]
array<int> $public = [4, 218, 208, 182, 83, 148, 34, 28, 249, 176, 81, 225, 254, 202, 87, 135, 208, 152, 223, 230, 55, 252, 144, 185, 239, 148, 93, 12, 55, 114, 88, 17, 128, 82, 113, 160, 70, 28, 219, 130, 82, 214, 31, 28, 69, 111, 163, 229, 154, 177, 244, 91, 51, 172, 207, 95, 88, 56, 158, 5, 119, 184, 153, 11, 179]
array<int> $peer = [4, 209, 45, 251, 82, 137, 200, 212, 248, 18, 8, 183, 2, 112, 57, 140, 52, 34, 150, 151, 10, 11, 204, 183, 76, 115, 111, 199, 85, 68, 148, 191, 99, 86, 251, 243, 202, 54, 108, 194, 62, 129, 87, 133, 76, 19, 197, 141, 106, 172, 35, 240, 70, 173, 163, 15, 131, 83, 231, 79, 51, 3, 152, 114, 171]
array<int> $secret = [214, 132, 15, 107, 66, 246, 237, 175, 209, 49, 22, 224, 225, 37, 101, 32, 47, 239, 142, 158, 206, 125, 206, 3, 129, 36, 100, 208, 75, 148, 66, 222]
array<int> $pub = JossP256::publicKey($scalar)
array<int> $shared = JossP256::sharedSecret($scalar, $peer)
int $i = 0
while ($i < 65) {
    guard ($pub[$i] == $public[$i]) : {
        throw "RFC 5903 public key mismatch at byte " . strval($i)
    }
    $i++
}
$i = 0
while ($i < 32) {
    guard ($shared[$i] == $secret[$i]) : {
        throw "RFC 5903 shared secret mismatch at byte " . strval($i)
    }
    $i++
}
$peer[64] = __joss_bit_xor($peer[64], 1)
bool $rejected = false
try {
    JossP256::sharedSecret($scalar, $peer)
} catch ($error) {
    $rejected = strval($error) == "P-256 peer point is not on the curve"
}
guard ($rejected) : {
    throw "P-256 accepted an invalid peer point"
}
print("P256_OK")
`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "p256", "native")
	if err != nil {
		t.Fatalf("build P256: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "P256_OK" {
		t.Fatalf("JIT P256: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "P256_OK" {
		t.Fatalf("AOT P256: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
