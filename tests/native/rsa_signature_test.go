package native_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDifferential_RSASignatureSHA256(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	message := []byte("Joss TLS certificate signature interoperability probe")
	digest := sha256.Sum256(message)
	pss, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, digest[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	if err != nil {
		t.Fatal(err)
	}
	pkcs, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{
		SerialNumber:       big.NewInt(1),
		SignatureAlgorithm: x509.SHA256WithRSA,
		NotBefore:          time.Unix(0, 0),
		NotAfter:           time.Unix(3600, 0),
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	tlsMessage := []byte(strings.Repeat(" ", 64) + "TLS 1.3, server CertificateVerify\x00")
	tlsMessage = append(tlsMessage, digest[:]...)
	tlsDigest := sha256.Sum256(tlsMessage)
	certificateVerify, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, tlsDigest[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	if err != nil {
		t.Fatal(err)
	}
	jossBytes := func(input []byte) string {
		words := make([]string, len(input))
		for i, value := range input {
			words[i] = fmt.Sprint(value)
		}
		return strings.Join(words, ", ")
	}
	const fixture = `
array<int> $message = [%s]
array<int> $modulus = [%s]
array<int> $pss = [%s]
array<int> $pkcs = [%s]
guard (JossRsaPublic::verifyPSSSHA256($message, $pss, $modulus)) : {
    throw "Rejected valid RSA-PSS SHA256 signature"
}
guard (JossRsaPublic::verifyPKCS1SHA256($message, $pkcs, $modulus)) : {
    throw "Rejected valid RSA-PKCS1 SHA256 certificate signature"
}
$message[0] = 0
guard (!JossRsaPublic::verifyPSSSHA256($message, $pss, $modulus)) : {
    throw "Accepted invalid RSA-PSS SHA256 signature"
}
guard (!JossRsaPublic::verifyPKCS1SHA256($message, $pkcs, $modulus)) : {
    throw "Accepted invalid RSA-PKCS1 SHA256 certificate signature"
}
guard (!JossRsaPublic::verifyPSSSHA256($message, $modulus, $modulus)) : {
    throw "Accepted RSA signature equal to modulus"
}
JossBytes $der = new JossBytes()
foreach ([%s] as $byte) {
    $der->writeU8($byte)
}
JossX509RSA $certificate = new JossX509RSA($der)
guard ($certificate->verifySignature($certificate) && $certificate->verifyTLSCertificateVerify([%s], [%s])) : {
    throw "Rejected valid X.509 certificate or TLS CertificateVerify signature"
}
int $last = $der->len() - 1
$der->writeAt($last, __joss_bit_xor($der->readU8($last), 1))
JossX509RSA $tampered = new JossX509RSA($der)
guard (!$tampered->verifySignature($certificate)) : {
    throw "Accepted a damaged X.509 signature"
}
print("RSA_VERIFY_OK")
`
	source := fmt.Sprintf(fixture, jossBytes(message), jossBytes(key.N.Bytes()), jossBytes(pss), jossBytes(pkcs), jossBytes(der), jossBytes(digest[:]), jossBytes(certificateVerify))
	dir := t.TempDir()
	path := filepath.Join(dir, "rsa_signature.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "rsa_signature", "native")
	if err != nil {
		t.Fatalf("build RSA signature verification: %v\n%s", err, output)
	}
	run := exec.Command(wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "RSA_VERIFY_OK" {
		t.Fatalf("JIT RSA signature verification: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "RSA_VERIFY_OK" {
		t.Fatalf("AOT RSA signature verification: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
