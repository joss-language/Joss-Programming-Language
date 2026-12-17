package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeTimerQueueInsertRemove(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "std", "date", "timer_queue.joss"))
	if err != nil {
		t.Fatal(err)
	}
	queue := strings.NewReplacer(
		"__joss_timer_insert", "probe_timer_insert",
		"__joss_timer_remove", "probe_timer_remove",
		"__joss_timer_take_due", "probe_timer_take_due",
	).Replace(string(body))
	source := queue + `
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

int $head = JossOS::allocRaw(8)
int $a = JossOS::allocRaw(32)
int $b = JossOS::allocRaw(32)
int $c = JossOS::allocRaw(32)
int $d = JossOS::allocRaw(32)
put($head, 0)
put($a + 16, 0)
put($b + 16, 0)
put($c + 16, 0)
put($d + 16, 0)
put($a + 24, 20)
put($b + 24, 10)
put($c + 24, 20)
put($d + 24, 30)

print(probe_timer_insert($a, $head) == 1)
print(word($head) == $a && word($a + 16) == 0)
print(probe_timer_insert($b, $head) == 1)
print(word($head) == $b && word($b + 16) == $a)
print(probe_timer_insert($c, $head) == 0)
print(word($head) == $b && word($a + 16) == $c && word($c + 16) == 0)
print(probe_timer_insert($d, $head) == 0)
print(word($c + 16) == $d && word($d + 16) == 0)

print(probe_timer_remove($c, $head) == 1)
print(word($a + 16) == $d && word($c + 16) == 0)
print(probe_timer_remove($c, $head) == 0)
print(probe_timer_remove($b, $head) == 1)
print(word($head) == $a && word($b + 16) == 0)
print(probe_timer_remove($d, $head) == 1)
print(word($a + 16) == 0)
print(probe_timer_remove($a, $head) == 1)
print(word($head) == 0 && word($a + 16) == 0)
print(probe_timer_remove($a, $head) == 0)
print(probe_timer_take_due($head, 100) == 0)
print(probe_timer_insert($a, $head) == 1)
print(probe_timer_insert($c, $head) == 0)
print(probe_timer_take_due($head, 19) == 0 && word($head) == $a)
print(probe_timer_take_due($head, 20) == $a && word($a + 16) == 0)
print(probe_timer_remove($a, $head) == 0)
print(probe_timer_take_due($head, 21) == $c && word($head) == 0)

JossOS::freeRaw($head)
JossOS::freeRaw($a)
JossOS::freeRaw($b)
JossOS::freeRaw($c)
JossOS::freeRaw($d)
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "<std/date/timer_queue.joss>", source)
	if strings.Join(strings.Fields(out), " ") != strings.TrimSpace(strings.Repeat("true ", 25)) || stderr != "" {
		t.Fatalf("queue stdout=%q stderr=%q", out, stderr)
	}
}
