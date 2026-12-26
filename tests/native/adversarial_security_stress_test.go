package native_test

import (
	"strings"
	"testing"
	"time"
)

// TestAdversarial_ManagedMapHashDoSAndDelete stress-tests the O(1) open-addressing
// hash map with thousands of insertions, lookups, updates, deletions, re-insertions,
// and long shared-prefix keys designed to trigger HashDoS / quadratic blowups.
func TestAdversarial_ManagedMapHashDoSAndDelete(t *testing.T) {
	src := `
		var $m = {};
		string $prefix = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
		int $n = 2000;
		int $i = 0;
		while ($i < $n) {
			string $k = $prefix . strval($i);
			$m[$k] = $i * 3 + 1;
			$i = $i + 1;
		}
		int $sum = 0;
		$i = 0;
		while ($i < $n) {
			string $k = $prefix . strval($i);
			$sum = $sum + intval($m[$k]);
			$i = $i + 1;
		}
		// Delete every even key to stress swap-with-last and tombstones.
		$i = 0;
		while ($i < $n) {
			(($i % 2) == 0) ? {
				map_delete($m, $prefix . strval($i));
			}
			$i = $i + 1;
		}
		int $remaining = count($m);
		int $oddSum = 0;
		$i = 0;
		while ($i < $n) {
			string $k = $prefix . strval($i);
			(isset($m[$k])) ? {
				$oddSum = $oddSum + intval($m[$k]);
			}
			$i = $i + 1;
		}
		// Re-insert deleted keys to verify tombstone reuse.
		$i = 0;
		while ($i < $n) {
			(($i % 2) == 0) ? {
				$m[$prefix . strval($i)] = $i;
			}
			$i = $i + 1;
		}
		echo "count=" . strval(count($m));
		echo "rem=" . strval($remaining);
		echo "sum=" . strval($sum);
		echo "odd=" . strval($oddSum);
	`
	start := time.Now()
	out, exitCode, err := compileAndRunNative(t, src, "adversarial_map_hashdos")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("native compile/run error: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("exit=%d out=%q", exitCode, out)
	}
	// Expected: sum(3i+1 for i=0..1999) = 3*(1999*2000/2) + 2000 = 5999000
	// Odd sum: 1000 odd indices (1,3,...,1999): sum = 1000^2 = 1000000; 3*1000000 + 1000 = 3001000
	for _, want := range []string{"count=2000", "rem=1000", "sum=5999000", "odd=3001000"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in output:\n%s", want, out)
		}
	}
	t.Logf("Adversarial HashDoS map test (2000 long-prefix keys + delete/reinsert) completed in %v", elapsed)
}

// TestAdversarial_ScalarPointerConfusion passes exact integers inside the
// [4 MiB, 256 TiB) heuristic pointer range through mixed, arrays, maps, truthy
// checks, string conversion, and GC cycles to catch false-pointer crashes.
func TestAdversarial_ScalarPointerConfusion(t *testing.T) {
	src := `
		array<int> $hazards = [
			4194304,
			4194312,
			16777216,
			1700000000000,
			281474976710648,
			281474976710656,
			1099511627776,
			9223372036854775800
		];
		int $ok = 0;
		var $store = {};
		int $i = 0;
		while ($i < count($hazards)) {
			int $v = intval($hazards[$i]);
			mixed $m = $v;
			($m ? true : false) ? {
				$ok = $ok + 1;
			}
			string $key = "k" . strval($i);
			$store[$key] = $v;
			$i = $i + 1;
		}
		Memory::gcCollect();
		int $verified = 0;
		$i = 0;
		while ($i < count($hazards)) {
			string $key = "k" . strval($i);
			(intval($store[$key]) == intval($hazards[$i])) ? {
				$verified = $verified + 1;
			}
			$i = $i + 1;
		}
		echo "ok=" . strval($ok);
		echo "verified=" . strval($verified);
	`
	out, exitCode, err := compileAndRunNative(t, src, "adversarial_scalar_ptr")
	if err != nil {
		t.Fatalf("native compile/run error: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("exit=%d out=%q", exitCode, out)
	}
	for _, want := range []string{"ok=8", "verified=8"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in output:\n%s", want, out)
		}
	}
}

// TestAdversarial_ArenaAndBytesOverflowAbuse tries to break JossArena, JossGC,
// and JossBytes with negative sizes, huge lengths, and INT64_MAX slice lengths.
func TestAdversarial_ArenaAndBytesOverflowAbuse(t *testing.T) {
	src := `
		var $arena = new JossArena(65536);
		var $badNeg = $arena->allocChecked(-1);
		var $badHuge = $arena->allocChecked(2000000000);
		var $good = $arena->allocChecked(4096);
		bool $negValid = $arena->isHandleValid($badNeg);
		bool $hugeValid = $arena->isHandleValid($badHuge);
		bool $goodValid = $arena->isHandleValid($good);
		$arena->reset();
		$arena->destroy();

		var $b = new JossBytes();
		$b->writeU8(65);
		$b->writeU8(66);
		$b->writeU8(67);
		var $s1 = $b->slice(0, 9223372036854775807);
		var $s2 = $b->slice(1, -50);
		var $s3 = $b->slice(10, 100);

		var $gc = new JossGC();
		int $t1 = $gc->computeNextThreshold(1024, 9223372036854775800);
		int $t2 = $gc->computeNextThreshold(1000000, 100000);
		$gc->freeAll();

		echo "badNeg=" . strval($negValid ? 1 : 0);
		echo "badHuge=" . strval($hugeValid ? 1 : 0);
		echo "goodOk=" . strval($goodValid ? 1 : 0);
		echo "s1=" . strval($s1->len);
		echo "s2=" . strval($s2->len);
		echo "s3=" . strval($s3->len);
		echo "t1Pos=" . strval($t1 > 0 ? 1 : 0);
		echo "t2Pos=" . strval($t2 > 0 ? 1 : 0);
	`
	out, exitCode, err := compileAndRunNative(t, src, "adversarial_overflow_abuse")
	if err != nil {
		t.Fatalf("native compile/run error: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("exit=%d out=%q", exitCode, out)
	}
	for _, want := range []string{"badNeg=0", "badHuge=0", "goodOk=1", "s1=3", "s2=0", "s3=0", "t1Pos=1", "t2Pos=1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in output:\n%s", want, out)
		}
	}
}

// TestAdversarial_AsyncChannelFlood spawns many concurrent async tasks pushing
// and consuming through a bounded channel to detect deadlocks or lost messages.
func TestAdversarial_AsyncChannelFlood(t *testing.T) {
	src := `
		var $ch = make_chan(16);
		int $producers = 16;
		int $perProducer = 25;
		int $p = 0;
		while ($p < $producers) {
			int $pid = $p;
			async {
				int $i = 0;
				while ($i < $perProducer) {
					send($ch, $pid * 100 + $i + 1);
					$i = $i + 1;
				}
			}
			$p = $p + 1;
		}
		int $total = $producers * $perProducer;
		int $received = 0;
		while ($received < $total) {
			mixed $v = recv($ch);
			(intval($v) > 0) ? {
				$received = $received + 1;
			}
		}
		echo "received=" . strval($received);
	`
	out, exitCode, err := compileAndRunNative(t, src, "adversarial_async_flood")
	if err != nil {
		t.Fatalf("native compile/run error: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("exit=%d out=%q", exitCode, out)
	}
	if !strings.Contains(out, "received=400") {
		t.Fatalf("expected received=400, got:\n%s", out)
	}
}
