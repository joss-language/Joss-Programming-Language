package native_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestDifferential_LinuxTCPReadTimeout(t *testing.T) {
	const fixture = `
string $host = env("JOSS_TEST_TCP_HOST", "127.0.0.1")
int $port = intval(env("JOSS_TEST_TCP_PORT", "0"))
mixed $socket = __joss_tcp_connect($host, $port, 180)
guard ($socket !== null) : {
    throw "TCP connection failed"
}
string $data = __joss_tcp_read_bytes($socket, 5)
__joss_tcp_close($socket)
guard ($data === "") : {
    throw "Expected an empty string on TCP read timeout"
}
print("TCP_TIMEOUT_OK")
`
	dir := t.TempDir()
	source := filepath.Join(dir, "tcp-timeout.joss")
	if err := os.WriteFile(source, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	artifact := filepath.Join(dir, "tcp-timeout")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, joss, "build", source, "-o", artifact)
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build TCP timeout fixture: %v\n%s", err, out)
	}

	for _, mode := range []struct {
		name    string
		command string
		args    []string
	}{
		{name: "JIT", command: joss, args: []string{"run", source}},
		{name: "AOT", command: artifact},
	} {
		for _, host := range []string{"127.0.0.1", "localhost"} {
			t.Run(mode.name+"/"+host, func(t *testing.T) {
				listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				runCtx, stop := context.WithTimeout(ctx, 50*time.Second)
				defer stop()
				deadline, _ := runCtx.Deadline()
				if err := listener.SetDeadline(deadline); err != nil {
					t.Fatal(err)
				}
				served := make(chan error, 1)
				go func() { served <- checkSilentTCPPeer(listener) }()

				cache := t.TempDir()
				cmd := exec.CommandContext(runCtx, mode.command, mode.args...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=",
					"TMPDIR="+cache, "JOSS_TEST_TCP_HOST="+host,
					"JOSS_TEST_TCP_PORT="+strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
				out, err := cmd.CombinedOutput()
				if err != nil || wbNormalizeOutput(string(out)) != "TCP_TIMEOUT_OK" {
					t.Fatalf("TCP timeout: %v\n%s", err, out)
				}
				if err := <-served; err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(cache, "joss-jit-cache")); !os.IsNotExist(err) {
					t.Fatalf("TCP timeout used a linked fallback: %v", err)
				}
			})
		}
	}
}

func checkSilentTCPPeer(listener *net.TCPListener) error {
	conn, err := listener.AcceptTCP()
	if err != nil {
		return err
	}
	start := time.Now()
	defer conn.Close()
	if err := conn.SetReadDeadline(start.Add(2 * time.Second)); err != nil {
		return err
	}
	// Only the client can end the read before the server deadline.
	var b [1]byte
	if _, err := conn.Read(b[:]); err != io.EOF {
		return fmt.Errorf("expected TCP client close after read timeout, got %v", err)
	}
	if elapsed := time.Since(start); elapsed < 90*time.Millisecond || elapsed >= 2*time.Second {
		return fmt.Errorf("TCP client closed after %s for a 180ms timeout", elapsed)
	}
	return nil
}
