package native

import (
	"errors"
	"testing"

	"golang.org/x/sys/windows"
)

func TestJITImportsLifetime(t *testing.T) {
	for _, candidate := range [][2]string{{"version.dll", "VerQueryValueW"}, {"winhttp.dll", "WinHttpOpen"}} {
		name := windows.StringToUTF16Ptr(candidate[0])
		loaded := func() bool {
			var h windows.Handle
			err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, name, &h)
			if err != nil && !errors.Is(err, windows.ERROR_MOD_NOT_FOUND) {
				t.Fatal(err)
			}
			return err == nil
		}
		if !loaded() {
			testJITImportLifetime(t, candidate[0], candidate[1], loaded)
			return
		}
	}
	t.Fatal("all test libraries already loaded")
}
