//go:build !windows && (amd64 || arm64)

package jit

import (
	"fmt"

	"github.com/ebitengine/purego"
)

// CallFunc0 executes a native machine code function taking 0 arguments on Unix (AMD64/ARM64).
func CallFunc0(entry uintptr) (uintptr, error) {
	if entry == 0 {
		return 0, fmt.Errorf("cannot call null function pointer")
	}
	r1, _, _ := purego.SyscallN(entry)
	return r1, nil
}

// CallFunc1 executes a native machine code function taking 1 argument on Unix (AMD64/ARM64).
func CallFunc1(entry uintptr, a1 uintptr) (uintptr, error) {
	if entry == 0 {
		return 0, fmt.Errorf("cannot call null function pointer")
	}
	r1, _, _ := purego.SyscallN(entry, a1)
	return r1, nil
}

// CallFunc2 executes a native machine code function taking 2 arguments on Unix (AMD64/ARM64).
func CallFunc2(entry uintptr, a1, a2 uintptr) (uintptr, error) {
	if entry == 0 {
		return 0, fmt.Errorf("cannot call null function pointer")
	}
	r1, _, _ := purego.SyscallN(entry, a1, a2)
	return r1, nil
}
