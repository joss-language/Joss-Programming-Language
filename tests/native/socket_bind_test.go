package native_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestNative_CancelBlockedTCPRead(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("interruptible TCP reads currently use Linux eventfd or overlapped Winsock")
	}
	const source = `
var $listener = Socket::listen("127.0.0.1", env("PORT", "9000"))
($listener == null) ? { throw "listen failed" }
print("LISTENING")
var $connection = $listener->accept()
($connection == null) ? { throw "accept failed" }
var $reader = async { return $connection->receive(32) }
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 1 && $tries < 2000) {
	usleep(1000)
	$tries = $tries + 1
}
(Memory::gcStats()["parked_threads"] != 1) ? { throw "read never parked" }
cancel($reader)
cancel($reader)
try {
	await($reader)
	throw "read completed"
} catch ($failure) {
	print(strval($failure) === "ExecutionCancelled: task cancelled")
}
var $next = async { return $connection->receive(32) }
print(await($next) === "x")
print(Memory::gcStats()["parked_threads"] == 0)
$connection->close()
$listener->close()
`
	exe := buildNativeTestServerExe(t, source, "cancel_tcp_read")
	path := filepath.Join(t.TempDir(), "cancel_tcp_read.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	for _, probe := range []struct {
		name string
		args []string
	}{
		{"AOT", []string{exe}},
		{"run", []string{wbBuildJossCLI(t), "run", path}},
	} {
		t.Run(probe.name, func(t *testing.T) {
			port := allocFreePort(t)
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, probe.args[0], probe.args[1:]...)
			cmd.Dir = t.TempDir()
			if err := os.WriteFile(filepath.Join(cmd.Dir, "env.joss"), fmt.Appendf(nil, "PORT=%d\n", port), 0600); err != nil {
				t.Fatal(err)
			}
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
			}()
			scanner := bufio.NewScanner(out)
			if !scanner.Scan() || scanner.Text() != "LISTENING" {
				t.Fatalf("expected loopback listener, got %q (%v)", scanner.Text(), scanner.Err())
			}
			connection, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			if !scanner.Scan() || scanner.Text() != "true" {
				t.Fatalf("read did not report cancellation with the peer connected: %q (%v)", scanner.Text(), scanner.Err())
			}
			if _, err := connection.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"the next read to receive the bytes", "the parked roots to be withdrawn"} {
				if !scanner.Scan() || scanner.Text() != "true" {
					t.Fatalf("expected %s, got %q (%v)", want, scanner.Text(), scanner.Err())
				}
			}
			if err := cmd.Wait(); err != nil {
				t.Fatalf("probe exited: %v\n%s", err, stderr.String())
			}
		})
	}
}

func TestNativeSocketListenHonorsIPv4Host(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	listener.Close()
	exe := buildNativeTestServerExe(t, fmt.Sprintf(`
		var $invalid = Socket::listen("127.0.0.999", %q)
		($invalid != null) ? { throw "invalid host accepted" }
		var $listener = Socket::listen("localhost", %q)
		($listener == null) ? { throw "loopback bind failed" }
		print("READY")
		sleep(5)
	`, port, port), "native_bind")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() || scanner.Text() != "READY" {
		t.Fatalf("listener did not start: %q", scanner.Text())
	}
	conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", port), time.Second)
	if err != nil {
		t.Fatalf("loopback connection: %v", err)
	}
	conn.Close()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addresses {
		ip, _, err := net.ParseCIDR(a.String())
		if err != nil || ip.To4() == nil || ip.IsLoopback() || ip.IsUnspecified() {
			continue
		}
		if conn, err := net.DialTimeout("tcp4", net.JoinHostPort(ip.String(), port), time.Second); err == nil {
			conn.Close()
			t.Fatalf("loopback listener unexpectedly accepts connections on %s", ip)
		}
	}
}

