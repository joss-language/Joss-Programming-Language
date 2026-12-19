package native_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

// Discover pure codecs from the standard library. Never pass generated data to
// arbitrary APIs (in particular files, shells, databases or network clients).
func textWorkloads() []string {
	var names []string
	for _, unit := range std.GetStdlibUnits() {
		if !strings.HasPrefix(unit.Path, "<std/json/") && !strings.HasPrefix(unit.Path, "<std/strings/") {
			continue
		}
		for _, stmt := range unit.Program.Statements {
			f, ok := stmt.(*parser.MethodStatement)
			if !ok || len(f.Parameters) == 0 || (len(f.Parameters) > 1 && f.Parameters[1].DefaultValue == nil) {
				continue
			}
			typ := f.Parameters[0].Type.Literal
			if typ != "string" && typ != "mixed" {
				continue
			}
			n := f.Name.Value
			switch {
			case strings.HasPrefix(n, "__joss_host_JSON_"):
				n = "JSON::" + strings.TrimPrefix(n, "__joss_host_JSON_")
			case strings.HasPrefix(n, "__joss_builtin_"):
				n = strings.TrimPrefix(n, "__joss_builtin_")
			default:
				continue
			}
			if n != "config" && n != "json" {
				names = append(names, n)
			}
		}
	}
	slices.Sort(names)
	return names
}

func TestNativeTextScaling(t *testing.T) {
	names := textWorkloads()
	for _, required := range []string{"JSON::parse", "json_decode", "json_verify", "json_encode", "base64_encode"} {
		if !slices.Contains(names, required) {
			t.Fatalf("missing workload %s in %v", required, names)
		}
	}
	var src strings.Builder
	// Equal input bytes per batch: linear work should stay close to constant.
	for i, size := range []int{1024, 16384} {
		data := `{"tag_name":"v1","assets":[{"size":12}],"body":"` + strings.Repeat("a", size) + `\n🚀"}`
		fmt.Fprintf(&src, "string $data%d = %q\n", i, data)
	}
	for i, name := range names {
		fmt.Fprintf(&src, `public func batch%d(string $s, int $n): int {
    int $start = CPUWatch::micros()
    int $k = 0
    while ($k < $n) {
        mixed $value = %s($s)
        ($value === null || $value === false) ? { return -1 }
        $k++
    }
    return CPUWatch::micros() - $start
}
echo batch%d($data0, 64)
echo batch%d($data1, 4)
`, i, name, i, i)
	}
	out, code, err := compileAndRunNative(t, src.String(), "text_scaling")
	if err != nil || code != 0 {
		t.Fatalf("text scaling: %.1500v", err)
	}
	fields := strings.Fields(out)
	if len(fields) != len(names)*2 {
		t.Fatalf("invalid measurements: %q", out)
	}
	for i, name := range names {
		t.Run(name, func(t *testing.T) {
			small, e1 := strconv.Atoi(fields[2*i])
			large, e2 := strconv.Atoi(fields[2*i+1])
			if e1 != nil || e2 != nil || small < 0 || large < 0 {
				t.Fatalf("invalid result or CPU clock: %v", fields[2*i:2*i+2])
			}
			t.Logf("CPU: 64 × 1 KiB = %d µs, 4 × 16 KiB = %d µs", small, large)
			// Allow three Windows clock ticks and allocator noise on shared runners.
			if large > 4*small+50000 {
				t.Errorf("superlinear CPU growth: %d -> %d µs", small, large)
			}
		})
	}
}
