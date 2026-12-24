package native

import (
	"os"
	"runtime"
	"unsafe"

	"github.com/jossecurity/joss/pkg/jit"
)

func callNativeEntry(entry uintptr, inheritProcessEnv bool) (uintptr, error) {
	originalMask, restoreMask, err := maskJITChildSignal()
	if err != nil {
		return 0, err
	}
	defer restoreMask()
	if !inheritProcessEnv {
		return jit.CallFunc0(entry)
	}
	var pins runtime.Pinner
	defer pins.Unpin()
	entries := os.Environ()
	storage := make([][]byte, len(entries))
	envp := make([]uintptr, len(entries)+2)
	// The Linux child restores the caller's signal mask before execve.
	envp[0] = originalMask
	for i, entry := range entries {
		storage[i] = append([]byte(entry), 0)
		pins.Pin(&storage[i][0])
		envp[i+1] = uintptr(unsafe.Pointer(&storage[i][0]))
	}
	pins.Pin(&envp[0])
	result, err := jit.CallFunc1(entry, uintptr(unsafe.Pointer(&envp[1])))
	runtime.KeepAlive(storage)
	runtime.KeepAlive(envp)
	return result, err
}
