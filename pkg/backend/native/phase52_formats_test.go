package native_test

import (
	"bytes"
	"debug/pe"
	"runtime"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestPhase52WindowsSQLiteSystemImport(t *testing.T) {
	p := ir.NewProgram("sqlite_import")
	main := ir.NewFunction("main", ir.TypeI64)
	p.AddFunction(main)
	version := &ir.TempValue{ID: 1, ValueType: ir.TypeI64}
	main.EntryBlock.AddInstruction(&ir.ExternCallInst{Dest: version, Symbol: "sqlite3_libversion_number", LibraryPath: "sqlite3", CallingConv: "C", RetType: ir.TypeI64})
	main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: version})
	for _, arch := range []string{"amd64", "arm64"} {
		target := backend.Target{OS: "windows", Arch: arch}
		data, _, err := backend.NewJossNativeBackend(target, false).Compile(p)
		if err != nil {
			t.Fatal(err)
		}
		file, err := pe.NewFile(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		names, err := file.ImportedSymbols()
		file.Close()
		found := false
		for _, name := range names {
			if name == "sqlite3_libversion_number:winsqlite3.dll" {
				found = true
			}
		}
		if err != nil || !found {
			t.Fatalf("%s imports %v, %v", arch, names, err)
		}
	}
}

// Compile the layout code from source and check its results in a standalone executable.
func TestPhase52FormatsSource(t *testing.T) {
	const src = `
foreach (["linux", "android", "darwin", "windows"] as $os) {
    NativeABIDescriptor $abi = selectNativeABI($os, "arm64")
    NativeSectionLayout $jit = NativeLayoutCalculator::computeForJIT($abi, 4097, 0, 4096)
    print($jit->rodataRVA)
    print($jit->dataRVA)
}
NativeABIDescriptor $linux = selectNativeABI("linux", "amd64")
NativeSectionLayout $base = NativeLayoutCalculator::computeForAOT($linux, 16, 4000, 4096)
array<NativeImportEntry> $imports = [new NativeImportEntry("c", "getpid", 0), new NativeImportEntry("libc", "getpid", 0)]
NativeELFLayoutResult $elf = NativeELFGenerator::prepareDynamic($base, 4000, 4096, $imports, "linux", "amd64")
print($base->dataRVA)
print($elf->layout->dataRVA)
print($elf->slots ["c::getpid"])
print($elf->slots ["libc::getpid"])
array<NativeImportEntry> $win = [new NativeImportEntry("Kernel32.DLL", "ExitProcess", 0), new NativeImportEntry("USER32.DLL", "MessageBoxA", 0)]
NativePELayoutResult $pe = NativePEGenerator::prepareLayout(16, [], $win, 4096)
print($pe->iatRVAs ["Kernel32.DLL::ExitProcess"])
print($pe->iatRVAs ["USER32.DLL::MessageBoxA"])
print($pe->layout->rodataRVA % 8)
`
	p := parser.NewParser(parser.NewLexer(src))
	units := []analyzer.SourceUnit{{Path: "formats_probe.joss", Program: p.ParseProgram()}}
	if len(p.Errors()) != 0 {
		t.Fatal(p.Errors())
	}
	prep := core.AnalyzeSourceUnitsForTarget(units, runtime.GOOS, runtime.GOARCH).Prepared
	if prep.HasErrors() {
		t.Fatal(prep.Diagnostics)
	}
	graph := analyzer.BuildReachabilityGraph(prep, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
	prog, err := ir.LowerAndVerify(prep, "formats_probe", graph)
	if err != nil {
		t.Fatal(err)
	}
	code, got := runAOTAndCapture(t, "formats", backend.NewJossNativeBackend(backend.HostTarget(), false), prog)
	if code != 0 {
		t.Fatalf("layout probe exit = %d, output = %q", code, got)
	}
	if want := "65536\n131072\n65536\n131072\n16384\n32768\n8192\n12288\n8192\n12288\n16384\n16384\n8224\n8256\n0\n"; got != want {
		t.Fatalf("layout probe = %q, want %q", got, want)
	}
}
