package native_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

const structParitySource = `
struct Producto {
    string nombre,
    decimal precio,
    int stock
}

Producto $producto = new Producto("cafe", 19.5m, 4)
echo $producto->nombre
echo $producto->precio
echo $producto->stock
$producto->stock = 5
echo $producto->stock
`

func TestDifferentialStructValueAndMutation(t *testing.T) {
	interpreterOut, success, interpreterErr := runInterpreter(t, structParitySource)
	if !success {
		t.Fatalf("interpreter failed: %s", interpreterErr)
	}
	units := structStdlibUnits()
	nativeOut, exitCode, err := compileAndRunNativeWithUnits(t, structParitySource, "struct_value_mutation", units)
	if err != nil {
		t.Fatalf("native failed: %v", err)
	}
	if exitCode != 0 || nativeOut != interpreterOut || nativeOut != "cafe\n19.5\n4\n5" {
		t.Fatalf("struct parity mismatch: interpreter=%q native=%q exit=%d", interpreterOut, nativeOut, exitCode)
	}
}

func TestDifferentialUnsafeStructPointerLayout(t *testing.T) {
	const source = `
unsafe {
    struct Nodo { int valor, Nodo* anterior, Nodo* siguiente }
}
unsafe {
    Nodo $nodo = new Nodo(7, null, null)
    echo $nodo->valor
}
`
	interpreterOut, success, interpreterErr := runInterpreter(t, source)
	if !success {
		t.Fatalf("interpreter failed: %s", interpreterErr)
	}
	nativeOut, exitCode, err := compileAndRunNative(t, source, "unsafe_struct_pointer_layout")
	if err != nil {
		t.Fatalf("native failed: %v", err)
	}
	if exitCode != 0 || nativeOut != interpreterOut || nativeOut != "7" {
		t.Fatalf("unsafe struct parity mismatch: interpreter=%q native=%q exit=%d", interpreterOut, nativeOut, exitCode)
	}
}

func TestStructEmitsAMD64AndAArch64(t *testing.T) {
	p := parser.NewParser(parser.NewLexer(structParitySource))
	program := p.ParseProgram()
	if errs := p.Errors(); len(errs) != 0 {
		t.Fatalf("parser errors: %v", errs)
	}
	units := append([]analyzer.SourceUnit{{Path: "struct_arch.joss", Program: program}}, structStdlibUnits()...)
	prepared := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		t.Fatalf("analysis errors: %v", prepared.Diagnostics)
	}
	irProgram, err := ir.LowerAndVerify(prepared, "struct_arch", nil)
	if err != nil {
		t.Fatalf("lowering failed: %v", err)
	}
	for _, target := range []backend.Target{{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}} {
		t.Run(target.Arch, func(t *testing.T) {
			binary, _, err := backend.SelectCodeEmitter(target, false).Compile(irProgram)
			if err != nil {
				t.Fatalf("%s emission failed: %v", target.Arch, err)
			}
			if len(binary) < 512 {
				t.Fatalf("%s output too small: %d", target.Arch, len(binary))
			}
		})
	}
}

func structStdlibUnits() []analyzer.SourceUnit {
	result := []analyzer.SourceUnit{}
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/math/decimal.joss>" || unit.Path == "<std/strings/strings.joss>" || unit.Path == "<std/strings/web_builtins.joss>" {
			result = append(result, unit)
		}
	}
	return result
}
