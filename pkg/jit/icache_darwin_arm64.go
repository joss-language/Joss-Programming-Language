//go:build darwin && arm64

package jit

import (
	"sync"

	"github.com/ebitengine/purego"
)

var (
	sysIcacheOnce sync.Once
	sysIcacheAddr uintptr
)

func flushInstructionCache(addr uintptr, size uintptr) {
	if size == 0 {
		return
	}
	sysIcacheOnce.Do(func() {
		if h, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
			if sym, err := purego.Dlsym(h, "sys_icache_invalidate"); err == nil {
				sysIcacheAddr = sym
			}
		}
	})
	if sysIcacheAddr != 0 {
		purego.SyscallN(sysIcacheAddr, addr, size)
	}
}
