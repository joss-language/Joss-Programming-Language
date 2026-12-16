package native

import "testing"

func TestNativeImageSymbolOwnership(t *testing.T) {
	a, b := newNativeImage(), newNativeImage()
	for _, s := range []string{"", "\n", "null", "true", "false", "Panic: "} {
		if a.internString(s) != b.internString(s) {
			t.Fatalf("different common constant %q", s)
		}
	}
	start := a.rodata.Len()
	if a.internString("ñ") != uint32(start) || a.internString("ñ") != uint32(start) || a.rodata.Len() != start+3 {
		t.Fatal("bad string interning")
	}
	a.text.WriteString("abcd")
	a.defineLabel("entry")
	if off, ok := a.labels["entry"]; !ok || off != 4 {
		t.Fatal("bad label")
	}
	key := a.registerDynamicImport("m", "f")
	if a.registerDynamicImport("m", "f") != key || len(a.dynamicImports) != 1 {
		t.Fatal("duplicate import")
	}
	if len(b.dynamicImports) != 0 || b.rodata.Len() != start || len(b.labels) != 0 || b.asmListing.Len() != 0 {
		t.Fatal("image shares mutable state")
	}
}
