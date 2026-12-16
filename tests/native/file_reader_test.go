package native_test

import (
	"context"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A real file rarely produces deterministic short reads. Substitute only the
// stream operations and run the production owner and managed byte storage.
func TestFileReaderShortReadAndCleanup(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "sys", "file_reader.joss"))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(data), "}")
	if !ok {
		t.Fatal("file reader extern declarations missing")
	}
	body = strings.NewReplacer("joss_stream_", "probeStream_", "__joss_read_", "probeRead_").Replace(body)
	source := body + `
private func probeStream_open(string $path, int $mode): int {
    return intval($path)
}
private func probeStream_extent(int $stream, int $offset, int $whence): int {
    return 4
}
private func probeStream_seek(int $stream, int $offset, int $whence): int {
    return 0
}
private func probeStream_read(int $stream, int $dst, int $bytes): int {
    echo $bytes
    ($stream == 4) ? { throw "cancelled" }
    ($bytes == 4) ? {
        JossOS::copyRaw($dst, __joss_view_base("AB"), 2)
        return 2
    }
    ($stream == 2) ? { return 0 }
    ($stream == 5) ? { return - 1 }
    JossOS::copyRaw($dst, __joss_view_base("CD"), 2)
    return 2
}
private func probeStream_close(int $stream): int {
    echo "close"
    return $stream == 3 ? - 1 : 0
}
echo probeRead_contents("1")
echo is_null(probeRead_contents("2"))
echo is_null(probeRead_contents("3"))
try {
    echo probeRead_contents("4")
} catch ($err) {
    echo $err
}
echo is_null(probeRead_contents("5"))
`
	p := lowerTestProgram(t, source, "<std/sys/reader_probe.joss>", backend.HostTarget(), true)
	result, err := backend.BuildProgram(p, backend.BuildOptions{OutputPath: filepath.Join(t.TempDir(), "reader.exe"), Backend: backend.BackendAuto})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, result.OutputPath).CombinedOutput()
	const want = "4 2 close ABCD 4 2 close true 4 2 close true 4 close cancelled 4 2 close true"
	if err != nil || strings.Join(strings.Fields(string(output)), " ") != want {
		t.Fatalf("reader trace %q: %v", output, err)
	}
}
