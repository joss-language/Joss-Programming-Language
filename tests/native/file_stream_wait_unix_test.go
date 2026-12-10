//go:build linux || darwin

package native_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestNativeFileStreamPublishesRootsWhileBlocked(t *testing.T) {
	const source = `
var $stream = FileStream::open("stream.fifo", "r")
var $reader = async { return $stream->read(4) }
int $attempts = 0
int $parked = 0
while ($parked == 0 && $attempts < 5000) {
    $parked = intval(Memory::gcStats()["parked_threads"])
    usleep(1000)
    $attempts = $attempts + 1
}
guard ($parked > 0) : { throw "file reader did not publish roots" }
Memory::gcCollect()
print("parked")
print(await($reader) === "data")
$stream->close()
`
	runNativeFileStreamFIFO(t, source, "parked")
}

func runNativeFileStreamFIFO(t *testing.T, source, waiting string) {
	t.Helper()
	work := t.TempDir()
	file := filepath.Join(work, "blocked_stream.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, output, err := wbBuildWithCLI(t, work, file, "blocked_stream", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, output)
	}
	for _, mode := range []struct {
		name string
		args []string
	}{
		{"JIT", []string{wbBuildJossCLI(t), "run", file}},
		{"AOT", []string{binary}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			dir := t.TempDir()
			fifo := filepath.Join(dir, "stream.fifo")
			if err := unix.Mkfifo(fifo, 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.args[0], mode.args[1:]...)
			cmd.Dir = dir
			cmd.Stderr = os.Stderr
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				if cmd.ProcessState == nil {
					_ = cmd.Wait()
				}
			}()
			writer := openFIFOWriter(ctx, t, fifo)
			defer writer.Close()
			scanner := bufio.NewScanner(out)
			if !scanner.Scan() || scanner.Text() != waiting {
				t.Fatalf("before sending data, expected %q, got %q (%v)", waiting, scanner.Text(), scanner.Err())
			}
			if _, err := io.WriteString(writer, "data"); err != nil {
				t.Fatal(err)
			}
			if !scanner.Scan() || scanner.Text() != "true" {
				t.Fatalf("file read after collection: %q (%v)", scanner.Text(), scanner.Err())
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func openFIFOWriter(ctx context.Context, t *testing.T, fifo string) *os.File {
	t.Helper()
	for ctx.Err() == nil {
		fd, err := unix.Open(fifo, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if err == nil {
			return os.NewFile(uintptr(fd), fifo)
		}
		if !errors.Is(err, unix.ENXIO) {
			t.Fatalf("open FIFO writer: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("native file reader did not open the FIFO: %v", ctx.Err())
	return nil
}
