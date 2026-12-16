package jit

import (
	"os"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsJITPagePermissions(t *testing.T) {
	page := os.Getpagesize()
	check := func(addr uintptr, want uint32) {
		t.Helper()
		var info windows.MemoryBasicInformation
		if err := windows.VirtualQuery(addr, &info, unsafe.Sizeof(info)); err != nil {
			t.Fatal(err)
		}
		if info.AllocationProtect != windows.PAGE_READWRITE || info.Protect != want {
			t.Fatalf("page %#x initially %#x, now %#x, want initial RW and final %#x", addr, info.AllocationProtect, info.Protect, want)
		}
	}
	b := newTestImage(t, 3*page)
	check(b.Addr, windows.PAGE_READWRITE)
	if err := b.Write(make([]byte, 3*page)); err != nil {
		t.Fatal(err)
	}
	if err := b.FinalizeImage(4, 2*page); err != nil {
		t.Fatal(err)
	}
	check(b.Addr, windows.PAGE_EXECUTE_READ)
	check(b.Addr+uintptr(page), windows.PAGE_READONLY)
	check(b.Addr+2*uintptr(page), windows.PAGE_READWRITE)
	code, err := AllocateExecutable(make([]byte, 4))
	if err != nil {
		t.Fatal(err)
	}
	defer code.Free()
	check(code.Addr, windows.PAGE_EXECUTE_READ)
}
