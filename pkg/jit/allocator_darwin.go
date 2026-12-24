//go:build darwin

package jit

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

type platformMapping struct {
	addr uintptr
	data []byte
}

// allocateMapping reserves anonymous read/write pages on Darwin without RWX.
// Note: under macOS Hardened Runtime / Apple Silicon code signing, JIT text
// allocations may require MAP_JIT (0x0800) with per-thread write/execute
// toggling via pthread_jit_write_protect_np rather than shared RWX mappings.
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
	if runtime.GOARCH == "arm64" {
		if err := invalidateDarwinText(m.addr, uintptr(codeSize)); err != nil {
			return err
		}
	}
	if err := syscall.Mprotect(m.data[:textEnd], syscall.PROT_READ|syscall.PROT_EXEC); err != nil {
		return fmt.Errorf("mprotect JIT text RX failed: %w", err)
	}
	return nil
}

func (m platformMapping) free() error {
	return syscall.Munmap(m.data)
}
