package native_test

import (
	"bufio"
	"context"
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

func TestProcessCommandCopyAcrossTargets(t *testing.T) {
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.DashString(), func(t *testing.T) {
			program := lowerTestProgram(t, `print(System::Run("echo café"))`, "process_copy", target, true)
			run := program.Functions["JossOS_systemRaw"]
			if run == nil {
				t.Fatal("missing JossOS::systemRaw")
			}
			calls := map[string]int{}
			for _, block := range run.Blocks {
				for _, instruction := range block.Instructions {
					if call, ok := instruction.(*ir.CallInst); ok {
						calls[call.Callee]++
					}
				}
			}
			for _, name := range []string{"__joss_view_size", "__joss_view_base", "JossOS_copyRaw"} {
				if calls[name] != 1 {
					t.Errorf("expected one call to %s, got %d", name, calls[name])
				}
			}
			if _, _, err := backend.SelectCodeEmitter(target, false).Compile(program); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNativeProcessWaitCancellation(t *testing.T) {
	if dir := os.Getenv("JOSS_TEST_PROCESS_WAIT_DIR"); dir != "" {
		if err := os.WriteFile(filepath.Join(dir, "started"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			os.Exit(2)
		}
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
				if err := os.WriteFile(filepath.Join(dir, "finished"), nil, 0600); err != nil {
					os.Exit(2)
				}
				os.Exit(0)
			}
			time.Sleep(20 * time.Millisecond)
		}
		os.Exit(3)
	}
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("process wait cancellation requires Windows, Linux or macOS")
	}
	const source = `
var $future = async {
    return System::Run(env("JOSS_TEST_PROCESS_WAIT_PREFIX") . "\"" . env("JOSS_TEST_PROCESS_WAIT_EXE") . "\" -test.run=TestNativeProcessWaitCancellation")
}
int $tries = 0
while (!file_exists("started") && $tries < 5000) {
    usleep(1000)
    $tries = $tries + 1
}
guard (file_exists("started")) : { throw "child did not start" }
bool $waitForPark = env("JOSS_TEST_PROCESS_WAIT_PREFIX") === "exec "
$tries = 0
while ($waitForPark && Memory::gcStats()["parked_threads"] == 0 && $tries < 5000) {
    usleep(1000)
    $tries = $tries + 1
}
guard (!$waitForPark || Memory::gcStats()["parked_threads"] > 0) : { throw "process wait did not publish roots" }
cancel($future)
cancel($future)
try {
    await($future)
    print(false)
} catch ($error) {
    print(strval($error) === "ExecutionCancelled: task cancelled")
}
var $next = async { return System::Run("exit 7") }
print(await($next) === intval(env("JOSS_TEST_PROCESS_WAIT_STATUS")))
while (!file_exists("finish-probe")) {
    usleep(1000)
}
`
	work := t.TempDir()
	path := filepath.Join(work, "cancel_process.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, output, err := wbBuildWithCLI(t, work, path, "cancel_process", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	testExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	modes := []struct {
		name string
		args []string
	}{
		{"JIT", []string{wbBuildJossCLI(t), "run", path}},
		{"AOT", []string{binary}},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			dir := t.TempDir()
			release := filepath.Join(dir, "release")
			finishProbe := filepath.Join(dir, "finish-probe")
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.args[0], mode.args[1:]...)
			cmd.Dir = dir
			prefix, status := "", "7"
			if runtime.GOOS != "windows" {
				prefix, status = "exec ", "1792"
			}
			cmd.Env = append(os.Environ(), "JOSS_TEST_PROCESS_WAIT_DIR="+dir, "JOSS_TEST_PROCESS_WAIT_EXE="+testExe,
				"JOSS_TEST_PROCESS_WAIT_PREFIX="+prefix, "JOSS_TEST_PROCESS_WAIT_STATUS="+status)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			stderr, err := os.Create(filepath.Join(dir, "stderr"))
			if err != nil {
				t.Fatal(err)
			}
			defer stderr.Close()
			cmd.Stderr = stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = os.WriteFile(release, nil, 0600)
				_ = os.WriteFile(finishProbe, nil, 0600)
				if cmd.ProcessState == nil {
					cancel()
					_ = cmd.Wait()
				}
			}()
			scanner := bufio.NewScanner(out)
			for range 2 {
				if !scanner.Scan() || scanner.Text() != "true" {
					output, _ := os.ReadFile(stderr.Name())
					t.Fatalf("expected cancellation while the child was still running and a successful second command, got %q\nstderr: %s", scanner.Text(), output)
				}
			}
			if err := os.WriteFile(release, nil, 0600); err != nil {
				t.Fatal(err)
			}
			finished := filepath.Join(dir, "finished")
			for {
				if _, err := os.Stat(finished); err == nil {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal("child did not finish after its wait was cancelled")
				case <-time.After(20 * time.Millisecond):
				}
			}
			if runtime.GOOS != "windows" {
				raw, err := os.ReadFile(filepath.Join(dir, "started"))
				if err != nil {
					t.Fatal(err)
				}
				pid, err := strconv.Atoi(string(raw))
				if err != nil || pid <= 0 {
					t.Fatalf("invalid process ID %q", raw)
				}
				for {
					if processWaitProbeReaped(ctx, pid) {
						break
					}
					select {
					case <-ctx.Done():
						t.Fatalf("child %d was not reaped while the Joss process was alive", pid)
					case <-time.After(20 * time.Millisecond):
					}
				}
			}
			if err := os.WriteFile(finishProbe, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Wait(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func processWaitProbeReaped(ctx context.Context, pid int) bool {
	if runtime.GOOS == "linux" {
		_, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
		return os.IsNotExist(err)
	}
	// ps includes zombies until the parent has collected their wait status.
	out, err := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.Itoa(pid), "-o", "pid=").Output()
	exit, exited := err.(*exec.ExitError)
	return exited && exit.ExitCode() == 1 && len(out) == 0
}

func TestNativeFileStreamCancellationPreservesHandleAndData(t *testing.T) {
	const source = `
var $stream = FileStream::open("stream.txt", "r+")
var $ready = make_chan(1)
var $task = async {
    send($ready, true)
    while (!file_exists("release")) {}
    bool $readCancelled = false
    bool $writeCancelled = false
    bool $openCancelled = false
    try {
        $stream->read(2)
    } catch ($failure) {
        $readCancelled = strval($failure) === "ExecutionCancelled: task cancelled"
    }
    try {
        $stream->write("XX")
    } catch ($failure) {
        $writeCancelled = strval($failure) === "ExecutionCancelled: task cancelled"
    }
    try {
        var $writer = FileStream::open("protected.txt", "w")
        $writer->close()
    } catch ($failure) {
        $openCancelled = strval($failure) === "ExecutionCancelled: task cancelled"
    }
    return $readCancelled && $writeCancelled && $openCancelled
}
recv($ready)
cancel($task)
file_put_contents("release", "go")
print(await($task) === true)
var $transfer = async {
    string $before = $stream->read(3)
    int $written = $stream->write("XY")
    int $seek = $stream->seek(0, 0)
    string $after = $stream->read(5)
    guard ($before === "abc" && $written === 2 && $after === "abcXY") : {
        print($before)
        print($written)
        print($seek)
        print($after)
        return false
    }
    return true
}
print(await($transfer) === true)
$stream->close()
print(file_get_contents("protected.txt") === "keep")
file_put_contents("shared.txt", str_repeat("ab", 48))
var $shared = FileStream::open("shared.txt", "r")
bool $positions = true
int $iteration = 0
while ($iteration < 48) {
    var $start = make_chan(2)
    var $left = async {
        recv($start)
        return $shared->read(1)
    }
    var $right = async {
        recv($start)
        return $shared->read(1)
    }
    send($start, true)
    send($start, true)
    string $pair = strval(await($left)) . strval(await($right))
    $positions = $positions && ($pair === "ab" || $pair === "ba")
    $iteration = $iteration + 1
}
$shared->close()
var $append = FileStream::open("shared.txt", "a")
int $appended = $append->write("!")
$append->close()
print($positions && $appended === 1 && file_get_contents("shared.txt") === str_repeat("ab", 48) . "!")
file_put_contents("lines.txt", "one\r\n\ntail")
var $lineReader = StreamReader::open("lines.txt")
var $lines = async {
    string? $first = $lineReader->readLine()
    string? $second = $lineReader->readLine()
    return $first === "one" && $second === ""
}
print(await($lines) === true && $lineReader->readToEnd() === "tail")
$lineReader->close()
`
	dir := t.TempDir()
	file := filepath.Join(dir, "cancel_stream.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, output, err := wbBuildWithCLI(t, dir, file, "cancel_stream", "native")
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
			for name, data := range map[string]string{"stream.txt": "abcde", "protected.txt": "keep"} {
				if err := os.WriteFile(filepath.Join(work, name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.args[0], mode.args[1:]...)
			cmd.Dir = work
			out, err := cmd.CombinedOutput()
			got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
			if err != nil || got != "true\ntrue\ntrue\ntrue\ntrue" {
				data, readErr := os.ReadFile(filepath.Join(work, "stream.txt"))
				t.Fatalf("%v: output %q, error %v, stream.txt=%q (%v)", cmd.Args, got, err, data, readErr)
			}
			if data, err := os.ReadFile(filepath.Join(work, "stream.txt")); err != nil || string(data) != "abcXY" {
				t.Fatalf("stream after read/write/seek: %q, error %v", data, err)
			}
		})
	}
}

func TestNativeFileStreamsAndProcessWithoutLibc(t *testing.T) {
	dir := t.TempDir()
	source := `
var $writer = FileStream::open("test.txt", "w")
print($writer->write("abc"))
$writer->flush()
$writer->close()
var $append = FileStream::open("test.txt", "a")
print($append->write("def"))
$append->close()
var $reader = FileStream::open("test.txt", "r")
print($reader->size())
$reader->seek(2, 0)
print($reader->read(3))
$reader->close()
var $utf8 = StreamWriter::open("utf8.txt", false)
print($utf8->writeLine("Otoño 日本語"))
print($utf8->writeLine("siguiente"))
$utf8->close()
var $lines = StreamReader::open("utf8.txt")
print($lines->readLine())
print($lines->readLine())
$lines->close()
`
	want := "3\n3\n6\ncde\n17\n10\nOtoño 日本語\nsiguiente"
	switch runtime.GOOS {
	case "windows":
		source += "print(System::Run(\"echo %JOSS_PROCESS_PROBE%\"))\nprint(System::Run(\"exit 7\"))\n"
		source += "print(System::Run(\"echo caféé >nul & exit 9\"))\n"
		want += "\ninherited\n0\n7\n9"
	case "linux", "darwin":
		source += "print(System::Run(\"printenv JOSS_PROCESS_PROBE\"))\nprint(System::Run(\"exit 7\"))\n"
		source += "print(System::Run(\"echo caféé >/dev/null; exit 9\"))\n"
		want += "\ninherited\n0\n1792\n2304"
	}
	source += "print(System::Run(urldecode(\"exit+1%00exit+2\")))\n"
	want += "\n-1"
	path := filepath.Join(dir, "io.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	exe, output, err := wbBuildWithCLI(t, dir, filepath.Base(path), "io", "")
	if err != nil {
		t.Fatalf("joss build: %v\n%s", err, output)
	}
	if runtime.GOOS == "linux" {
		assertStaticELF(t, exe)
	}
	for _, mode := range []struct {
		name string
		args []string
	}{
		{"JIT", []string{wbBuildJossCLI(t), "run", path}},
		{"AOT", []string{exe}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.args[0], mode.args[1:]...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "JOSS_PROCESS_PROBE=inherited")
			out, err := cmd.CombinedOutput()
			if err != nil || strings.TrimSpace(strings.ReplaceAll(string(out), "\r", "")) != want {
				t.Fatalf("%s: %v\ngot:\n%s\nwant:\n%s", mode.name, err, out, want)
			}
		})
	}
}

func assertStaticELF(t *testing.T, path string) {
	t.Helper()
	f, err := elf.Open(path)
	if err != nil {
		t.Fatalf("open ELF: %v", err)
	}
	defer f.Close()
	libraries, err := f.ImportedLibraries()
	if err != nil || len(libraries) > 0 {
		t.Fatalf("ELF imports %v: %v", libraries, err)
	}
	for _, segment := range f.Progs {
		if segment.Type == elf.PT_INTERP {
			t.Fatal("ELF requires a userspace interpreter")
		}
	}
}
