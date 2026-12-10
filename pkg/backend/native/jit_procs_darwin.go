package native

import (
	"fmt"
	"sync"

	"github.com/ebitengine/purego"
)

const darwinSystemLibrary = "/usr/lib/libSystem.B.dylib"

var openDarwinSystemLibrary = sync.OnceValues(func() (uintptr, error) {
	return purego.Dlopen(darwinSystemLibrary, purego.RTLD_NOW|purego.RTLD_LOCAL)
})

func resolveDynamicImportAddress(library, symbol string) (uintptr, error) {
	// The macOS host already depends on libSystem. Application libraries use
	// the linked execution path, which lets dyld resolve their install names.
	if normalizeMachODylib(library) == darwinSystemLibrary {
		if handle, err := openDarwinSystemLibrary(); err == nil {
			if address, err := purego.Dlsym(handle, symbol); err == nil && address != 0 {
				return address, nil
			}
		}
	}
	return 0, fmt.Errorf("JOSS-NATIVE-001: dynamic import %s from %s requires a linked native executable", symbol, library)
}
