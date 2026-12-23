//go:build !windows

package native

import (
	"runtime"

	"github.com/ebitengine/purego"
)

func jitLibraryKey(name string) string {
	if runtime.GOOS == "darwin" {
		return normalizeMachODylib(name)
	}
	if name == "c" || name == "libc" {
		if runtime.GOOS == "android" {
			return "libc.so"
		}
		return "libc.so.6"
	}
	return name
}

func openJITLibrary(name string) (uintptr, error) {
	return purego.Dlopen(jitLibraryKey(name), purego.RTLD_NOW|purego.RTLD_LOCAL)
}

func lookupJITSymbol(handle uintptr, symbol string) (uintptr, error) {
	return purego.Dlsym(handle, symbol)
}

func closeJITLibrary(handle uintptr) error {
	return purego.Dlclose(handle)
}
