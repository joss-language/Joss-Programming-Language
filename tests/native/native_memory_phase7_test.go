package native_test

import (
	"debug/elf"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

func TestNativeMemoryPhase7_PureJossArenaAndMemoryDiagnosticsZeroLLVM(t *testing.T) {
	src := `
int $raw0 = JossOS::allocRaw(64);
__joss_mem_write_word($raw0, 123);
int $r0 = __joss_mem_read_word($raw0);
JossOS::zeroRaw($raw0, 64);
JossOS::freeRaw($raw0);

int $arena = __joss_arena_create(4096);
int $i = 0;
while ($i < 100) {
	int $p = __joss_arena_alloc($arena, 64);
	__joss_mem_write_word($p, $i);
	$i = $i + 1;
}
__joss_arena_reset($arena);
int $p2 = __joss_arena_alloc($arena, 64);
__joss_mem_write_word($p2, 777);
int $v = __joss_mem_read_word($p2);
__joss_arena_destroy($arena);

int $rss = Memory::rss();
int $used = Memory::arenaUsed();
var $snap = Memory::snapshot();
var $d = Memory::diff($snap);
bool $ok = Memory::checkGrowth($snap, 2097152, "phase7_arena");

print("RAW:" . strval($r0));
print("VAL:" . strval($v));
print("RSS_OK:" . strval($rss > 0));
print("USED_OK:" . strval($used >= 0));
print("DIFF_OK:" . strval(intval($d["rss_delta"]) >= 0));
print("GROWTH_OK:" . strval($ok));
`
	mod := prepareTestProgram(t, src, "<std/mem/phase7_mem_native.joss>")

	// Cross-compile verification across all 6 OS/Arch targets using BackendAuto -> BackendNative
	for _, tgt := range []backend.Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
	} {
		outPath := filepath.Join(t.TempDir(), "mem_"+tgt.OS+"_"+tgt.Arch)
		if tgt.OS == "windows" {
			outPath += ".exe"
		}
		res, err := backend.BuildProgram(mod, backend.BuildOptions{
			Target:     tgt,
			Backend:    backend.BackendAuto,
			OutputPath: outPath,
		})
		if err != nil {
			t.Fatalf("%s build failed: %v", tgt, err)
		}
		if res.BackendUsed != backend.BackendNative {
			t.Fatalf("%s expected BackendNative, got %s", tgt, res.BackendUsed)
		}
		if tgt.OS == "linux" {
			file, err := elf.Open(res.OutputPath)
			if err != nil {
				t.Fatalf("%s open ELF: %v", tgt, err)
			}
			libraries, err := file.ImportedLibraries()
			if err != nil || len(libraries) != 0 {
				file.Close()
				t.Fatalf("%s memory probe imports %v: %v", tgt, libraries, err)
			}
			for _, program := range file.Progs {
				if program.Type == elf.PT_INTERP {
					file.Close()
					t.Fatalf("%s memory probe requires a userspace ELF interpreter", tgt)
				}
			}
			if err := file.Close(); err != nil {
				t.Fatalf("%s close ELF: %v", tgt, err)
			}
		}
	}

	// Host execution verification
	hostOut := filepath.Join(t.TempDir(), "mem_host")
	if runtime.GOOS == "windows" {
		hostOut += ".exe"
	}
	res, err := backend.BuildProgram(mod, backend.BuildOptions{
		Target:     backend.HostTarget(),
		Backend:    backend.BackendAuto,
		OutputPath: hostOut,
	})
	if err != nil {
		t.Fatalf("host build failed: %v", err)
	}
	outBytes, err := exec.Command(res.OutputPath).CombinedOutput()
	if err != nil {
		t.Fatalf("host run failed: %v\n%s", err, string(outBytes))
	}
	got := strings.ReplaceAll(string(outBytes), "\r\n", "\n")
	for _, want := range []string{"RAW:123", "VAL:777", "RSS_OK:true", "USED_OK:true", "DIFF_OK:true", "GROWTH_OK:true"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in output, got:\n%s", want, got)
		}
	}
}
