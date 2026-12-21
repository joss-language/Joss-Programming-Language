package native_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Each cancelled read must withdraw its event and parked roots. Reuse one
// verified connection and collect while the native worker owns its buffer.
func TestSocketRepeatedCancellationAndGC(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("socket workers require a supported native host")
	}
	const source = `
string $port = env("PORT", "0")
var $socket = env("PROBE_TLS", "0") == "1" ? Socket::tls("localhost", $port) : Socket::tcp("127.0.0.1", $port)
($socket == null) ? { throw "connection failed" }
int $round = 0
while ($round < 6) {
    var $reader = async { return $socket->receive(32) }
    int $tries = 0
    while (Memory::gcStats()["parked_threads"] != 1 && $tries < 2000) {
        usleep(1000)
        $tries = $tries + 1
    }
    (Memory::gcStats()["parked_threads"] != 1) ? { throw "read not parked" }
    Memory::gcCollect()
    cancel($reader)
    cancel($reader)
    try {
        await($reader)
        throw "cancelled read returned"
    } catch ($failure) {
        (strval($failure) !== "ExecutionCancelled: task cancelled") ? { throw $failure }
    }
    (Memory::gcStats()["parked_threads"] != 0) ? { throw "read still parked" }
    $round = $round + 1
}
print("READY")
var $next = async { return $socket->receive(1) }
print(await($next) === "x")
print(Memory::gcStats()["parked_threads"] == 0)
$socket->close()
$socket->close()
`
	certPEM, keyPEM := localhostCertificate(t)
	certificate, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ca := filepath.Join(dir, "localhost.pem")
	path := filepath.Join(dir, "read_reuse.joss")
	if err := os.WriteFile(ca, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	exe := buildNativeTestServerExe(t, source, "read_reuse")
	cli := wbBuildJossCLI(t)
	for _, transport := range []string{"TCP", "TLS"} {
		t.Run(transport, func(t *testing.T) {
			var reference []byte
			for _, probe := range []struct {
				name string
				args []string
			}{{"AOT", []string{exe}}, {"JIT", []string{cli, "run", path}}} {
				t.Run(probe.name, func(t *testing.T) {
					listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
					if err != nil {
						t.Fatal(err)
					}
					defer listener.Close()
					deadline := time.Now().Add(25 * time.Second)
					if err := listener.SetDeadline(deadline); err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithDeadline(context.Background(), deadline)
					defer cancel()
					cmd := exec.CommandContext(ctx, probe.args[0], probe.args[1:]...)
					cmd.Dir = t.TempDir()
					mode := "0"
					if transport == "TLS" {
						mode = "1"
					}
					cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+ca, "PROBE_TLS="+mode, fmt.Sprintf("PORT=%d", listener.Addr().(*net.TCPAddr).Port))
					var stderr bytes.Buffer
					cmd.Stderr = &stderr
					out, err := cmd.StdoutPipe()
					if err != nil {
						t.Fatal(err)
					}
					if err := cmd.Start(); err != nil {
						t.Fatal(err)
					}
					defer func() {
						if cmd.ProcessState == nil {
							cancel()
							_ = cmd.Wait()
						}
						if stderr.Len() != 0 {
							t.Errorf("stderr: %s", stderr.String())
						}
					}()
					conn, err := listener.AcceptTCP()
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					if err := conn.SetDeadline(deadline); err != nil {
						t.Fatal(err)
					}
					var peer net.Conn = conn
					if transport == "TLS" {
						server := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
						if err := server.HandshakeContext(ctx); err != nil {
							t.Fatal(err)
						}
						defer server.Close()
						peer = server
					}
					reader := bufio.NewReader(out)
					line, err := reader.ReadString('\n')
					if err != nil || (line != "READY\n" && line != "READY\r\n") {
						t.Fatalf("cancel loop: %q, %v", line, err)
					}
					if _, err := peer.Write([]byte("x")); err != nil {
						t.Fatal(err)
					}
					rest, err := io.ReadAll(reader)
					if err != nil {
						t.Fatal(err)
					}
					if err := cmd.Wait(); err != nil {
						t.Fatal(err)
					}
					if string(rest) != "true\ntrue\n" && string(rest) != "true\r\ntrue\r\n" {
						t.Fatalf("probe result %q", rest)
					}
					stdout := append([]byte(line), rest...)
					if reference == nil {
						reference = stdout
					} else if !bytes.Equal(reference, stdout) {
						t.Fatalf("AOT %q, JIT %q", reference, stdout)
					}
				})
			}
		})
	}
}
