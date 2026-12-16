package jit

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestLinuxJITPagePermissions(t *testing.T) {
	page := os.Getpagesize()
	b := newTestImage(t, 3*page)
	check := func(addr uintptr, want string) {
		t.Helper()
		maps, err := os.ReadFile("/proc/self/maps")
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(maps), "\n") {
			var lo, hi uintptr
			var perms string
			if _, err := fmt.Sscanf(line, "%x-%x %s", &lo, &hi, &perms); err == nil && addr >= lo && addr < hi {
				if perms != want {
					t.Fatalf("page %#x has permissions %s, want %s", addr, perms, want)
				}
				return
			}
		}
		t.Fatalf("mapping for %#x not found", addr)
	}
	check(b.Addr, "rw-p")
	if err := b.Write(make([]byte, 3*page)); err != nil {
		t.Fatal(err)
	}
	if err := b.FinalizeImage(4, 2*page); err != nil {
		t.Fatal(err)
	}
	check(b.Addr, "r-xp")
	check(b.Addr+uintptr(page), "r--p")
	check(b.Addr+2*uintptr(page), "rw-p")
}
