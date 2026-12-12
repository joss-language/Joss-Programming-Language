package native_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDifferential_TLS13AuthenticatedSocket(t *testing.T) {
	testAuthenticatedTLSSocket(t, tls.VersionTLS13, tls.TLS_CHACHA20_POLY1305_SHA256)
}

func TestDifferential_TLS12AuthenticatedSocket(t *testing.T) {
	testAuthenticatedTLSSocket(t, tls.VersionTLS12, tls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256)
}

func TestDifferential_TLS12AESAuthenticatedSocket(t *testing.T) {
	testAuthenticatedTLSSocket(t, tls.VersionTLS12, tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256)
}

func testAuthenticatedTLSSocket(t *testing.T, version, cipher uint16) {
	t.Helper()
	generateKey := func() *rsa.PrivateKey {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	now := time.Now()
	root := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Database Root"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	rootKey, leafKey := generateKey(), generateKey()
	encode := func(cert, issuer *x509.Certificate, subjectKey, issuerKey *rsa.PrivateKey) []byte {
		der, err := x509.CreateCertificate(rand.Reader, cert, issuer, &subjectKey.PublicKey, issuerKey)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	rootDER := encode(root, root, rootKey, rootKey)
	peerDER := encode(leaf, root, leafKey, rootKey)
	wrongRoot := encode(root, root, leafKey, leafKey)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	outcomes := make(chan string, 6)
	config := &tls.Config{
		Certificates:     []tls.Certificate{{Certificate: [][]byte{peerDER, rootDER}, PrivateKey: leafKey}},
		CurvePreferences: []tls.CurveID{tls.X25519},
		MinVersion:       version,
		MaxVersion:       version,
		CipherSuites:     []uint16{cipher},
		ClientAuth:       tls.RequestClientCert,
	}
	serve := func(tcp net.Conn) string {
		_ = tcp.SetDeadline(time.Now().Add(25 * time.Second))
		peer := tls.Server(tcp, config)
		defer peer.Close()
		if err := peer.Handshake(); err != nil {
			return "rejected"
		}
		if peer.ConnectionState().CipherSuite != cipher {
			return "wrong cipher"
		}
		var wire [3]byte
		if _, err := io.ReadFull(peer, wire[:]); err != nil {
			return fmt.Sprintf("read application record: %v", err)
		}
		if wire != [3]byte{11, 0, 22} {
			return fmt.Sprintf("incorrect request: %v", wire)
		}
		if _, err := peer.Write([]byte{33, 0, 44}); err != nil {
			return fmt.Sprintf("write application record: %v", err)
		}
		return "accepted"
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			outcomes <- serve(conn)
		}
	}()
	toJossArray := func(der []byte) string {
		values := make([]string, len(der))
		for i, value := range der {
			values[i] = strconv.Itoa(int(value))
		}
		return strings.Join(values, ", ")
	}
	const fixture = `
private func parseAnchor(array<int> $der): JossX509RSA {
    JossBytes $bytes = new JossBytes()
    foreach ($der as $byte) {
        $bytes->writeU8($byte)
    }
    return new JossX509RSA($bytes)
}
private func rejected(string $host, int $port, JossX509RSA $anchor): string {
    try {
        JossTLS13Connection $tls = new JossTLS13Connection(__joss_tcp_connect("127.0.0.1", $port), $host, $anchor)
        $tls->close()
    } catch ($error) {
        return strval($error)
    }
    return ""
}
JossX509RSA $anchor = parseAnchor([%s])
JossX509RSA $wrong = parseAnchor([%s])
int $port = %d
JossTLS13Connection $tls = new JossTLS13Connection(__joss_tcp_connect("127.0.0.1", $port), "localhost", $anchor)
$tls->write([11, 0, 22])
array<int> $first = $tls->read(1)
array<int> $rest = $tls->read(2)
guard (count($first) == 1 && $first[0] == 33 && count($rest) == 2 && $rest[0] == 0 && $rest[1] == 44) : {
    throw "Incorrect authenticated TLS response"
}
$tls->close()
string $badHost = rejected("wrong.localhost", $port, $anchor)
guard ($badHost == "X.509 certificate does not identify the requested server") : {
    throw "Unexpected TLS name validation result: " . $badHost
}
string $badRoot = rejected("localhost", $port, $wrong)
guard ($badRoot == "X.509 issuer is unsuitable for certificate signing" || $badRoot == "Unsupported self-issued intermediate X.509 certificate" || $badRoot == "X.509 certificate issuer or signature is invalid") : {
    throw "Unexpected TLS trust validation result: " . $badRoot
}
print("TLS_AUTHENTICATED_OK")
`
	dir := t.TempDir()
	path := filepath.Join(dir, "tls13_authenticated.joss")
	source := fmt.Sprintf(fixture, toJossArray(rootDER), toJossArray(wrongRoot), listener.Addr().(*net.TCPAddr).Port)
	if runtime.GOOS == "linux" {
		source = strings.ReplaceAll(source, "__joss_tcp_connect(", "JossLinuxTCP::connectAddress(")
	}
	if version == tls.VersionTLS12 {
		source = strings.ReplaceAll(source, "JossTLS13Connection", "JossTLS12Connection")
		source = strings.ReplaceAll(source, "$host, $anchor)", "$host, $anchor, false)")
		source = strings.ReplaceAll(source, `"localhost", $anchor)`, `"localhost", $anchor, false)`)
	}
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "tls13_authenticated", "native")
	if err != nil {
		t.Fatalf("build authenticated TLS: %v\n%s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	run := exec.CommandContext(ctx, wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	cache := t.TempDir()
	if runtime.GOOS == "linux" {
		run.Env = append(os.Environ(), "TMPDIR="+cache)
	}
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "TLS_AUTHENTICATED_OK" {
		t.Fatalf("JIT authenticated TLS: %v\n%s", err, got)
	}
	if runtime.GOOS == "linux" {
		if _, err := os.Stat(filepath.Join(cache, "joss-jit-cache")); !os.IsNotExist(err) {
			t.Fatalf("authenticated TLS used a linked fallback: %v", err)
		}
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "TLS_AUTHENTICATED_OK" {
		t.Fatalf("AOT authenticated TLS: exit %d (%v)\n%s", exit, err, gotAOT)
	}
	for _, want := range []string{"accepted", "rejected", "rejected", "accepted", "rejected", "rejected"} {
		select {
		case got := <-outcomes:
			if got != want {
				t.Fatalf("TLS peer outcome %q, expected %q", got, want)
			}
		case <-ctx.Done():
			t.Fatal("TLS peer outcome wait expired")
		}
	}
}
