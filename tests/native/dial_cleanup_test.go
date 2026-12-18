package native_test

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"time"
)

func TestNativeSocketTCPReconnectsAfterRefusedConnections(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("Socket::tcp cleanup probe requires a desktop host")
	}
	attempts := 32
	if runtime.GOOS == "windows" {
		attempts = 2
	}
	source := fmt.Sprintf(`
string $port = env("PORT", "0")
int $attempt = 0
while ($attempt < %d) {
	var $refused = Socket::tcp("127.0.0.1", $port)
	($refused != null) ? { throw "refused connection unexpectedly succeeded" }
	$attempt = $attempt + 1
}
print("READY")
var $socket = Socket::tcp("localhost", env("LIVE_PORT","0"))
($socket == null) ? { throw "connection after refusals failed" }
string $reply = ""
while (strlen($reply) < 13) {
    string $chunk = $socket->receive(13 - strlen($reply))
    ($chunk == "") ? { throw "short response" }
    $reply = $reply . $chunk
}
print($reply)
$socket->close()
`, attempts)
	exe := buildNativeTestServerExe(t, source, "dial_cleanup")
	sourcePath := filepath.Join(t.TempDir(), "dial_cleanup.joss")
	if err := os.WriteFile(sourcePath, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}

	for _, probe := range []struct {
		name string
		args []string
	}{
		{"JIT", []string{wbBuildJossCLI(t), "run", sourcePath}},
		{"AOT", []string{exe}},
	} {
		t.Run(probe.name, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			port := allocFreePort(t)
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, probe.args[0], probe.args[1:]...)
			cmd.Dir = t.TempDir()
			cmd.Env = append(os.Environ(), fmt.Sprintf("PORT=%d", port), fmt.Sprintf("LIVE_PORT=%d", listener.Addr().(*net.TCPAddr).Port))
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()

			scanner := bufio.NewScanner(stdout)
			if !scanner.Scan() || scanner.Text() != "READY" {
				t.Fatalf("refused-connect phase failed: %q (%v)", scanner.Text(), scanner.Err())
			}

			if err := listener.SetDeadline(time.Now().Add(12 * time.Second)); err != nil {
				listener.Close()
				t.Fatal(err)
			}
			conn, err := listener.AcceptTCP()
			if err != nil {
				listener.Close()
				t.Fatalf("accept final localhost connection: %v", err)
			}
			if _, err := conn.Write([]byte("HELLO_FROM_GO")); err != nil {
				conn.Close()
				listener.Close()
				t.Fatal(err)
			}
			conn.Close()
			listener.Close()

			if !scanner.Scan() || scanner.Text() != "HELLO_FROM_GO" {
				t.Fatalf("unexpected greeting: %q (%v)", scanner.Text(), scanner.Err())
			}
			if err := cmd.Wait(); err != nil {
				t.Fatalf("%s dial probe exited: %v\n%s", probe.name, err, stderr.String())
			}
		})
	}
}

// Force the cancellation branch even on networks that reject connect()
// immediately. The production loop owns iteration, release and cleanup order.
func TestDialCleanupTrace(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "dial.joss"))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(data), "}")
	if !ok {
		t.Fatal("missing dial extern declarations")
	}
	source := strings.NewReplacer("__joss_dial_fd", "probeDial", "joss_dial_", "probe_").Replace(body) + `
private func probe_resolve(string $host, string $service): int {
    return intval($host)
}
private func probe_open(int $node): int {
    echo $node
    return $node == 1 ? - 1 : $node + 10
}
private func probe_next(int $node): int {
    return $node < 5 ? $node + 1 : 0
}
private func probe_connect(int $fd, int $node): int {
    ($node == 3) ? { return 0 }
    ($node == 4) ? { return - 2 }
    return - 1
}
private func probe_release(int $fd): int {
    echo "release"
    echo $fd
    return $fd == 15 ? - 1 : 0
}
private func probe_free(int $head): void {
    echo "free"
    echo $head
}
echo probeDial("0", "80")
echo probeDial("1", "80")
echo probeDial("4", "80")
try {
    echo probeDial("5", "80")
} catch ($err) {
    echo $err
}
`
	p := lowerTestProgram(t, source, "<std/net/dial_probe.joss>", backend.HostTarget(), true)
	result, err := backend.BuildProgram(p, backend.BuildOptions{OutputPath: filepath.Join(t.TempDir(), "dial.exe"), Backend: backend.BackendAuto})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, result.OutputPath).CombinedOutput()
	const want = "-1 1 2 release 12 3 free 1 13 4 release 14 free 4 -2 5 release 15 free 5 Socket::tcp could not release the descriptor"
	if err != nil || strings.Join(strings.Fields(string(output)), " ") != want {
		t.Fatalf("dial trace %q: %v", output, err)
	}
}
