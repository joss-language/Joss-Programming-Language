package native_test

import (
	"context"
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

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
`
	want := "3\n3\n6\ncde"
	switch runtime.GOOS {
	case "windows":
		source += "print(System::Run(\"echo %JOSS_PROCESS_PROBE%\"))\nprint(System::Run(\"exit 7\"))\n"
		want += "\ninherited\n0\n7"
	case "linux", "darwin":
		source += "print(System::Run(\"printenv JOSS_PROCESS_PROBE\"))\nprint(System::Run(\"exit 7\"))\n"
		want += "\ninherited\n0\n1792"
	}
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
