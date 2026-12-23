package native

import (
	"strings"

	"golang.org/x/sys/windows"
)

// DLL names are case-insensitive. Pass the original path to the loader and
// preserve symbol spelling for GetProcAddress.
func jitLibraryKey(name string) string { return strings.ToLower(name) }

func openJITLibrary(name string) (uintptr, error) {
	h, err := windows.LoadLibrary(name)
	return uintptr(h), err
}

func lookupJITSymbol(handle uintptr, symbol string) (uintptr, error) {
	return windows.GetProcAddress(windows.Handle(handle), symbol)
}

func closeJITLibrary(handle uintptr) error {
	return windows.FreeLibrary(windows.Handle(handle))
}
