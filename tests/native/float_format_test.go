package native_test

import (
	"strings"
	"testing"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

const nativeFloatFormatSource = `echo 0.0
echo -0.125
echo 1.5
echo -125.75
echo 0.00125
echo 9223372036854775808.0
echo 18446744073709551616.0
mixed $value = 3.25
echo $value
echo strval($value)
echo strval(-0.5)
echo "value=" . strval(-0.5)
echo 0.03125
echo 1.99999
echo 10000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000.0
`

func TestFloatFormatJITAndAOT(t *testing.T) {
	const want = "0.0000 -0.1250 1.5000 -125.7500 0.0012 9223372036854775808.0000 18446744073709551616.0000 3.2500 3.2500 -0.5000 value=-0.5000 0.0312 1.9999 10000000000000000159028911097599180468360808563945281389781327557747838772170381060813469985856815104.0000"
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), nativeFloatFormatSource, want)
}

func TestFloatFormatTargets(t *testing.T) {
	for _, target := range []backend.Target{
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.DashString(), func(t *testing.T) {
			prog := lowerTestProgram(t, nativeFloatFormatSource, "float_format", target, true)
			_, listing, err := backend.SelectCodeEmitter(target, false).Compile(prog)
			if err != nil {
				t.Fatal(err)
			}
			for _, owner := range []string{"fn___joss_format_f64:", "fn___joss_format_wide_f64:"} {
				if strings.Count(listing, owner) != 1 {
					t.Errorf("expected exactly one %s", owner)
				}
			}
		})
	}
}

func TestIntegerOutputOmitsFloatFormat(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		target := backend.Target{OS: "linux", Arch: arch}
		prog := lowerTestProgram(t, "echo 10 + 20", "integer_only", target, true)
		_, listing, err := backend.SelectCodeEmitter(target, false).Compile(prog)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"joss_f64_to_string:", "fn___joss_format_f64:", "fn___joss_format_wide_f64:"} {
			if strings.Contains(listing, name) {
				t.Errorf("%s retained %s", arch, name)
			}
		}
	}
}
