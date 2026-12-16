package native_test

import (
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

const utf8OwnerSource = `
public func main(): int {
    string $text = "aé😊z"
    guard (strlen($text) == 4 && strlen("") == 0) : { return 1 }
    guard (substr($text, 1, 2) == "é😊") : { return 2 }
    guard (substr($text, -2) == "😊z") : { return 3 }
    guard (substr($text, -20, -1) == "aé😊") : { return 4 }
    guard (substr($text, 1, 9223372036854775807) == "é😊z") : { return 5 }
    guard (substr($text, 4) == "" && substr($text, 2, -4) == "") : { return 6 }
    guard (substr($text, 9223372036854775807) == "") : { return 7 }
    var $buffer = new ByteBuffer(8)
    $buffer->appendString("é")
    $buffer->appendByte(0)
    $buffer->appendString("BC")
    string $binary = $buffer->toString()
    $buffer->free()
    guard (strlen($binary) == 5 && substr($binary, -2) == "BC") : { return 8 }
    string $slice = substr($binary, 2, 2)
    guard (__joss_binary_length($slice) == 2 && __joss_string_byte_at($slice, 0) == 0 && __joss_string_byte_at($slice, 1) == 66) : { return 9 }
    array<string> $parts = explode("::", "hello::world")
    guard (count($parts) == 2 && $parts[0] == "hello" && $parts[1] == "world" && chr(65) == "A") : { return 10 }
    guard (strpos("aé😊z", "😊") == 2 && strpos("aé😊z", "x") === false) : { return 11 }
    guard (strtolower("AbC-é") == "abc-é" && strtoupper("xYz-é") == "XYZ-é") : { return 12 }
    guard (strpos("aaaaab", "aaab") == 2 && strpos("éaéaéz", "aéz") == 3) : { return 13 }
    guard (rawurldecode("a+b%2Bc") == "a+b+c" && urldecode("a+b%2Bc") == "a b+c") : { return 14 }
    guard (urldecode("a+%41%2") == "a+%41%2") : { return 15 }
    string $zero = urldecode("a%00B")
    guard (__joss_binary_length($zero) == 3 && __joss_string_byte_at(strtoupper($zero), 2) == 66) : { return 16 }
    guard (!WebSocketProtocol::isUpgradeRequest("websocket", "x-upgrade") && WebSocketProtocol::isUpgradeRequest("WebSocket", "keep-alive, Upgrade")) : { return 17 }
    string $wire = WebSocketProtocol::encodeTextFrame("é")
    guard (__joss_view_size($wire) == 4 && __joss_string_byte_at($wire, 1) == 2) : { return 18 }
    string $empty = WebSocketProtocol::encodeTextFrame("")
    guard (__joss_view_size($empty) == 2 && __joss_string_byte_at($empty, 0) == 129 && __joss_string_byte_at($empty, 1) == 0) : { return 19 }
    return 0
}`

func TestNativeUTF8Owners(t *testing.T) {
	target := backend.HostTarget()
	program := lowerTestProgram(t, utf8OwnerSource, "utf8_owner", target, true)
	for _, name := range []string{"__joss_utf8_length", "__joss_utf8_substr", "__joss_utf8_suffix", "__joss_utf8_strpos", "__joss_utf8_lower", "__joss_utf8_upper", "__joss_builtin_chr", "explode"} {
		if program.Functions[name] == nil {
			t.Fatalf("missing Joss owner %s", name)
		}
	}
	assertNativeProbeSuccess(t, program)
}
