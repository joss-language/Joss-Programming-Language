package ir_test

import (
	"testing"

	"github.com/jossecurity/joss/pkg/ir"
)

func TestStructLowersThroughCanonicalNativeObjectLayout(t *testing.T) {
	prepared := preparedForPipeline(t, `
struct Producto { string nombre, decimal precio, int stock }
Producto $producto = new Producto("cafe", 19.5m, 4)
$producto->stock = 5
print($producto->nombre)
print($producto->stock)
`)
	if prepared.HasErrors() {
		t.Fatalf("analysis errors: %v", prepared.Diagnostics)
	}
	program, err := ir.LowerAndVerify(prepared, "struct_layout", nil)
	if err != nil {
		t.Fatalf("LowerAndVerify() error = %v", err)
	}
	layout := program.ClassLayouts["Producto"]
	if layout == nil {
		t.Fatal("missing native struct layout")
	}
	for _, field := range []string{"nombre", "precio", "stock"} {
		if _, exists := layout.FieldOffsets[field]; !exists {
			t.Fatalf("missing native offset for %s: %#v", field, layout.FieldOffsets)
		}
	}
	foundLoad, foundStore := false, false
	for _, function := range program.Functions {
		for _, block := range function.Blocks {
			for _, instruction := range block.Instructions {
				switch value := instruction.(type) {
				case *ir.LoadFieldInst:
					foundLoad = foundLoad || value.FieldName == "nombre" || value.FieldName == "stock"
				case *ir.StoreFieldInst:
					foundStore = foundStore || value.FieldName == "stock"
				}
			}
		}
	}
	if !foundLoad || !foundStore {
		t.Fatalf("struct field operations missing from IR:\n%s", program.Dump())
	}
}

func TestClosureEnvironmentUsesVerifiedFields(t *testing.T) {
	prepared := preparedForPipeline(t, `
public func counter(int $start, int $delta): mixed {
    return func(): int {
        $start = $start + $delta
        return $start
    }
}
mixed $next = counter(4,2)
echo $next()
echo $next()
`)
	if prepared.HasErrors() {
		t.Fatal(prepared.Diagnostics)
	}
	prog, err := ir.LowerAndVerify(prepared, "counter", nil)
	if err != nil {
		t.Fatal(err)
	}
	env := prog.ClassLayouts["@env.__closure_0"]
	if env == nil || !env.IsStruct || env.FieldOffsets["$delta"] != 8 || env.FieldOffsets["$start"] != 16 {
		t.Fatalf("unexpected capture layout %#v", env)
	}
	var loads, writes int
	for _, block := range prog.Functions["__closure_0"].Blocks {
		for _, inst := range block.Instructions {
			switch v := inst.(type) {
			case *ir.LoadFieldInst:
				if _, ok := prog.FieldOffset(v.Obj, v.FieldName, true); !ok {
					t.Fatal(v)
				}
				loads++
			case *ir.StoreFieldInst:
				if v.FieldName != "$start" {
					t.Fatal(v)
				}
				writes++
			case *ir.MapGetInst, *ir.MapSetInst, *ir.BoxValueInst, *ir.UnboxValueInst:
				t.Fatalf("unexpected dynamic capture operation %v", v)
			}
		}
	}
	if loads != 2 || writes != 1 {
		t.Fatal(prog.Dump())
	}
}

func TestClassHeaderAndInheritedOffsets(t *testing.T) {
	prepared := preparedForPipeline(t, `public class Base { public int $first = 1; }
 public class Child extends Base { public int $second = 2; }
 Child $child = new Child();
 echo $child->first;`)
	if prepared.HasErrors() {
		t.Fatal(prepared.Diagnostics)
	}
	prog, err := ir.LowerAndVerify(prepared, "class_header", nil)
	if err != nil {
		t.Fatal(err)
	}
	child := prog.ClassLayouts["Child"]
	if child == nil || child.FieldOffsets["first"] != 16 || child.FieldOffsets["second"] != 24 || child.AllocSize < 32 {
		t.Fatalf("layout: %+v", child)
	}
	child.FieldOffsets["first"] = 8
	if ir.NewVerifier().Verify(prog) == nil {
		t.Fatal("accepted overlapping dynamic head")
	}
}

func TestMatchStatementFallthroughWithoutDefaultInitializesSlot(t *testing.T) {
	prepared := preparedForPipeline(t, `
public func resolveMime(string $ext): string {
    match ($ext) {
        "html" => {
            return "text/html"
        }
        "css" => {
            return "text/css"
        }
    }
    return "application/octet-stream"
}
print(resolveMime("bin"))
print(resolveMime("html"))
`)
	if prepared.HasErrors() {
		t.Fatalf("analysis errors: %v", prepared.Diagnostics)
	}
	prog, err := ir.LowerAndVerify(prepared, "match_fallthrough", nil)
	if err != nil {
		t.Fatalf("LowerAndVerify() failed on match fallthrough without default: %v", err)
	}
	if err := ir.NewVerifier().Verify(prog); err != nil {
		t.Fatalf("post-optimization verification failed: %v", err)
	}
}
