package main

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Keep stdin open after killing the launcher. EOF on stdout must come from
// the native child exiting, not from closing its input or forwarding a signal.
func TestNativeChildExitsWithLauncher(t *testing.T) {
	if os.Getenv("JOSS_TEST_LINKED_CHILD") == "1" {
		code, err := executeLinkedNativeJIT("/bin/cat")
		if err != nil {
			t.Fatal(err)
		}
		os.Exit(code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNativeChildExitsWithLauncher$")
	cmd.Env = append(os.Environ(), "JOSS_TEST_LINKED_CHILD=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	if _, err := io.WriteString(in, "ready\n"); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(out)
	if line, err := reader.ReadString('\n'); err != nil || line != "ready\n" {
		t.Fatalf("native child did not start: %q, %v", line, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	eof := make(chan error, 1)
	go func() { _, err := reader.ReadByte(); eof <- err }()
	select {
	case err := <-eof:
		if err != io.EOF {
			t.Fatalf("expected EOF, got %v", err)
		}
	case <-ctx.Done():
		t.Fatal("native child retained the test output pipe after launcher exit")
	}
}
