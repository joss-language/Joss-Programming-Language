package native_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestNativeWindowsCancelPendingFileStreamIO(t *testing.T) {
	const source = `
private func cancelPending(mixed $task): bool {
    int $attempts = 0
    int $parked = 0
    while ($parked == 0 && $attempts < 5000) {
        $parked = intval(Memory::gcStats()["parked_threads"])
        usleep(1000)
        $attempts = $attempts + 1
    }
    guard ($parked > 0) : { throw "pipe I/O was not pending" }
    cancel($task)
    try {
        await($task)
    } catch ($failure) {
        return strval($failure) === "ExecutionCancelled: task cancelled"
    }
    return false
}
var $stream = FileStream::open(env("JOSS_TEST_PIPE"), "r+")
var $reader = async { return $stream->read(4) }
print(cancelPending($reader))
print($stream->read(4) === "data")
var $writer = async { return $stream->write(str_repeat("x", 65536)) }
print(cancelPending($writer))
$stream->close()
`
	dir := t.TempDir()
	file := filepath.Join(dir, "cancel_pipe.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, output, err := wbBuildWithCLI(t, dir, file, "cancel_pipe", "native")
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
			pipeName := fmt.Sprintf(`\\.\pipe\JossNativeFileCancel-%d-%d`, os.Getpid(), time.Now().UnixNano())
			path, err := windows.UTF16PtrFromString(pipeName)
			if err != nil {
				t.Fatal(err)
			}
			pipe, err := windows.CreateNamedPipe(path, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED, windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 4096, 4096, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(pipe)
			event, err := windows.CreateEvent(nil, 1, 0, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(event)
			connect := &windows.Overlapped{HEvent: event}
			var pinned runtime.Pinner
			pinned.Pin(connect)
			defer pinned.Unpin()
			if err := windows.ConnectNamedPipe(pipe, connect); !errors.Is(err, windows.ERROR_IO_PENDING) {
				t.Fatalf("queue connection: %v", err)
			}
			defer func() {
				_ = windows.CancelIoEx(pipe, connect)
				var ignored uint32
				_ = windows.GetOverlappedResult(pipe, connect, &ignored, true)
			}()

			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.args[0], mode.args[1:]...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "JOSS_TEST_PIPE="+pipeName)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
			if err != nil {
				t.Fatal(err)
			}
			defer stderr.Close()
			cmd.Stderr = stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				cancel()
				if cmd.ProcessState == nil {
					_ = cmd.Wait()
				}
			}()
			scanner := bufio.NewScanner(out)
			if !scanner.Scan() || scanner.Text() != "true" {
				data, _ := os.ReadFile(stderr.Name())
				t.Fatalf("pipe read did not cancel before the peer sent data: %q\n%s", scanner.Text(), data)
			}
			write := &windows.Overlapped{HEvent: event}
			payload := []byte("data")
			pinned.Pin(write)
			pinned.Pin(&payload[0])
			var n uint32
			err = windows.WriteFile(pipe, payload, &n, write)
			if errors.Is(err, windows.ERROR_IO_PENDING) {
				defer func() {
					_ = windows.CancelIoEx(pipe, write)
					var ignored uint32
					_ = windows.GetOverlappedResult(pipe, write, &ignored, true)
				}()
				var status uint32
				status, err = windows.WaitForSingleObject(event, 4000)
				if err != nil || status != windows.WAIT_OBJECT_0 {
					t.Fatalf("pending pipe write: status %d, error %v", status, err)
				}
				err = windows.GetOverlappedResult(pipe, write, &n, false)
			}
			if err != nil || n != 4 {
				t.Fatalf("write after cancellation: %d bytes, %v", n, err)
			}
			if !scanner.Scan() || scanner.Text() != "true" {
				t.Fatalf("read through the same handle after cancellation: %q", scanner.Text())
			}
			if !scanner.Scan() || scanner.Text() != "true" {
				data, _ := os.ReadFile(stderr.Name())
				t.Fatalf("pipe write did not cancel while the peer held its data: %q\n%s", scanner.Text(), data)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
