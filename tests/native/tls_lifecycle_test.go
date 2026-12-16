package native_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

// Exercise the production Joss state machine even on hosts without OpenSSL.
// The adapter records handle ownership, including failed verification and
// cancellation before SSL_shutdown is legal.
func TestSocketTLSLifecycleTrace(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "net", "socket_object.joss"))
	if err != nil {
		t.Fatal(err)
	}
	var source strings.Builder
	for _, name := range []string{"__joss_dispose_socket", "__joss_tls_handshake", "__joss_close_tls_socket", "__joss_tls_socket"} {
		start := "private func " + name + "("
		_, tail, ok := strings.Cut(strings.ReplaceAll(string(data), "\r\n", "\n"), start)
		if !ok {
			t.Fatal("missing " + name)
		}
		body, _, ok := strings.Cut(tail, "\n}")
		if !ok {
			t.Fatal("unterminated " + name)
		}
		source.WriteString(start + body + "\n}\n")
	}
	source.WriteString(`
 private func __joss_tcp_socket(string $host, string $port): mixed {
     int $base = 0
     unsafe { $base = allocProbe(96) }
     unsafe {
         explicit *int $descriptor = $base + 8
         (*$descriptor) = intval($port)
     }
     return $base
 }
 private func __joss_socket_address(mixed $value): int { int $base = $value return $base }
 private func joss_tls_open(): int { return 99 }
 private func joss_tls_bind(int $lib, int $socket): int { return 1 }
 private func joss_tls_method(int $lib): int { return 10 }
 private func joss_tls_context(int $lib, int $method): int { return 20 }
 private func joss_tls_trust(int $lib, int $context): int { echo "trust" return 1 }
 private func joss_tls_verify(int $lib, int $context, int $mode): int { echo $mode return 1 }
 private func joss_tls_session(int $lib, int $context): int { return 30 }
 private func joss_tls_sni(int $lib, int $ssl, string $host): int { echo "sni" return 1 }
 private func joss_tls_hostname(int $lib, int $ssl, string $host): int { echo $host return $host == "invalid" ? 0 : 1 }
 private func joss_tls_fd(int $lib, int $ssl, int $fd): int { echo "attach" return 1 }
 private func joss_tls_connect(int $socket, int $address, int $size, int $operation): int {
     guard ($address == 0 && $size == 0 && $operation == 0) : { throw "invalid TLS connect arguments" }
     echo "connect"
     int $fd = 0
     unsafe {
         explicit *int $descriptor = $socket + 8
         $fd = *$descriptor
     }
     return $fd == 2 ? -2 : 1
 }
 private func joss_tls_shutdown(int $socket, int $ssl): void { echo "shutdown" }
 private func joss_tls_free(int $socket, int $ssl): void { echo $ssl }
 private func joss_tls_free_context(int $socket, int $ctx): void { echo $ctx }
 private func joss_socket_release(int $fd): int { echo $fd return $fd == 3 ? -1 : 0 }
 private func joss_tls_unload(int $lib): void { echo $lib }
 mixed $first = __joss_tls_socket("valid", "0")
 __joss_close_tls_socket($first)
 __joss_close_tls_socket($first)
 mixed $second = __joss_tls_socket("invalid", "1")
 guard ($second === null) : { throw "invalid host accepted" }
 try { mixed $third = __joss_tls_socket("cancel", "2") } catch ($err) { echo $err }
 try {
    mixed $fourth = __joss_tls_socket("valid", "3")
    __joss_close_tls_socket($fourth)
 } catch ($err) { echo $err }
 `)
	fixture := strings.NewReplacer("allocProbe", "__joss_managed_alloc", "__joss_", "probe_", "joss_tls_", "probe_api_", "joss_socket_release", "probe_release").Replace(source.String())
	p := lowerTestProgram(t, fixture, "<std/net/tls_probe.joss>", backend.HostTarget(), true)
	result, err := backend.BuildProgram(p, backend.BuildOptions{OutputPath: filepath.Join(t.TempDir(), "tls.exe"), Backend: backend.BackendAuto})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, result.OutputPath).CombinedOutput()
	const want = "trust 1 sni valid attach connect shutdown 30 20 0 99 " +
		"trust 1 sni invalid 30 20 1 99 " +
		"trust 1 sni cancel attach connect 30 20 2 99 ExecutionCancelled: task cancelled " +
		"trust 1 sni valid attach connect shutdown 30 20 3 99 Socket::close failed"
	if err != nil || strings.Join(strings.Fields(string(output)), " ") != want {
		t.Fatalf("TLS lifecycle %q: %v", output, err)
	}
}
