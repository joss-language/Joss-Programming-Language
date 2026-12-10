//go:build !windows && !darwin

package native

import "fmt"

func resolveDynamicImportAddress(library, symbol string) (uintptr, error) {
	return 0, fmt.Errorf("JOSS-NATIVE-001: dynamic import %s from %s requires a linked native executable", symbol, library)
}
