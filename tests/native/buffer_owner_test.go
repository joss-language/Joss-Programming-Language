package native_test

import (
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

const bufferOwnerSource = `
public func readFirst(ByteBuffer $buf): int {
    return $buf->get(0)
}

public func main(): int {
    var $buf = new ByteBuffer(4)
    $buf->appendByte(321)
    $buf->appendByte(0)
    $buf->appendString("BC")
    guard (readFirst($buf) == 65 && $buf->len() == 4 && $buf->get(1) == 0) : { return 1 }
    string $snapshot = $buf->toString()
    guard (__joss_binary_length($snapshot) == 4 && __joss_string_byte_at($snapshot, 2) == 66) : { return 2 }
    $buf->set(1, 90)
    guard ($buf->toString() == "AZBC") : { return 3 }
    $buf->appendString("01234567890123456789")
    guard ($buf->len() == 24 && $buf->get(1) == 90 && $buf->get(23) == 57) : { return 4 }
    $buf->appendString($snapshot)
    guard ($buf->len() == 28 && $buf->get(25) == 0 && $buf->get(27) == 67) : { return 5 }
    try {
        $buf->set(28, 42)
        return 6
    } catch ($bounds) {
        guard ($buf->len() == 28) : { return 7 }
    }
    $buf->free()
    $buf->free()
    guard ($buf->len() == 0 && $buf->toString() == "") : { return 8 }
    guard (__joss_string_byte_at($snapshot, 3) == 67) : { return 9 }
    try {
        $buf->appendByte(10)
        return 10
    } catch ($released) {
        guard ($buf->len() == 0) : { return 11 }
    }
    var $builder = new StringBuilder()
    $builder->append("á")
    $builder->appendInt(42)
    guard ($builder->len() == 4 && $builder->toString() == "á42") : { return 12 }
    $builder->free()
    return 0
}`

func TestNativeJossBufferOwner(t *testing.T) {
	target := backend.HostTarget()
	program := lowerTestProgram(t, bufferOwnerSource, "buffer_owner", target, true)
	for _, name := range []string{"JossBuffer_appendByte", "JossBuffer_appendString", "JossBuffer_get", "JossBuffer_set", "JossBuffer_free", "__joss_view_snapshot"} {
		if program.Functions[name] == nil {
			t.Fatalf("missing Joss owner %s", name)
		}
	}
	assertNativeProbeSuccess(t, program)
}
