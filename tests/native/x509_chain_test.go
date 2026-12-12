package native_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDifferential_X509ServerChain(t *testing.T) {
	at := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	newKey := func() *rsa.PrivateKey {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	newCert := func(serial int64, name string) x509.Certificate {
		return x509.Certificate{
			SerialNumber:          big.NewInt(serial),
			Subject:               pkix.Name{CommonName: name},
			SignatureAlgorithm:    x509.SHA256WithRSA,
			NotBefore:             at.Add(-time.Hour),
			NotAfter:              at.Add(time.Hour),
			BasicConstraintsValid: true,
		}
	}
	encode := func(cert, issuer *x509.Certificate, subjectKey, signingKey *rsa.PrivateKey) string {
		der, err := x509.CreateCertificate(rand.Reader, cert, issuer, &subjectKey.PublicKey, signingKey)
		if err != nil {
			t.Fatal(err)
		}
		values := make([]string, len(der))
		for i, value := range der {
			values[i] = strconv.Itoa(int(value))
		}
		return strings.Join(values, ", ")
	}
	rootKey, intermediateKey, leafKey := newKey(), newKey(), newKey()
	root := newCert(1, "Database Root")
	root.IsCA, root.KeyUsage, root.MaxPathLen = true, x509.KeyUsageCertSign, 1
	intermediate := newCert(2, "Database Issuer")
	intermediate.IsCA, intermediate.KeyUsage, intermediate.MaxPathLenZero = true, x509.KeyUsageCertSign, true
	leaf := newCert(3, "unused.example")
	leaf.DNSNames = []string{"*.db.example"}
	leaf.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 1), net.ParseIP("2001:db8::99")}
	leaf.KeyUsage = x509.KeyUsageDigitalSignature
	leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	wrongRoot := root
	wrongRoot.SerialNumber = big.NewInt(4)
	restrictedRoot := root
	restrictedRoot.SerialNumber, restrictedRoot.MaxPathLen, restrictedRoot.MaxPathLenZero = big.NewInt(5), 0, true
	clientCert := leaf
	clientCert.SerialNumber = big.NewInt(6)
	clientCert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}

	const fixture = `
private func certificate(array<int> $input): JossX509RSA {
    JossBytes $bytes = new JossBytes()
    foreach ($input as $byte) {
        $bytes->writeU8($byte)
    }
    return new JossX509RSA($bytes)
}
private func rejectionReason(array<JossX509RSA> $chain, JossX509RSA $root, string $host, int $time): string {
    try {
        JossX509RSA::verifyServerChain($chain, $root, $host, $time)
    } catch ($error) {
        return strval($error)
    }
    return ""
}
private func requireRejection(array<JossX509RSA> $chain, JossX509RSA $root, string $host, int $time, string $expected): void {
    string $actual = rejectionReason($chain, $root, $host, $time)
    guard ($actual == $expected) : {
        throw "Unexpected X.509 result for " . $host . " expecting " . $expected . ": " . $actual
    }
}
JossX509RSA $root = certificate([%s])
JossX509RSA $intermediate = certificate([%s])
JossX509RSA $leaf = certificate([%s])
JossX509RSA $wrongRoot = certificate([%s])
JossX509RSA $restrictedRoot = certificate([%s])
JossX509RSA $client = certificate([%s])
int $at = %d
array<JossX509RSA> $chain = [$leaf, $intermediate]
array<JossX509RSA> $chainWithRoot = [$leaf, $intermediate, $root]
JossX509RSA::verifyServerChain($chain, $root, "Node.DB.Example.", $at)
JossX509RSA::verifyServerChain($chainWithRoot, $root, "127.0.0.1", $at)
JossX509RSA::verifyServerChain($chain, $root, "2001:DB8:0000:0:0:0:0:99", $at)
requireRejection($chain, $root, "2001:db8::100", $at, "X.509 certificate does not identify the requested server")
requireRejection($chain, $root, "::ffff:127.0.0.1", $at, "X.509 certificate does not identify the requested server")
requireRejection($chain, $root, "2001:db8:::99", $at, "X.509 certificate does not identify the requested server")
JossDatabaseEndpoint $endpoint = __joss_database_endpoint("Test", "[2001:db8::99]:6543", "5432", "")
guard ($endpoint->host === "2001:db8::99" && $endpoint->port == 6543 && JossX509Identity::serverName($endpoint->host) === "") : {
    throw "GranDB did not parse a bracketed IPv6 address without treating it as an SNI name"
}
array<int> $mapped = JossIPAddress::parse("::ffff:127.0.0.1")
guard (count($mapped) == 16 && $mapped[10] == 255 && $mapped[11] == 255 && $mapped[12] == 127 && $mapped[15] == 1 && count(JossIPAddress::parse("1:2:3::4::5")) == 0 && count(JossIPAddress::parse("1:2:3:4:5:6:7:8::")) == 0) : {
    throw "Malformed IPv6 addresses or IPv4-mapped bytes were interpreted incorrectly"
}
requireRejection($chain, $root, "deep.node.db.example", $at, "X.509 certificate does not identify the requested server")
requireRejection($chain, $root, "unused.example", $at, "X.509 certificate does not identify the requested server")
requireRejection($chain, $root, "127.1", $at, "X.509 certificate does not identify the requested server")
requireRejection($chain, $root, "node.db.example", $at + 3601, "X.509 certificate is expired or not yet valid")
requireRejection($chain, $root, "node.db.example", $at - 3601, "X.509 certificate is expired or not yet valid")
requireRejection($chain, $wrongRoot, "node.db.example", $at, "X.509 certificate issuer or signature is invalid")
requireRejection($chain, $restrictedRoot, "node.db.example", $at, "X.509 CA path length exceeded")
requireRejection([$client, $intermediate], $root, "node.db.example", $at, "X.509 certificate is unsuitable for TLS server authentication")
print("X509_CHAIN_OK")
`
	source := fmt.Sprintf(fixture,
		encode(&root, &root, rootKey, rootKey),
		encode(&intermediate, &root, intermediateKey, rootKey),
		encode(&leaf, &intermediate, leafKey, intermediateKey),
		encode(&wrongRoot, &wrongRoot, leafKey, leafKey),
		encode(&restrictedRoot, &restrictedRoot, rootKey, rootKey),
		encode(&clientCert, &intermediate, leafKey, intermediateKey),
		at.Unix(),
	)
	dir := t.TempDir()
	path := filepath.Join(dir, "x509_chain.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "x509_chain", "native")
	if err != nil {
		t.Fatalf("build X.509 verification: %v\n%s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	run := exec.CommandContext(ctx, wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "X509_CHAIN_OK" {
		t.Fatalf("JIT X.509 verification: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "X509_CHAIN_OK" {
		t.Fatalf("AOT X.509 verification: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
