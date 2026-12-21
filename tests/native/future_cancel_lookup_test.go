package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeFutureCancelLookup(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "mem", "future_cancel.joss"))
	if err != nil {
		t.Fatal(err)
	}
	lookup := strings.ReplaceAll(string(body), "__joss_future_", "probe_future_")
	source := lookup + `
private func word(int $address): int {
    int $value = 0
    unsafe {
        explicit * int $slot = $address
        $value = *$slot
    }
    return $value
}
private func put(int $address, int $value): void {
    unsafe {
        explicit * int $slot = $address
        (*$slot) = $value
    }
}

int $head = JossOS::allocRaw(104)
int $invalidHeader = JossOS::allocRaw(104)
int $cancelledHeader = JossOS::allocRaw(104)
int $payload = $head + 24
int $invalidPayload = $invalidHeader + 24
int $cancelledPayload = $cancelledHeader + 24
int $candidate = JossOS::allocRaw(64)

put($head, $invalidHeader)
put($head + 8, 8080)
put($head + 16, 12)
put($head + 24, $payload)
put($invalidHeader, $cancelledHeader)
put($invalidHeader + 8, 8181)
put($invalidHeader + 16, 8)
put($invalidHeader + 24, $invalidPayload)
put($cancelledHeader, 0)
put($cancelledHeader + 8, 8282)
put($cancelledHeader + 16, 4)
put($cancelledHeader + 24, $cancelledPayload)

put($payload + 32, 3232)
put($payload + 40, 0)
put($invalidPayload + 32, 3332)
put($invalidPayload + 40, 4343)
put($cancelledPayload + 32, 3432)
put($cancelledPayload + 40, 1)
put($candidate + 32, 3532)
put($candidate + 40, 4545)

print(probe_future_find($cancelledPayload, $head) == $cancelledPayload)
print(probe_future_find($invalidPayload, $head) == 0)
print(probe_future_find(4194304, $head) == 0)
print(probe_future_for_cancel($payload, $head) == $payload)
print(word($payload + 32) == 3232 && word($payload + 40) == 0)
print(probe_future_for_cancel($candidate, $head) == 0)
print(word($candidate + 32) == 3532 && word($candidate + 40) == 4545)
print(probe_future_for_cancel(0, $head) == 0)
print(probe_future_for_cancel(1, $head) == 0)
print(probe_future_for_cancel($payload, 0) == 0)
print(probe_future_for_cancel($invalidPayload, $head) == 0)
print(word($invalidPayload + 32) == 3332 && word($invalidPayload + 40) == 4343)
print(probe_future_for_cancel($cancelledPayload, $head) == -1)
print(word($cancelledPayload + 32) == 3432 && word($cancelledPayload + 40) == 1)
print(word($head + 8) == 8080 && word($head + 16) == 12 && word($head + 24) == $payload)
print(word($invalidHeader + 8) == 8181 && word($invalidHeader + 16) == 8 && word($invalidHeader + 24) == $invalidPayload)
print(word($cancelledHeader + 8) == 8282 && word($cancelledHeader + 16) == 4 && word($cancelledHeader + 24) == $cancelledPayload)

JossOS::freeRaw($head)
JossOS::freeRaw($invalidHeader)
JossOS::freeRaw($cancelledHeader)
JossOS::freeRaw($candidate)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/mem/future_cancel.joss>", source)
	want := strings.Repeat("true ", 17)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(want) || stderr != "" {
		t.Fatalf("future cancel stdout=%q stderr=%q", out, stderr)
	}
}
