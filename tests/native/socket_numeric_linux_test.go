package native_test

import (
	"context"
	"debug/elf"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const linuxNumericSocketSource = `
string $host = env("JOSS_TEST_TCP_ADDRESS", "")
int $port = intval(env("JOSS_TEST_TCP_PORT", "0"))
guard (JossLinuxTCP::connectAddress("localhost", $port) === null && JossLinuxTCP::connectAddress($host, 65536) === null) : {
    throw "Linux numeric socket accepted an invalid endpoint"
}
mixed $socket = JossLinuxTCP::connectAddress($host, $port)
guard ($socket !== null) : {
    throw "Linux numeric TCP connection failed"
}
defer __joss_tcp_close($socket)
guard (__joss_tcp_write($socket, "PING") == 4) : {
    throw "Linux numeric TCP send failed"
}
array<int> $reply = __joss_tcp_read_byte_array($socket, 4)
guard (count($reply) == 4 && $reply [0] == 80 && $reply [1] == 79 && $reply [2] == 78 && $reply [3] == 71) : {
    throw "Linux numeric TCP receive failed"
}
print("LINUX_NUMERIC_TCP_OK")
`

func TestNative_LinuxNumericSocketAddress(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires a Linux kernel")
	}
	joss := wbBuildJossCLI(t)
	work := t.TempDir()
	source := filepath.Join(work, "socket-address.joss")
	if err := os.WriteFile(source, []byte(linuxNumericSocketSource), 0600); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(work, "socket-address")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	build := exec.CommandContext(ctx, joss, "build", source, "-o", artifact)
	build.Dir = work
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("compile numeric socket: %v\n%s", err, out)
	}
	binary, err := elf.Open(artifact)
	if err != nil {
		t.Fatal(err)
	}
	libraries, err := binary.ImportedLibraries()
	binary.Close()
	if err != nil || len(libraries) != 0 {
		t.Fatalf("numeric socket imports shared libraries: %v (%v)", libraries, err)
	}

	for _, network := range []struct {
		name   string
		listen string
	}{
		{name: "tcp4", listen: "127.0.0.1:0"},
		{name: "tcp6", listen: "[::1]:0"},
	} {
		t.Run(network.name, func(t *testing.T) {
			for _, mode := range []struct {
				name    string
				command string
				args    []string
			}{
				{name: "JIT", command: joss, args: []string{"run", source}},
				{name: "AOT", command: artifact},
			} {
				t.Run(mode.name, func(t *testing.T) {
					listener, err := net.ListenTCP(network.name, mustNumericTestAddress(t, network.name, network.listen))
					if err != nil {
						if network.name == "tcp6" {
							t.Skipf("no IPv6 loopback: %v", err)
						}
						t.Fatal(err)
					}
					defer listener.Close()
					deadline := time.Now().Add(20 * time.Second)
					if err := listener.SetDeadline(deadline); err != nil {
						t.Fatal(err)
					}
					peerResult := make(chan error, 1)
					go func() {
						peer, err := listener.Accept()
						if err != nil {
							peerResult <- err
							return
						}
						defer peer.Close()
						if err := peer.SetDeadline(deadline); err != nil {
							peerResult <- err
							return
						}
						request := make([]byte, 4)
						if _, err := io.ReadFull(peer, request); err != nil {
							peerResult <- err
							return
						}
						if string(request) != "PING" {
							peerResult <- fmt.Errorf("request = %q, want PING", request)
							return
						}
						_, err = io.WriteString(peer, "PONG")
						peerResult <- err
					}()

					address, port, err := net.SplitHostPort(listener.Addr().String())
					if err != nil {
						t.Fatal(err)
					}
					cache := t.TempDir()
					cmd := exec.CommandContext(ctx, mode.command, mode.args...)
					cmd.Dir = work
					cmd.Env = append(os.Environ(), "DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=",
						"TMPDIR="+cache, "JOSS_TEST_TCP_ADDRESS="+address, "JOSS_TEST_TCP_PORT="+port)
					out, err := cmd.CombinedOutput()
					if err != nil || !strings.Contains(string(out), "LINUX_NUMERIC_TCP_OK") {
						t.Fatalf("numeric TCP client: %v\n%s", err, out)
					}
					if err := <-peerResult; err != nil {
						t.Fatal(err)
					}
					if _, err := os.Stat(filepath.Join(cache, "joss-jit-cache")); !os.IsNotExist(err) {
						t.Fatalf("numeric TCP used a linked fallback: %v", err)
					}
				})
			}
		})
	}
}

func mustNumericTestAddress(t *testing.T, network, address string) *net.TCPAddr {
	t.Helper()
	value, err := net.ResolveTCPAddr(network, address)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
