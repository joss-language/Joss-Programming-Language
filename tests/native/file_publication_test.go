package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

// Each mode starts from an empty destination and ends with the same directory
// contents. Publishing twice must never truncate the first file.
func TestNativeExclusiveFilePublication(t *testing.T) {
	dir := t.TempDir()
	const source = `
var $image = new JossBytes()
$image->writeU8(65)
$image->writeU8(0)
$image->writeU8(255)
JossOS::installFileNew("published.bin", $image)
$image->writeU8(42)
try {
    JossOS::installFileNew("published.bin", $image)
    print("replaced")
} catch ($err) {
    print("exists")
}
print(base64_encode(file_get_contents("published.bin")))
print(unlink("published.bin") ? "removed" : "missing")
print(unlink("published.bin") ? "removed" : "missing")
`
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr := jitAndAOTStreams(t, wbBuildJossCLI(t), dir)
	if out != "exists\nQQD/\nremoved\nmissing\n" || stderr != "" {
		t.Fatalf("publication stdout=%q stderr=%q", out, stderr)
	}
	found, err := filepath.Glob(filepath.Join(dir, "published.bin*"))
	if err != nil || len(found) != 0 {
		t.Fatalf("publication left files %q: %v", found, err)
	}
}

func checkIOEventOwners(t *testing.T, listing string, target backend.Target, cancellable bool) {
	t.Helper()
	for name, enabled := range map[string]bool{
		"__joss_process_wait":             target.OS != "windows",
		"__joss_process_events":           cancellable,
		"__joss_process_signal":           cancellable && target.OS == "darwin",
		"__joss_file_aio_wait":            cancellable && target.OS == "darwin",
		"__joss_file_overlapped_begin":    cancellable && target.OS == "windows",
		"__joss_file_overlapped_complete": cancellable && target.OS == "windows",
	} {
		want := 0
		if enabled {
			want = 1
		}
		if n := strings.Count(listing, "fn_"+name+":"); n != want {
			t.Errorf("cancellable=%t %s definitions=%d, want %d", cancellable, name, n, want)
		}
	}
}

func TestFilePublicationOwnersAcrossTargets(t *testing.T) {
	const source = `
var $image = new JossBytes()
JossOS::installFileNew("probe", $image)
print(unlink("probe"))
print(System::Run("exit 0"))
`
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.DashString(), func(t *testing.T) {
			p := lowerTestProgram(t, source, "publish", target, true)
			owner, shell := "directory.posix.joss", "environment.posix.joss"
			if target.OS == "windows" {
				owner, shell = "file_control.windows.joss", "environment.windows.joss"
			}
			for name, file := range map[string]string{
				"__joss_file_remove":      owner,
				"__joss_file_install_new": owner,
				"__joss_process_command":  shell,
			} {
				if f := p.Functions[name]; f == nil || f.SourceFile != "<std/sys/"+file+">" {
					t.Fatalf("%s must belong to %s", name, file)
				}
			}
			_, listing, err := backend.SelectCodeEmitter(target, false).Compile(p)
			if err != nil {
				t.Fatal(err)
			}
			checkIOEventOwners(t, listing, target, false)
			for _, old := range []string{"joss_file_remove", "joss_file_install_new", "joss_process_mode"} {
				if strings.Contains(listing, "\n"+old+":") {
					t.Fatalf("obsolete file adapter %s", old)
				}
			}
			const asyncSource = `
var $stream = FileStream::open("stream", "r+")
var $reader = async { return $stream->read(1) }
cancel($reader)
var $child = async { return System::Run("exit 7") }
cancel($child)
$stream->close()
`
			asyncProg := lowerTestProgram(t, asyncSource, "file_events", target, true)
			_, listing, err = backend.SelectCodeEmitter(target, false).Compile(asyncProg)
			if err != nil {
				t.Fatal(err)
			}
			checkIOEventOwners(t, listing, target, true)
		})
	}
}

// Win64 declarations used by the runtime must not claim names in user code.
// Verify the actual PE imports as well as the user functions in the listing.
func TestFileAndProcessImportsDoNotReserveUserNames(t *testing.T) {
	api := []string{"CreateFileA", "GetFileType", "DeleteFileA", "MoveFileExA", "GetSystemDirectoryA", "CreateProcessA", "GetExitCodeProcess", "CreateEventA", "SetFilePointerEx", "CancelIoEx"}
	var source strings.Builder
	for _, name := range api {
		source.WriteString("private func " + name + "(int $v): int { ($v > 0) ? { return " + name + "($v - 1) } return $v }\n")
		source.WriteString("print(" + name + "(1))\n")
	}
	source.WriteString(`
var $image = new JossBytes()
JossOS::installFileNew("probe", $image)
var $stream = FileStream::open("probe", "r+")
var $worker = async { return $stream->read(1) }
cancel($worker)
$stream->close()
print(unlink("probe"))
print(System::Run("exit 0"))
`)
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			target := backend.Target{OS: "windows", Arch: arch}
			p := lowerTestProgram(t, source.String(), "file_imports", target, true)
			bin, listing, err := backend.SelectCodeEmitter(target, false).Compile(p)
			if err != nil {
				t.Fatal(err)
			}
			image := string(bin)
			for _, name := range api {
				if !strings.Contains(image, name+"\x00") || strings.Contains(image, "__joss_win_"+name+"\x00") {
					t.Errorf("invalid Win64 import %s", name)
				}
				if strings.Count(listing, "fn_"+name+":") != 1 {
					t.Errorf("missing user function %s, IR present=%t", name, p.Functions[name] != nil)
				}
			}
		})
	}
}

func TestNativeProcessZeroExitType(t *testing.T) {
	const source = `
mixed $direct = System::Run("exit 0")
print(is_int($direct))
print($direct === 0)
print(System::Run("exit 0") === 0)
var $task = async { return System::Run("exit 0") }
mixed $status = await($task)
print(is_int($status))
print($status === 0)
print(System::Run(urldecode("exit+1%00exit+2")) === -1)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true true true true true")
}

func TestProcessRunResultIR(t *testing.T) {
	p := lowerTestProgram(t, `mixed $code = System::Run("exit 0")
print($code === 0)`, "process_zero", backend.HostTarget(), true)
	var status ir.Value
	for _, b := range p.Functions["main"].Blocks {
		for _, inst := range b.Instructions {
			switch i := inst.(type) {
			case *ir.CallInst:
				if i.Callee == "__joss_host_System_Run" && i.Dest != nil && i.Dest.Type().Equal(ir.TypeI64) {
					status = i.Dest
				}
			case *ir.BoxValueInst:
				if status != nil && i.Val == status && i.Dest.Type().Equal(ir.TypeMixed) {
					return
				}
			}
		}
	}
	t.Fatalf("missing typed owner or scalar conversion: %s", p.Functions["main"].Dump())
}