func TestNative_RuntimeGCCollectsWhileAcceptWaits(t *testing.T) {
	port := allocFreePort(t)
	exe := buildNativeTestServerExe(t, fmt.Sprintf(`
private func discardCycles(): void {
	int $i = 0
	while ($i < 500) {
		array<mixed> $cycle = []
		array_push($cycle, $cycle)
		$i = $i + 1
	}
}

var $server = Socket::listen("127.0.0.1", "%d")
($server == null) ? { throw "listener failed" }
var $task = async {
	string $root = str_repeat("before accept", 30)
	var $client = $server->accept()
	($client == null) ? { throw "accept failed" }
	$client->close()
	return $root
}
discardCycles()
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 1 && $tries < 300) {
	usleep(1000)
	$tries = $tries + 1
}
print(Memory::gcStats()["parked_threads"] == 1 && Memory::gcCollect() > 0)
print(await($task) === str_repeat("before accept", 30))
print(Memory::gcStats()["parked_threads"] == 0)
$server->close()
`, port), "gc_waiting_accept")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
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
	}()
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() || scanner.Text() != "true" {
		t.Fatalf("expected collection while accept parks a task, got %q (%v)", scanner.Text(), scanner.Err())
	}
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	for _, want := range []string{"the rooted local to survive accept", "the task to withdraw its roots"} {
		if !scanner.Scan() || scanner.Text() != "true" {
			t.Fatalf("expected %s, got %q (%v)", want, scanner.Text(), scanner.Err())
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("accept probe exited: %v\n%s", err, stderr.String())
	}
}

func TestNative_RuntimeGCCollectsWhileSocketReadWaits(t *testing.T) {
	port := allocFreePort(t)
	exe := buildNativeTestServerExe(t, fmt.Sprintf(`
private func discardCycles(): void {
	int $i = 0
	while ($i < 500) {
		array<mixed> $cycle = []
		array_push($cycle, $cycle)
		$i = $i + 1
	}
}
var $server = Socket::listen("127.0.0.1", "%d")
($server == null) ? { throw "listener failed" }
print("LISTENING")
var $client = $server->accept()
($client == null) ? { throw "accept failed" }
var $task = async {
	string $root = str_repeat("before receive", 30)
	var $data = $client->receive(32)
	$client->send($data)
	$client->close()
	return strlen($data) == 1 && $root === str_repeat("before receive", 30)
}
discardCycles()
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 1 && $tries < 300) {
	usleep(1000)
	$tries = $tries + 1
}
print(Memory::gcStats()["parked_threads"] == 1 && Memory::gcCollect() > 0)
print(await($task) === true && Memory::gcStats()["parked_threads"] == 0)
$server->close()
`, port), "gc_waiting_receive")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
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
	}()
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() || scanner.Text() != "LISTENING" {
		t.Fatalf("expected a loopback listener, got %q (%v)", scanner.Text(), scanner.Err())
	}
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if !scanner.Scan() || scanner.Text() != "true" {
		t.Fatalf("expected collection before the client sends anything, got %q (%v)", scanner.Text(), scanner.Err())
	}
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte{0}); err != nil {
		t.Fatal(err)
	}
	echo := []byte{255}
	if _, err := io.ReadFull(conn, echo); err != nil || echo[0] != 0 {
		t.Fatalf("expected a NUL byte after collection, got %v (%v)", echo, err)
	}
	if !scanner.Scan() || scanner.Text() != "true" {
		t.Fatalf("expected the blocked worker to retain its local and withdraw its roots, got %q (%v)", scanner.Text(), scanner.Err())
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("receive probe exited: %v\n%s", err, stderr.String())
	}
}

