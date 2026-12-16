package jit

import (
	"errors"
	"math"
	"os"
	"runtime"
	"testing"
	"time"
)

func newTestImage(t *testing.T, size int) *ExecutableBlock {
	t.Helper()
	b, err := AllocateJITImage(size)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := b.Free(); err != nil {
			t.Error(err)
		}
	})
	return b
}

func TestImageLifecycle(t *testing.T) {
	page := os.Getpagesize()
	for _, size := range []int{-1, 0, math.MaxInt} {
		if b, err := AllocateJITImage(size); err == nil || b != nil {
			t.Fatalf("accepted image size %d", size)
		}
	}
	if b, err := AllocateExecutable(nil); err == nil || b != nil {
		t.Fatal("empty code published")
	}
	never := func(uintptr) (uintptr, error) { t.Fatal("unpublished code reached"); return 0, nil }
	for _, b := range []*ExecutableBlock{nil, {}} {
		if b.Write(nil) == nil || b.FinalizeCode(4) == nil || b.Free() != nil {
			t.Fatal("invalid zero handle state")
		}
		if _, err := b.WithEntry(never); err == nil {
			t.Fatal("invalid handle executed")
		}
	}
	b := newTestImage(t, 3*page)
	if _, err := b.WithEntry(never); err == nil {
		t.Fatal("unpublished image executed")
	}
	if b.Write(make([]byte, 3*page+1)) == nil {
		t.Fatal("oversize write accepted")
	}
	if b.FinalizeCode(4) == nil {
		t.Fatal("uninitialized code published")
	}
	if err := b.Write(make([]byte, page+4)); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{-1, 0, page + 5, math.MaxInt} {
		if b.FinalizeCode(size) == nil {
			t.Fatalf("published %d code bytes", size)
		}
	}
	for _, offset := range []int{-page, 0, page, 2*page - 1, 2*page + 1, 4 * page} {
		if b.FinalizeImage(page+4, offset) == nil {
			t.Fatalf("invalid data offset %d accepted", offset)
		}
	}
	if err := b.Write(make([]byte, 3*page)); err != nil {
		t.Fatal(err)
	}
	if err := b.FinalizeImage(4, 2*page); err != nil {
		t.Fatal(err)
	}
	if err := b.WriteDataUint64(0, 1); err == nil {
		t.Fatal("accepted write into .text region")
	}
	if err := b.WriteDataUint64(page, 1); err == nil {
		t.Fatal("accepted write into .rodata region")
	}
	if err := b.WriteDataUint64(2*page+3, 1); err == nil {
		t.Fatal("accepted unaligned write into .data region")
	}
	if err := b.WriteDataUint64(2*page+8, 0x1122334455667788); err != nil {
		t.Fatalf("valid .data write rejected: %v", err)
	}
	if got, err := b.ReadDataUint64(2*page + 8); err != nil || got != 0x1122334455667788 {
		t.Fatalf("data roundtrip got %x, %v", got, err)
	}
	if b.Write([]byte{1}) == nil || b.FinalizeCode(4) == nil {
		t.Fatal("sealed image was modified")
	}
	if _, err := b.WithEntry(nil); err == nil {
		t.Fatal("nil callback accepted")
	}
	if err := b.Free(); err != nil {
		t.Fatal(err)
	}
	if b.Addr != 0 || b.Size != 0 || b.Write(nil) == nil || b.FinalizeCode(4) == nil {
		t.Fatal("released image still usable")
	}
	if _, err := b.WithEntry(never); err == nil {
		t.Fatal("released image executed")
	}
}

func TestFreeWaitsForActiveEntryAndInvalidatesCopies(t *testing.T) {
	b, err := AllocateExecutable(make([]byte, 4))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Free()
	alias := *b
	if b.Size != 4 || b.Addr == 0 {
		t.Fatal("text-only metadata changed")
	}
	done := make(chan error, 1)
	wantErr := errors.New("entry failure")
	got, err := alias.WithEntry(func(entry uintptr) (uintptr, error) {
		if entry != b.Addr {
			t.Fatal("wrong entry")
		}
		go func() { done <- b.Free() }()
		// A queued writer blocks new readers. Wait until Free has reached
		// that point without depending on an arbitrary sleep.
		timeout := time.After(5 * time.Second)
		for b.image.mu.TryRLock() {
			b.image.mu.RUnlock()
			select {
			case <-done:
				t.Fatal("Free returned before execution completed")
			case <-timeout:
				t.Fatal("Free never queued")
			default:
				runtime.Gosched()
			}
		}
		return 42, wantErr
	})
	if got != 42 || err != wantErr {
		t.Fatalf("entry returned %d, %v", got, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := alias.WithEntry(func(uintptr) (uintptr, error) { t.Fatal("stale alias executed"); return 0, nil }); err == nil {
		t.Fatal("released alias accepted")
	}
	if err := alias.Free(); err != nil {
		t.Fatal(err)
	}
}

func TestFreeClearsOnlyMatchingHostBridgeAddress(t *testing.T) {
	page := os.Getpagesize()
	first := newTestImage(t, 2*page)
	second := newTestImage(t, 2*page)
	slot := second.Addr + uintptr(page)
	SetLastFileSizeAddress(slot)
	defer SetLastFileSizeAddress(0)
	if err := first.Free(); err != nil {
		t.Fatal(err)
	}
	if lastFileSizeAddr != slot {
		t.Fatal("Free cleared another image's callback slot")
	}
	if err := second.Free(); err != nil {
		t.Fatal(err)
	}
	if lastFileSizeAddr != 0 {
		t.Fatal("host bridge retained an unmapped pointer")
	}
}
