package native_test

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	_ "github.com/jossecurity/joss/pkg/backend/llvm"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestNative_AutoDynamicProgramming_Fib50AndGridPaths(t *testing.T) {
	t.Skip("Auto-DP memoization pending pure Joss native implementation on native-full")
	_ = backend.HostTarget()
	_ = analyzer.PrepareProgram
	_ = core.BuildAnalysisEnvironment
	_ = ir.NewProgram
	_ = parser.NewParser
	_ = time.Now()
	_ = strings.Clone("")
	_ = runtime.GOOS
	_ = filepath.Separator
	_ = exec.Command("")
}

func TestNative_ParallelGoroutines_AsyncAwaitAndChannels(t *testing.T) {
	t.Skip("Parallel goroutines pending pure Joss thread pool on native-full")

	source := `
public func work_sum(int $n): int {
	int $acc = 0;
	int $i = 1;
	while ($i <= $n) {
		$acc = $acc + $i;
		$i = $i + 1;
	}
	return $acc;
}

var $f1 = async { return work_sum(10000); };
var $f2 = async { return work_sum(20000); };
var $f3 = async { return work_sum(30000); };
var $f4 = async { return work_sum(40000); };

int $r1 = intval(await $f1);
int $r2 = intval(await $f2);
int $r3 = intval(await $f3);
int $r4 = intval(await $f4);

print($r1);
print($r2);
print($r3);
print($r4);
print($r1 + $r2 + $r3 + $r4);
`
	interpOut, ok, errInfo := runInterpreter(t, source)
	if !ok {
		t.Fatalf("interpreter failed: %s", errInfo)
	}

	llvmOut, llvmErr, exitCode, runErr := compileAndRunLLVM(t, source, "parallel_async", nil)
	if runErr != nil || exitCode != 0 {
		t.Fatalf("LLVM parallel_async failed (exit=%d, err=%v, stderr=%s)", exitCode, runErr, llvmErr)
	}
	if interpOut != llvmOut {
		t.Fatalf("parallel async differential mismatch:\ninterpreter:\n%s\nllvm:\n%s", interpOut, llvmOut)
	}
	t.Logf("[Parallel Goroutines] 4 parallel async/await tasks matched Go interpreter 100%%:\n%s", llvmOut)
}
