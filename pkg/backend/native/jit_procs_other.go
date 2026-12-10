//go:build !windows

package native

import "fmt"

func getPlatformIATPointers() [iatSlotCount]uintptr {
	// For non-Windows platforms, system calls are emitted directly in machine code.
	return [iatSlotCount]uintptr{}
}

func resolveDynamicImportAddress(dll, symbol string) (uintptr, error) {
	return 0, fmt.Errorf("JOSS-NATIVE-001: dynamic import %s from %s requires a linked native executable", symbol, dll)
}
