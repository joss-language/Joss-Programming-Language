package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeFloatFormattingPreservesNumericType(t *testing.T) {
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), `
public func report(int $bytes): string {
    float $mb = floatval($bytes) / 1048576.0
    return strval($mb)
}
print(report(2621440))
print(strval(-0.25))
print(strval(42))
`, "2.5000 -0.2500 42")
}

func TestPhase34FloatTruncation(t *testing.T) {
	dir := t.TempDir()
	source, err := os.ReadFile("testdata/phase3/truncation.joss")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/phase3/truncation.stdout")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), source, 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr := jitAndAOTStreams(t, wbBuildJossCLI(t), dir)
	if stderr != "" || out != string(want) {
		t.Fatalf("truncation stdout=%q stderr=%q want=%q", out, stderr, want)
	}
}

func TestNative_NumberTextOwners(t *testing.T) {
	const source = `
echo __joss_parse_integer(" +9007199254740993 ")
echo __joss_parse_integer("-9223372036854775808")
echo __joss_parse_integer("9223372036854775807")
echo __joss_parse_integer("9223372036854775808")
echo __joss_parse_integer("-12.99")
echo __joss_parse_integer(" +.75E+2　")
echo __joss_parse_integer("1e-2")
echo __joss_parse_integer("12 34")
echo __joss_parse_integer("1e9999999999999999999999")
echo (__joss_parse_float(" -1_2.5e-0_1 ") == -1.25)
echo (__joss_parse_float("+.5") == 0.5)
echo (__joss_parse_float("12.") == 12.0)
echo (__joss_parse_float("1.7976931348623158e308") == __joss_parse_float("1.7976931348623157e308"))
echo (__joss_parse_float("1.7976931348623157e308") > 0.0)
echo (__joss_parse_float("1.7976931348623159e308") == 0.0)
echo (__joss_parse_float("5e-324") > 0.0)
echo (__joss_parse_float("2e-324") == 0.0)
echo (__joss_parse_float("1e309") == 0.0)
echo (__joss_parse_float("1e-500") == 0.0)
echo (__joss_parse_float("1e+") == 0.0)
echo (__joss_parse_float("1_.0") == 0.0)
echo (__joss_parse_float("1.2.3") == 0.0)
echo (__joss_parse_float("1e2a") == 0.0)
echo (__joss_parse_float("") == 0.0)
`
	cli := wbBuildJossCLI(t)
	for _, input := range []string{source, strings.NewReplacer("__joss_parse_integer", "intval", "__joss_parse_float", "floatval").Replace(source)} {
		assertJITAndAOTOutput(t, cli, input,
			"9007199254740993 -9223372036854775808 9223372036854775807 -9223372036854775808 -12 75 0 0 0 true true true true true true true true true true true true true true true")
	}
}

func TestDifferential_NumberTextMixed(t *testing.T) {
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), `
public func convert(mixed $input): void {
 echo intval($input)
 echo (floatval($input) == doubleval($input))
 echo (floatval($input) == 125.5)
}
convert(" +1.255e2 ")
convert(125.5)
convert("12tail")
convert(1700000000)
convert(true)
convert(null)
`, "125 true true 125 true true 0 true false 1700000000 true false 1 true false 0 true false")
}

func TestNativeOrdinalFloatOwner(t *testing.T) {
	assertManagedOutput(t, []byte(`public func main(): int {
    echo floatval(true)
    echo doubleval(false)
    echo floatval(-31)
    echo doubleval("0.5")
    return 0
}
`), "1.0000\n0.0000\n-31.0000\n0.5000\n")
}
