package std_test

import (
	"os"
	"strings"
	"testing"
)

func TestPureJossSocketPolicyHasNoPlatformSpecificFFI(t *testing.T) {
	source, err := os.ReadFile("net/socket_native.joss")
	if err != nil {
		t.Fatalf("read socket stdlib: %v", err)
	}
	text := string(source)
	for _, forbidden := range []string{
		"extern ", "ws2_32", "JossWin32", "JossLinux",
		"allocRaw", "freeRaw", "sockaddr_in",
	} {
		if strings.Contains(text, forbidden) {
			t.Errorf("socket policy still contains platform-specific primitive %q", forbidden)
		}
	}
	for _, required := range []string{
		"Socket::tcp", "func __joss_native_Socket_send(", "func __joss_socket_send_bytes(", "__joss_socket_send_raw(", "__joss_view_size(", "func __joss_native_Socket_receive(", "func __joss_socket_recv_bytes(", "->receive(", "->close(",
	} {
		if !strings.Contains(text, required) {
			t.Errorf("socket policy is missing shared Socket adapter call %q", required)
		}
	}
}
