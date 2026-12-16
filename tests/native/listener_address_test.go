package native_test

import (
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"testing"
)

func TestJossListenerAddress(t *testing.T) {
	const source = `
public func main(): int {
    guard (__joss_socket_ipv4("localhost") == 16777343) : { return 1 }
    guard (__joss_socket_ipv4("127.000.0.1") == 16777343) : { return 2 }
    guard (__joss_socket_ipv4("0.0.0.0") == 0) : { return 3 }
    guard (__joss_socket_ipv4("255.255.255.255") == 4294967295) : { return 4 }
    guard (__joss_socket_ipv4("1.2.3.4") == 67305985) : { return 5 }
    array<string> $invalid = ["", "Localhost", "127.0.0", "1.2.3.4.", "1.2.3.04x", "0.0000.1.2", "1.2..123", "256.0.0.1", "1.2.3.4.5", "1.2.3.-1", "1.2.3.é"]
    foreach ($invalid as $host) {
        guard (__joss_socket_ipv4($host) == -1) : { return 6 }
    }
    guard (__joss_socket_ipv4(urldecode("1.2.3.4%00")) == -1) : { return 7 }
    guard (__joss_socket_endpoint("0.0.0.0", "0") == 0) : { return 8 }
    guard (__joss_socket_endpoint("0.0.0.0", "8080") == 36895) : { return 9 }
    guard (__joss_socket_endpoint("255.255.255.255", "65535") == 281474976710655) : { return 10 }
    array<string> $ports = ["", "-1", "65536", "123456", "80x", " 80", "+80"]
    foreach ($ports as $port) {
        guard (__joss_socket_endpoint("localhost", $port) == -1) : { return 11 }
    }
    guard (Socket::listen("127.0.0.1", "80x") == null) : { return 12 }
    guard (Socket::listen(urldecode("127.0.0.1%00"), "0") == null) : { return 13 }
    guard (Socket::listen("localhost", urldecode("0%00")) == null) : { return 14 }
    var $socket = Socket::listen("127.000.0.1", "0")
    guard ($socket != null) : { return 15 }
    $socket->close()
    return 0
}
`
	prog := lowerTestProgram(t, source, "listener_address", backend.HostTarget(), true)
	if prog.Functions["__joss_socket_endpoint"] == nil {
		t.Fatal("missing Joss endpoint policy")
	}
	assertNativeProbeSuccess(t, prog)
}
