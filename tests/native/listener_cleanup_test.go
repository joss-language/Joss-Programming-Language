package native_test

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNativeSocketListenReleasesFailedBindDescriptors(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" && runtime.GOOS != "darwin" {
		t.Skip("the descriptor/handle cleanup probe supports Linux, Darwin and Windows")
	}
	port := allocFreePort(t)
	// Linux rejects a second listener on this active loopback port even
	// with SO_REUSEADDR. Winsock may permit it, so use an unassigned address.
	badHost, badPort := "127.0.0.1", port
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		badHost, badPort = unassignedIPv4(t), 0
	}
	exe := buildNativeTestServerExe(t, fmt.Sprintf(`
var $control = Socket::listen("127.0.0.1", "%d")
($control == null) ? { throw "control listener failed" }
print("BEFORE")
var $first = $control->accept()
$first->close()
int $attempt = 0
while ($attempt < 256) {
	var $failed = Socket::listen("%s", "%d")
	($failed != null) ? { throw "unexpected successful bind" }
	$attempt = $attempt + 1
}
print("AFTER")
var $second = $control->accept()
$second->close()
$control->close()
var $listener = Socket::listen("127.0.0.1", "%d")
($listener == null) ? { throw "listener failed after bind errors" }
// The descriptor may have been reused for the new listener.
$control->close()
($control->accept() != null) ? { throw "closed listener accepted" }
print("READY")
var $connection = $listener->accept()
($connection == null) ? { throw "listener did not accept" }
$connection->close()
$listener->close()
print("ACCEPTED")
`, port, badHost, badPort, port), "listener_cleanup")

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	if runtime.GOOS == "linux" {
		// Leave descriptor zero available for socket(). The path is passed as
		// a positional argument and never interpolated into the shell program.
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", `exec "$1" 0<&-`, "listener-cleanup", exe)
	}
	cmd.Dir = filepath.Dir(exe)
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
	if !scanner.Scan() || scanner.Text() != "BEFORE" {
		t.Fatalf("failed-bind probe did not start: %q (%v)", scanner.Text(), scanner.Err())
	}
	// The child blocks in accept at both samples. A pipe write alone is
	// insufficient because the child could open the next listener first.
	advance := func() {
		conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
	}
	if runtime.GOOS == "linux" {
		descriptor, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/0", cmd.Process.Pid))
		if err != nil || !strings.HasPrefix(descriptor, "socket:") {
			t.Fatalf("listener should own descriptor zero: %q (%v)", descriptor, err)
		}
	}
	before := processDescriptorCount(t, cmd.Process.Pid)
	advance()
	if !scanner.Scan() || scanner.Text() != "AFTER" {
		t.Fatalf("failed-bind probe did not finish: %q (%v)", scanner.Text(), scanner.Err())
	}
	after := processDescriptorCount(t, cmd.Process.Pid)
	if (runtime.GOOS == "linux" || runtime.GOOS == "darwin") && after > before {
		t.Fatalf("failed binds leaked descriptors: before=%d after=%d", before, after)
	}

	advance()
	if !scanner.Scan() || scanner.Text() != "READY" {
		t.Fatalf("listener was not functional after failed binds: %q (%v)", scanner.Text(), scanner.Err())
	}
	conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		t.Fatalf("connect to subsequent listener: %v", err)
	}
	_ = conn.Close()
	if !scanner.Scan() || scanner.Text() != "ACCEPTED" {
		t.Fatalf("subsequent listener did not accept: %q (%v)", scanner.Text(), scanner.Err())
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("listener cleanup probe exited: %v", err)
	}
}

func unassignedIPv4(t *testing.T) string {
	t.Helper()
	addresses, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	assigned := make(map[string]bool)
	for _, address := range addresses {
		ip, _, err := net.ParseCIDR(address.String())
		if err == nil && ip.To4() != nil {
			assigned[ip.To4().String()] = true
		}
	}
	for _, candidate := range []string{"192.0.2.1", "198.51.100.1", "203.0.113.1"} {
		if !assigned[candidate] {
			return candidate
		}
	}
	t.Skip("all reserved test IPv4 candidates are assigned locally")
	return ""
}

func processDescriptorCount(t *testing.T, pid int) int {
	t.Helper()
	if runtime.GOOS == "darwin" {
		// macOS has no /proc. Ignore cwd, mapped files and other nonnumeric fields.
		out, err := exec.Command("/usr/sbin/lsof", "-nP", "-p", fmt.Sprint(pid), "-Ff").Output()
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, field := range strings.Split(string(out), "\n") {
			if len(field) > 1 && field[0] == 'f' && field[1] >= '0' && field[1] <= '9' {
				count++
			}
		}
		if count == 0 {
			t.Fatal("no numeric descriptors reported for listener")
		}
		return count
	}
	if runtime.GOOS != "linux" {
		t.Log("descriptor count skipped: /proc is unavailable")
		return 0
	}
	entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid))
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}
