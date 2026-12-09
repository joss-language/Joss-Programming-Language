package native_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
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
	if runtime.GOOS != "linux" {
		t.Skip("interruptible TCP reads currently use Linux eventfd")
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
