package native_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestDifferential_DERReader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "der_reader.joss")
	const source = `
JossBytes $bytes = new JossBytes()
foreach ([48, 5, 2, 1, 3, 5, 0] as $byte) {
    $bytes->writeU8($byte)
}
JossDERReader $top = new JossDERReader($bytes, 0, $bytes->len())
JossDERElement $parent = $top->require(48)
JossDERReader $reader = $top->children($parent)
JossDERElement $number = $reader->require(2)
JossDERElement $empty = $reader->require(5)
guard ($top->done() && $reader->done() && $number->end - $number->value == 1 && $bytes->readU8($number->value) == 3 && $empty->end == $empty->value) : {
    throw "Incorrect DER element bounds"
}
private func rejectDERLength(array<int> $input): void {
    JossBytes $item = new JossBytes()
    foreach ($input as $byte) {
        $item->writeU8($byte)
    }
    JossDERReader $invalid = new JossDERReader($item, 0, $item->len())
    bool $rejected = false
    try {
        $invalid->next()
    } catch ($error) {
        $rejected = str_starts_with(strval($error), "Invalid DER") || str_starts_with(strval($error), "Non-minimal DER") || str_starts_with(strval($error), "DER value exceeds")
    }
    guard ($rejected) : {
        throw "DER decoder accepted invalid length encoding"
    }
}
rejectDERLength([48, 128, 0, 0])
rejectDERLength([48, 129, 1, 0])
rejectDERLength([48, 130, 0, 128])
rejectDERLength([48, 4, 2, 0])
print("DER_OK")
`
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "der_reader", "native")
	if err != nil {
		t.Fatalf("build DERReader: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "DER_OK" {
		t.Fatalf("JIT DERReader: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "DER_OK" {
		t.Fatalf("AOT DERReader: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
