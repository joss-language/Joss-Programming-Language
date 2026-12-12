package native_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestDifferential_TLS13SocketFirstFlight(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	config := &tls.Config{
		Certificates:     []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		CurvePreferences: []tls.CurveID{tls.X25519},
		MinVersion:       tls.VersionTLS13,
		MaxVersion:       tls.VersionTLS13,
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
			server := tls.Server(conn, config)
			// The client reads and decrypts the first server flight, then closes.
			_ = server.Handshake()
			_ = server.Close()
		}
	}()

	const fixture = `
array<int> $scalar = []
array<int> $random = []
array<int> $session = []
int $i = 0
while ($i < 32) {
    $scalar[] = $i + 1
    $random[] = $i + 33
    $session[] = $i + 65
    $i++
}
mixed $socket = __joss_tcp_connect("127.0.0.1", %d)
JossTLS13Socket $io = new JossTLS13Socket($socket)
JossBytes $client = JossTLS13Hello::client("localhost", $random, $session, JossX25519::publicKey($scalar))
$io->writeClientHello($client)
JossBytes $server = $io->readServerHello()
array<int> $peer = JossTLS13Hello::serverKeyShare($server, $session)
array<int> $shared = JossX25519::sharedSecret($scalar, $peer)
array<int> $transcript = $client->data
foreach ($server->data as $byte) {
    $transcript[] = $byte
}
JossTLS13KeySchedule $schedule = new JossTLS13KeySchedule($shared)
JossTLS13TrafficSecrets $secrets = $schedule->handshakeTraffic(__joss_sha256_bytes($transcript))
JossTLS13RecordCipher $cipher = new JossTLS13RecordCipher($secrets->server)
JossTLS13Plaintext $flight = $io->readHandshake($cipher)
guard (count($flight->content) >= 4 && $flight->content[0] == 8) : {
    throw "Expected TLS EncryptedExtensions from the server"
}
__joss_tcp_close($socket)
print("TLS_SOCKET_OK")
`
	dir := t.TempDir()
	path := filepath.Join(dir, "tls13_socket.joss")
	source := fmt.Sprintf(fixture, listener.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, path, "tls13_socket", "native")
	if err != nil {
		t.Fatalf("build TLS socket: %v\n%s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	run := exec.CommandContext(ctx, wbBuildJossCLI(t), "run", path)
	run.Dir = dir
	got, err := run.CombinedOutput()
	if err != nil || wbNormalizeOutput(string(got)) != "TLS_SOCKET_OK" {
		t.Fatalf("JIT TLS socket: %v\n%s", err, got)
	}
	gotAOT, exit, err := wbRunBinary(t, bin, dir, nil)
	if err != nil || exit != 0 || gotAOT != "TLS_SOCKET_OK" {
		t.Fatalf("AOT TLS socket: exit %d (%v)\n%s", exit, err, gotAOT)
	}
}
