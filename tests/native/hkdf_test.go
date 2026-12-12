package native_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential_HKDFSHA256(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hkdf.joss")
	const source = `
public func sameBytes(array<int> $left, array<int> $right): bool {
    guard (count($left) == count($right)) : { return false }
    int $i = 0
    while ($i < count($left)) {
        guard ($left[$i] == $right[$i]) : { return false }
        $i++
    }
    return true
}
array<int> $ikm = [11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11, 11]
array<int> $salt = [0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12]
array<int> $info = [240, 241, 242, 243, 244, 245, 246, 247, 248, 249]
array<int> $prk = JossHKDF::extract($salt, $ikm)
array<int> $okm = JossHKDF::expand($prk, $info, 42)
array<int> $expectedKey = [7, 119, 9, 54, 44, 46, 50, 223, 13, 220, 63, 13, 196, 123, 186, 99, 144, 182, 199, 59, 181, 15, 156, 49, 34, 236, 132, 74, 215, 194, 179, 229]
array<int> $expectedOutput = [60, 178, 95, 37, 250, 172, 213, 122, 144, 67, 79, 100, 208, 54, 47, 42, 45, 45, 10, 144, 207, 26, 90, 76, 93, 176, 45, 86, 236, 196, 197, 191, 52, 0, 114, 8, 213, 184, 135, 24, 88, 101]
guard (sameBytes($prk, $expectedKey) && sameBytes($okm, $expectedOutput)) : {
    throw "RFC 5869 HKDF-SHA256 test case 1 failed"
}
array<int> $encoded = [0, 42, 9, 116, 108, 115, 49, 51, 32, 107, 101, 121, 2, 1, 2]
array<int> $withLabel = JossHKDF::expandTLS13Label($prk, "key", [1, 2], 42)
guard (sameBytes($withLabel, JossHKDF::expand($prk, $encoded, 42))) : {
    throw "TLS 1.3 HKDF label encoding failed"
}
print("HKDF_OK")
`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "hkdf", "native")
	if err != nil {
		t.Fatalf("build HKDF: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "HKDF_OK" {
		t.Fatalf("JIT HKDF: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "HKDF_OK" {
		t.Fatalf("AOT HKDF: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
