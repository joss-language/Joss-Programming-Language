package native_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/parser"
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
	nativeOut, exitCode, err := compileAndRunNative(t, structParitySource, "struct_value_mutation")
	if err != nil {
		t.Fatalf("native failed: %v", err)
	}
	if exitCode != 0 || nativeOut != interpreterOut || nativeOut != "cafe\n19.5\n4\n5" {
		t.Fatalf("struct parity mismatch: interpreter=%q native=%q exit=%d", interpreterOut, nativeOut, exitCode)
	}
}

func TestDifferentialStructPaddingAndAlias(t *testing.T) {
	const source = `
struct Pair { int x, int y }
Pair $original = new Pair(6, 9)
Pair $alias = $original
$alias->y = 12
echo $original->x
echo $original->y
echo sizeof(Pair)
echo alignof(Pair)
`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "struct_padding")
	if !ok || err != nil || code != 0 || observed != out || out != "6\n12\n32\n8" {
		t.Fatalf("core=%q stderr=%q native=%q exit=%d err=%v", observed, stderr, out, code, err)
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
	units := []analyzer.SourceUnit{{Path: "struct_arch.joss", Program: program}}
	for _, target := range []backend.Target{{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}} {
		t.Run(target.Arch, func(t *testing.T) {
			irProgram := lowerDifferentialTarget(t, units, target)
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
