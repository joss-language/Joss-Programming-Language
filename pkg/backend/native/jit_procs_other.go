//go:build !windows

package native

func getPlatformIATPointers() [iatSlotCount]uintptr {
	// For non-Windows platforms, system calls are emitted directly in machine code.
	return [iatSlotCount]uintptr{}
}

func resolveDynamicImportAddress(dll, symbol string) (uintptr, error) {
	return 0, nil
}
