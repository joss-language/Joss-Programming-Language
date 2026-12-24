package jit

import (
	"fmt"
	"sync"

	"github.com/ebitengine/purego"
)

// The symbol remains live for the process lifetime. A failure prevents
// publication and FinalizeImage releases the partially protected mapping.
var darwinInvalidate = sync.OnceValues(func() (uintptr, error) {
	handle, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return 0, fmt.Errorf("open libSystem for JIT instruction cache: %w", err)
	}
	symbol, err := purego.Dlsym(handle, "sys_icache_invalidate")
	if err != nil || symbol == 0 {
		_ = purego.Dlclose(handle)
		return 0, fmt.Errorf("missing sys_icache_invalidate for JIT publication: %v", err)
	}
	return symbol, nil
})

func invalidateDarwinText(addr, size uintptr) error {
	symbol, err := darwinInvalidate()
	if err != nil {
		return err
	}
	purego.SyscallN(symbol, addr, size)
	return nil
}
