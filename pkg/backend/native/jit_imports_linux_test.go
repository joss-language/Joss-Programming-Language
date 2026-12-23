//go:build !android

package native

import (
	"testing"

	"github.com/ebitengine/purego"
)

func TestJITImportsLifetime(t *testing.T) {
	const rtldNoLoad = 0x4 // Linux dlfcn.h
	for _, candidate := range [][2]string{{"libm.so.6", "cos"}, {"libresolv.so.2", "ns_get16"}} {
		loaded := func() bool {
			h, err := purego.Dlopen(candidate[0], rtldNoLoad|purego.RTLD_NOW)
			if err != nil {
				return false
			}
			if err := purego.Dlclose(h); err != nil {
				t.Fatal(err)
			}
			return true
		}
		if !loaded() {
			testJITImportLifetime(t, candidate[0], candidate[1], loaded)
			return
		}
	}
	t.Fatal("all test libraries already loaded")
}
