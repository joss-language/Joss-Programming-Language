package native_test

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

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
