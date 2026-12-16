package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
)

func TestStandaloneUsesSelectedListing(t *testing.T) {
	prog := ir.NewProgram("host_listing")
	main := ir.NewFunction("main", ir.TypeI64)
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(42, ir.TypeI64)})
	prog.AddFunction(main)
	_, want, err := backend.SelectCodeEmitter(backend.HostTarget(), false).Compile(prog)
	if err != nil {
		t.Fatal(err)
	}
	got := backend.NewStandaloneBuilder().GenerateSource(prog)
	if got != want || !strings.Contains(got, "; Target: ") {
		pos := 0
		for pos < len(got) && pos < len(want) && got[pos] == want[pos] {
			pos++
		}
		pos = max(0, pos-40)
		t.Fatalf("listing mismatch near %d: %.180s vs %.180s", pos, got[pos:], want[pos:])
	}

	dir := t.TempDir()
	output := filepath.Join(dir, "program")
	if err := os.Mkdir(filepath.Join(dir, "host_listing.asm"), 0755); err != nil {
		t.Fatal(err)
	}
	_, err = backend.BuildProgram(prog, backend.BuildOptions{OutputPath: output, TraceDir: dir, Trace: true})
	if err == nil || !strings.Contains(err.Error(), "host_listing.asm") {
		t.Fatalf("failed listing must be reported: %v", err)
	}
	for _, path := range []string{output, output + ".exe"} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected output after failed trace: %s (%v)", path, err)
		}
	}
}
