package native_test

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

const byteViewProbe = `
public func main(): int {
    string $text = "ñZ"
    guard (__joss_string_byte_at("", 0) == 0) : { return 1 }
    guard (__joss_string_byte_at($text, -1) == 0) : { return 2 }
    guard (__joss_string_byte_at($text, 0) == 195) : { return 3 }
    guard (__joss_string_byte_at($text, 1) == 177) : { return 4 }
    guard (__joss_string_byte_at($text, 2) == 90) : { return 5 }
    guard (__joss_string_byte_at($text, 3) == 0) : { return 6 }
    guard (__joss_string_byte_at($text, 9223372036854775807) == 0) : { return 7 }
    guard (__joss_view_size($text) == 3 && strlen($text) == 2) : { return 8 }
    return 0
}`

func TestByteViewOwner(t *testing.T) {
	for _, target := range []backend.Target{{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"}, {OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}, {OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"}, {OS: "android", Arch: "arm64"}} {
		t.Run(target.OS+"-"+target.Arch, func(t *testing.T) {
			prog := lowerTestProgram(t, byteViewProbe, "byte_view_probe", target, true)
			if prog.Functions["__joss_view_byte"] == nil {
				t.Fatal("missing Joss implementation")
			}
			if target != backend.HostTarget() {
				_, _, err := backend.SelectCodeEmitter(target, false).Compile(prog)
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			out := filepath.Join(t.TempDir(), "bytes")
			if target.OS == "windows" {
				out += ".exe"
			}
			if _, err := backend.BuildProgram(prog, backend.BuildOptions{Target: target, Backend: backend.BackendAuto, OutputPath: out}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if data, err := exec.CommandContext(ctx, out).CombinedOutput(); err != nil || len(data) > 0 {
				t.Fatalf("AOT: %v, %q", err, data)
			}
			block, err := backend.SelectCodeEmitter(target, true).CompileInMemory(prog)
			if err != nil {
				t.Fatal(err)
			}
			defer block.Free()
			if code, err := block.Execute(); err != nil || code != 0 {
				t.Fatalf("JIT: %d, %v", code, err)
			}
		})
	}
}

func TestNativeManagedByteStrings(t *testing.T) {
	assertManagedOutput(t, []byte(`public func main(): int {
    var $buffer = new ByteBuffer(3)
    $buffer->appendByte(65)
    $buffer->appendByte(0)
    $buffer->appendByte(255)
    string $snapshot = $buffer->toString()
    $buffer->free()
    echo __joss_binary_length("normal")
    echo __joss_binary_length($snapshot)
    echo __joss_string_byte_at($snapshot, 2)
    echo __joss_string_byte_at(__joss_byte_string(321), 0)
    echo __joss_string_byte_at(__joss_byte_string(-1), 0)
    echo (__joss_byte_string(0) === "")
    return 0
}`), "-1\n3\n255\n65\n255\ntrue\n")
}
