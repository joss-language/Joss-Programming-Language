package jit_test

import (
	"encoding/binary"
	"os"
	"runtime"
	"testing"

	"github.com/jossecurity/joss/pkg/jit"
)

func TestJITImageKeepsWritableDataAfterFinalizingText(t *testing.T) {
	imageSize := os.Getpagesize() * 2
	image, err := jit.AllocateJITImage(imageSize)
	if err != nil {
		t.Fatalf("AllocateJITImage() error = %v", err)
	}
	defer image.Free()
	if err := image.Write(make([]byte, imageSize)); err != nil {
		t.Fatalf("Write() before finalization error = %v", err)
	}
	if err := image.FinalizeCode(16); err != nil {
		t.Fatalf("FinalizeCode() error = %v", err)
	}
	if err := image.Write(make([]byte, 1)); err == nil {
		t.Fatal("Write() after code finalization must fail")
	}
}

func TestJITHostBridgeSupportMatchesCallbackABI(t *testing.T) {
	want := runtime.GOOS == "windows" && runtime.GOARCH == "amd64"
	if got := jit.SupportsInProcessHostBridge(); got != want {
		t.Fatalf("SupportsInProcessHostBridge() = %v, want %v for %s/%s", got, want, runtime.GOOS, runtime.GOARCH)
	}
}

func TestJIT_AllocateAndExecuteBasic(t *testing.T) {
	var code []byte
	switch runtime.GOARCH {
	case "amd64":
		code = []byte{0xb8, 42, 0, 0, 0, 0xc3}
	case "arm64":
		code = []byte{0x40, 0x05, 0x80, 0xd2, 0xc0, 0x03, 0x5f, 0xd6}
	default:
		t.Skipf("no JIT fixture for %s", runtime.GOARCH)
	}

	block, err := jit.AllocateExecutable(code)
	if err != nil {
		t.Fatalf("AllocateExecutable failed: %v", err)
	}
	defer func() {
		if err := block.Free(); err != nil {
			t.Errorf("Free failed: %v", err)
		}
	}()

	ret, err := block.WithEntry(jit.CallFunc0)
	if err != nil {
		t.Fatalf("CallFunc0 failed: %v", err)
	}

	if ret != 42 {
		t.Fatalf("expected return 42, got %d", ret)
	}
}

func TestJIT_ArithmeticAdd(t *testing.T) {
	var code []byte
	switch {
	case runtime.GOARCH == "arm64":
		code = []byte{0, 0, 1, 0x8b, 0xc0, 0x03, 0x5f, 0xd6}
	case runtime.GOARCH != "amd64":
		t.Skipf("no JIT fixture for %s", runtime.GOARCH)
	case runtime.GOOS == "windows":
		// Windows x64 ABI: arg1 in RCX, arg2 in RDX, return in RAX
		// lea rax, [rcx + rdx]  -> 48 8D 04 11
		// ret                   -> C3
		code = []byte{
			0x48, 0x8D, 0x04, 0x11, // lea rax, [rcx + rdx]
			0xC3, // ret
		}
	default:
		// System V AMD64 ABI: arg1 in RDI, arg2 in RSI, return in RAX
		// lea rax, [rdi + rsi]  -> 48 8D 04 37
		// ret                   -> C3
		code = []byte{
			0x48, 0x8D, 0x04, 0x37, // lea rax, [rdi + rsi]
			0xC3, // ret
		}
	}

	block, err := jit.AllocateExecutable(code)
	if err != nil {
		t.Fatalf("AllocateExecutable failed: %v", err)
	}
	defer block.Free()

	ret, err := block.WithEntry(func(entry uintptr) (uintptr, error) {
		return jit.CallFunc2(entry, 15, 27)
	})
	if err != nil {
		t.Fatalf("CallFunc2 failed: %v", err)
	}
	if ret != 42 {
		t.Fatalf("expected return 42 (15 + 27), got %d", ret)
	}
}

// Both independent ABI fixtures follow a relocated pointer at text+32 to
// a constant slot, then increment and return the global it points to.
// Two calls must observe the same live data after the staging bytes change.
func TestJITRelocatedSections(t *testing.T) {
	var fixture []byte
	switch runtime.GOARCH {
	case "amd64":
		fixture = []byte{
			0x48, 0x8b, 0x05, 25, 0, 0, 0, // load the literal at +32
			0x48, 0x8b, 0x00, // read the constant slot
			0x48, 0xff, 0x00, // increment the global
			0x48, 0x8b, 0x00, 0xc3,
		}
	case "arm64":
		fixture = []byte{
			0x00, 0x01, 0x00, 0x58, // load the literal at +32
			0x00, 0x00, 0x40, 0xf9, // read the constant slot
			0x01, 0x00, 0x40, 0xf9,
			0x21, 0x04, 0x00, 0x91,
			0x01, 0x00, 0x00, 0xf9,
			0x00, 0x00, 0x40, 0xf9, // read back the updated global
			0xc0, 0x03, 0x5f, 0xd6,
		}
	default:
		t.Skipf("no JIT fixture for %s", runtime.GOARCH)
	}
	page := os.Getpagesize()
	raw := make([]byte, 3*page)
	block, err := jit.AllocateJITImage(len(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := block.Free(); err != nil {
			t.Error(err)
		}
	}()
	copy(raw, fixture)
	binary.LittleEndian.PutUint64(raw[32:], uint64(block.Addr)+uint64(page))
	binary.LittleEndian.PutUint64(raw[page:], uint64(block.Addr)+2*uint64(page))
	binary.LittleEndian.PutUint64(raw[2*page:], 41)
	if err := block.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := block.FinalizeImage(40, 2*page); err != nil {
		t.Fatal(err)
	}
	clear(raw)
	for _, want := range []uintptr{42, 43} {
		got, err := block.WithEntry(jit.CallFunc0)
		if err != nil || got != want {
			t.Fatalf("relocated image returned %d, %v, want %d", got, err, want)
		}
	}
}
