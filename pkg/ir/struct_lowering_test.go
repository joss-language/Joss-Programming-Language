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
