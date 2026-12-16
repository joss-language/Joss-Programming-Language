package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeClosureEntryAndEnvironment(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "mem", "managed_closure.joss"))
	if err != nil {
		t.Fatal(err)
	}
	// The harness never invokes the synthetic entry. It checks the hidden
	// word across boxed and plain references, including unaligned labels.
	policy := strings.ReplaceAll(string(body), "__joss_managed_closure_", "probe_closure_")
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/managed_closure.joss>", policy+`
private func probeWord(int $address): int {
    int $result = 0
    unsafe {
        explicit * int $slot = $address
        $result = *$slot
    }
    return $result
}
int $slot = JossOS::allocRaw(16)
int $entry = $slot + 1
int $box = probe_closure_alloc($entry, $slot + 8)
print(probeWord($box) == -9110039102727651319)
print(probe_closure_prepare($box, $slot) == $entry && probeWord($slot) == $slot + 8)
print(probe_closure_prepare($entry, $slot) == $entry && probeWord($slot) == 0)
print(probe_closure_prepare($box, $slot) == $entry && probeWord($slot) == $slot + 8)
JossOS::freeRaw($slot)
`)
	if strings.Join(strings.Fields(out), " ") != "true true true true" || stderr != "" {
		t.Fatalf("closure ABI stdout=%q stderr=%q", out, stderr)
	}
}
