package native_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeFileResizeRawPreservesCursorDataAndErrors(t *testing.T) {
	const source = `
public func runResizeProbe(): void {
    int $stream = JossOS::fopenRaw("resize.txt", "r+")
    guard ($stream != 0) : { throw "read/write open failed" }
    guard (JossOS::fseekRaw($stream, 5, 0) == 0) : { throw "initial seek failed" }
    int $cursorBefore = JossOS::ftellRaw($stream)
    int $truncateResult = JossOS::resizeRaw($stream, 3)
    bool $truncated = $truncateResult == 0 && JossOS::ftellRaw($stream) == $cursorBefore
    int $negativeResult = JossOS::resizeRaw($stream, -1)
    bool $negativeRejected = $negativeResult == -1 && JossOS::ftellRaw($stream) == $cursorBefore
    int $extendResult = JossOS::resizeRaw($stream, 8)
    bool $extended = $extendResult == 0 && JossOS::ftellRaw($stream) == $cursorBefore
    JossOS::fcloseRaw($stream)
    var $bytes = JossOS::readFileBytes("resize.txt", 16)
    bool $contents = $bytes->len() == 8 && $bytes->readU8(0) == 97 && $bytes->readU8(1) == 98 && $bytes->readU8(2) == 99
    bool $zeroExtension = $contents && $bytes->readU8(3) == 0 && $bytes->readU8(4) == 0 && $bytes->readU8(5) == 0 && $bytes->readU8(6) == 0 && $bytes->readU8(7) == 0
    int $readOnly = JossOS::fopenRaw("resize.txt", "r")
    guard ($readOnly != 0) : { throw "read-only open failed" }
    bool $readOnlyRejected = JossOS::resizeRaw($readOnly, 2) == -1
    JossOS::fcloseRaw($readOnly)
    print($truncated)
    print($negativeRejected)
    print($extended)
    print($contents && $zeroExtension)
    print($readOnlyRejected)
}
runResizeProbe()
`
	dir := t.TempDir()
	file := filepath.Join(dir, "resize.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, output, err := wbBuildWithCLI(t, dir, file, "file_resize", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	for _, mode := range []struct {
		name string
		args []string
	}{
		{"JIT", []string{wbBuildJossCLI(t), "run", file}},
		{"AOT", []string{binary}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			work := t.TempDir()
			if err := os.WriteFile(filepath.Join(work, "resize.txt"), []byte("abcdef"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.args[0], mode.args[1:]...)
			cmd.Dir = work
			out, err := cmd.CombinedOutput()
			got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
			if err != nil || got != "true\ntrue\ntrue\ntrue\ntrue" {
				t.Fatalf("%s: output %q, error %v", mode.name, got, err)
			}
		})
	}
}