func TestNative_CancelBlockedTCPAccept(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("interruptible TCP accept requires Linux, Windows, or macOS")
	}
	const source = `
var $listener = Socket::listen("127.0.0.1", env("PORT", "9000"))
($listener == null) ? { throw "listen failed" }
print("LISTENING")
var $accepter = async { return $listener->accept() }
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 1 && $tries < 2000) {
	usleep(1000)
	$tries = $tries + 1
}
(Memory::gcStats()["parked_threads"] != 1) ? { throw "accept never parked" }
cancel($accepter)
cancel($accepter)
try {
	await($accepter)
	throw "accept completed"
} catch ($failure) {
	print(strval($failure) === "ExecutionCancelled: task cancelled")
}
var $next = async {
	var $conn = $listener->accept()
	($conn == null) ? { throw "next accept failed" }
	var $msg = $conn->receive(32)
	$conn->close()
	return $msg
}
print(await($next) === "ok")
print(Memory::gcStats()["parked_threads"] == 0)
$listener->close()
`
	exe := buildNativeTestServerExe(t, source, "cancel_tcp_accept")
	path := filepath.Join(t.TempDir(), "cancel_tcp_accept.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	for _, probe := range []struct {
		name string
		args []string
	}{
		{"AOT", []string{exe}},
		{"run", []string{wbBuildJossCLI(t), "run", path}},
	} {
		t.Run(probe.name, func(t *testing.T) {
			port := allocFreePort(t)
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, probe.args[0], probe.args[1:]...)
			cmd.Dir = t.TempDir()
			if err := os.WriteFile(filepath.Join(cmd.Dir, "env.joss"), fmt.Appendf(nil, "PORT=%d\n", port), 0600); err != nil {
				t.Fatal(err)
			}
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
			}()
			scanner := bufio.NewScanner(out)
			if !scanner.Scan() || scanner.Text() != "LISTENING" {
				t.Fatalf("expected loopback listener, got %q (%v)", scanner.Text(), scanner.Err())
			}
			if !scanner.Scan() || scanner.Text() != "true" {
				t.Fatalf("accept did not report cancellation: %q (%v)", scanner.Text(), scanner.Err())
			}
			conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if _, err := conn.Write([]byte("ok")); err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{"subsequent accept to succeed", "parked roots to be withdrawn"} {
				if !scanner.Scan() || scanner.Text() != "true" {
					t.Fatalf("expected %s, got %q (%v)", want, scanner.Text(), scanner.Err())
				}
			}
			if err := cmd.Wait(); err != nil {
				t.Fatalf("probe exited: %v\n%s", err, stderr.String())
			}
		})
	}
}

func TestNative_CancelBlockedTCPSend(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("interruptible TCP send requires Linux, Windows, or macOS")
	}
	const source = `
var $listener = Socket::listen("127.0.0.1", env("PORT", "9000"))
($listener == null) ? { throw "listen failed" }
print("LISTENING")
var $connection = $listener->accept()
($connection == null) ? { throw "accept failed" }
var $sender = async {
	string $chunk = str_repeat("A", 65536)
	int $i = 0
	while ($i < 1000) {
		$connection->send($chunk)
		$i = $i + 1
	}
	return $i
}
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 1 && $tries < 3000) {
	usleep(1000)
	$tries = $tries + 1
}
(Memory::gcStats()["parked_threads"] != 1) ? { throw "send never parked" }
cancel($sender)
try {
	await($sender)
	throw "send completed"
} catch ($failure) {
	print(strval($failure) === "ExecutionCancelled: task cancelled")
}
print(Memory::gcStats()["parked_threads"] == 0)
$connection->close()
$listener->close()
`
	exe := buildNativeTestServerExe(t, source, "cancel_tcp_send")
	path := filepath.Join(t.TempDir(), "cancel_tcp_send.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	for _, probe := range []struct {
		name string
		args []string
	}{
		{"AOT", []string{exe}},
		{"run", []string{wbBuildJossCLI(t), "run", path}},
	} {
		t.Run(probe.name, func(t *testing.T) {
			port := allocFreePort(t)
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, probe.args[0], probe.args[1:]...)
			cmd.Dir = t.TempDir()
			if err := os.WriteFile(filepath.Join(cmd.Dir, "env.joss"), fmt.Appendf(nil, "PORT=%d\n", port), 0600); err != nil {
				t.Fatal(err)
			}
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
			}()
			scanner := bufio.NewScanner(out)
			if !scanner.Scan() || scanner.Text() != "LISTENING" {
				t.Fatalf("expected loopback listener, got %q (%v)", scanner.Text(), scanner.Err())
			}
			conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if tc, ok := conn.(*net.TCPConn); ok {
				_ = tc.SetReadBuffer(4096)
			}
			defer conn.Close()
			for _, want := range []string{"send cancellation", "parked roots to be withdrawn"} {
				if !scanner.Scan() || scanner.Text() != "true" {
					t.Fatalf("expected %s, got %q (%v)", want, scanner.Text(), scanner.Err())
				}
			}
			if err := cmd.Wait(); err != nil {
				t.Fatalf("probe exited: %v\n%s", err, stderr.String())
			}
		})
	}
}

