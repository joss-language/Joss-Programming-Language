package native_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential_ChaCha20Poly1305(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "chacha20_poly1305.joss")
	const source = `
array<int> $key = []
int $i = 0
while ($i < 32) {
    $key[] = 128 + $i
    $i++
}
array<int> $nonce = [7, 0, 0, 0, 64, 65, 66, 67, 68, 69, 70, 71]
array<int> $aad = [80, 81, 82, 83, 192, 193, 194, 195, 196, 197, 198, 199]
array<int> $expected = [211, 26, 141, 52, 100, 142, 96, 219, 123, 134, 175, 188, 83, 239, 126, 194, 164, 173, 237, 81, 41, 110, 8, 254, 169, 226, 181, 167, 54, 238, 98, 214, 61, 190, 164, 94, 140, 169, 103, 18, 130, 250, 251, 105, 218, 146, 114, 139, 26, 113, 222, 10, 158, 6, 11, 41, 5, 214, 165, 182, 126, 205, 59, 54, 146, 221, 189, 127, 45, 119, 139, 140, 152, 3, 174, 227, 40, 9, 27, 88, 250, 179, 36, 228, 250, 214, 117, 148, 85, 133, 128, 139, 72, 49, 215, 188, 63, 244, 222, 240, 142, 75, 122, 157, 229, 118, 210, 101, 134, 206, 198, 75, 97, 22, 26, 225, 11, 89, 79, 9, 226, 106, 126, 144, 46, 203, 208, 96, 6, 145]
array<int> $plaintext = []
string $message = "Ladies and Gentlemen of the class of '99: If I could offer you only one tip for the future, sunscreen would be it."
$i = 0
while ($i < strlen($message)) {
    $plaintext[] = __joss_string_byte_at($message, $i)
    $i++
}
array<int> $sealed = JossChaCha20Poly1305::seal($key, $nonce, $aad, $plaintext)
guard (count($sealed) == count($expected)) : {
    throw "RFC 8439 AEAD length mismatch"
}
$i = 0
while ($i < count($expected)) {
    guard ($sealed[$i] == $expected[$i]) : {
        throw "RFC 8439 AEAD mismatch at byte " . strval($i)
    }
    $i++
}
array<int> $opened = JossChaCha20Poly1305::open($key, $nonce, $aad, $sealed)
guard (count($opened) == count($plaintext)) : {
    throw "AEAD opened length mismatch"
}
$i = 0
while ($i < count($plaintext)) {
    guard ($opened[$i] == $plaintext[$i]) : {
        throw "AEAD opened plaintext mismatch"
    }
    $i++
}
$aad[0] = 81
bool $rejected = false
try {
    JossChaCha20Poly1305::open($key, $nonce, $aad, $sealed)
} catch ($error) {
    $rejected = strval($error) == "ChaCha20-Poly1305 authentication failed"
}
guard ($rejected) : {
    throw "AEAD accepted altered associated data"
}
print("AEAD_OK")
`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "chacha20_poly1305", "native")
	if err != nil {
		t.Fatalf("build ChaCha20Poly1305: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "AEAD_OK" {
		t.Fatalf("JIT ChaCha20Poly1305: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "AEAD_OK" {
		t.Fatalf("AOT ChaCha20Poly1305: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
