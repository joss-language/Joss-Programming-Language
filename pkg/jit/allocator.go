package jit

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
)

// ExecutableBlock owns a JIT mapping. Addr and Size are relocation metadata,
// only valid while the caller owns the block. Execute through WithEntry so
// Free cannot unmap a running entry point.
type ExecutableBlock struct {
	Addr  uintptr
	Size  uintptr
	image *image
}

// Keep the lifetime and the OS mapping together even if a handle is copied.
// In particular, exported relocation metadata never controls an OS operation.
type image struct {
	mu         sync.RWMutex
	mapping    platformMapping
	size       int
	written    int
	dataOffset int
	published  bool
	closed     bool
}

func pageSpan(size int) (int, error) {
	page := os.Getpagesize()
	if size <= 0 || size > math.MaxInt-(page-1) {
		return 0, fmt.Errorf("invalid JIT section size %d", size)
	}
	return (size + page - 1) / page * page, nil
}

// AllocateJITImage reserves non-executable, writable pages. Relocations may
// use the final address before the caller writes and publishes the image.
func AllocateJITImage(size int) (*ExecutableBlock, error) {
	span, err := pageSpan(size)
	if err != nil {
		return nil, err
	}
	mapping, err := allocateMapping(span)
	if err != nil {
		return nil, err
	}
	return &ExecutableBlock{Addr: mapping.addr, Size: uintptr(size), image: &image{mapping: mapping, size: size}}, nil
}

// AllocateExecutable is the text-only form of the same publication path.
func AllocateExecutable(code []byte) (*ExecutableBlock, error) {
	b, err := AllocateJITImage(len(code))
	if err != nil {
		return nil, err
	}
	if err = b.Write(code); err == nil {
		err = b.FinalizeCode(len(code))
	}
	if err != nil {
		return nil, errors.Join(err, b.Free())
	}
	return b, nil
}

// Write initializes an image from offset zero before publication.
func (b *ExecutableBlock) Write(data []byte) error {
	if b == nil || b.image == nil {
		return errors.New("nil JIT image")
	}
	i := b.image
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed || i.published {
		return errors.New("JIT image is not writable")
	}
	if len(data) > i.size {
		return fmt.Errorf("JIT image exceeds allocated size: %d > %d", len(data), i.size)
	}
	if err := i.mapping.write(data); err != nil {
		return errors.Join(err, b.releaseLocked())
	}
	i.written = len(data)
	return nil
}

// FinalizeCode publishes an image without a separate read-only section.
func (b *ExecutableBlock) FinalizeCode(codeSize int) error {
	textEnd, err := pageSpan(codeSize)
	if err != nil {
		return err
	}
	return b.FinalizeImage(codeSize, textEnd)
}

// FinalizeImage seals the text pages RX and any constant pages R. Writable
// globals begin at the page-aligned dataOffset and remain non-executable.
// A text-only allocation may end partway through its final OS page.
func (b *ExecutableBlock) FinalizeImage(codeSize, dataOffset int) error {
	if b == nil || b.image == nil {
		return errors.New("nil JIT image")
	}
	i := b.image
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.closed || i.published {
		return errors.New("JIT image cannot be finalized")
	}
	textEnd, err := pageSpan(codeSize)
	if err != nil {
		return err
	}
	if codeSize > i.written {
		return fmt.Errorf("JIT code size %d exceeds initialized bytes %d", codeSize, i.written)
	}
	textOnly := codeSize == i.size && dataOffset == textEnd
	if dataOffset < textEnd || dataOffset%os.Getpagesize() != 0 || (!textOnly && dataOffset > i.size) {
		return fmt.Errorf("invalid JIT section layout: text %d, data offset %d, image %d", codeSize, dataOffset, i.size)
	}
	if err := i.mapping.publish(codeSize, textEnd, dataOffset); err != nil {
		// The OS may already have sealed a subset of pages. Never permit
		// retries or writes on a partially protected mapping.
		return errors.Join(err, b.releaseLocked())
	}
	i.dataOffset = dataOffset
	i.published = true
	return nil
}

//go:noinline
func reserveJITStack(depth int, acc uint64) uint64 {
	var pad [4096]byte
	pad[depth&4095] = byte(acc)
	pad[(depth*131)&4095] = byte(depth)
	if depth <= 1 {
		return acc + uint64(pad[0])
	}
	return reserveJITStack(depth-1, acc+uint64(pad[(depth*7)&4095]))
}

// WithEntry holds a lease for one synchronous execution. The callback must
// neither retain the address nor call another method on this block.
func (b *ExecutableBlock) WithEntry(call func(uintptr) (uintptr, error)) (uintptr, error) {
	if b == nil || b.image == nil || call == nil {
		return 0, errors.New("invalid JIT entry")
	}
	i := b.image
	i.mu.RLock()
	defer i.mu.RUnlock()
	if !i.published || i.closed {
		return 0, errors.New("JIT image is not executable")
	}
	if reserveJITStack(256, 1) == 0 {
		_ = i.size
	}
	return call(i.mapping.addr)
}

// WriteDataUint64 updates a 64-bit word strictly within the writable .data
// region after publication while holding an active read lease on the image.
func (b *ExecutableBlock) WriteDataUint64(offset int, value uint64) error {
	if b == nil || b.image == nil {
		return errors.New("invalid JIT image")
	}
	i := b.image
	i.mu.RLock()
	defer i.mu.RUnlock()
	if !i.published || i.closed {
		return errors.New("JIT image is not writable")
	}
	if offset < i.dataOffset || offset > i.size-8 || (offset%8) != 0 {
		return fmt.Errorf("JIT data write offset %d outside writable [.data %d..%d)", offset, i.dataOffset, i.size)
	}
	return i.mapping.writeUint64(offset, value)
}

// ReadDataUint64 reads an aligned 64-bit word strictly within the .data region.
func (b *ExecutableBlock) ReadDataUint64(offset int) (uint64, error) {
	if b == nil || b.image == nil {
		return 0, errors.New("invalid JIT image")
	}
	i := b.image
	i.mu.RLock()
	defer i.mu.RUnlock()
	if !i.published || i.closed {
		return 0, errors.New("JIT image is not readable")
	}
	if offset < i.dataOffset || offset > i.size-8 || (offset%8) != 0 {
		return 0, fmt.Errorf("JIT data read offset %d outside [.data %d..%d)", offset, i.dataOffset, i.size)
	}
	return i.mapping.readUint64(offset)
}

// Free waits for active executions and prevents new entries during teardown.
// It is safe to call repeatedly, including after a failed publication.
func (b *ExecutableBlock) Free() error {
	if b == nil || b.image == nil {
		return nil
	}
	b.image.mu.Lock()
	defer b.image.mu.Unlock()
	return b.releaseLocked()
}

func (b *ExecutableBlock) releaseLocked() error {
	i := b.image
	i.closed = true
	if i.mapping.addr != 0 {
		clearLastFileSizeAddress(i.mapping.addr, uintptr(i.size))
		if err := i.mapping.free(); err != nil {
			return err
		}
		i.mapping = platformMapping{}
	}
	b.Addr, b.Size = 0, 0
	return nil
}
