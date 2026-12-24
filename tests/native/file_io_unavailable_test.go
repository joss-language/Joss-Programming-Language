package native_test

import (
	"strings"
	"testing"
)

func TestInactiveAsyncFileIORejectsOperations(t *testing.T) {
	const source = `
unsafe {
    print(joss_file_ring_slot() == 0)
    print(joss_file_ring_page_bytes() == 0)
    print(joss_darwin_file_aio_supported() == false)
    print(joss_darwin_file_aio_active() == false)
    try {
        print(joss_file_ring_event())
    } catch ($e) {
        print(str_contains(strval($e), "asynchronous file operation unavailable"))
    }
    try {
        print(joss_darwin_file_aio_transfer(0, 0, 0, 0, false))
    } catch ($e) {
        print(str_contains(strval($e), "asynchronous file operation unavailable"))
    }
    try {
        print(joss_file_ring_load32(0))
    } catch ($e) {
        print(str_contains(strval($e), "asynchronous file operation unavailable"))
    }
    try {
        joss_file_ring_store32(0, 1)
        print(false)
    } catch ($e) {
        print(str_contains(strval($e), "asynchronous file operation unavailable"))
    }
}
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/sys/os.joss>", source)
	if strings.Join(strings.Fields(out), " ") != "true true true true true true true true" || stderr != "" {
		t.Fatalf("inactive file I/O stdout=%q stderr=%q", out, stderr)
	}
}
