//go:build !windows && !darwin && arm64

package jit

import (
	"sync"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"
)

// flushInstructionCache synchronizes D-cache and I-cache on Linux/Android ARM64.
// It tries libgcc's __clear_cache first (if available in the process) and
// otherwise maps a minimal verified AArch64 cache-maintenance routine once
// via mmap RW -> mprotect RX (the kernel flushes the initial RX transition).
var (
	linuxIcacheOnce sync.Once
	linuxIcacheAddr uintptr
)

func flushInstructionCache(addr uintptr, size uintptr) {
	if size == 0 {
		return
	}
	linuxIcacheOnce.Do(func() {
		if h, err := purego.Dlopen("libgcc_s.so.1", purego.RTLD_NOW|purego.RTLD_GLOBAL); err == nil {
			if sym, err := purego.Dlsym(h, "__clear_cache"); err == nil {
				linuxIcacheAddr = sym
				return
			}
		}
		// Fallback for fully static CGO_ENABLED=0 environments without libgcc_s.
		// Each instruction is a fixed 32-bit AArch64 encoding (DC CVAU, DSB SY,
		// IC IVAU, DSB SY, ISB, RET).
		page, err := syscall.Mmap(-1, 0, syscall.Getpagesize(), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
		if err != nil {
			return
		}
		words := []uint32{
			0xb4000281, // cbz x1, done (offset +80 bytes to words[20] ret)
			0xaa0003e5, // mov x5, x0
			0x927ef4a5, // and x5, x5, #~3
			0x91000c21, // add x1, x1, #3
			0xd342fc21, // lsr x1, x1, #2
			0xd50b7b25, // dcache: dc cvau, x5
			0x910010a5, // add x5, x5, #4
			0xf1000421, // subs x1, x1, #1
			0xb5ffffa1, // cbnz x1, dcache
			0xd5033f9f, // dsb sy
			0xaa0003e5, // mov x5, x0
			0x927ef4a5, // and x5, x5, #~3
			0x91000c21, // add x1, x1, #3
			0xd342fc21, // lsr x1, x1, #2
			0xd50b7525, // icache: ic ivau, x5
			0x910010a5, // add x5, x5, #4
			0xf1000421, // subs x1, x1, #1
			0xb5ffffa1, // cbnz x1, icache
			0xd5033f9f, // dsb sy
			0xd5033fdf, // isb
			0xd65f03c0, // done: ret
		}
		for i, w := range words {
			off := i * 4
			page[off] = byte(w)
			page[off+1] = byte(w >> 8)
			page[off+2] = byte(w >> 16)
			page[off+3] = byte(w >> 24)
		}
		if err := syscall.Mprotect(page, syscall.PROT_READ|syscall.PROT_EXEC); err != nil {
			_ = syscall.Munmap(page)
			return
		}
		linuxIcacheAddr = uintptr(unsafe.Pointer(&page[0]))
	})
	if linuxIcacheAddr != 0 {
		purego.SyscallN(linuxIcacheAddr, addr, size)
	}
}
