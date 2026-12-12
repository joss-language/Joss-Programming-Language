package native_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/chacha20poly1305"
)

func TestDifferential_TLS12KeysAndRecords(t *testing.T) {
	mac := func(key, message []byte) []byte {
		h := hmac.New(sha256.New, key)
		h.Write(message)
		return h.Sum(nil)
	}
	reference := func(key []byte, label string, seed []byte, n int) []byte {
		context := append([]byte(label), seed...)
		var result []byte
		for a := mac(key, context); len(result) < n; a = mac(key, a) {
			message := append(append([]byte(nil), a...), context...)
			result = append(result, mac(key, message)...)
		}
		return result[:n]
	}
	wireArray := func(bytes []byte) string {
		parts := make([]string, len(bytes))
		for i, b := range bytes {
			parts[i] = strconv.Itoa(int(b))
		}
		return strings.Join(parts, ", ")
	}
	var preMaster, session, client, server [32]byte
	for i := range preMaster {
		preMaster[i], session[i], client[i], server[i] = byte(i+1), byte(i+33), byte(i+65), byte(i+97)
	}
	master := reference(preMaster[:], "extended master secret", session[:], 48)
	block := reference(master, "key expansion", append(server[:], client[:]...), 88)
	finished := reference(master, "server finished", session[:], 12)
	aead, err := chacha20poly1305.New(block[:32])
	if err != nil {
		t.Fatal(err)
	}
	expected := func(sequence byte, payload []byte) []byte {
		nonce := append([]byte(nil), block[64:76]...)
		nonce[11] ^= sequence
		aad := []byte{0, 0, 0, 0, 0, 0, 0, sequence, 23, 3, 3, 0, byte(len(payload))}
		return aead.Seal([]byte{23, 3, 3, 0, byte(len(payload) + 16)}, nonce, payload, aad)
	}
	const fixture = `
private func compare(array<int> $actual, array<int> $expected): void {
    guard (count($actual) == count($expected)) : {
        throw "TLS 1.2 test length mismatch"
    }
    int $i = 0
    while ($i < count($actual)) {
        guard ($actual[$i] == $expected[$i]) : {
            throw "TLS 1.2 test byte mismatch at " . strval($i)
        }
        $i++
    }
}
array<int> $shared = []
array<int> $hash = []
array<int> $client = []
array<int> $server = []
int $i = 0
while ($i < 32) {
    $shared[] = $i + 1
    $hash[] = $i + 33
    $client[] = $i + 65
    $server[] = $i + 97
    $i++
}
JossTLS12Keys $keys = new JossTLS12Keys($shared, $hash)
JossTLS12TrafficKeys $traffic = $keys->traffic($client, $server)
compare($traffic->serverKey, [%s])
compare($traffic->serverIV, [%s])
$keys->verifyFinished($hash, [%s])
JossTLS12RecordCipher $writer = new JossTLS12RecordCipher($traffic->clientKey, $traffic->clientIV)
JossTLS12RecordCipher $reader = new JossTLS12RecordCipher($traffic->clientKey, $traffic->clientIV)
array<int> $first = $writer->seal(23, [11, 0, 22])
array<int> $second = $writer->seal(23, [33])
compare($first, [%s])
compare($second, [%s])
compare($reader->open($first)->content, [11, 0, 22])
compare($reader->open($second)->content, [33])
bool $rejected = false
try {
    $reader->open($second)
} catch ($error) {
    $rejected = strval($error) == "ChaCha20-Poly1305 authentication failed"
}
guard ($rejected) : {
    throw "TLS 1.2 accepted a record replay"
}
print("TLS12_OK")
`
	source := fmt.Sprintf(fixture, wireArray(block[32:64]), wireArray(block[76:]), wireArray(finished), wireArray(expected(0, []byte{11, 0, 22})), wireArray(expected(1, []byte{33})))
	dir := t.TempDir()
	path := filepath.Join(dir, "tls12_probe.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "tls12_probe", "native")
	if err != nil {
		t.Fatalf("build TLS 1.2 record: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "TLS12_OK" {
		t.Fatalf("JIT TLS 1.2 record: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "TLS12_OK" {
		t.Fatalf("AOT TLS 1.2 record: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
