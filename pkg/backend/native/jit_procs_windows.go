//go:build windows

package native

import (
	"fmt"
	"syscall"
)

func resolveDynamicImportAddress(dll, symbol string) (uintptr, error) {
	h, err := syscall.LoadLibrary(dll)
	if err != nil {
		return 0, fmt.Errorf("failed to load DLL %q: %w", dll, err)
	}
	addr, err := syscall.GetProcAddress(h, symbol)
	if err != nil {
		return 0, fmt.Errorf("symbol %q not found in %q: %w", symbol, dll, err)
	}
	return addr, nil
}