func TestNative_CancelVsCompletionRaceTCPRead(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("interruptible TCP read requires Linux, Windows, or macOS")
	}
	const source = `
var $listener = Socket::listen("127.0.0.1", env("PORT", "9000"))
($listener == null) ? { throw "listen failed" }
print("LISTENING")
int $round = 0
while ($round < 8) {
	var $connection = $listener->accept()
	($connection == null) ? { throw "accept failed" }
	var $reader = async { return $connection->receive(32) }
	usleep(500)
	cancel($reader)
	bool $ok = false
	try {
		var $data = await($reader)
		$ok = ($data === "z")
	} catch ($failure) {
		(strval($failure) === "ExecutionCancelled: task cancelled") ? {
			var $next = async { return $connection->receive(32) }
			$ok = (await($next) === "z")
		}
	}
	(!$ok) ? {
		throw "race round failed"
	}
	$connection->close()
	$round = $round + 1
}
print(Memory::gcStats()["parked_threads"] == 0)
$listener->close()
`
	exe := buildNativeTestServerExe(t, source, "cancel_race_tcp_read")
	port := allocFreePort(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(cmd.Dir, "env.joss"), fmt.Appendf(nil, "PORT=%d\n", port), 0600); err != nil {
		t.Fatal(err)
	}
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
	}()
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() || scanner.Text() != "LISTENING" {
		t.Fatalf("expected loopback listener, got %q (%v)", scanner.Text(), scanner.Err())
	}
	for round := 0; round < 8; round++ {
		conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err != nil {
			t.Fatalf("round %d dial: %v", round, err)
		}
		time.Sleep(500 * time.Microsecond)
		_, _ = conn.Write([]byte("z"))
		_ = conn.Close()
	}
	if !scanner.Scan() || scanner.Text() != "true" {
		t.Fatalf("expected all race rounds to pass, got %q (%v)\n%s", scanner.Text(), scanner.Err(), stderr.String())
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("race probe exited: %v\n%s", err, stderr.String())
	}
}

func TestNative_CancelBlockedTCPConnect(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("interruptible TCP connect requires Linux, Windows, or macOS")
	}
	const source = `
var $connector = async {
	return Socket::tcp("192.0.2.1", "81")
}
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 1 && $tries < 300) {
	usleep(1000)
	$tries = $tries + 1
}
(Memory::gcStats()["parked_threads"] != 1) ? {
	print("SKIP")
	await($connector)
} : {
	cancel($connector)
	try {
		await($connector)
		throw "connect completed"
	} catch ($failure) {
		print(strval($failure) === "ExecutionCancelled: task cancelled")
	}
	print(Memory::gcStats()["parked_threads"] == 0)
}
`
	exe := buildNativeTestServerExe(t, source, "cancel_tcp_connect")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("connect cancel probe exited: %v\n%s", err, string(out))
	}
	text := string(bytes.TrimSpace(out))
	if text == "SKIP" {
		t.Skip("192.0.2.1:81 did not block in connect in this network environment")
	}
	if text != "true\r\ntrue" && text != "true\ntrue" {
		t.Fatalf("expected connect cancellation and parked_threads==0, got %q", text)
	}
}

