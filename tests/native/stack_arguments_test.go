package native_test

import (
	"strconv"
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

const stackArgumentsProbe = `
private func stackRef(int $a, int $b, int $c, int $d, int $e, int $f, int $g, int $h, ref int $value): int {
    $value = $value + $a + $h
    return $value
}
private func stackDirect(int $p1, int $p2, int $p3, int $p4, int $p5, int $p6, int $p7, int $p8, int $p9, int $p10, int $p11, int $p12): int {
    return $p1 + $p2 + $p3 + $p4 + $p5 + $p6 + $p7 + $p8 + $p9 * 100 + $p10 * 1000 + $p11 * 10000 + $p12 * 100000
}
private func makeStackClosure(int $captured): mixed {
    return func(int $p1, int $p2, int $p3, int $p4, int $p5, int $p6, int $p7, int $p8, int $p9, int $p10, int $p11, int $p12): int {
        return $captured + stackDirect($p1, $p2, $p3, $p4, $p5, $p6, $p7, $p8, $p9, $p10, $p11, $p12)
    }
}
private func stackRecursive(int $depth, int $p1, int $p2, int $p3, int $p4, int $p5, int $p6, int $p7, int $p8, int $p9, int $p10, int $p11, int $p12): int {
    ($depth == 0) ? {
        return stackDirect($p1, $p2, $p3, $p4, $p5, $p6, $p7, $p8, $p9, $p10, $p11, $p12)
    }
    return 1 + stackRecursive($depth - 1, $p1, $p2, $p3, $p4, $p5, $p6, $p7, $p8, $p9, $p10, $p11, $p12)
}
private func stackNine(int $p1, int $p2, int $p3, int $p4, int $p5, int $p6, int $p7, int $p8, int $p9): int {
    ($p9 < 0) ? { throw "nine" }
    return $p1 + $p2 + $p3 + $p4 + $p5 + $p6 + $p7 + $p8 + $p9
}
int $counter = 1
int $observed = stackRef(1,2,3,4,5,6,7,8,ref $counter)
guard ($counter == 10 && $observed == 10) : { throw "ref" }
var $bump = func(ref int $n): int {
    $n = $n + 1
    return $n
}
int $viaClosure = $bump(ref $counter)
guard ($counter == 11 && $viaClosure == 11) : { throw "closure-ref" }
guard (stackDirect(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12) == 1320936) : { throw "direct" }
mixed $closure = makeStackClosure(100)
guard (intval($closure(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12)) == 1321036) : { throw "closure" }
guard (stackRecursive(3, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12) == 1320939) : { throw "recursive" }
bool $caught = false
try {
    stackNine(1, 2, 3, 4, 5, 6, 7, 8, -1)
} catch ($error) {
    $caught = true
}
guard ($caught && stackNine(1, 2, 3, 4, 5, 6, 7, 8, 9) == 45) : { throw "catch" }
`

func TestNativeStackArgumentsAcrossTargets(t *testing.T) {
	targets := []backend.Target{
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	}
	for _, target := range targets {
		t.Run(target.DashString(), func(t *testing.T) {
			program := lowerTestProgram(t, stackArgumentsProbe, "stack_arguments", target, true)
			if target == backend.HostTarget() {
				assertNativeProbeSuccess(t, program)
				return
			}
			if _, _, err := backend.SelectCodeEmitter(target, false).Compile(program); err != nil {
				t.Fatalf("cross-target compilation failed: %v", err)
			}
		})
	}
}

// Crossing 4095 scaled words exercises both bases on ARM64. The caller and
// callee together also cross the Windows executable's initial stack commit.
func TestNativeLargeFrameArguments(t *testing.T) {
	const count = 4130
	params, args := make([]string, count), make([]string, count)
	for i := range args {
		args[i] = strconv.Itoa(i + 1)
		params[i] = "int $v" + args[i]
	}
	source := "private func many(" + strings.Join(params, ", ") + "): int { return $v1 + $v9 + $v4095 + $v4105 + $v4130 }\necho many(" + strings.Join(args, ", ") + ")\n"
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "12340")
	// Check that stack probing and materialization preserve the closure entry and environment.
	closure := "private func makeWide(int $seed): mixed { return func(" + strings.Join(params, ", ") + "): int { return $seed + $v1 + $v9 + $v4095 + $v4105 + $v4130 } }\nmixed $wide = makeWide(37)\necho $wide(" + strings.Join(args, ", ") + ")\n"
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), closure, "12377")
	for _, os := range []string{"windows", "linux", "darwin", "android"} {
		target := backend.Target{OS: os, Arch: "arm64"}
		for _, probe := range []struct{ name, body string }{{"many", source}, {"wide_closure", closure}} {
			program := lowerTestProgram(t, probe.body, probe.name, target, true)
			if _, _, err := backend.SelectCodeEmitter(target, false).Compile(program); err != nil {
				t.Errorf("%s %s: %v", target, probe.name, err)
			}
		}
	}
}
