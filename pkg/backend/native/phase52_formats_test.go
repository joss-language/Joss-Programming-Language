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
	if got, want := runFormatProbe(t, src), "65536\n131072\n65536\n131072\n16384\n32768\n8192\n12288\n8192\n12288\n16384\n16384\n8224\n8256\n0\n"; got != want {
		t.Fatalf("layout probe = %q, want %q", got, want)
	}
}

// Check actual encodings against an equivalent address, without embedding
// any ARM64 instruction bytes. After an external adjustment the original
// frame pointer must still identify the slot.
func TestPhase52Arm64StackAddresses(t *testing.T) {
	const src = `
private func probe(int $frame, int $slot, bool $adjust, bool $reference, bool $scaled): array<int> {
    array<NativeMachineInstruction> $ops = [mInst("mach.prologue", [mOpImm($frame)])]
    ($adjust) ? {
        $ops [] = mInst("mach.extern_stack", [mOpImm(-32)])
    }
    (!$reference) ? {
        $ops [] = mInst("mach.store_slot", [mOpSlot($slot), mOpReg(19)])
        $ops [] = mInst("mach.load_slot", [mOpReg(20), mOpSlot($slot)])
    } : ($scaled) ? {
        $ops [] = mInst("mach.store_mem", [mOpReg(31), mOpImm($frame - $slot), mOpReg(19)])
        $ops [] = mInst("mach.load_mem", [mOpReg(20), mOpReg(31), mOpImm($frame - $slot)])
    } : {
        $ops [] = mInst("mach.addr_slot", [mOpReg(16), mOpSlot($slot)])
        $ops [] = mInst("mach.store_mem", [mOpReg(16), mOpImm(0), mOpReg(19)])
        $ops [] = mInst("mach.addr_slot", [mOpReg(16), mOpSlot($slot)])
        $ops [] = mInst("mach.load_mem", [mOpReg(20), mOpReg(16), mOpImm(0)])
    }
    ($adjust) ? {
        $ops [] = mInst("mach.extern_stack", [mOpImm(32)])
    }
    $ops [] = mInst("mach.epilogue", [])
    NativeDeclarativeEncoder $encoder = new NativeDeclarativeEncoder("arm64")
    $encoder->encodeFunction(new NativeMachineFunction("frame", $frame, $frame >> 3, [new NativeMachineBlock("entry", $ops)]))
    return $encoder->text->bytes
}
private func same(int $frame, int $slot, bool $adjust, bool $scaled): bool {
    array<int> $a = probe($frame, $slot, $adjust, false, $scaled)
    array<int> $b = probe($frame, $slot, $adjust, true, $scaled)
    guard (count($a) > 0 && count($a) == count($b)) : { return false }
    int $i = 0
    while ($i < count($a)) {
        guard ($a[$i] == $b[$i]) : { return false }
        $i++
    }
    return true
}
print(same(96, 96, false, true))
print(same(32768, 8, false, true))
print(same(32784, 16, false, false))
print(same(96, 8, true, false))
print(same(8192, 4096, true, false))
`
	if got, want := runFormatProbe(t, src), "true\ntrue\ntrue\ntrue\ntrue\n"; got != want {
		t.Fatalf("stack probe = %q, want %q", got, want)
	}
}

func runFormatProbe(t *testing.T, src string) string {
	t.Helper()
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
	return got
}