func TestNative_CancelBlockedTLSRead(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("interruptible TLS read requires Linux, Windows, or macOS")
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{tlsCert}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	const source = `
var $sock = Socket::tls("127.0.0.1", env("PORT", "9000"))
($sock == null) ? {
	print("NO_TLS")
} : {
	print("TLS_OK")
	var $reader = async { return $sock->receive(32) }
	int $tries = 0
	while (Memory::gcStats()["parked_threads"] != 1 && $tries < 2000) {
		usleep(1000)
		$tries = $tries + 1
	}
	(Memory::gcStats()["parked_threads"] != 1) ? { throw "tls read never parked" }
	cancel($reader)
	try {
		await($reader)
		throw "tls read completed"
	} catch ($failure) {
		print(strval($failure) === "ExecutionCancelled: task cancelled")
	}
	var $next = async { return $sock->receive(32) }
	print(await($next) === "tls-ok")
	print(Memory::gcStats()["parked_threads"] == 0)
	$sock->close()
}
`
	exe := buildNativeTestServerExe(t, source, "cancel_tls_read")
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+caPath)
	if err := os.WriteFile(filepath.Join(cmd.Dir, "env.joss"), fmt.Appendf(nil, "PORT=%d\n", port), 0600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, accErr := ln.Accept()
		if accErr == nil {
			if tc, ok := conn.(*tls.Conn); ok {
				_ = tc.Handshake()
			}
			accepted <- conn
		}
	}()

	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
	}()

	scanner := bufio.NewScanner(out)
	if !scanner.Scan() {
		waitErr := cmd.Wait()
		t.Fatalf("tls probe exited without output (scan=%v, wait=%v): %s", scanner.Err(), waitErr, stderr.String())
	}
	first := scanner.Text()
	if first == "NO_TLS" {
		t.Skip("OpenSSL shared library unavailable in test environment")
	}
	if first != "TLS_OK" || !scanner.Scan() {
		waitErr := cmd.Wait()
		t.Fatalf("tls probe failed after %q (scan=%v, wait=%v): %s", first, scanner.Err(), waitErr, stderr.String())
	}
	if scanner.Text() != "true" {
		t.Fatalf("tls read did not report cancellation: %q (%v)", scanner.Text(), scanner.Err())
	}
	peer := <-accepted
	defer peer.Close()
	if _, err := peer.Write([]byte("tls-ok")); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"next tls read", "parked_threads == 0"} {
		if !scanner.Scan() || scanner.Text() != "true" {
			t.Fatalf("expected %s, got %q (%v)", want, scanner.Text(), scanner.Err())
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("tls probe exited: %v\n%s", err, stderr.String())
	}
}

func TestNativeTCPWriteTextAndBinary(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	source := fmt.Sprintf(`
var $sender = Socket::tcp("127.0.0.1", "%d")
($sender == null) ? { throw "connect failed" }
array<int> $bytes = [65, 0, 255, 90]
print($sender->send("ñ"))
print(__joss_tcp_write($sender, "á🚀"))
print(__joss_tcp_write_byte_array($sender, $bytes))
// An invalid size must not consume the first byte.
print($sender->receive(2147483647) == "")
array<int> $received = __joss_tcp_read_byte_array($sender, 7)
foreach ($received as $byte) { print(intval($byte)) }
print($sender->receive(1) == "")
$sender->close()
`, listener.Addr().(*net.TCPAddr).Port)
	exe := buildNativeTestServerExe(t, source, "tcp_write_bytes")
	path := filepath.Join(t.TempDir(), "tcp_write_bytes.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	for _, probe := range []struct {
		name string
		args []string
	}{
		{"AOT", []string{exe}},
		{"run", []string{wbBuildJossCLI(t), "run", path}},
	} {
		t.Run(probe.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, probe.args[0], probe.args[1:]...)
			cmd.Dir = t.TempDir()
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					cancel()
					_ = cmd.Wait()
				}
			}()
			if err := listener.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			conn, err := listener.AcceptTCP()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(io.LimitReader(conn, 12))
			want := append([]byte("ñá🚀"), 65, 0, 255, 90)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("received %x, want %x, err=%v", got, want, err)
			}
			if _, err := conn.Write([]byte{0, 65, 0, 255, 66, 0}); err != nil {
				t.Fatal(err)
			}
			if err := conn.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatalf("probe failed: %v, %s", err, stderr.Bytes())
			}
			if got := bytes.ReplaceAll(stdout.Bytes(), []byte("\r\n"), []byte("\n")); !bytes.Equal(got, []byte("2\n6\n4\ntrue\n0\n65\n0\n255\n66\n0\ntrue\n")) || stderr.Len() != 0 {
				t.Fatalf("socket probe stdout=%q stderr=%q", got, stderr.Bytes())
			}
		})
	}
}
