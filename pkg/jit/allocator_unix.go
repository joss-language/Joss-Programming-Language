//go:build !windows && !darwin

package jit

import (
	"encoding/binary"
	"fmt"
	"syscall"
	"unsafe"
)

type platformMapping struct {
	addr uintptr
	data []byte
}

func allocateMapping(size int) (platformMapping, error) {
	data, err := syscall.Mmap(-1, 0, size, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		return platformMapping{}, fmt.Errorf("mmap writable JIT image failed: %w", err)
	}
	return platformMapping{addr: uintptr(unsafe.Pointer(&data[0])), data: data}, nil
}

func (m platformMapping) write(data []byte) error {
	copy(m.data, data)
	return nil
}

func (m platformMapping) writeUint64(offset int, value uint64) error {
	binary.LittleEndian.PutUint64(m.data[offset:offset+8], value)
	return nil
}

func (m platformMapping) readUint64(offset int) (uint64, error) {
	return binary.LittleEndian.Uint64(m.data[offset : offset+8]), nil
}

func (m platformMapping) publish(codeSize, textEnd, dataOffset int) error {
	if dataOffset > textEnd {
		if err := syscall.Mprotect(m.data[textEnd:dataOffset], syscall.PROT_READ); err != nil {
			return fmt.Errorf("mprotect JIT constants failed: %w", err)
		}
	}
	// Text is private, freshly allocated, and never reopened for writing.
	// Linux arm64 synchronizes the instruction cache on the first executable
	// mapping of these pages (arch/arm64/mm/flush.c, __sync_icache_dcache).
	// This one-way transition must succeed before any entry is published.
	if err := syscall.Mprotect(m.data[:textEnd], syscall.PROT_READ|syscall.PROT_EXEC); err != nil {
		return fmt.Errorf("mprotect JIT text RX failed: %w", err)
	}
	return nil
}

func (m platformMapping) free() error {
	return syscall.Munmap(m.data)
}
