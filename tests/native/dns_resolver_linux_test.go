package native_test

import (
	"context"
	"encoding/binary"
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

func TestDifferential_LinuxDNSLookup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires a Linux kernel")
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	dir := t.TempDir()
	source := filepath.Join(dir, "dns-lookup.joss")
	const fixture = `
int $port = intval(env("JOSS_TEST_DNS_PORT", "0"))
JossDNSReply $reply = JossLinuxDNS::lookup("db.test.", 1, "127.0.0.1", $port)
array<JossDNSAddress> $addresses = $reply->addresses
guard ($reply->canonicalName == "alias.test" && count($addresses) == 1) : {
    throw "DNS alias resolution failed"
}
JossDNSAddress $address = $addresses [0]
array<int> $bytes = $address->bytes
guard (count($bytes) == 4 && $bytes [0] == 127 && $bytes [3] == 42) : {
    throw "DNS address mismatch"
}
JossDNSConfiguration $config = JossLinuxDNSConfig::parse("nameserver 192.0.2.1\nnameserver ::1 # local\nsearch old.test\nsearch corp.test test\noptions ndots:2\n")
array<string> $names = JossLinuxDNSConfig::candidates("db.site", $config)
array<string> $absolute = JossLinuxDNSConfig::candidates("db.site.", $config)
array<string> $servers = $config->servers
guard (count($names) == 3 && $names [0] == "db.site.corp.test" && $names [2] == "db.site" && count($absolute) == 1 && $absolute [0] == "db.site" && count($servers) == 2 && $servers [1] == "::1") : {
    throw "Incorrect resolv.conf configuration"
}
array<JossDNSAddress> $local = JossLinuxDNSConfig::hosts("192.0.2.1 other # db\n127.0.0.1\tprimary DB\n::1 db\n", "db.")
guard (count($local) == 2) : {
    throw "Incorrect hosts alias resolution"
}
mixed $socket = JossLinuxDNS::connectSystem("localhost", $port)
guard ($socket !== null) : {
    throw "Could not connect using the system hosts file"
}
__joss_tcp_close($socket)
bool $timedOut = false
try {
    JossLinuxDNS::lookup("db.test", 1, "127.0.0.1", $port, 200)
} catch ($error) {
    $timedOut = str_contains(strval($error), "missing its length")
}
guard ($timedOut) : {
    throw "DNS did not reject the stalled reply"
}
print("DNS_TCP_OK")
`
	if err := os.WriteFile(source, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	artifact := filepath.Join(dir, "dns-lookup")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, joss, "build", source, "-o", artifact)
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build DNS lookup: %v\n%s", err, out)
	}

	for _, mode := range []struct {
		name    string
		command string
		args    []string
	}{
		{name: "JIT", command: joss, args: []string{"run", source}},
		{name: "AOT", command: artifact},
	} {
		t.Run(mode.name, func(t *testing.T) {
			deadline := time.Now().Add(50 * time.Second)
			if err := listener.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			served := make(chan error, 1)
			go func() {
				alias := []byte{5, 'a', 'l', 'i', 'a', 's', 192, 15}
				if err := serveDNSLookupFixture(listener, deadline, "db", 5, alias); err != nil {
					served <- err
					return
				}
				if err := serveDNSLookupFixture(listener, deadline, "alias", 1, []byte{127, 0, 0, 42}); err != nil {
					served <- err
					return
				}
				conn, err := listener.Accept()
				if err != nil {
					served <- err
					return
				}
				if err := conn.Close(); err != nil {
					served <- err
					return
				}
				served <- serveStalledDNSReply(listener)
			}()
			cache := t.TempDir()
			cmd := exec.CommandContext(ctx, mode.command, mode.args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=",
				"TMPDIR="+cache, "JOSS_TEST_DNS_PORT="+strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
			out, err := cmd.CombinedOutput()
			if err != nil || wbNormalizeOutput(string(out)) != "DNS_TCP_OK" {
				t.Fatalf("DNS lookup: %v\n%s", err, out)
			}
			if err := <-served; err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(cache, "joss-jit-cache")); !os.IsNotExist(err) {
				t.Fatalf("DNS lookup used a linked fallback: %v", err)
			}
		})
	}
}

func serveDNSLookupFixture(listener *net.TCPListener, deadline time.Time, label string, kind byte, data []byte) error {
	conn, err := listener.AcceptTCP()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	var frame [2]byte
	if _, err := io.ReadFull(conn, frame[:]); err != nil {
		return err
	}
	question := make([]byte, binary.BigEndian.Uint16(frame[:]))
	if _, err := io.ReadFull(conn, question); err != nil {
		return err
	}
	if len(question) < 13+len(label) || question[12] != byte(len(label)) || string(question[13:13+len(label)]) != label {
		return fmt.Errorf("unexpected DNS question for %s: %x", label, question)
	}
	question[2], question[3], question[7] = 129, 128, 1
	answer := append(question, 192, 12, 0, kind, 0, 1, 0, 0, 0, 10, 0, byte(len(data)))
	answer = append(answer, data...)
	binary.BigEndian.PutUint16(frame[:], uint16(len(answer)))
	_, err = conn.Write(append(frame[:], answer...))
	return err
}

func serveStalledDNSReply(listener *net.TCPListener) error {
	conn, err := listener.AcceptTCP()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	var prefix [2]byte
	if _, err := io.ReadFull(conn, prefix[:]); err != nil {
		return err
	}
	if _, err := io.CopyN(io.Discard, conn, int64(binary.BigEndian.Uint16(prefix[:]))); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{0}); err != nil {
		return err
	}
	// Hold the second length byte until the client closes its side.
	if _, err := conn.Read(prefix[:]); err != io.EOF {
		return fmt.Errorf("stalled DNS client did not close its socket: %v", err)
	}
	return nil
}
