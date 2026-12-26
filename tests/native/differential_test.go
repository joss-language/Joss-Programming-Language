package native_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/mobile"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
	"github.com/shopspring/decimal"
	_ "modernc.org/sqlite"
)

// runInterpreter ejecuta código Joss mediante el intérprete oficial (joss run).
func runInterpreter(t *testing.T, source string) (string, bool, string) {
	t.Helper()
	res := mobile.RunDirect(source, 5000)
	out := strings.TrimSpace(res.Stdout)
	errInfo := res.Error
	if len(res.Diagnostics) > 0 {
		var diags []string
		for _, d := range res.Diagnostics {
			diags = append(diags, d.Code+": "+d.Message)
		}
		errInfo += " | Diags: " + strings.Join(diags, "; ")
	}
	return out, res.Success, errInfo
}

func runInterpreterWithUnits(t *testing.T, source string, additionalUnits []analyzer.SourceUnit) (string, bool, string) {
	t.Helper()
	parsed := parser.NewParser(parser.NewLexer(source))
	program := parsed.ParseProgram()
	if len(parsed.Diagnostics()) > 0 {
		return "", false, fmt.Sprintf("parse diagnostics: %v", parsed.Diagnostics())
	}
	units := append([]analyzer.SourceUnit{{Path: "differential.joss", Program: program}}, additionalUnits...)
	prepared := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		return "", false, fmt.Sprintf("analysis diagnostics: %v", prepared.Diagnostics)
	}
	var stdout, stderr bytes.Buffer
	runtime := core.NewRuntime()
	defer runtime.Free()
	runtime.Out = &stdout
	runtime.ErrOut = &stderr
	runtime.ExecutePrepared(prepared)
	return strings.TrimSpace(stdout.String()), true, stderr.String()
}

// compileAndRunNative compila código Joss mediante la ruta oficial de compilador nativo (joss build)
// y ejecuta el binario resultante.
func compileAndRunNative(t *testing.T, source string, name string) (string, int, error) {
	return compileAndRunNativeWithUnits(t, source, name, nil)
}

func lowerDifferentialTarget(t *testing.T, units []analyzer.SourceUnit, target backend.Target) *ir.Program {
	t.Helper()
	prep := core.AnalyzeSourceUnitsForTarget(units, target.OS, target.Arch).Prepared
	if prep.HasErrors() {
		t.Fatalf("analyze %s on %s: %v", units[0].Path, target.DashString(), prep.Diagnostics)
	}
	graph := analyzer.BuildReachabilityGraph(prep, analyzer.ReachabilityOptions{Entrypoint: units[0].Path, RouteFiles: []string{"routes.joss", "api.joss"}})
	module, err := ir.LowerAndVerify(prep, strings.TrimSuffix(units[0].Path, ".joss"), graph)
	if err != nil {
		t.Fatalf("lower %s on %s: %v", units[0].Path, target.DashString(), err)
	}
	return module
}

func compileAndRunNativeWithUnits(t *testing.T, source string, name string, additionalUnits []analyzer.SourceUnit) (string, int, error) {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(source))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parser errors in %s: %v", name, p.Errors())
	}

	units := append([]analyzer.SourceUnit{{Path: name + ".joss", Program: prog}}, additionalUnits...)
	prep := core.AnalyzeSourceUnitsForTarget(units, runtime.GOOS, runtime.GOARCH).Prepared
	if prep.HasErrors() {
		t.Fatalf("analyzer errors in %s: %v", name, prep.Diagnostics)
	}

	graph := analyzer.BuildReachabilityGraph(prep, analyzer.ReachabilityOptions{Entrypoint: units[0].Path})
	irProg, err := ir.LowerAndVerify(prep, name, graph)
	if err != nil {
		return "", -1, err
	}

	tempDir := t.TempDir()
	outExe := filepath.Join(tempDir, name+".exe")

	res, err := backend.BuildProgram(irProg, backend.BuildOptions{
		OutputPath: outExe,
		Backend:    backend.BackendAuto,
	})
	if err != nil {
		return "", -1, fmt.Errorf("%w\nIR:\n%s", err, irProg.Dump())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, res.OutputPath)
	outBytes, runErr := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(outBytes), -1, ctx.Err()
	}
	exitCode := 0
	if runErr != nil {
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return "", -1, runErr
		}
	}
	if exitCode != 0 {
		return strings.TrimSpace(string(outBytes)), exitCode, fmt.Errorf("native executable exited with %d\nIR:\n%s", exitCode, irProg.Dump())
	}

	return strings.TrimSpace(string(outBytes)), exitCode, nil
}

func TestDifferential_TypedMapOrder(t *testing.T) {
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), `
map<string, int> $ints = {"large": 1000000, "zero": 0, "small": -5}
map<string, float> $floats = {"high": 1.5, "low": -2.25}
print($ints["large"] > $ints["zero"])
print($ints["zero"] <= $ints["small"])
print($floats["low"] < $floats["high"])
print($floats["high"] >= $floats["high"])
`, "true false true true")
}

// The bootstrap compiler writes bytes through a receiver, masking its second
// argument before using the first. Both arguments must be live at entry.
func TestDifferential_RegisterLifetimes(t *testing.T) {
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), `
public class ByteSink {
    public array<int> $bytes = []
    public func append(int $value): ByteSink {
        $this->bytes[] = __joss_bit_and($value, 255)
        return $this
    }
}
public func rolling(int $seed, int $steps): int {
    int $result = $seed
    int $i = 0
    while ($i < $steps) {
        ($i % 2 == 0) ? {
            $result = $result + $i
        } : {
            $result = $result - $i
        }
        $i++
    }
    return $result + $seed
}
ByteSink $sink = new ByteSink()
$sink->append(257)->append(511)
print($sink->bytes[0])
print($sink->bytes[1])
print(rolling(20, 6))
print(rolling(7, 5))
`, "1 255 37 16")
}

func TestDifferential_BinaryMapKeys(t *testing.T) {
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), `
map<string, int> $entries = {"left": 1}
string $a = urldecode("left%00first")
string $b = urldecode("left%00second")
string $prefix = urldecode("left%00")
$entries[$a] = 2
$entries[$b] = 3
$entries[$prefix] = 4
$entries[urldecode("left%00first")] = 5
print(count($entries))
print($entries["left"])
print($entries[$prefix])
print($entries[$a])
print($entries[urldecode("left%00second")])
`, "4 1 4 5 3")
}

func TestDifferential_FloatOrder(t *testing.T) {
	const source = `public func order(float $left, float $right): int {
    return $left <=> $right
}
public func verify(float $left, float $right): int {
    int $mask = 0
    ($left == $right) ? { $mask = $mask + 1 }
    ($left != $right) ? { $mask = $mask + 2 }
    ($left < $right) ? { $mask = $mask + 4 }
    ($left <= $right) ? { $mask = $mask + 8 }
    ($left > $right) ? { $mask = $mask + 16 }
    ($left >= $right) ? { $mask = $mask + 32 }
    return $mask
}

    echo order(-2.5, 0.25)
    echo order(0.25, 0.25)
    echo order(2.5, 0.25)
    echo verify(-2.5, 0.25)
    echo verify(0.25, 0.25)
    echo verify(2.5, 0.25)
`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "float_order")
	if !ok || code != 0 || err != nil || out != observed || out != "-1\n0\n1\n14\n41\n50" {
		t.Fatalf("float order: native=%q code=%d err=%v interpreter=%q stderr=%s", out, code, err, observed, stderr)
	}
}

func TestDifferential_StackArguments(t *testing.T) {
	const source = stackArgumentsProbe + `echo $observed; echo $counter;`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "stack_arguments")
	if !ok || err != nil || code != 0 || observed != out || out != "10\n11" {
		t.Fatalf("core=%q stderr=%q native=%q exit=%d err=%v", observed, stderr, out, code, err)
	}
}

func TestDifferential_FixedIntegerLayout(t *testing.T) {
	const source = `explicit i8 $a = -128; explicit i16 $b = 32767; explicit i64 $c = 42;
	echo $a; echo $b; echo $c; echo sizeof(i8); echo alignof(i16); echo sizeof(i64);`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "fixed_integer_layout")
	if !ok || err != nil || code != 0 || observed != out || out != "-128\n32767\n42\n1\n2\n8" {
		t.Fatalf("core=%q stderr=%q native=%q exit=%d err=%v", observed, stderr, out, code, err)
	}
}

func TestDifferential_PureJossOrd(t *testing.T) {
	const source = `echo ord("J"); echo ord("");`
	interpreterOut, success, interpreterErr := runInterpreter(t, source)
	if !success {
		t.Fatalf("interpreter failed: %s", interpreterErr)
	}
	nativeOut, exitCode, err := compileAndRunNative(t, source, "pure_joss_ord")
	if err != nil {
		t.Fatalf("native failed: %v", err)
	}
	if exitCode != 0 || nativeOut != interpreterOut || nativeOut != "74\n0" {
		t.Fatalf("ord parity mismatch: interpreter=%q native=%q exit=%d", interpreterOut, nativeOut, exitCode)
	}
}

func TestDifferential_PureJossAuthUnauthenticatedPolicies(t *testing.T) {
	source := `echo Auth::check(); echo Auth::guest(); echo Auth::hasRole("admin");`
	var authUnit []analyzer.SourceUnit
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/auth/auth.joss>" || unit.Path == "<std/http/session_host.joss>" || unit.Path == "<std/strings/strings.joss>" || strings.HasPrefix(unit.Path, "<std/date/") {
			authUnit = append(authUnit, unit)
		}
	}
	if len(authUnit) < 6 {
		t.Fatalf("Auth, session, strings, and date Standard Library modules embedded = %d, want >= 6", len(authUnit))
	}
	interpOut, interpSuccess, interpErr := runInterpreter(t, source)
	if !interpSuccess {
		t.Fatalf("interpreter failed: %s", interpErr)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "pure_joss_auth_check_guest", authUnit)
	if err != nil {
		t.Fatalf("native compiler failed: %v", err)
	}
	if nativeExit != 0 || strings.ReplaceAll(nativeOut, "\r\n", "\n") != strings.ReplaceAll(interpOut, "\r\n", "\n") {
		t.Fatalf("Auth differential mismatch: interpreted=%q native=%q exit=%d", interpOut, nativeOut, nativeExit)
	}
}

func TestDifferential_PureJossRequestFacadeOwners(t *testing.T) {
	source := `echo Request::root();
echo Request::cookie("missing", "fallback");
echo Request::header("x-test");
echo Request::cookie("sid");
echo Request::method();
echo Request::path();
echo Request::isMethod("POST") ? "match" : "mismatch";
echo Request::ip();
echo Request::bearerToken();
echo count(Request::all());
echo count(Request::except(["email"]));`
	var requestUnit []analyzer.SourceUnit
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/http/request.joss>" || unit.Path == "<std/strings/strings.joss>" || unit.Path == "<std/strings/web_builtins.joss>" {
			requestUnit = append(requestUnit, unit)
		}
	}
	if len(requestUnit) != 3 {
		t.Fatalf("embedded HTTP request and string module count = %d, want 3", len(requestUnit))
	}
	interpOut, interpSuccess, interpErr := runInterpreterWithUnits(t, source, requestUnit)
	if !interpSuccess {
		t.Fatalf("interpreter failed: %s", interpErr)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "pure_joss_request_facades", requestUnit)
	if err != nil {
		t.Fatalf("native compiler failed: %v", err)
	}
	if nativeExit != 0 || strings.ReplaceAll(nativeOut, "\r\n", "\n") != strings.ReplaceAll(interpOut, "\r\n", "\n") {
		t.Fatalf("Request facade differential mismatch: interpreted=%q native=%q exit=%d", interpOut, nativeOut, nativeExit)
	}
	if want := "fallback\n\n\nGET\n/\nmismatch\n127.0.0.1\n\n0\n0"; interpOut != want {
		t.Fatalf("Request facade output=%q, want %q", interpOut, want)
	}

	parsed := parser.NewParser(parser.NewLexer(source))
	program := parsed.ParseProgram()
	units := []analyzer.SourceUnit{{Path: "pure_joss_request_facades.joss", Program: program}}
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		irProgram := lowerDifferentialTarget(t, units, target)
		if _, _, err := backend.SelectCodeEmitter(target, false).Compile(irProgram); err != nil {
			t.Errorf("compile Request facade for %s: %v", target.DashString(), err)
		}
	}
}

func TestNativeRequestAllUsesCompiledRequestContext(t *testing.T) {
	mainSource := `echo __joss_http_dispatch("GET", "/request", {"email": "ada@example.test", "name": "Ada", "_host": "example.test", "_files": {}}, {}, "");`
	routesSource := `Router::get("/request", "RequestController@show");`
	controllerSource := `public class RequestController { public func show(): string { map $all = Request::all(); map $filtered = Request::except(["email"]); return strval(count($all)) . ":" . strval(count($filtered)) . ":" . strval($all["name"]); } }`
	var projectUnits []analyzer.SourceUnit
	for _, source := range []struct{ path, code string }{
		{path: "routes.joss", code: routesSource},
		{path: "RequestController.joss", code: controllerSource},
	} {
		parsed := parser.NewParser(parser.NewLexer(source.code))
		program := parsed.ParseProgram()
		if len(parsed.Diagnostics()) > 0 {
			t.Fatalf("parse %s: %v", source.path, parsed.Diagnostics())
		}
		projectUnits = append(projectUnits, analyzer.SourceUnit{Path: source.path, Program: program})
	}
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/http/request.joss>" || unit.Path == "<std/strings/strings.joss>" {
			projectUnits = append(projectUnits, unit)
		}
	}
	if len(projectUnits) != 4 {
		t.Fatalf("request context Standard Library and project units = %d, want 4", len(projectUnits))
	}
	interpreted, ok, errText := runInterpreterWithUnits(t, mainSource, projectUnits)
	if !ok {
		t.Fatalf("interpreted request dispatcher failed: %s", errText)
	}
	if _, body, found := strings.Cut(interpreted, "\r\n\r\n"); found {
		interpreted = body
	}
	mainParser := parser.NewParser(parser.NewLexer(mainSource))
	mainProgram := mainParser.ParseProgram()
	if len(mainParser.Diagnostics()) > 0 {
		t.Fatalf("parse request dispatcher entrypoint: %v", mainParser.Diagnostics())
	}
	allUnits := append([]analyzer.SourceUnit{{Path: "main.joss", Program: mainProgram}}, projectUnits...)
	irProgram := lowerDifferentialTarget(t, allUnits, backend.HostTarget())
	if irProgram.Functions["__joss_http_dispatch"] == nil {
		t.Fatal("request route did not produce the shared native HTTP dispatcher")
	}
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"},
		{OS: "linux", Arch: "amd64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		targetModule := lowerDifferentialTarget(t, allUnits, target)
		if _, _, err := backend.SelectCodeEmitter(target, false).Compile(targetModule); err != nil {
			t.Errorf("compile request dispatcher for %s: %v", target.DashString(), err)
		}
	}
	outputPath := filepath.Join(t.TempDir(), "native_request_all_context")
	if backend.HostTarget().OS == "windows" {
		outputPath += ".exe"
	}
	if _, err := backend.BuildProgram(irProgram, backend.BuildOptions{Target: backend.HostTarget(), OutputPath: outputPath}); err != nil {
		t.Fatalf("build request dispatcher: %v", err)
	}
	output, err := exec.Command(outputPath).CombinedOutput()
	if err != nil {
		t.Fatalf("run request dispatcher: %v, output=%q", err, output)
	}
	nativeOut := strings.TrimSpace(strings.ReplaceAll(string(output), "\r\n", "\n"))
	exitCode := 0
	if exitCode != 0 || nativeOut != interpreted {
		t.Fatalf("request context mismatch: interpreted=%q native=%q exit=%d", interpreted, nativeOut, exitCode)
	}
	if want := "2:1:Ada"; interpreted != want {
		t.Fatalf("Request::all/except response=%q, want %q", interpreted, want)
	}
}

func TestDifferential_PureJossJSONDecoder(t *testing.T) {
	source := `string $source = "{\"items\":[1,true],\"message\":\"Jos\\u0073!\"}";
mixed $decoded = json_decode($source);
echo count($decoded["items"]);
echo JSONDecoder::decode("\"plain\"");
echo JSON::parse("\"Ñ🚀\\nfin\"");
echo JSON::parse("\"🚀\"");
echo JSONDecoder::verify("{\"a\":[true,null,2]}");
echo JSONDecoder::verify("\"\\uD800\"");
echo JSONDecoder::verify("\"unterminated");
echo JSONDecoder::verify("[1e");
echo JSONDecoder::verify("  null\t ");
echo JSONDecoder::verify("  false ");
echo JSONDecoder::verify("  ` + "\uFEFF" + `[1]  ");
echo JSONDecoder::verify("  [1]  x ");
echo JSON::stringify("Ñ🚀\\\"\t\n");
echo JSONDecoder::decode("[1,]") == null;
echo JSONDecoder::decode("\"raw\ncontrol\"") == null;
echo JSONDecoder::decode("01") == null;
echo JSONDecoder::decode("-0.5E+2") != null;`
	var jsonUnits []analyzer.SourceUnit
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/json/decoder.joss>" || unit.Path == "<std/strings/strings.joss>" || unit.Path == "<std/strings/web_builtins.joss>" {
			jsonUnits = append(jsonUnits, unit)
		}
	}
	if len(jsonUnits) != 3 {
		t.Fatalf("JSON Standard Library decoder units = %d, want 3", len(jsonUnits))
	}
	interpOut, interpSuccess, interpErr := runInterpreter(t, source)
	if !interpSuccess {
		t.Fatalf("interpreter failed: %s", interpErr)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "pure_joss_json_decoder", jsonUnits)
	if err != nil {
		t.Fatalf("native compiler failed: %v", err)
	}
	if nativeExit != 0 || strings.ReplaceAll(nativeOut, "\r\n", "\n") != strings.ReplaceAll(interpOut, "\r\n", "\n") {
		t.Fatalf("JSON decoder differential mismatch: interpreted=%q native=%q exit=%d", interpOut, nativeOut, nativeExit)
	}

	parsed := parser.NewParser(parser.NewLexer(source))
	program := parsed.ParseProgram()
	if issues := parsed.Diagnostics(); len(issues) > 0 {
		t.Fatalf("parse JSON decoder target matrix: %v", issues)
	}
	units := []analyzer.SourceUnit{{Path: "pure_joss_json_decoder.joss", Program: program}}
	targets := []backend.Target{
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	}
	for _, target := range targets {
		t.Run("target/"+target.DashString(), func(t *testing.T) {
			irProgram := lowerDifferentialTarget(t, units, target)
			if _, _, err := backend.SelectCodeEmitter(target, false).Compile(irProgram); err != nil {
				t.Fatalf("compile pure Joss JSON decoder for %s: %v", target.DashString(), err)
			}
		})
	}
}

func TestJITAndAOTSharePureJossGranDBStructureValidation(t *testing.T) {
	source := `
public func main(): int {
    int $blocked = 0
    try { GranDB::table("users; DROP TABLE users")->toSql(); } catch ($error) { $blocked = $blocked + 1; }
    try { GranDB::table("users")->where("email", "= ? OR 1=1 --", "x")->toSql(); } catch ($error) { $blocked = $blocked + 1; }
    try { GranDB::table("users")->orderBy("id; DROP")->toSql(); } catch ($error) { $blocked = $blocked + 1; }
    string $safe = GranDB::table("users")->where("email", "ada; DROP TABLE users")->orderBy("id")->toSql()
    ($safe == "SELECT * FROM users WHERE email = ? ORDER BY id ASC") ? { $blocked = $blocked + 1; }
    string $stringSelect = GranDB::table("users")->select("email, id")->toSql()
    string $arraySelect = GranDB::table("users")->select(["email", "id"])->toSql()
    ($stringSelect == $arraySelect) ? { $blocked = $blocked + 1; }
    return ($blocked == 5) ? 0 : 1
}
`
	parsed := parser.NewParser(parser.NewLexer(source))
	program := parsed.ParseProgram()
	if issues := parsed.Diagnostics(); len(issues) > 0 {
		t.Fatalf("parse GranDB security parity source: %v", issues)
	}
	units := append([]analyzer.SourceUnit{{Path: "grandb_security_parity.joss", Program: program}}, std.GetStdlibUnits()...)
	prepared := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		t.Fatalf("analyze GranDB security parity source: %v", prepared.Diagnostics)
	}
	interpreterOut, interpreterOK, interpreterErr := runInterpreterWithUnits(t, source+"\necho main();", std.GetStdlibUnits())
	if !interpreterOK || interpreterErr != "" || interpreterOut != "0" {
		t.Fatalf("interpreter GranDB security result out=%q err=%q ok=%v, want out=0", interpreterOut, interpreterErr, interpreterOK)
	}
	irProgram, err := ir.LowerAndVerify(prepared, "grandb_security_parity", nil)
	if err != nil {
		t.Fatalf("lower GranDB security parity source: %v", err)
	}
	jitExecutable, err := backend.SelectCodeEmitter(backend.HostTarget(), true).CompileInMemory(irProgram)
	if err != nil {
		t.Fatalf("compile GranDB security parity source in JIT: %v", err)
	}
	defer jitExecutable.Free()
	if exitCode, err := jitExecutable.Execute(); err != nil || exitCode != 0 {
		t.Fatalf("JIT GranDB security result exit=%d err=%v, want 0", exitCode, err)
	}
	aotPath := filepath.Join(t.TempDir(), "grandb_security_parity.exe")
	if _, err := backend.BuildProgram(irProgram, backend.BuildOptions{OutputPath: aotPath, Backend: backend.BackendNative}); err != nil {
		t.Fatalf("compile GranDB security source in AOT: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, aotPath)
	cmd.Dir = filepath.Dir(aotPath)
	_, err = cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("run AOT GranDB security source: %v", ctx.Err())
	}
	aotExit := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			aotExit = exitErr.ExitCode()
		} else {
			t.Fatalf("run AOT GranDB security source: %v", err)
		}
	}
	if aotExit != 0 {
		t.Fatalf("AOT GranDB security result exit=%d, want 0 (interpreter returned %q)", aotExit, interpreterOut)
	}
}

func TestGranDBSelectFormsCompileAcrossNativeTargets(t *testing.T) {
	source := `
string $stringSelect = GranDB::table("users")->select("email, id")->toSql()
string $arraySelect = GranDB::table("users")->select(["email", "id"])->toSql()
echo $stringSelect == $arraySelect
`
	parsed := parser.NewParser(parser.NewLexer(source))
	program := parsed.ParseProgram()
	if issues := parsed.Diagnostics(); len(issues) > 0 {
		t.Fatalf("parse GranDB select target matrix source: %v", issues)
	}
	units := append([]analyzer.SourceUnit{{Path: "grandb_select_targets.joss", Program: program}}, std.GetStdlibUnits()...)
	prepared := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		t.Fatalf("analyze GranDB select target matrix source: %v", prepared.Diagnostics)
	}
	irProgram, err := ir.LowerAndVerify(prepared, "grandb_select_targets", nil)
	if err != nil {
		t.Fatalf("lower GranDB select target matrix source: %v", err)
	}
	targets := []backend.Target{
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	}
	for _, target := range targets {
		t.Run(target.DashString(), func(t *testing.T) {
			if _, _, err := backend.SelectCodeEmitter(target, false).Compile(irProgram); err != nil {
				t.Fatalf("compile both GranDB select forms for %s: %v", target.DashString(), err)
			}
		})
	}
}

func TestDifferential_ManagedStringBoundaries(t *testing.T) {
	dir := t.TempDir()
	const source = `public func joinWords(string $a, string $b, int $number): void {
    echo $a . $b
    echo $b . $a
    echo $a . $number
    echo $a == $b
    echo $a != $b
}
joinWords("12345678", "ñ1234567", -9223372036854775807 - 1)
joinWords("", "", 0)
joinWords("texto", "texto", 99)
var $x = file_get_contents("sample411.bin")
var $y = file_get_contents("other413.bin")
echo $x . "text"
echo "start" . $x
echo $x . $y
echo $x . 123
echo $x == $y
echo $x != $y
echo $x == file_get_contents("sample411.bin")
echo $x != file_get_contents("sample411.bin")
public func sameBytes(string $a, string $b): bool { return $a == $b }
echo sameBytes($x ?? "", $y ?? "")
echo sameBytes($x ?? "", file_get_contents("sample411.bin") ?? "")`
	for file, data := range map[string]string{"sample411.bin": "A\x00B\xff", "other413.bin": "A\x00C\xff", "main.joss": source} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	out, stderr := jitAndAOTStreams(t, wbBuildJossCLI(t), dir)
	want := "12345678ñ1234567\nñ123456712345678\n12345678-9223372036854775808\nfalse\ntrue\n\n\n0\ntrue\nfalse\ntextotexto\ntextotexto\ntexto99\ntrue\nfalse\nA\x00B\xfftext\nstartA\x00B\xff\nA\x00B\xffA\x00C\xff\nA\x00B\xff123\nfalse\ntrue\ntrue\nfalse\nfalse\ntrue\n"
	if out != want || stderr != "" {
		t.Fatalf("stdout=%q stderr=%q want=%q", out, stderr, want)
	}
}

func TestDifferential_ConsoleByteStreams(t *testing.T) {
	dir := t.TempDir()
	source := `echo null
echo ""
echo 0
echo "Joss ñ"
echo file_get_contents("sample411.bin")
cerr("error ñ")
cerr("")`
	if err := os.WriteFile(filepath.Join(dir, "sample411.bin"), []byte{65, 0, 66, 255}, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr := jitAndAOTStreams(t, wbBuildJossCLI(t), dir)
	if out != "null\n\n0\nJoss ñ\nA\x00B\xff\n" || stderr != "error ñ\n\n" {
		t.Fatalf("stdout=%q stderr=%q", out, stderr)
	}
}

func TestDifferential_NullConsoleOutput(t *testing.T) {
	assertDifferential(t, "null_console_output", `echo null; echo ""; echo 0;`)
}

func TestDifferential_TimeBuiltinUsesUnixWallClock(t *testing.T) {
	assertDifferential(t, "time_builtin_wall_clock", `echo time() > 0;`)
}

func TestDifferential_FloatToIntConversion(t *testing.T) {
	assertDifferential(t, "float_to_int_conversion", `echo intval(floatval(1.25));`)
}

func TestDifferential_ScalarConversionPlans(t *testing.T) {
	const source = `public func convertWord(int $x, float $y, string $text): void {
    echo intval(floatval($x))
    echo intval(doubleval($x))
    echo intval($y)
    echo intval(doubleval($y))
    echo intval(floatval($text))
    echo intval(doubleval($text))
    echo intval($x)
    echo intval($y > floatval($x))
}
convertWord(-42, -2.75, "17.25")
convertWord(9007199254740991, 3.75, "-10.75")`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "-42 -42 -2 -2 17 17 -42 1 9007199254740991 9007199254740991 3 3 -10 -10 9007199254740991 0")
}

func TestDifferential_WordFormatting(t *testing.T) {
	const source = `public func showInteger(int $value): void {
    echo strval($value)
}
public func showMixed(mixed $value): void {
    echo $value
    echo strval($value)
}
showInteger(0)
showInteger(12345678)
showInteger(-1234567890123456)
showInteger(9223372036854775807)
showInteger(-9223372036854775807 - 1)
showMixed(-41)
showMixed(false)
showMixed(true)
showMixed("text")
showMixed(floatval(-0.5))
showMixed(0.1m + 0.2m)`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "0 12345678 -1234567890123456 9223372036854775807 -9223372036854775808 -41 -41 false false true true text text -0.5000 -0.5000 0.3 0.3")
}

func TestDifferential_ManagedScalarBoxes(t *testing.T) {
	const source = `public func carry(mixed $value): mixed { return $value }
var $items = {"one": carry(9007199254740991), "two": carry(-42), "no": carry(false), "yes": carry(true), "real": carry(floatval(-2.75)), "money": carry(0.1m + 0.2m)}
echo is_int($items["one"])
echo intval($items["one"])
echo intval($items["two"])
echo strval($items["no"])
echo strval($items["yes"])
echo is_float($items["real"])
echo $items["money"]`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true 9007199254740991 -42 false true true 0.3")
}

func TestDifferential_BoxedScalarConversion(t *testing.T) {
	assertDifferential(t, "boxed_scalar_conversion", `
map<string, mixed> $values = {"deadline": 1796671908, "yes": true, "no": false, "text": "-42"};
print(intval($values["deadline"]));
print(strval($values["yes"]));
print(strval($values["no"]));
print(strval($values["text"]));
print(intval($values["text"]));
`)
}

func TestDifferential_FloatFunctionArgumentAndReturn(t *testing.T) {
	assertDifferential(t, "float_function_argument_and_return", `public func identity(float $value): float { return $value; } echo intval(identity(floatval(1.25)));`)
}

func TestDifferential_FloatComparisonAndBranch(t *testing.T) {
	source := `public func ceilLike(float $value): float { int $truncated = intval($value); float $truncatedFloat = floatval($truncated); return ($value > $truncatedFloat) ? floatval($truncated + 1) : $truncatedFloat; } echo intval(ceilLike(floatval(1.25)));`
	assertDifferential(t, "float_comparison_and_branch", source)

	parsed := parser.NewParser(parser.NewLexer(source))
	program := parsed.ParseProgram()
	if issues := parsed.Diagnostics(); len(issues) > 0 {
		t.Fatalf("parse float parity source: %v", issues)
	}
	prepared := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "float_parity.joss", Program: program}}, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		t.Fatalf("analyze float parity source: %v", prepared.Diagnostics)
	}
	irProgram, err := ir.LowerAndVerify(prepared, "float_parity", nil)
	if err != nil {
		t.Fatalf("lower float parity source: %v", err)
	}
	for _, target := range []backend.Target{
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		if _, _, err := backend.SelectCodeEmitter(target, false).Compile(irProgram); err != nil {
			t.Errorf("float AOT compile for %s failed: %v", target.DashString(), err)
		}
	}

	jitSource := `public func ceilLike(float $value): float { int $truncated = intval($value); float $truncatedFloat = floatval($truncated); return ($value > $truncatedFloat) ? floatval($truncated + 1) : $truncatedFloat; } public func main(): int { return intval(ceilLike(floatval(1.25))) + intval(ceilLike(floatval(-1.25))); }`
	jitParsed := parser.NewParser(parser.NewLexer(jitSource))
	jitAST := jitParsed.ParseProgram()
	if issues := jitParsed.Diagnostics(); len(issues) > 0 {
		t.Fatalf("parse JIT float parity source: %v", issues)
	}
	jitPrepared := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "float_jit_parity.joss", Program: jitAST}}, core.BuildAnalysisEnvironment())
	if jitPrepared.HasErrors() {
		t.Fatalf("analyze JIT float parity source: %v", jitPrepared.Diagnostics)
	}
	jitIR, err := ir.LowerAndVerify(jitPrepared, "float_jit_parity", nil)
	if err != nil {
		t.Fatalf("lower JIT float parity source: %v", err)
	}
	jitExecutable, err := backend.SelectCodeEmitter(backend.HostTarget(), true).CompileInMemory(jitIR)
	if err != nil {
		t.Fatalf("JIT compile float parity source: %v", err)
	}
	defer jitExecutable.Free()
	if exitCode, err := jitExecutable.Execute(); err != nil || exitCode != 1 {
		t.Fatalf("JIT float conversion returned exit=%d, err=%v; want exit=1", exitCode, err)
	}
}

func TestDifferential_PureJossNowFormatsLocalClock(t *testing.T) {
	dateUnits := make([]analyzer.SourceUnit, 0, 3)
	for _, unit := range std.GetStdlibUnits() {
		if strings.HasPrefix(unit.Path, "<std/date/") {
			dateUnits = append(dateUnits, unit)
		}
	}
	if len(dateUnits) < 3 {
		t.Fatalf("date Standard Library modules embedded = %d, want >= 3", len(dateUnits))
	}
	source := `echo now("Y-m-d H:i:s O P");`
	interpOut, interpSuccess, interpErr := runInterpreter(t, source)
	if !interpSuccess {
		t.Fatalf("interpreter failed: %s", interpErr)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "pure_joss_now", dateUnits)
	if err != nil {
		t.Fatalf("native compiler failed: %v", err)
	}
	pattern := regexp.MustCompile(`^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2} [+-]\d{4} [+-]\d{2}:\d{2}$`)
	if nativeExit != 0 || !pattern.MatchString(nativeOut) {
		t.Fatalf("now() native output %q, exit %d; interpreted output was %q", nativeOut, nativeExit, interpOut)
	}
	if got, want := nativeOut[len(nativeOut)-12:], time.Now().Format("-0700 -07:00"); got != want {
		t.Fatalf("native local offset = %q, want process local offset %q", got, want)
	}
	clock, err := time.ParseInLocation("2006-01-02 15:04:05", nativeOut[:19], time.Local)
	if err != nil {
		t.Fatalf("parse native local clock %q: %v", nativeOut[:19], err)
	}
	if delta := time.Since(clock); delta < -3*time.Second || delta > 3*time.Second {
		t.Fatalf("native local clock differs from system clock by %s", delta)
	}
}

func TestDifferential_PureJossDateFormatterNative(t *testing.T) {
	var dateUnits []analyzer.SourceUnit
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/date/format.joss>" {
			dateUnits = append(dateUnits, unit)
		}
	}
	got, exitCode, err := compileAndRunNativeWithUnits(t, `echo DateFormatter::formatEpoch("Y-m-d H:i:s D l F M c O P T", 0, 3600, "STD"); echo DateFormatter::formatEpoch("\\Y", 0, 0);`, "pure_joss_formatter", dateUnits)
	if err != nil {
		t.Fatalf("native compiler failed: %v", err)
	}
	if exitCode != 0 || got != "1970-01-01 01:00:00 Thu Thursday January Jan 1970-01-01T01:00:00+01:00 +0100 +01:00 STD\nY" {
		t.Fatalf("native formatter output %q, exit %d", got, exitCode)
	}
}

func TestNativeHTTPFormParserReportsMissingJSONDecodeEmission(t *testing.T) {
	source := `
string $raw = "POST /password/reset HTTP/1.1\r\nContent-Type: application/x-www-form-urlencoded\r\n\r\ntoken=smoke&password=strong-password-123&password_confirmation=different-password";
var $request = HttpRequestParser::parse($raw);
echo $request["password_confirmation"];
`
	var requestUnits []analyzer.SourceUnit
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/http/request.joss>" || unit.Path == "<std/strings/strings.joss>" {
			requestUnits = append(requestUnits, unit)
		}
	}
	if len(requestUnits) != 2 {
		t.Fatalf("canonical request and string Standard Library units embedded = %d, want 2", len(requestUnits))
	}
	interpOut, interpSuccess, interpErr := runInterpreter(t, source)
	if !interpSuccess {
		t.Fatalf("interpreter failed: %s", interpErr)
	}
	// Deliberately omit the JSON owner here to test the unsupported-capability
	// diagnostic. The normal target loader supplies this dependency.
	p := parser.NewParser(parser.NewLexer(source))
	units := append([]analyzer.SourceUnit{{Path: "pure_joss_http_form_parser.joss", Program: p.ParseProgram()}}, requestUnits...)
	if len(p.Errors()) > 0 {
		t.Fatal(p.Errors())
	}
	prep := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prep.HasErrors() {
		t.Fatal(prep.Diagnostics)
	}
	module, err := ir.LowerAndVerify(prep, "pure_joss_http_form_parser", nil)
	if err == nil {
		_, err = backend.BuildProgram(module, backend.BuildOptions{OutputPath: filepath.Join(t.TempDir(), "incomplete.exe"), Backend: backend.BackendAuto})
	}
	if err == nil || !strings.Contains(err.Error(), "JOSS-NATIVE-001") || !strings.Contains(err.Error(), "json_decode") {
		t.Fatalf("AOT must report the JSON decoder gap before emitting a partial HTTP parser, got %v (interpreter output %q)", err, interpOut)
	}
}

func TestDifferential_HTTPParserStringPrimitives(t *testing.T) {
	cases := map[string]string{
		"strpos":                 `echo strpos("abc", "b");`,
		"strpos_at_start":        `echo strpos("abc", "a");`,
		"strpos_unicode":         `echo strpos("café", "é");`,
		"substr":                 `echo substr("abc", 1, 1);`,
		"substr_unicode":         `echo substr("aé😊z", 1, 2);`,
		"substr_negative":        `echo substr("aé😊z", -2, 1);`,
		"substr_negative_length": `echo substr("aé😊z", 1, -1);`,
		"substr_omitted_length":  `echo substr("aé😊z", 2);`,
		"substr_zero_length":     `echo substr("abc", 1, 0);`,
		"urldecode":              `echo urldecode("a%20b");`,
		"urldecode_plus":         `echo urldecode("a+b");`,
		"urldecode_utf8":         `echo urldecode("%C3%A9");`,
		"binary_base64":          `echo base64_encode(base64_decode("QQBCAP8="));`,
		"binary_url":             `echo rawurlencode(rawurldecode("A%00B%00%FF"));`,
		"urldecode_invalid":      `echo urldecode("bad%2Xescape");`,
		"strtoupper_ascii":       `echo strtoupper("get");`,
		"strtolower_ascii":       `echo strtolower("POST");`,
		"map_assign":             `var $data = {}; $data["email"] = "ada@example.test"; echo $data["email"];`,
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) { assertDifferential(t, "http_parser_primitive_"+name, source) })
	}
}

func TestJITAndAOTShareUnicodeStringIR(t *testing.T) {
	source := `public func main(): int { return strlen(substr("aé😊z", -2, 1)) + intval(strpos("aé😊z", "😊")); }`
	program := lowerTestProgram(t, source, "string_parity", backend.HostTarget(), true)
	jitExecutable, err := backend.SelectCodeEmitter(backend.HostTarget(), true).CompileInMemory(program)
	if err != nil {
		t.Fatalf("JIT compile string parity program: %v", err)
	}
	defer jitExecutable.Free()
	jitCode, err := jitExecutable.Execute()
	if err != nil {
		t.Fatalf("JIT execute string parity program: %v", err)
	}
	if jitCode != 3 {
		t.Fatalf("JIT string result = %d, want 3", jitCode)
	}
	if _, _, err := backend.SelectCodeEmitter(backend.HostTarget(), false).Compile(program); err != nil {
		t.Fatalf("AOT compile shared string IR: %v", err)
	}
}

func TestDifferential_ComplexityOptimizationsPreserveEffects(t *testing.T) {
	source := `
public func trace(int $key): int { print($key); return $key; }
public func sameThreshold(int $key): bool { return ($key < 250) === ($key < 250); }
public func selectCode(int $key): int {
    guard (true) : { return trace(-99); }
    return match (trace($key)) {
        -8 => trace(80), 65 => trace(650), 2 => trace(20), 3 => trace(30),
        4 => trace(40), 5 => trace(50), 6 => trace(60), 7 => trace(70),
        8 => trace(81), 2 => trace(21), 9 => trace(90), 10 => trace(100),
        9223372036854775807 => trace(101), default => trace(0)
    };
}
public func main(): int {
    var $sum = selectCode(2) + selectCode(-8) + selectCode(100) + selectCode(9223372036854775807);
    var $fallback = match (2) { trace(1), trace(2) => trace(11), trace(3) => trace(12), default => 0 };
    var $nested = true ? (false ? trace(77) : trace(4)) : trace(55);
    try { throw "observed"; } catch ($error) { print($error); }
    return sameThreshold($sum) ? ($sum + $fallback + $nested - 216) : 1;
}
`
	const wantedStdout = "2\n20\n-8\n80\n100\n0\n9223372036854775807\n101\n1\n2\n11\n4\nobserved\n"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	cli := buildJossCLIBinaryForTest(t)
	type execution struct {
		stdout, stderr string
		exit           int
	}
	run := func(disable string, executable string, args ...string) execution {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "JOSS_DISABLE_COMPLEXITY_OPT="+disable, "JOSS_SUPPRESS_COMPLEXITY=")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		exit := 0
		if err := cmd.Run(); err != nil {
			if result, ok := err.(*exec.ExitError); ok && ctx.Err() == nil && result.ExitCode() >= 0 {
				exit = result.ExitCode()
			} else {
				t.Fatalf("execute %q %v: %v\n%s\n%s", executable, args, err, &stdout, &stderr)
			}
		}
		return execution{stdout.String(), stderr.String(), exit}
	}
	var baselineJIT, baselineAOT execution
	for _, disable := range []string{"1", "0"} {
		dump := filepath.Join(dir, "complexity-"+disable+".ir")
		if emitted := run(disable, cli, "emit-ir", "main.joss", "-o", dump); emitted.exit != 0 {
			t.Fatalf("emit-ir disable=%s: %+v", disable, emitted)
		}
		data, err := os.ReadFile(dump)
		if err != nil {
			t.Fatal(err)
		}
		if balanced := bytes.Contains(data, []byte("match_search_left")); balanced != (disable == "0") {
			t.Fatalf("match dispatch tree present=%v with disable=%s", balanced, disable)
		}
		jit := run(disable, cli, "run", "main.joss")
		if jit.exit != 0 || strings.ReplaceAll(jit.stdout, "\r\n", "\n") != wantedStdout || !strings.Contains(jit.stderr, "JOSS-COMPLEXITY-001") {
			t.Fatalf("JIT disable=%s: %+v", disable, jit)
		}
		artifact := filepath.Join(dir, "complexity-"+disable)
		if runtime.GOOS == "windows" {
			artifact += ".exe"
		}
		build := run(disable, cli, "build", "main.joss", "-o", artifact)
		if build.exit != 0 || !strings.Contains(build.stderr, "JOSS-COMPLEXITY-001") {
			t.Fatalf("build disable=%s: %+v", disable, build)
		}
		aot := run(disable, artifact)
		if aot.exit != jit.exit || aot.stdout != jit.stdout || aot.stderr != "" {
			t.Fatalf("AOT disable=%s: %+v, JIT: %+v", disable, aot, jit)
		}
		if disable == "1" {
			baselineJIT, baselineAOT = jit, aot
		} else if jit != baselineJIT || aot != baselineAOT {
			t.Fatalf("optimized results differ from baseline: JIT %+v / %+v, AOT %+v / %+v", jit, baselineJIT, aot, baselineAOT)
		}
	}
	check := run("0", cli, "check", "main.joss")
	if check.exit != 0 || !strings.Contains(check.stdout, "JOSS-COMPLEXITY-001") {
		t.Fatalf("check: %+v", check)
	}
}

// assertDifferential verifica que el intérprete y el binario compilado producen la misma salida.
func assertDifferential(t *testing.T, name string, source string) {
	t.Helper()

	// 1. Ejecutar con intérprete (joss run)
	interpOut, interpSuccess, interpErr := runInterpreter(t, source)
	if !interpSuccess {
		t.Fatalf("[%s] intérprete falló al ejecutar el código: %s", name, interpErr)
	}

	// 2. Compilar y ejecutar con backend nativo (joss build)
	nativeOut, nativeExit, err := compileAndRunNative(t, source, name)
	if err != nil {
		t.Fatalf("[%s] compilador nativo falló: %v", name, err)
	}
	if nativeExit != 0 {
		t.Logf("[%s] native stdout/stderr: %q", name, nativeOut)
		t.Fatalf("[%s] binario nativo terminó con código de salida %d (esperado 0)", name, nativeExit)
	}

	// 3. Comparación diferencial exacta (normalizando saltos de línea para portabilidad multiplataforma)
	normInterp := strings.ReplaceAll(strings.TrimSpace(interpOut), "\r\n", "\n")
	normNative := strings.ReplaceAll(strings.TrimSpace(nativeOut), "\r\n", "\n")
	if normInterp != normNative {
		t.Errorf("[%s] Discrepancia diferencial detectada:\n--- Intérprete (joss run) ---\n%s\n--- Nativo (joss build) ---\n%s", name, normInterp, normNative)
	}
}

func TestDifferential_SQLiteSignedVarint(t *testing.T) {
	const source = `
JossBytes $bytes = new JossBytes()
foreach ([255, 255, 255, 255, 255, 255, 255, 255, 252, 129, 0] as $byte) {
    $bytes->writeU8($byte)
}
map $rowid = JossSQLiteFormat::readVarint($bytes, 0, true)
map $length = JossSQLiteFormat::readVarint($bytes, 9, false, 11)
print(intval($rowid ["value"]))
print(intval($rowid ["next"]))
print(intval($length ["value"]))
`
	const want = "-4\n9\n128"
	interpreted, ok, detail := runInterpreter(t, source)
	if got := strings.TrimSpace(strings.ReplaceAll(interpreted, "\r\n", "\n")); !ok || got != want {
		t.Fatalf("interpreter: output %q, error %s, want %q", got, detail, want)
	}
	native, exit, err := compileAndRunNativeWithUnits(t, source, "sqlite_signed_varint", std.GetStdlibUnits())
	if got := strings.TrimSpace(strings.ReplaceAll(native, "\r\n", "\n")); err != nil || exit != 0 || got != want {
		t.Fatalf("native: output %q, exit %d, error %v, want %q", got, exit, err, want)
	}
}

func TestDifferential_LargeArrayIndexRemainsAnInteger(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "large_array_index.joss")
	const source = `
public func verifyIndices(): void {
    array<int> $values = [11]
    int $pageBoundary = 65536
    int $addressBoundary = 4194320
    $values[$pageBoundary - 1] = 22
    $values[$pageBoundary] = 33
    $values[$addressBoundary] = 44
    guard ($values[0] == 11 && $values[$pageBoundary - 1] == 22 && $values[$pageBoundary] == 33 && $values[$addressBoundary] == 44) : {
        throw "Array indexing changed across a native address boundary"
    }
    print(count($values))
}
verifyIndices()
`
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	artifact, output, err := wbBuildWithCLI(t, dir, file, "large-array-index", "native")
	if err != nil {
		t.Fatalf("build large array: %v\n%s", err, output)
	}
	for _, mode := range []struct {
		name    string
		program string
		args    []string
	}{
		{"JIT", joss, []string{"run", file}},
		{"AOT", artifact, nil},
	} {
		t.Run(mode.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.program, mode.args...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if got := wbNormalizeOutput(string(out)); err != nil || got != "4194321" {
				t.Fatalf("array length: got %q (%v), want %q", got, err, "4194321")
			}
		})
	}
}

func TestDifferential_ConstructorDefaultArguments(t *testing.T) {
	const source = `
public class ConstructorDefaults {
    public func Init(string $name = "", int $count = 37, array<int> $values = [3, 5], int $derived = $count * 2): void {
        print($name === "" ? "empty" : $name)
        print($count)
        print(count($values))
        print($derived)
    }
}
var $_omitted = new ConstructorDefaults()
var $_explicit = new ConstructorDefaults("explicit", 9, [8])
`
	const expected = "empty\n37\n2\n74\nexplicit\n9\n1\n18"
	dir := t.TempDir()
	path := filepath.Join(dir, "constructor-defaults.joss")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	binary, buildOutput, err := wbBuildWithCLI(t, dir, path, "constructor-defaults", "native")
	if err != nil {
		t.Fatalf("build constructor default regression: %v\n%s", err, buildOutput)
	}
	for _, mode := range []struct {
		name       string
		executable string
		args       []string
	}{
		{"JIT", joss, []string{"run", path}},
		{"AOT", binary, nil},
	} {
		t.Run(mode.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.executable, mode.args...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if got := wbNormalizeOutput(string(out)); err != nil || got != expected {
				t.Fatalf("constructor output = %q, want %q (error %v)", got, expected, err)
			}
		})
	}
}

func TestDifferential_SQLiteSnapshot(t *testing.T) {
	dir := t.TempDir()
	fixtures := filepath.Join(wbRepoRoot(t), "tests", "grandb")
	source := filepath.Join(fixtures, "sqlite-reader.joss")
	seed := filepath.Join(fixtures, "sqlite-reader-seed.joss")
	joss := wbBuildJossCLI(t)
	run := func(env []string, executable string, args ...string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		return wbNormalizeOutput(string(out)), err
	}

	path := filepath.Join(dir, "snapshot.sqlite")
	seedEnv := []string{"DB=sqlite", "DB_CONNECTION=sqlite", "DB_DATABASE=" + path, "DB_PATH=" + path}
	if got, err := run(seedEnv, joss, "run", seed); err != nil || got != "SQLITE_SEED_OK" {
		t.Fatalf("seed SQLite snapshot: %v\n%s", err, got)
	}
	artifact, out, err := wbBuildWithCLI(t, dir, source, "sqlite-snapshot", "native")
	if err != nil {
		t.Fatalf("build SQLite snapshot reader: %v\n%s", err, out)
	}
	checkSQLiteReaderImports(t, artifact)
	image, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeImage := func(name string, data []byte) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	partial := writeImage("partial.sqlite", image[:len(image)-1])
	absentPage := writeImage("absent-page.sqlite", image[:len(image)-512])
	journal := writeImage("has-journal.sqlite", image)
	writeImage("has-journal.sqlite-journal", nil)
	walImage := bytes.Clone(image)
	walImage[18], walImage[19] = 2, 2
	wal := writeImage("wal.sqlite", walImage)

	for _, scenario := range []struct {
		name, path, limit, table, expected string
		fail                               bool
	}{
		{"valid", path, "1048576", "VALUES_FIXTURE", "SQLITE_READER_OK", false},
		{"size_limit", path, "512", "values_fixture", "File exceeds the configured byte limit", true},
		{"partial_page", partial, "1048576", "values_fixture", "not aligned to complete pages", true},
		{"missing_page", absentPage, "1048576", "values_fixture", "page count does not match its file size", true},
		{"journal_sidecar", journal, "1048576", "values_fixture", "has a journal or WAL sidecar", true},
		{"wal_mode", wal, "1048576", "values_fixture", "requires a database in rollback journal mode", true},
		{"missing_table", path, "1048576", "missing", "SQLite snapshot table not found: missing", true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			env := []string{"DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=",
				"JOSS_SQLITE_IMAGE=" + scenario.path, "JOSS_SQLITE_IMAGE_LIMIT=" + scenario.limit, "JOSS_SQLITE_IMAGE_TABLE=" + scenario.table}
			for _, mode := range []struct {
				name, executable string
				args             []string
			}{
				{"JIT", joss, []string{"run", source}},
				{"AOT", artifact, nil},
			} {
				t.Run(mode.name, func(t *testing.T) {
					got, err := run(env, mode.executable, mode.args...)
					if (err != nil) != scenario.fail || !strings.Contains(got, scenario.expected) {
						t.Fatalf("got %q (%v), want %q", got, err, scenario.expected)
					}
				})
			}
		})
	}
}

func checkSQLiteReaderImports(t *testing.T, artifact string) {
	t.Helper()
	binary, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	binary = bytes.ToLower(binary)
	for _, library := range []string{"sqlite3.dll", "libsqlite3.so", "libsqlite3.dylib"} {
		if bytes.Contains(binary, []byte(library)) {
			t.Fatalf("snapshot reader imports %s", library)
		}
	}
}

func TestDifferential_MySQLRSAPublic(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(wbRepoRoot(t), "tests", "grandb", "mysql-rsa-reference.joss")
	cli := wbBuildJossCLI(t)
	native, out, err := wbBuildWithCLI(t, dir, source, "mysql-rsa-reference", "native")
	if err != nil {
		t.Fatalf("build RSA reference: %v\n%s", err, out)
	}
	for _, mode := range []struct {
		name, executable string
		args             []string
	}{
		{"JIT", cli, []string{"run", source}},
		{"AOT", native, nil},
	} {
		t.Run(mode.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.executable, mode.args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=")
			output, err := cmd.CombinedOutput()
			if got := wbNormalizeOutput(string(output)); err != nil || got != "RSA_OAEP_REFERENCE_OK" {
				t.Fatalf("RSA reference: got %q (%v)", got, err)
			}
		})
	}
}

func TestDifferential_SQLiteWALReplay(t *testing.T) {
	dir := t.TempDir()
	fixtures := filepath.Join(wbRepoRoot(t), "tests", "grandb")
	source := filepath.Join(fixtures, "sqlite-wal-reader.joss")
	joss := wbBuildJossCLI(t)

	dbPath := filepath.Join(dir, "source.sqlite")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, statement := range []string{
		"PRAGMA page_size=512",
		"PRAGMA journal_mode=WAL",
		"CREATE TABLE t (optional TEXT, number INTEGER, title TEXT, binary BLOB)",
		"INSERT INTO t VALUES (NULL, 7, 'old', X'410042')",
		"PRAGMA wal_checkpoint(TRUNCATE)",
		"UPDATE t SET number=42, title='new', binary=X'424243' WHERE rowid=1",
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("reference SQLite statement %q: %v", statement, err)
		}
	}
	base, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	wal, err := os.ReadFile(dbPath + "-wal")
	if err != nil {
		t.Fatalf("read reference WAL: %v", err)
	}
	if _, err := db.Exec("PRAGMA cache_size=1"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("UPDATE t SET number=99, title='uncommitted' WHERE rowid=1"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("WITH RECURSIVE rows(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM rows WHERE n<40) INSERT INTO t SELECT NULL, n, 'uncommitted', zeroblob(500) FROM rows"); err != nil {
		t.Fatal(err)
	}
	walWithTail, err := os.ReadFile(dbPath + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if len(walWithTail) < len(wal)+24+512 || !bytes.Equal(wal, walWithTail[:len(wal)]) {
		t.Fatal("reference SQLite did not spill a complete frame after the committed WAL")
	}
	for start := len(wal); start+24+512 <= len(walWithTail); start += 24 + 512 {
		if !bytes.Equal(walWithTail[start+4:start+8], []byte{0, 0, 0, 0}) {
			t.Fatal("reference SQLite unexpectedly committed the tail")
		}
	}
	basePath := filepath.Join(dir, "snapshot.sqlite")
	walPath := basePath + "-wal"
	tailPath := filepath.Join(dir, "snapshot-with-tail.wal")
	if err := os.WriteFile(basePath, base, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(walPath, wal, 0600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(tailPath, walWithTail, 0600); err != nil {
		t.Fatal(err)
	}

	artifact, out, err := wbBuildWithCLI(t, dir, source, "sqlite-wal-replay", "native")
	if err != nil {
		t.Fatalf("build SQLite WAL reader: %v\n%s", err, out)
	}
	checkSQLiteReaderImports(t, artifact)
	run := func(walFile, executable string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, executable, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"DB=", "DB_CONNECTION=", "DB_DATABASE=", "DB_PATH=",
			"JOSS_SQLITE_BASE="+basePath,
			"JOSS_SQLITE_WAL="+walFile,
			"JOSS_SQLITE_IMAGE_LIMIT=1048576",
		)
		output, err := cmd.CombinedOutput()
		return wbNormalizeOutput(string(output)), err
	}
	for _, mode := range []struct {
		name, executable string
		args             []string
	}{
		{"JIT", joss, []string{"run", source}},
		{"AOT", artifact, nil},
	} {
		for _, snapshot := range []struct{ name, path string }{{"committed", walPath}, {"uncommitted_tail", tailPath}} {
			t.Run(mode.name+"/"+snapshot.name, func(t *testing.T) {
				got, err := run(snapshot.path, mode.executable, mode.args...)
				if err != nil || got != "SQLITE_WAL_REPLAY_OK" {
					t.Fatalf("SQLite WAL replay: got %q (%v), want %q", got, err, "SQLITE_WAL_REPLAY_OK")
				}
			})
		}
	}
}

func TestDifferential_SQLiteImageWriter(t *testing.T) {
	t.Run("multiple_tables_and_catalog_pages", func(t *testing.T) {
		verifySQLiteImageWriter(t, "sqlite-writer", "sqlite-writer-verify", "SQLITE_WRITER_OK", "SQLITE_REFERENCE_INTEGRITY_OK", 2)
	})
	t.Run("interior_levels_and_overflow", func(t *testing.T) {
		verifySQLiteImageWriter(t, "sqlite-multipage-writer", "sqlite-multipage-verify", "SQLITE_MULTIPAGE_WRITER_OK", "SQLITE_MULTIPAGE_INTEGRITY_OK", 17)
	})
}

func verifySQLiteImageWriter(t *testing.T, writer, verifier, writerMarker, referenceMarker string, minPages int) {
	t.Helper()
	dir := t.TempDir()
	fixtures := filepath.Join(wbRepoRoot(t), "tests", "grandb")
	source := filepath.Join(fixtures, writer+".joss")
	verify := filepath.Join(fixtures, verifier+".joss")
	joss := wbBuildJossCLI(t)

	run := func(env []string, program string, args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("run %s %v: %v\n%s", program, args, err, out)
		}
		return wbNormalizeOutput(string(out))
	}
	decode := func(label, output string) []byte {
		t.Helper()
		lines := strings.Split(output, "\n")
		if len(lines) < 2 || lines[len(lines)-1] != writerMarker {
			t.Fatalf("%s: missing SQLite image or completion marker", label)
		}
		image, err := hex.DecodeString(strings.Join(lines[:len(lines)-1], ""))
		if err != nil || len(image) < minPages*512 || len(image)%512 != 0 {
			t.Fatalf("%s: image length %d, error %v", label, len(image), err)
		}
		return image
	}

	artifact, output, err := wbBuildWithCLI(t, dir, source, writer, "native")
	if err != nil {
		t.Fatalf("build writer: %v\n%s", err, output)
	}
	imageDeps, err := os.ReadFile(artifact)
	if err != nil {
		t.Fatal(err)
	}
	imageDeps = bytes.ToLower(imageDeps)
	for _, library := range []string{"sqlite3.dll", "libsqlite3.so", "libsqlite3.dylib"} {
		if bytes.Contains(imageDeps, []byte(library)) {
			t.Fatalf("writer references external library %s", library)
		}
	}

	runWriter := func(label, program string, args ...string) []byte {
		t.Helper()
		if writer == "sqlite-writer" {
			return decode(label, run(nil, program, args...))
		}
		path := filepath.Join(dir, label+".sqlite")
		sentinel := []byte("existing file must be preserved")
		if err := os.WriteFile(path+".existing", sentinel, 0600); err != nil {
			t.Fatal(err)
		}
		expected := decode(label, run([]string{"JOSS_SQLITE_SAVE_PATH=" + path}, program, args...))
		image, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(image, expected) {
			t.Fatalf("%s: saved image length %d, want %d, error %v", label, len(image), len(expected), err)
		}
		got, err := os.ReadFile(path + ".existing")
		if err != nil || !bytes.Equal(got, sentinel) {
			t.Fatalf("%s: publication modified an existing file, error %v", label, err)
		}
		leftovers, err := filepath.Glob(path + "*.joss-*")
		if err != nil || len(leftovers) != 0 {
			t.Fatalf("%s: staging files left after publication: %v (error %v)", label, leftovers, err)
		}
		return image
	}
	jit := runWriter("JIT", joss, "run", source)
	aot := runWriter("AOT", artifact)
	if !bytes.Equal(jit, aot) {
		t.Fatal("JIT and AOT wrote different SQLite bytes")
	}
	db := filepath.Join(dir, "reference.sqlite")
	for _, image := range [][]byte{jit, aot} {
		if err := os.WriteFile(db, image, 0600); err != nil {
			t.Fatal(err)
		}
		env := []string{"DB=sqlite", "DB_PATH=" + db}
		if got := run(env, joss, "run", verify); got != referenceMarker {
			t.Fatalf("SQLite reference output %q", got)
		}
	}
}
func TestDifferential_PostgreSQLDataRow(t *testing.T) {
	const source = `
var $packet = new JossBytes()
$packet->writeU8(68)
$packet->writeU32BE(21)
$packet->writeU16BE(3)
$packet->writeU32BE(3)
$packet->writeU8(0)
$packet->writeU8(255)
$packet->writeU8(42)
$packet->writeU32BE(4294967295)
$packet->writeU32BE(0)
array $row = JossDbWire::decodePgDataRow($packet)
JossBytes $binary = $row[0]
JossBytes $empty = $row[2]
guard (count($row) == 3 && $binary->len() == 3 && $binary->readU8(0) == 0 && $binary->readU8(1) == 255 && $binary->readU8(2) == 42 && $row[1] === null && $empty->len() == 0) : {
    throw "PostgreSQL field values changed"
}
print("binary, null, empty")
`
	const want = "binary, null, empty"
	const invalid = source + `
$packet->writeAt(10, 250)
JossDbWire::decodePgDataRow($packet)
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "postgresql_data_row.joss")
	assertOutput := func(t *testing.T, mode string, cmd *exec.Cmd, reject bool) {
		t.Helper()
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
		if reject {
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 1 || !strings.Contains(got, "Panic: Invalid PostgreSQL DataRow field length") {
				t.Fatalf("%s: oversized field was not rejected: output %q, error %v", mode, got, err)
			}
		} else if err != nil || got != want {
			t.Fatalf("%s: output %q, error %v, want %q", mode, got, err, want)
		}
	}
	joss := wbBuildJossCLI(t)
	for _, fixture := range []struct {
		name, source string
		reject       bool
	}{
		{"valid", source, false},
		{"oversized", invalid, true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			if err := os.WriteFile(file, []byte(fixture.source), 0600); err != nil {
				t.Fatal(err)
			}
			assertOutput(t, "JIT", exec.Command(joss, "run", file), fixture.reject)
			binary, buildOutput, err := wbBuildWithCLI(t, workDir, file, fixture.name, "native")
			if err != nil {
				t.Fatalf("AOT build failed: %v\n%s", err, buildOutput)
			}
			assertOutput(t, "AOT", exec.Command(binary), fixture.reject)
		})
	}
}

func TestDifferential_NativeFileRemoval(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "remove.txt")
	emptyDir := filepath.Join(dir, "empty")
	source := fmt.Sprintf(`
string $file = %q
print(unlink($file) ? "removed" : "missing")
print(unlink($file) ? "removed" : "missing")
`, filepath.ToSlash(file))
	want := "removed\nmissing"
	if runtime.GOOS != "windows" {
		source += fmt.Sprintf(`
string $dir = %q
print(unlink($dir) ? "removed" : "missing")
print(unlink($dir) ? "removed" : "missing")
`, filepath.ToSlash(emptyDir))
		want += "\nremoved\nmissing"
	}
	srcPath := filepath.Join(dir, "remove.joss")
	if err := os.WriteFile(srcPath, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}
	exePath, buildOut, err := wbBuildWithCLI(t, dir, filepath.Base(srcPath), "remove", "")
	if err != nil {
		t.Fatalf("joss build: %v\n%s", err, buildOut)
	}
	for _, mode := range []struct {
		name string
		args []string
	}{
		{"JIT", []string{wbBuildJossCLI(t), "run", srcPath}},
		{"AOT", []string{exePath}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			if err := os.WriteFile(file, nil, 0644); err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" {
				if err := os.MkdirAll(emptyDir, 0755); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, mode.args[0], mode.args[1:]...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err != nil || wbNormalizeOutput(string(out)) != want {
				t.Fatalf("remove: %v\noutput: %s\nwant: %s", err, out, want)
			}
		})
	}
}

func TestDifferential_ArithmeticAndVariables(t *testing.T) {
	source := `
		int $a = 10;
		int $b = 25;
		int $sum = $a + $b;
		int $sub = $b - $a;
		int $mul = $a * 3;
		echo $sum;
		echo $sub;
		echo $mul;
	`
	assertDifferential(t, "arithmetic_vars", source)
}

func TestDifferential_SourceStaticMethodOverridesNativeClass(t *testing.T) {
	source := `
public class SEO {
    public static func pureMarker(): int { return 42; }
}
echo(SEO::pureMarker());
`
	assertDifferential(t, "source_static_method_native_precedence", source)
}

func TestDifferential_StaticMapPropertyReadWrite(t *testing.T) {
	source := `
public class RequestCache {
    public static map<string, string> $items = {}
    public static func put(string $key, string $value): void {
        RequestCache::$items[$key] = $value;
    }
    public static func get(string $key): string {
        return RequestCache::$items[$key];
    }
}
RequestCache::put("request", "joss-state");
echo RequestCache::get("request");
`
	assertDifferential(t, "static_map_property_read_write", source)
}

func TestDifferential_ControlFlowBranching(t *testing.T) {
	source := `
		int $x = 42;
		string $res1 = ($x > 50) ? "mayor" : "menor o igual";
		string $res2 = ($x == 42) ? "exacto" : "otro";
		echo $res1;
		echo $res2;
	`
	assertDifferential(t, "control_flow_branching", source)
}

func TestDifferential_Loops(t *testing.T) {
	source := `
		int $sum = 0;
		int $i = 1;
		while ($i <= 5) {
			$sum = $sum + $i;
			$i = $i + 1;
		}
		echo $sum;

		int $c = 3;
		while ($c > 0) {
			echo $c;
			$c = $c - 1;
		}
	`
	assertDifferential(t, "loops", source)
}

func TestDifferential_FunctionsAndCalls(t *testing.T) {
	source := `
		public func square(int $n): int {
			return $n * $n;
		}

		public func addThree(int $a, int $b, int $c): int {
			return $a + $b + $c;
		}

		echo square(7);
		echo addThree(10, 20, 30);
	`
	assertDifferential(t, "functions", source)
}

func TestDifferential_FibonacciRecursion(t *testing.T) {
	source := `
		public func fib(int $n): int {
			guard ($n > 1) else {
				return $n;
			}
			return fib($n - 1) + fib($n - 2);
		}

		echo fib(0);
		echo fib(1);
		echo fib(6);
		echo fib(8);
	`
	assertDifferential(t, "fibonacci", source)
}

func TestDifferential_StringsAndMultiplePrints(t *testing.T) {
	source := `
		string $saludo = "Hola";
		string $mundo = "Mundo";
		echo $saludo;
		echo $mundo;
		echo "Fin de prueba";
	`
	assertDifferential(t, "strings_echo", source)
}

func TestDifferential_PureJossStringPredicates(t *testing.T) {
	const source = `
print(str_contains("abc", "b"));
print(str_contains("abc", "a"));
print(str_contains("abc", "z"));
print(str_contains("café", "é"));
print(str_contains("abc", ""));
string $big = str_repeat("abcdefghij", 2000);
print(str_contains($big, "NOT_PRESENT"));
print(str_contains($big, "fghijabc"));
print(str_starts_with("café", "ca"));
print(str_starts_with("café", "café"));
print(str_starts_with("abc", "abcd"));
print(str_starts_with("abc", ""));
print(str_ends_with("café", "fé"));
print(str_ends_with("café", "café"));
print(str_ends_with("abc", ""));
print(str_ends_with("", "x"));
print(str_replace("aa", "b", "aaa"));
print(str_replace("é", "_", "café"));
print(str_replace("x", "y", "abc"));
print(str_replace("a", "", "banana"));
print(str_replace("", "-", "ab"));
print(str_replace("", "-", ""));
array<string> $parts = explode("::", "a::b::");
print(count($parts));
print($parts[0]);
print($parts[1]);
print($parts[2]);
array<string> $emptyParts = explode("::", "");
print(count($emptyParts));
print($emptyParts[0]);
array<string> $characters = explode("", "é🙂");
print(count($characters));
print($characters[0]);
print($characters[1]);
print(implode("-", [1, "two", 3]));
print(implode(",", []));
print(str_repeat("é", 3));
print(str_repeat("x", 0));
print(str_repeat("x", -2));
`
	var stringUnits []analyzer.SourceUnit
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/strings/strings.joss>" {
			stringUnits = append(stringUnits, unit)
		}
	}
	if len(stringUnits) != 1 {
		t.Fatalf("strings Standard Library modules embedded = %d, want 1", len(stringUnits))
	}
	interpOut, interpSuccess, interpErr := runInterpreter(t, source)
	if !interpSuccess {
		t.Fatalf("interpreter failed: %s", interpErr)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "pure_joss_string_predicates", stringUnits)
	if err != nil {
		t.Fatalf("native compiler failed: %v", err)
	}
	if nativeExit != 0 || strings.ReplaceAll(nativeOut, "\r\n", "\n") != strings.ReplaceAll(interpOut, "\r\n", "\n") {
		t.Fatalf("string predicate differential mismatch: interpreted=%q native=%q exit=%d", interpOut, nativeOut, nativeExit)
	}
}

func TestDifferential_Fase1LinearStdlibPerformance(t *testing.T) {
	const source = `
string $jsonIn = "{\"msg\":\"caf\\u00e9\\n\\t🙂\",\"num\":-42.5e1,\"items\":[" . str_repeat("\"ok\",", 149) . "\"ok\"]}"
mixed $decoded = json_decode($jsonIn)
print(is_map($decoded))
print($decoded["msg"])
print(count($decoded["items"]))
print($decoded["items"][149])
print(json_verify($jsonIn))
print(json_verify("{bad"))

string $md = "# Title\n\n---\n\n1. First item\n2. Second item\n\n| Col A | Col B |\n| :--- | ---: |\n| ` + "`code`" + ` | **bold** |\n"
string $html = Markdown::toHtml($md)
print(str_contains($html, "<h1"))
print(str_contains($html, "<hr"))
print(str_contains($html, "<ol>"))
print(str_contains($html, "<table>"))
print(str_contains($html, "<code>code</code>"))
print(str_contains($html, "<strong>bold</strong>"))

print(__joss_route_matches("/users/42/posts/hello-world", "/users/{id}/posts/{slug}"))
print(__joss_route_param("/users/42/posts/hello-world", "/users/{id}/posts/{slug}", 0))
print(__joss_route_param("/users/42/posts/hello-world", "/users/{id}/posts/{slug}", 1))

string $digest = sha256(str_repeat("joss-native-speed-", 50))
print(strlen($digest))
print($digest)
`
	p := parser.NewParser(parser.NewLexer(source))
	mainProgram := p.ParseProgram()
	if issues := p.Diagnostics(); len(issues) > 0 {
		t.Fatalf("parse failed: %v", issues)
	}
	units := append([]analyzer.SourceUnit{{Path: "main.joss", Program: mainProgram}}, std.GetStdlibUnits()...)
	prepared := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		t.Fatalf("analyze failed: %v", prepared.Diagnostics)
	}
	program, err := ir.LowerAndVerify(prepared, "fase1_linear_stdlib_perf", nil)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}
	outputPath := filepath.Join(t.TempDir(), "fase1_linear_stdlib_perf")
	if backend.HostTarget().OS == "windows" {
		outputPath += ".exe"
	}
	if _, err := backend.BuildProgram(program, backend.BuildOptions{Target: backend.HostTarget(), Backend: backend.BackendAuto, OutputPath: outputPath}); err != nil {
		t.Fatalf("native build failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	outBytes, err := exec.CommandContext(ctx, outputPath).CombinedOutput()
	if err != nil {
		t.Fatalf("native run failed: %v, output=%q", err, string(outBytes))
	}
	nativeOut := strings.TrimSpace(strings.ReplaceAll(string(outBytes), "\r\n", "\n"))
	wantOut := strings.Join([]string{
		"true",
		"café\n\t🙂",
		"150",
		"ok",
		"true",
		"false",
		"true",
		"true",
		"true",
		"true",
		"true",
		"true",
		"true",
		"42",
		"hello-world",
		"64",
		"b1249caa399cf2fcef6f69be1d39165982c576fdfcae551276cbbcf48a918d39",
	}, "\n")
	if nativeOut != wantOut {
		t.Fatalf("fase1 native output mismatch:\ngot:\n%s\nwant:\n%s", nativeOut, wantOut)
	}
}

func TestDifferential_ArrayKeyExists(t *testing.T) {
	const source = `
	var $values = {"present_null": null, "present_false": false, "present_zero": 0}
	print(array_key_exists("present_null", $values))
	print(array_key_exists("present_false", $values))
	print(array_key_exists("present_zero", $values))
	print(array_key_exists("missing", $values))
	`
	assertDifferential(t, "array_key_exists", source)
}

func TestDifferential_MapDeleteRemovesKeyFromMutableMap(t *testing.T) {
	const source = `
	var $values = {"remove": 1, "keep": 2}
	map_delete($values, "remove")
	print(array_key_exists("remove", $values))
	print(array_key_exists("keep", $values))
	print(count($values))
	`
	assertDifferential(t, "map_delete", source)
}

func TestDifferential_PureJossStringRandomLength(t *testing.T) {
	const source = `print(strlen(str_random(8))); print(strlen(str_random(0))); print(strlen(str_random(-2)));`
	var stringUnits []analyzer.SourceUnit
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/strings/strings.joss>" {
			stringUnits = append(stringUnits, unit)
		}
	}
	if len(stringUnits) != 1 {
		t.Fatalf("strings Standard Library modules embedded = %d, want 1", len(stringUnits))
	}
	interpOut, interpSuccess, interpErr := runInterpreter(t, source)
	if !interpSuccess {
		t.Fatalf("interpreter failed: %s", interpErr)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "pure_joss_str_random_length", stringUnits)
	if err != nil {
		t.Fatalf("native compiler failed: %v", err)
	}
	if nativeExit != 0 || strings.ReplaceAll(nativeOut, "\r\n", "\n") != strings.ReplaceAll(interpOut, "\r\n", "\n") {
		t.Fatalf("str_random differential mismatch: interpreted=%q native=%q exit=%d", interpOut, nativeOut, nativeExit)
	}
}

func TestDifferential_ClassesAndFields(t *testing.T) {
	source := `
		public class Persona {
			public string $nombre = "Joss";
			public int $edad = 30;
			public func celebrar(): int {
				$this->edad = $this->edad + 1;
				return $this->edad;
			}
		}

		var $p = new Persona();
		echo $p->nombre;
		echo $p->edad;
		int $nuevaEdad = $p->celebrar();
		echo $nuevaEdad;
	`
	assertDifferential(t, "class_properties_methods", source)
}

func TestDifferential_LogicalAndRelational(t *testing.T) {
	source := `
		int $x = 12;
		int $y = 3;
		int $c1 = ($x > 10 && $y < 5) ? 1 : 0;
		int $c2 = ($x < 5 || $y == 3) ? 1 : 0;
		int $c3 = (!($x == $y)) ? 1 : 0;
		int $c4 = ($x >= 12 && $y <= 3) ? 1 : 0;
		echo $c1;
		echo $c2;
		echo $c3;
		echo $c4;
	`
	assertDifferential(t, "logical_relational", source)
}

func TestDifferential_NestedFunctionCalls(t *testing.T) {
	source := `
		public func doubleVal(int $n): int {
			return $n * 2;
		}

		public func quadVal(int $n): int {
			return doubleVal(doubleVal($n));
		}

		echo quadVal(5);
	`
	assertDifferential(t, "nested_calls", source)
}

func TestDifferential_ArraysAndMaps(t *testing.T) {
	source := `
		var $arr = [10, 20, 30];
		echo $arr[0];
		echo $arr[1];
		echo $arr[2];

		$arr[1] = 99;
		echo $arr[1];

		var $map = {"clave": "valor", "otro": "mundo"};
		echo $map["clave"];
		echo $map["otro"];

		$map["clave"] = "nuevo";
		echo $map["clave"];
	`
	assertDifferential(t, "arrays_and_maps", source)
}

func TestDifferential_ClassMethodsAndSemanticBridge(t *testing.T) {
	source := `
		public class MathUtil {
			public static func add(int $a, int $b): int {
				return $a + $b;
			}
			public static func multiply(int $x, int $y): int {
				return $x * $y;
			}
		}

		int $s = MathUtil::add(15, 27);
		int $p = MathUtil::multiply(6, 7);
		echo $s;
		echo $p;
	`
	assertDifferential(t, "class_methods", source)
}

func TestDifferential_FeatureProbe_Spaceship(t *testing.T) {
	source := `
		public func compareNumbers(int $a, int $b): int {
			return $a <=> $b;
		}

		int $res1 = compareNumbers(15, 30);
		int $res2 = compareNumbers(42, 42);
		int $res3 = compareNumbers(100, 50);

		echo $res1;
		echo $res2;
		echo $res3;
	`
	assertDifferential(t, "feature_probe_spaceship", source)
}

func TestDifferential_CapabilityContract_DiagnosticFormatting(t *testing.T) {
	formatted := analyzer.FormatCapabilityError("DynamicClasses")
	if !strings.Contains(formatted, "JOSS-NATIVE-001") {
		t.Fatalf("expected JOSS-NATIVE-001 in formatted error, got:\n%s", formatted)
	}
	if !strings.Contains(formatted, "joss run") {
		t.Fatalf("expected alternative suggestion 'joss run', got:\n%s", formatted)
	}
	if !strings.Contains(formatted, "DynamicClasses") {
		t.Fatalf("expected feature name 'DynamicClasses', got:\n%s", formatted)
	}
}

func TestDifferential_FeatureProbe_Deep(t *testing.T) {
	source := `
		public class MathEngine {
			public static func power(int $base, int $exp): int {
				int $result = 1;
				int $i = 0;
				while ($i < $exp) {
					$result = $result * $base;
					$i = $i + 1;
				}
				return $result;
			}
		}

		public func evaluateComparison(int $val, int $target): int {
			int $sq = MathEngine::power($val, 2);
			int $cmp = $sq <=> $target;
			return $cmp;
		}

		int $t1 = evaluateComparison(3, 10);
		int $t2 = evaluateComparison(4, 16);
		int $t3 = evaluateComparison(5, 20);

		echo $t1;
		echo $t2;
		echo $t3;
	`
	assertDifferential(t, "feature_probe_deep", source)
}

func TestDifferential_AcceptanceFullParity(t *testing.T) {
	source := `
		public class Item {
			public string $title = "Default";
			public int $quantity = 1;

			public func totalCost(int $price): int {
				return $this->quantity * $price;
			}
		}

		public class Order {
			public string $customer = "Cliente";
			public int $status = 0;

			public func process(): string {
				$this->status = 1;
				return "Procesada";
			}
		}

		var $item = new Item();
		$item->title = "Laptop";
		$item->quantity = 3;

		int $cost = $item->totalCost(500);
		echo $item->title;
		echo $cost;

		var $order = new Order();
		string $res = $order->process();
		echo $res;
		echo $order->status;

		var $items = ["Laptop", "Mouse", "Teclado"];
		echo $items[0];
		echo $items[1];
		echo $items[2];

		$items[1] = "Monitor";
		echo $items[1];

		var $metadata = {"categoria": "Tech", "region": "LATAM"};
		echo $metadata["categoria"];
		echo $metadata["region"];

		$metadata["region"] = "Global";
		echo $metadata["region"];
	`
	assertDifferential(t, "acceptance_full_parity", source)
}

func TestDifferential_Interfaces(t *testing.T) {
	source := `
		public interface Greeter {
			public func greet(string $target): string;
		}

		public class SpanishGreeter implements Greeter {
			public func greet(string $target): string {
				return "Hola, " . $target;
			}
		}

		public class EnglishGreeter implements Greeter {
			public func greet(string $target): string {
				return "Hello, " . $target;
			}
		}

		var $g1 = new SpanishGreeter();
		var $g2 = new EnglishGreeter();
		echo $g1->greet("Mundo");
		echo $g2->greet("World");
	`
	assertDifferential(t, "interfaces_parity", source)
}

func TestDifferential_RegionPreservesRequestArena(t *testing.T) {
	source := `
private func requestedCapacity(): int {
	print("capacity")
	return 4096
}
private func visitRegions(bool $stop): void {
	region $outer(requestedCapacity()) {
		region $inner(4096) {
			string $scratch = str_repeat("b", 8192)
			($scratch == "") ? { throw "empty scratch" }
			($stop) ? { return }
		}
		print(Memory::arenaUsed() > 0)
	}
}
__joss_http_request_begin()
string $requestState = str_repeat("a", 8192)
print($requestState != "" && Memory::arenaUsed() > 0)
visitRegions(false)
visitRegions(true)
print(Memory::arenaUsed() > 0)
__joss_http_request_end()
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "request_regions.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	binary, buildOutput, err := wbBuildWithCLI(t, workDir, file, "request_regions", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, buildOutput)
	}
	for _, cmd := range []*exec.Cmd{exec.Command(joss, "run", file), exec.Command(binary)} {
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		if got := strings.Join(strings.Fields(string(out)), " "); err != nil || got != "true capacity true capacity true" {
			t.Fatalf("%v: output %q, error %v", cmd.Args, got, err)
		}
	}
}

func TestDifferential_Exceptions_TryCatch(t *testing.T) {
	source := `
		public func fail(): string {
			throw "boom";
		}

		public func computeSafe(int $val): string {
			try {
				guard ($val != 0) else {
					throw "cero no permitido";
				}
				return "safe";
			} catch ($e) {
				return "caught: " . $e;
			}
		}

		string $r1 = computeSafe(10);
		string $r2 = computeSafe(0);
		echo $r1;
		echo $r2;

		try {
			echo "intentando directo";
			throw "error directo";
			echo "nunca";
		} catch ($err) {
			echo "recuperado: " . $err;
		}
		int $continued = 0;
		try {
			guard ($r1 === "safe") else {
				throw "valid guard entered its failure block";
			}
			$continued = $continued + 1;
		} catch ($err) {
			echo $err;
		}
		try {
			throw "expected";
		} catch ($err) {
			guard ($err === "expected") else {
				throw "catch entered its guard failure block";
			}
			$continued = $continued + 1;
		}
		echo $continued;
		echo "continuando flujo";
	`
	assertDifferential(t, "exceptions_try_catch_parity", source)
}

func TestDifferential_ClosureLocalAfterEarlyReturn(t *testing.T) {
	const source = `public func choose(bool $cached, int $base): int {
    ($cached) ? {
        var $user = $base + 1
        return $user
    }
    var $callback = func(): int {
        var $user = $base + 2
        return $user
    }
    return $callback()
}
print(choose(true, 40))
print(choose(false, 40))`
	const want = "41 42"
	if out, ok, detail := runInterpreter(t, source); !ok || strings.Join(strings.Fields(out), " ") != want {
		t.Fatalf("core output %q, want %q (%s)", out, want, detail)
	}
	assertJITAndAOTOutput(t, buildJossCLIBinaryForTest(t), source, want)
}

func TestDifferential_ClosuresAndIndirectCalls(t *testing.T) {
	source := `
		public func applyTwice(mixed $fn, int $val): int {
			return $fn($fn($val));
		}

		var $double = func(int $x): int {
			return $x * 2;
		};

		int $r = applyTwice($double, 5);
		echo $r;
	`
	assertDifferential(t, "closures_indirect_parity", source)
}

func TestDifferential_CaptureSlotWrites(t *testing.T) {
	assertDifferential(t, "capture_slot_writes", `
public func makeCounter(int $start, int $step): mixed {
    string $label = "count"
    return func(): string {
        $start++
        $start++
        $start = $start + $step
        return $label . strval($start)
    }
}
mixed $a = makeCounter(1,3)
mixed $b = makeCounter(8,2)
string $first = $a()
string $other = $b()
string $second = $a()
guard ($first == "count6" && $other == "count12" && $second == "count11") : {
    throw "wrong closure state"
}
echo $second
`)
}

func TestDifferential_ClosureCaptureManyArgumentsAndTemporaries(t *testing.T) {
	source := `
public func weighted(int $p1, int $p2, int $p3, int $p4, int $p5, int $p6, int $p7, int $p8, int $p9, int $p10, int $p11, int $p12): int {
    return $p1 + $p2 * 10 + $p3 * 100 + $p4 * 1000 + $p5 * 10000 + $p6 * 100000 + $p7 * 1000000 + $p8 * 10000000 + $p9 * 100000000 + $p10 * 1000000000 + $p11 * 10000000000 + $p12 * 100000000000
}
public func makeCaptured(int $seed): mixed {
    int $first = $seed * 100
    int $second = $seed * 200
    string $label = "captured-" . strval($seed)
    return func(int $p1, int $p2, int $p3, int $p4, int $p5, int $p6, int $p7, int $p8, int $p9, int $p10, int $p11, int $p12): string {
        int $total = weighted($p1, $p2, $p3, $p4, $p5, $p6, $p7, $p8, $p9, $p10, $p11, $p12)
        return $label . ":" . strval($first + $second + $total)
    }
}
mixed $captured = makeCaptured(7)
string $one = $captured(1 + 0, 1 + 1, 1 + 2, 1 + 3, 1 + 4, 1 + 5, 1 + 6, 1 + 7, 1 + 8, 1 + 9, 1 + 10, 1 + 11)
string $two = $captured(2 + 0, 2 + 1, 2 + 2, 2 + 3, 2 + 4, 2 + 5, 2 + 6, 2 + 7, 2 + 8, 2 + 9, 2 + 10, 2 + 11)
guard ($one == "captured-7:1320987656421" && $two == "captured-7:1432098767532") : {
    throw "wrong captured arguments"
}
echo $one
echo $two
`
	assertDifferential(t, "closure_capture_many_args_temporaries", source)
}

func TestNativeAOT_StandaloneBinaryDoesNotContainASTInterpreter(t *testing.T) {
	source := `
		int $x = 10;
		int $y = 20;
		int $z = $x + $y;
		echo $z;
	`
	p := parser.NewParser(parser.NewLexer(source))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("parser errors: %v", p.Errors())
	}
	units := []analyzer.SourceUnit{{Path: "pure_aot_check.joss", Program: prog}}
	prep := analyzer.PrepareProgram(units, analyzer.NewEnvironment())
	if prep.HasErrors() {
		t.Fatalf("analyzer errors: %v", prep.Diagnostics)
	}
	lowerer := ir.NewLowerer(prep, nil)
	irProg, err := lowerer.LowerProgram("pure_aot_check")
	if err != nil {
		t.Fatalf("lowering failed: %v", err)
	}
	verifier := ir.NewVerifier()
	if err := verifier.Verify(irProg); err != nil {
		t.Fatalf("verification failed: %v", err)
	}

	tempDir := t.TempDir()
	outExe := filepath.Join(tempDir, "pure_aot_check.exe")
	res, err := backend.BuildProgram(irProg, backend.BuildOptions{
		OutputPath: outExe,
		Backend:    backend.BackendStandalone,
	})
	if err != nil {
		t.Fatalf("build failed: %v", err)
	}

	// Standalone inspection must describe the same target as the executable.
	standalone := backend.NewStandaloneBuilder()
	src := standalone.GenerateSource(irProg)
	if !strings.Contains(src, "; Target: "+res.Target.OS+"/"+res.Target.Arch+"\n") {
		t.Fatalf("missing native target in standalone listing: %.180s", src)
	}
	forbidden := []string{
		"github.com/jossecurity/joss/pkg/core",
		"github.com/jossecurity/joss/pkg/parser",
		"github.com/jossecurity/joss/pkg/analyzer",
		"ExecutePrepared",
		"evaluator",
	}
	for _, f := range forbidden {
		if strings.Contains(src, f) {
			t.Errorf("AOT standalone source contains forbidden interpreter dependency: %q", f)
		}
	}

	// Verify the executable runs independently and outputs 30
	cmd := exec.Command(res.OutputPath)
	outBytes, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("execution failed: %v", err)
	}
	outStr := strings.TrimSpace(string(outBytes))
	if outStr != "30" {
		t.Errorf("expected output 30, got %q", outStr)
	}
}

func TestDifferential_NativeBuiltins_MathAndCollections(t *testing.T) {
	source := `
		var $val1 = abs(-42);
		var $val2 = abs(17);
		int $m1 = min(15, 30);
		int $m2 = max(15, 30);
		int $iv = intval(123);
		int $b1 = boolval(1) ? 1 : 0;
		int $b2 = boolval(0) ? 1 : 0;

		var $arr = [10, 20, 30, 40];
		int $popped = array_pop($arr);

		echo $val1;
		echo $val2;
		echo $m1;
		echo $m2;
		echo $iv;
		echo $b1;
		echo $b2;
		echo $popped;
		echo count($arr);
	`
	assertDifferential(t, "native_builtins_math_colls", source)
}

func TestDifferential_PrimitiveMethods_ArrayStringMap(t *testing.T) {
	source := `
		var $nums = [5, 10, 15];
		echo $nums->length();
		echo $nums->count();

		var $nums2 = $nums->push(20);
		echo $nums2->length();
		echo $nums2[3];

		string $txt = "Joss Lang";
		echo strlen($txt);

		var $dict = {"alpha": 1, "beta": 2, "gamma": 3};
		echo $dict->length();
		echo $dict->count();
	`
	assertDifferential(t, "primitive_methods_asm", source)
}

func TestDifferential_Algorithms_SieveOfEratosthenes(t *testing.T) {
	source := `
		public func countPrimes(int $limit): int {
			var $isPrime = [];
			int $i = 0;
			while ($i <= $limit) {
				$isPrime = $isPrime->push(1);
				$i = $i + 1;
			}
			$isPrime[0] = 0;
			$isPrime[1] = 0;

			int $p = 2;
			while ($p * $p <= $limit) {
				int $v = $isPrime[$p];
				int $multiple = ($v == 1) ? ($p * $p) : ($limit + 1);
				while ($multiple <= $limit) {
					$isPrime[$multiple] = 0;
					$multiple = $multiple + $p;
				}
				$p = $p + 1;
			}

			int $count = 0;
			int $idx = 2;
			while ($idx <= $limit) {
				int $isP = $isPrime[$idx];
				$count = ($isP == 1) ? ($count + 1) : $count;
				$idx = $idx + 1;
			}
			return $count;
		}

		echo countPrimes(100);
		echo countPrimes(1000);
	`
	assertDifferential(t, "sieve_algorithm", source)
}

func TestDifferential_Algorithms_Quicksort(t *testing.T) {
	source := `
		public func partition(var $arr, int $low, int $high): int {
			int $pivot = $arr[$high];
			int $i = $low;
			int $j = $low;
			while ($j < $high) {
				int $val = $arr[$j];
				int $less = ($val <= $pivot) ? 1 : 0;
				int $tmp = $arr[$j];
				$arr[$j] = ($less == 1) ? $arr[$i] : $arr[$j];
				$arr[$i] = ($less == 1) ? $tmp : $arr[$i];
				$i = ($less == 1) ? ($i + 1) : $i;
				$j = $j + 1;
			}
			int $tmp2 = $arr[$i];
			$arr[$i] = $arr[$high];
			$arr[$high] = $tmp2;
			return $i;
		}

		public func quicksort(var $arr, int $low, int $high): int {
			guard ($low < $high) else {
				return 0;
			}
			int $pi = partition($arr, $low, $high);
			quicksort($arr, $low, $pi - 1);
			quicksort($arr, $pi + 1, $high);
			return 1;
		}

		var $items = [64, 25, 12, 22, 11, 90, 42, 1, 88, 55];
		int $len = $items->length();
		quicksort($items, 0, $len - 1);

		int $k = 0;
		while ($k < $len) {
			echo $items[$k];
			$k = $k + 1;
		}
	`
	assertDifferential(t, "quicksort_algorithm", source)
}

func TestDifferential_NativeCaseConversion(t *testing.T) {
	assertDifferential(t, "native_case_conversion", `
		public func printCase(mixed $text): void {
			echo strtolower($text);
			echo strtoupper($text);
		}
		echo strtolower("AbC 42");
		echo strtoupper("xYz 42");
		printCase("MiXeD 42");
	`)
}

func TestDifferential_MixedOrderingAndBooleanText(t *testing.T) {
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), `
public func order(mixed $left, mixed $right): int {
    return $left <=> $right
}
print(order(9007199254740993, 9007199254740992))
print(order(7, 7))
print(order(-2.5, -1))
print(order(3, 1.25))
print(order("zebra", "ant"))
print(order("abc", "abc"))
print(order(null, 1))
print(order(null, null))
print("ok=" . true)
print(strval(false))
`, "1 0 -1 1 1 0 -1 0 ok=true false")
}

func TestNativeMixedMapArithmeticAndComparison(t *testing.T) {
	assertDifferential(t, "mixed_map_arithmetic_and_comparison", `
		map<string, mixed> $m = {"page": 1, "total_pages": 1, "next": 2}
		echo ($m["page"] > 1)
		echo ($m["page"] < $m["total_pages"])
		echo ($m["page"] - 1)
		echo ($m["page"] + 1)
		echo ($m["next"] > 1)
	`)
}

func TestNativeAsyncAwaitBoxedMapAndCount(t *testing.T) {
	assertDifferential(t, "async_await_boxed_map_and_count", `
		var $m = {"a": 42}
		var $f = async { return $m }
		var $r = await($f)
		print(is_map($r))
		print(count($r))
		print(isset($r["a"]))
		print($r["a"])
	`)
}

func TestSelfHostVersionAndManifest(t *testing.T) {
	source := `
		print(JossVersion::fullVersion())
		print(JOSS_VERSION)
		map $m = BuildManifest::generate(
			"main.joss",
			"release",
			"windows",
			"amd64",
			"server",
			"build/app.exe",
			["main.joss", "routes.joss"],
			["unused.joss"],
			4096
		)
		print($m["compiler_version"])
		print($m["reachability"]["scanned_files"])
		print($m["reachability"]["included_files"])
		print($m["reachability"]["pruned_files"])
		string $json = BuildManifest::toJSON($m)
		print(str_contains($json, "main.joss"))
	`
	stdUnits := std.GetStdlibUnits()
	interpOut, ok, errInfo := runInterpreterWithUnits(t, source, stdUnits)
	if !ok {
		t.Fatalf("interpreter failed: %s", errInfo)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "selfhost_version_and_manifest", stdUnits)
	if err != nil || nativeExit != 0 {
		t.Fatalf("native failed (exit=%d, err=%v): %s", nativeExit, err, nativeOut)
	}
	normInterp := strings.ReplaceAll(strings.TrimSpace(interpOut), "\r\n", "\n")
	normNative := strings.ReplaceAll(strings.TrimSpace(nativeOut), "\r\n", "\n")
	if normInterp != normNative {
		t.Fatalf("differential mismatch:\ninterp:\n%s\nnative:\n%s", normInterp, normNative)
	}
	wantPrefix := fmt.Sprintf("%s %s (native)\n%s\n%s\n",
		std.CompilerName(), std.CompilerVersion(), std.CompilerVersion(), std.CompilerVersion())
	if !strings.HasPrefix(normNative, wantPrefix) {
		t.Fatalf("version and manifest output = %q, want prefix %q", normNative, wantPrefix)
	}
}

func TestSelfHostViewVFSAndTester(t *testing.T) {
	source := `
		string $tpl = "<h1>{{ $title }}</h1>@if($show)<p>{!! $raw !!}</p>@endif<footer>@yield(\"foot\")</footer>"
		string $rendered = JossViewTemplate::render($tpl, {
			"title": "<Joss>",
			"show": true,
			"raw": "<b>ok</b>",
			"__section_foot": "v1"
		})
		print(str_contains($rendered, "&lt;Joss&gt;"))
		print(str_contains($rendered, "<b>ok</b>"))
		print(str_contains($rendered, "<footer>v1</footer>"))
		array $dirs = JossViewTemplate::extractDirectives($tpl)
		print(count($dirs))

		JossVFS $vfs = new JossVFS()
		$vfs->put("css/app.css", "body{}")
		print($vfs->has("css/app.css"))
		print($vfs->get("css/app.css"))
		print($vfs->count())
		print($vfs->delete("css/app.css"))
		print($vfs->count())

		map $res = JossTestRunner::runSuite("core", [
			{"name": "t1", "ok": true},
			{"name": "t2", "ok": true},
			{"name": "skip_me", "ok": false}
		], "t")
		print($res["total"])
		print($res["passed"])
		print($res["status"])
	`
	stdUnits := std.GetStdlibUnits()
	interpOut, ok, errInfo := runInterpreterWithUnits(t, source, stdUnits)
	if !ok {
		t.Fatalf("interpreter failed: %s", errInfo)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "selfhost_view_vfs_tester", stdUnits)
	if err != nil || nativeExit != 0 {
		t.Fatalf("native failed (exit=%d, err=%v): %s", nativeExit, err, nativeOut)
	}
	normInterp := strings.ReplaceAll(strings.TrimSpace(interpOut), "\r\n", "\n")
	normNative := strings.ReplaceAll(strings.TrimSpace(nativeOut), "\r\n", "\n")
	if normInterp != normNative {
		t.Fatalf("differential mismatch:\ninterp:\n%s\nnative:\n%s", normInterp, normNative)
	}
}

func TestSelfHostCatalogAndStage2CLI(t *testing.T) {
	source := `
		map $cat = JossCatalog::summary()
		print($cat["backend"])
		print($cat["primitive_count"])
		Stage2CLI $cli = new Stage2CLI()
		print(str_contains($cli->dispatch("full-version", ""), JOSS_VERSION))
		print(str_contains($cli->dispatch("catalog", ""), "native"))
		print(str_contains($cli->dispatch("test", "print(1)"), "PASS"))
		print(str_contains($cli->dispatch("view-directives", "@if($a)@endif"), "@if"))
	`
	stdUnits := std.GetStdlibUnits()
	interpOut, ok, errInfo := runInterpreterWithUnits(t, source, stdUnits)
	if !ok {
		t.Fatalf("interpreter failed: %s", errInfo)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "selfhost_catalog_cli", stdUnits)
	if err != nil || nativeExit != 0 {
		t.Fatalf("native failed (exit=%d, err=%v): %s", nativeExit, err, nativeOut)
	}
	normInterp := strings.ReplaceAll(strings.TrimSpace(interpOut), "\r\n", "\n")
	normNative := strings.ReplaceAll(strings.TrimSpace(nativeOut), "\r\n", "\n")
	if normInterp != normNative {
		t.Fatalf("differential mismatch:\ninterp:\n%s\nnative:\n%s", normInterp, normNative)
	}
}

func TestSelfHostFormatterLinterFixer(t *testing.T) {
	source := `
		string $sample = "public func demo() {\nlet $x = nil\nprint(\"let nil\")\n}\n"
		string $formatted = JossFormatter::format($sample)
		print(str_contains($formatted, "    let $x = nil"))
		array $diags = JossLinter::lint("demo.joss", $sample)
		print(count($diags))
		map $fixed = JossFixer::fix($sample)
		print($fixed["changes"])
		string $fixedSrc = strval($fixed["source"])
		print(str_contains($fixedSrc, "    var $x = nil"))
		print(str_contains($fixedSrc, "\"let nil\""))
		Stage2CLI $cli = new Stage2CLI()
		print(str_contains($cli->dispatch("format", $sample), "    let $x = nil"))
		print(str_contains($cli->dispatch("lint", $sample), "JOSS-LINT-001"))
		print(str_contains($cli->dispatch("fix", $sample), "var $x = nil"))
	`
	stdUnits := std.GetStdlibUnits()
	interpOut, ok, errInfo := runInterpreterWithUnits(t, source, stdUnits)
	if !ok {
		t.Fatalf("interpreter failed: %s", errInfo)
	}
	nativeOut, nativeExit, err := compileAndRunNativeWithUnits(t, source, "selfhost_formatter_linter_fixer", stdUnits)
	if err != nil || nativeExit != 0 {
		t.Fatalf("native failed (exit=%d, err=%v): %s", nativeExit, err, nativeOut)
	}
	normInterp := strings.ReplaceAll(strings.TrimSpace(interpOut), "\r\n", "\n")
	normNative := strings.ReplaceAll(strings.TrimSpace(nativeOut), "\r\n", "\n")
	if normInterp != normNative {
		t.Fatalf("differential mismatch:\ninterp:\n%s\nnative:\n%s", normInterp, normNative)
	}
}

func TestDifferential_ExactDecimalArithmetic(t *testing.T) {
	source := `
JossDecimalParts $a = JossDecimalArithmetic::parse("0.1")
JossDecimalParts $b = JossDecimalArithmetic::parse("0.2")
JossDecimalParts $large = JossDecimalArithmetic::parse("9223372036854775808.01")
JossDecimalParts $negative = JossDecimalArithmetic::parse("-10.50")
JossDecimalParts $three = JossDecimalArithmetic::parse("3")
print(JossDecimalArithmetic::format(JossDecimalArithmetic::add($a, $b, false)))
print(JossDecimalArithmetic::format(JossDecimalArithmetic::add($large, $a, true)))
print(JossDecimalArithmetic::format(JossDecimalArithmetic::multiply($large, $b)))
print(JossDecimalArithmetic::format(JossDecimalArithmetic::divide($a, $three, false)))
print(JossDecimalArithmetic::format(JossDecimalArithmetic::divide($negative, $three, true)))
print(JossDecimalArithmetic::format(JossDecimalArithmetic::parse("1.2345e-40")))
print(JossDecimalArithmetic::compare($negative, $a))

public func roundTrip(decimal $value): decimal { return $value; }
public class DecimalConfig { public static decimal $rate = 0.125m; }
decimal $literal = 9223372036854775808.01m;
decimal $promoted = 3;
print(roundTrip(0.1m + 0.2m));
print($literal - 0.1m);
print($literal * 0.2m);
print(0.1m / $promoted);
print(-10.50m % 3);
print(decimal("1.2345e-40"));
print(-10.50m <=> 0.1m);
print(0.1m + 0.2m === 0.3m);
print(1m === 1);
mixed $dynamic = $literal;
print($dynamic);
print($dynamic === 9223372036854775808.01m);
print($dynamic === "9223372036854775808.01");
print(is_decimal($dynamic));
mixed $zero = 0.0m;
print(boolval($zero));
print($zero is decimal);
print(0 is decimal);
array<decimal> $typed = [0.1m, 0.2m];
print($typed[0] + $typed[1]);
map<string, decimal> $mapped = {"amount": 0.1m};
print($mapped["amount"] + 0.2m);
print($dynamic + 0.99m);
mixed $increment = 0.99m;
print($dynamic + $increment);
mixed $integer = 2;
mixed $decimalTwo = 2m;
print($integer == $decimalTwo);
print($integer === $decimalTwo);
print($integer + $integer);
print(match ($dynamic) { "9223372036854775808.01" => "text", 9223372036854775808.01m => "decimal", default => "missing" });
print(sum([0.10m, 0.20m, 1, 2.70m]));
print(sum($typed));
print(sum([1, 2, 3]));
print(sum([0.25, 0.75]) === 1.0);
print(intval(-9223372036854775808.9m) === -9223372036854775807 - 1);
mixed $fraction = -41.99m;
print(intval($fraction) === -41);
try {
    print(intval($dynamic));
} catch ($error) {
    print(str_contains(strval($error), "JOSS-ARITH-001"));
}
float $binary = 0.10000000000000002;
mixed $mixedFloat = -1.0000000000000002;
print(decimal($binary));
print(decimal($mixedFloat));
print(decimal(true));
print(decimal(null));
print(DecimalConfig::$rate);
print(floatval(0.1m) === 0.1);
mixed $quarter = 0.25m;
print(floatval($quarter) === 0.25);
print(floatval(decimal("1.00000000000000011102230246251565404236316680908203125")) === 1.0);
print(decimal(floatval(decimal("1e200"))) === decimal("1e200"));
try {
    print(floatval(decimal("1e400")));
} catch ($error) {
    print(str_contains(strval($error), "JOSS-ARITH-001"));
}
try {
    print(decimal("1e"));
} catch ($error) {
    print(str_contains(strval($error), "JOSS-DECIMAL-001"));
}
print(json_encode({"a": [$dynamic, $typed], "z": $zero}));
`
	a := decimal.RequireFromString("0.1")
	b := decimal.RequireFromString("0.2")
	large := decimal.RequireFromString("9223372036854775808.01")
	negative := decimal.RequireFromString("-10.50")
	three := decimal.NewFromInt(3)
	want := strings.Join([]string{
		a.Add(b).String(),
		large.Sub(a).String(),
		large.Mul(b).String(),
		a.Div(three).String(),
		negative.Mod(three).String(),
		decimal.RequireFromString("1.2345e-40").String(),
		"-1",
	}, "\n")
	want += "\n" + want + "\ntrue\nfalse"
	want += "\n" + large.String() + "\ntrue\nfalse\ntrue\nfalse\ntrue\nfalse\n0.3\n0.3\n9223372036854775809\n9223372036854775809\ntrue\nfalse\n4\ndecimal\n4\n0.3\n6\ntrue\ntrue\ntrue\ntrue"
	want += "\n" + decimal.NewFromFloat(0.10000000000000002).String()
	want += "\n" + decimal.NewFromFloat(-1.0000000000000002).String() + "\n1\n0\n0.125\ntrue\ntrue\ntrue\ntrue\ntrue\ntrue"
	want += "\n" + `{"a":["9223372036854775808.01",["0.1","0.2"]],"z":"0"}`
	for _, number := range []float64{math.SmallestNonzeroFloat64, math.SmallestNonzeroFloat64 * 2, 2.2250738585072014e-308, math.MaxFloat64, 1.234567890123456e35} {
		source += fmt.Sprintf("\nprint(JossDecimalArithmetic::format(JossDecimalArithmetic::fromFloatBits(%d)));", math.Float64bits(number))
		want += "\n" + decimal.NewFromFloat(number).String()
	}

	workDir := t.TempDir()
	file := filepath.Join(workDir, "decimal_arithmetic_core.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	binary, buildOutput, err := wbBuildWithCLI(t, workDir, file, "decimal_arithmetic_core", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, buildOutput)
	}
	for _, cmd := range []*exec.Cmd{exec.Command(wbBuildJossCLI(t), "run", file), exec.Command(binary)} {
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")); err != nil || got != want {
			t.Fatalf("%v: output %q, error %v, want %q", cmd.Args, got, err, want)
		}
	}
}

func TestDifferential_AwaitPreservesStrictResultTypes(t *testing.T) {
	source := `
var $boolTask = async { return true }
var $falseTask = async { return false }
var $intTask = async { return 1 }
var $floatTask = async { return 1.5 }
var $decimalTask = async { return 0.1m + 0.2m }
var $nullTask = async { return null }
mixed $flag = await($boolTask)
print($flag === true && $flag !== 1)
print(await($falseTask) === false)
print(await($intTask) === 1)
print(await($floatTask) === 1.5)
print(await($decimalTask) === 0.3m)
print(await($nullTask) === null)
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "async_types.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	binary, buildOutput, err := wbBuildWithCLI(t, workDir, file, "async_types", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, buildOutput)
	}
	for _, cmd := range []*exec.Cmd{exec.Command(joss, "run", file), exec.Command(binary)} {
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		want := "true\ntrue\ntrue\ntrue\ntrue\ntrue"
		if got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")); err != nil || got != want {
			t.Fatalf("%v: output %q, error %v, want %q", cmd.Args, got, err, want)
		}
	}
}

func TestDifferential_ChannelRequestPublication(t *testing.T) {
	const source = `
private func publish(mixed $channel, int $id): void {
    __joss_http_request_begin()
    send($channel, "request:" . strval($id))
    __joss_http_request_end()
}
var $buffer = make_chan(2)
publish($buffer, 359)
publish($buffer, 461)
Memory::gcCollect()
print(recv($buffer))
print(recv($buffer))
close($buffer)
print(recv($buffer) === null)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "request:359 request:461 true")
}

func TestDifferential_ChannelBufferedSelect(t *testing.T) {
	const source = `
var $buffer = make_chan(1)
select {
    case recv($buffer): print(false)
    default: print(true)
}
select {
    case send($buffer, 71): print(true)
}
select {
    case $value = recv($buffer): print($value === 71)
}
close($buffer)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true true")
}

func TestDifferential_NativeChannelLifecycle(t *testing.T) {
	const source = `
private func publishRequestValue(mixed $channel, int $id): void {
    __joss_http_request_begin()
    send($channel, "request:" . strval($id))
    __joss_http_request_end()
}

var $buffer = make_chan(2)
send($buffer, 0.3m)
send($buffer, false)
close($buffer)
print(recv($buffer) === 0.3m && recv($buffer) === false && recv($buffer) === null)

var $handoff = make_chan()
var $sender = async {
    send($handoff, "ready")
    return true
}
print(recv($handoff) === "ready" && await($sender) === true)

var $parked = make_chan()
var $reader = async {
    string $saved = "live:" . strval(719)
    return recv($parked) === null && $saved === "live:719"
}
int $attempts = 0
while (Memory::gcStats()["parked_threads"] == 0 && $attempts < 1000) {
    usleep(1000)
    $attempts = $attempts + 1
}
print(Memory::gcStats()["parked_threads"] == 1)
int $before = Memory::gcStats()["collections"]
Memory::gcCollect()
print(Memory::gcStats()["collections"] > $before)
close($parked)
print(await($reader) === true)

var $blocked = make_chan(1)
send($blocked, 71)
var $writer = async {
    try {
        send($blocked, 99)
        return false
    } catch ($error) {
        return str_contains(strval($error), "JOSS-CHANNEL-001")
    }
}
$attempts = 0
while (Memory::gcStats()["parked_threads"] == 0 && $attempts < 1000) {
    usleep(1000)
    $attempts = $attempts + 1
}
print(Memory::gcStats()["parked_threads"] == 1)
close($blocked)
print(recv($blocked) === 71 && recv($blocked) === null && await($writer) === true)

try {
    close($blocked)
    print(false)
} catch ($error) {
    print(str_contains(strval($error), "JOSS-CHANNEL-001"))
}
try {
    make_chan(-1)
    print(false)
} catch ($error) {
    print(str_contains(strval($error), "JOSS-CHANNEL-002"))
}

var $persistent = make_chan(1)
publishRequestValue($persistent, 359)
Memory::gcCollect()
print(recv($persistent) === "request:359")
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "native_channels.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	binary, output, err := wbBuildWithCLI(t, workDir, file, "native_channels", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	want := strings.TrimSpace(strings.Repeat("true\n", 10))
	for _, cmd := range []*exec.Cmd{exec.CommandContext(ctx, joss, "run", file), exec.CommandContext(ctx, binary)} {
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")); err != nil || got != want {
			t.Fatalf("%v: output %q, error %v, want %q", cmd.Args, got, err, want)
		}
	}
}

func TestDifferential_WorkerNestedClosureIsolation(t *testing.T) {
	const source = `
private func evaluate(int $base): int {
    var $inner = func(int $increment): int {
        return $base + $increment
    }
    var $outer = func(): int {
        int $sum = 0
        int $i = 0
        while ($i < 50) {
            $sum = $sum + $inner($i)
            $i = $i + 1
        }
        return $sum + $base
    }
    return $outer()
}
var $a = async { return evaluate(10) }
var $b = async { return evaluate(100) }
print(await($a))
print(await($b))
print(evaluate(1))
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "1735 6325 1276")
}

func TestDifferential_ActiveTaskCount(t *testing.T) {
	const source = `
var $ready = make_chan(1)
var $release = make_chan(1)
var $worker = async {
    send($ready, true)
    recv($release)
    return true
}
recv($ready)
var $busy = Memory::gcStats()
print($busy["active_threads"] === 1)
send($release, true)
print(await($worker))
var $idle = Memory::gcStats()
print($idle["active_threads"] === 0)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true true")
}

func TestDifferential_NativeChannelForeach(t *testing.T) {
	const source = `
private func consume(mixed $items): string {
    string $result = ""
    foreach ($items as $key => $value) {
        ($key === 1) ? { continue }
        $result = $result . strval($key) . ":" . (($value === null) ? "null" : strval($value)) . "|"
    }
    return $result
}
var $channel = make_chan(1)
var $producer = async {
    send($channel, null)
    send($channel, "skip")
    send($channel, 0.3m)
    close($channel)
    return true
}
print(consume($channel))
print(await($producer))
print(consume(["a", "b", "c"]))
print(consume({"k": "v"}))

channel<int> $typed = make_chan(2)
send($typed, 10)
send($typed, 20)
close($typed)
foreach ($typed as $item) {
    print($item === 10)
    break
}
print(recv($typed) === 20)
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "channel_foreach.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	binary, output, err := wbBuildWithCLI(t, workDir, file, "channel_foreach", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	const want = "0:null|2:0.3|\ntrue\n0:a|2:c|\nk:v|\ntrue\ntrue"
	for _, cmd := range []*exec.Cmd{exec.CommandContext(ctx, joss, "run", file), exec.CommandContext(ctx, binary)} {
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")); err != nil || got != want {
			t.Fatalf("%v: output %q, error %v, want %q", cmd.Args, got, err, want)
		}
	}
}

func TestDifferential_NullAndStrictTypeIdentity(t *testing.T) {
	source := `
public func absent(): int? { return null; }
public func maybe(bool $present): int? { return $present ? 0 : null; }
public func identity(int? $value): int? { return $value; }
public func flag(): bool? { return false; }
public func fallback(bool? $value): bool { return $value ?? true; }
public func next(int? $value): int {
    guard ($value !== null) : { return -1; }
    return $value + 1;
}

public func finish(): void { return; }
finish();
mixed $zero = 0;
mixed $empty = [];
mixed $flag = false;
mixed $absent = absent();
print(0 === []);
print($zero === $empty);
print($flag === $zero);
print($absent === $zero);
print($absent === null);
print(identity(maybe(true)) === 0);
print(identity(maybe(false)) === null);
print(flag() === false);
print(flag() === null);
print((identity(null) ?? 9) === 9);
print((identity(0) ?? 9) === 0);
print(fallback(false) === false);
print(fallback(null) === true);
print(next(null) === -1);
print(next(0) === 1);
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "null_identity.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	want := "false\nfalse\nfalse\nfalse\ntrue\ntrue\ntrue\ntrue\nfalse\ntrue\ntrue\ntrue\ntrue\ntrue\ntrue"
	joss := wbBuildJossCLI(t)
	assertOutput := func(mode string, cmd *exec.Cmd) {
		t.Helper()
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")); err != nil || got != want {
			t.Fatalf("%s: output %q, error %v, want %q", mode, got, err, want)
		}
	}
	assertOutput("JIT", exec.Command(joss, "run", file))
	binary, buildOutput, err := wbBuildWithCLI(t, workDir, file, "null_identity", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, buildOutput)
	}
	assertOutput("AOT", exec.Command(binary))

	for _, source := range []string{"print(nil);", "public func broken(): int { return; }"} {
		if err := os.WriteFile(file, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"run", "build"} {
			cmd := exec.Command(joss, mode, file)
			cmd.Dir = workDir
			out, err := cmd.CombinedOutput()
			expected := "JOSS-SYM-001"
			if strings.Contains(source, "return") {
				expected = "JOSS-TYPE-008"
			}
			if err == nil || !strings.Contains(string(out), expected) {
				t.Fatalf("%s %q: wanted %s and nonzero exit, got %v\n%s", mode, source, expected, err, out)
			}
		}
	}
}

func TestDifferential_NativeChannelSelect(t *testing.T) {
	const source = `
var $buffer = make_chan(1)
select {
    case recv($buffer): print(false)
    default: print(true)
}

select {
    case send($buffer, 0.3m): print(true)
}
select {
    case $decimal = recv($buffer): print($decimal === 0.3m)
}

var $a = make_chan()
var $b = make_chan()
var $receiver = async {
    select {
        case recv($a): return false
        case $message = recv($b): return $message === null
    }
}
int $attempts = 0
while (Memory::gcStats()["parked_threads"] == 0 && $attempts < 1000) {
    usleep(1000)
    $attempts = $attempts + 1
}
int $before = Memory::gcStats()["collections"]
Memory::gcCollect()
print(Memory::gcStats()["collections"] > $before)
select {
    case send($b, null): print(true)
}
print(await($receiver) === true)
select {
    case send($a, 7): print(false)
    default: print(true)
}

var $closed = make_chan()
var $writer = async {
    try {
        select {
            case send($closed, "pending"): return false
        }
    } catch ($err) {
        return str_contains(strval($err), "JOSS-CHANNEL-001")
    }
}
$attempts = 0
while (Memory::gcStats()["parked_threads"] == 0 && $attempts < 1000) {
    usleep(1000)
    $attempts = $attempts + 1
}
print(Memory::gcStats()["parked_threads"] == 1)
close($closed)
print(await($writer) === true)
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "channel_select.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	binary, output, err := wbBuildWithCLI(t, workDir, file, "channel_select", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	want := strings.TrimSpace(strings.Repeat("true\n", 9))
	for _, cmd := range []*exec.Cmd{exec.CommandContext(ctx, joss, "run", file), exec.CommandContext(ctx, binary)} {
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")); err != nil || got != want {
			t.Fatalf("%v: output %q, error %v, want %q", cmd.Args, got, err, want)
		}
	}
}

func TestDifferential_NativeFutureReleasesCaptures(t *testing.T) {
	const source = `
private func makeTask(bool $fail): mixed {
    string $body = str_repeat("x", 2097152)
    return async {
        int $size = strlen($body)
        ($fail) ? { throw {"size": $size} }
        return {"size": $size}
    }
}
private func observe(mixed $task, bool $fail): bool {
    try {
        mixed $value = await($task)
        return !$fail && $value["size"] == 2097152
    } catch ($err) {
        mixed $failure = $err
        return $fail && $failure["size"] == 2097152
    }
}
var $ok = makeTask(false)
var $bad = makeTask(true)
print(observe($ok, false))
print(observe($bad, true))
Memory::gcCollect()
print(Memory::gcStats()["bytes_live"] < 2097152)
print(observe($ok, false))
print(observe($bad, true))
`
	checkFutureLifetime(t, source, strings.Repeat("true\n", 5))
}

func TestDifferential_NativeFutureCollectionAfterAwait(t *testing.T) {
	const source = `
__joss_http_request_begin()
string $body = str_repeat("a", 25)
int $length = strlen($body)
__joss_http_request_end()
int $i = 0
while ($i < 128) {
    var $future = async { return 1 }
    int $result = intval(await($future))
    int $before = Memory::gcStats()["collections"]
    Memory::gcCollect()
    ($length != 25 || $result != 1 || Memory::gcStats()["collections"] <= $before) ? {
        throw "GC unavailable after await"
    }
    $i++
}
print($i)
`
	checkFutureLifetime(t, source, "128\n")
}

func checkFutureLifetime(t *testing.T, source, want string) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "future_collect.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	bin, output, err := wbBuildWithCLI(t, dir, file, "future_collect", "native")
	if err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	for _, args := range [][]string{{wbBuildJossCLI(t), "run", file, "--no-watch"}, {bin}} {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir = dir
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		cancel()
		if err != nil || string(out) != want || stderr.Len() != 0 {
			t.Fatalf("%v: stdout=%q stderr=%q err=%v", args, out, stderr.String(), err)
		}
	}
}

// A worker may finish with an open request. Both a second waiter and the
// original caller must be able to traverse the result after arena reuse.
func TestDifferential_NativeFutureKeepsRequestResult(t *testing.T) {
	const source = `
private func checkResult(mixed $task): bool {
    mixed $value = await($task)
    return $value["code"] === 42 && $value["body"] === str_repeat("result", 20000)
}
var $task = async {
    __joss_http_request_begin()
    string $body = str_repeat("result", 20000)
    return {"code": 42, "body": $body}
}
var $other = async { return checkResult($task) }
print(await($other) === true)
var $reuse = async {
    __joss_http_request_begin()
    int $size = strlen(str_repeat("second", 20000))
    __joss_http_request_end()
    return $size
}
print(await($reuse) === 120000)
Memory::gcCollect()
print(checkResult($task))
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true true")
}

func TestDifferential_NativeFutureRethrowsAtAwait(t *testing.T) {
	const source = `
private func observe(mixed $task): bool {
    try {
        await($task)
    } catch ($failure) {
        mixed $details = $failure
        return $details["code"] === 42 && $details["message"] === "worker-failure"
    }
    return false
}

var $task = async {
    __joss_http_request_begin()
    string $reason = "worker" . "-failure"
    throw {"code": 42, "message": $reason}
}
var $other = async { return observe($task) }
print(await($other) === true)
Memory::gcCollect()
print(observe($task))
print(observe($task))
print(await(async { return 7 }) === 7)
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "future_throw.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	binary, output, err := wbBuildWithCLI(t, workDir, file, "future_throw", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	for _, args := range [][]string{{joss, "run", file}, {binary}} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		cancel()
		const want = "true\ntrue\ntrue\ntrue\n"
		if got := strings.ReplaceAll(string(out), "\r\n", "\n"); err != nil || got != want {
			t.Fatalf("%v: output %q, error %v, want %q", args, got, err, want)
		}
	}
}

func TestDifferential_HeadRoute(t *testing.T) {
	const source = `Router::head("/head", func(): string { return "pong" })
public func main(): int {
    print(__joss_http_dispatch("HEAD", "/head", {}, {}, ""))
    return 0
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "pong")
}

func TestDifferential_CancelWithoutWorker(t *testing.T) {
	const source = `public func main(): int {
    check_cancellation()
    try { cancel(42) } catch ($e) { print(strval($e)) }
    return 0
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "JOSS-TYPE-002: cancel expects a Future")
}

func TestDifferential_NativeFutureCancellation(t *testing.T) {
	const source = `
var $started = make_chan()
var $task = async {
    send($started, true)
    while (true) {
        check_cancellation()
        usleep(1000)
    }
}

print(recv($started) === true)
cancel($task)
cancel($task)
try {
    await($task)
    print(false)
} catch ($error) {
    print(strval($error) === "ExecutionCancelled: task cancelled")
}
try {
    mixed $invalid = 4294967296
    cancel($invalid)
    print(false)
} catch ($error) {
    print(str_contains(strval($error), "cancel expects a Future"))
}
check_cancellation()
print(await(async { return 7 }) === 7)

private func waitParked(): bool {
    int $tries = 0
    while (Memory::gcStats()["parked_threads"] == 0 && $tries < 1000) {
        usleep(1000)
        $tries = $tries + 1
    }
    return Memory::gcStats()["parked_threads"] == 1
}
private func awaitCancelled(mixed $task): bool {
    try {
        await($task)
    } catch ($error) {
        return strval($error) === "ExecutionCancelled: task cancelled"
    }
    return false
}

var $channel = make_chan()
var $writer = async { send($channel, 31) }
print(waitParked())
cancel($writer)
print(awaitCancelled($writer))
select {
    case recv($channel): print(false)
    default: print(true)
}
var $other = make_chan()
var $receiver = async {
    select {
        case recv($channel): print(false)
        case send($other, 42): print(false)
    }
}
print(waitParked())
cancel($receiver)
print(awaitCancelled($receiver))
select {
    case send($channel, 1): print(false)
    case recv($other): print(false)
    default: print(true)
}
var $plain = async { recv($channel) }
print(waitParked())
cancel($plain)
print(awaitCancelled($plain))

var $release = make_chan()
var $target = async { return recv($release) }
var $first = async { return await($target) }
var $second = async { return await($target) }
int $attempts = 0
while (Memory::gcStats()["parked_threads"] < 3 && $attempts < 1000) {
    usleep(1000)
    $attempts = $attempts + 1
}
print(Memory::gcStats()["parked_threads"] == 3)
Memory::gcCollect()
cancel($first)
print(awaitCancelled($first))
send($release, 17)
print(await($target) === 17 && await($second) === 17)
print(Memory::gcStats()["thread_handles"] == 0)

var $seconds = async { sleep(30); return false }
print(waitParked())
cancel($seconds)
print(awaitCancelled($seconds))
var $micros = async { usleep(30000000); return false }
print(waitParked())
cancel($micros)
print(awaitCancelled($micros))
var $timeout = async {
    int $start = time()
    usleep(1100000)
    return time() > $start
}
print(await($timeout) === true)
print(Memory::gcStats()["thread_handles"] == 0)
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "future_cancel.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	binary, output, err := wbBuildWithCLI(t, workDir, file, "future_cancel", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	for _, args := range [][]string{{joss, "run", file}, {binary}} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Dir = workDir
		out, err := cmd.CombinedOutput()
		cancel()
		want := strings.Repeat("true\n", 22)
		if got := strings.ReplaceAll(string(out), "\r\n", "\n"); err != nil || got != want {
			t.Fatalf("%v: output %q, error %v, want %q", args, got, err, want)
		}
	}
}

// Exercise the first wait immediately after discarding a large temporary.
// An extra allocation before sleeping could mask an old pointer in the frame.
func TestDifferential_ParkedStackHomes(t *testing.T) {
	const source = `private func discard(): int {
    string $body = str_repeat("x", 2097152)
    return strlen($body)
}
var $task = async {
    int $count = discard()
    usleep(1200000)
    return $count
}
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 1 && $tries < 500) {
    usleep(1000)
    $tries = $tries + 1
}
int $before = Memory::gcStats()["collections"]
Memory::gcCollect()
var $snapshot = Memory::gcStats()
print($snapshot["parked_threads"] == 1 && $snapshot["collections"] > $before)
print($snapshot["bytes_live"] < 2097152)
($snapshot["bytes_live"] >= 2097152) ? {
    cerr("parked live bytes=" . strval($snapshot["bytes_live"]) . " collections=" . strval($snapshot["collections"]) . " workers=" . strval($snapshot["parked_threads"]))
}
print(intval(await($task)) == 2097152)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true true")
}

// A worker that has moved on to a second payload must not keep a discarded
// exception alive in its parked context. A catch still in use must survive GC.
func TestDifferential_ParkedExceptionLifetime(t *testing.T) {
	const source = `private func discard(): int {
    try {
        throw str_repeat("x", 2097152)
    } catch ($message) {
        return strlen($message)
    }
}
var $task = async {
    int $count = discard()
    string $other = str_repeat("z", 32768)
    $count = $count + strlen($other) - 32768
    usleep(1200000)
    return $count
}
int $tries = 0
while (Memory::gcStats()["parked_threads"] != 1 && $tries < 500) {
    usleep(1000)
    $tries = $tries + 1
}
int $before = Memory::gcStats()["collections"]
Memory::gcCollect()
var $snapshot = Memory::gcStats()
print($snapshot["parked_threads"] == 1 && $snapshot["collections"] > $before)
print($snapshot["bytes_live"] < 2097152)
($snapshot["bytes_live"] >= 2097152) ? {
    cerr("parked live bytes=" . strval($snapshot["bytes_live"]) . " collections=" . strval($snapshot["collections"]) . " workers=" . strval($snapshot["parked_threads"]))
}
print(intval(await($task)) == 2097152)
private func rethrow(): void {
    try {
        throw str_repeat("live", 16384)
    } catch ($kept) {
        Memory::gcCollect()
        throw $kept
    }
}
try { rethrow() } catch ($outer) {
    print($outer == str_repeat("live", 16384))
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true true true")
}

func TestDifferential_AutomaticLoopGC(t *testing.T) {
	const source = `private func churn(int $n): int {
    string $temp = str_repeat("x", 8192)
    return strlen($temp) + $n
}
string $keep = str_repeat("a", 8200)
int $n = 0
int $sum = 0
int $before = Memory::gcStats()["collections"]
while ($n < 512) {
    $sum = $sum + churn(0)
    $n = $n + 1
    continue
}
var $after = Memory::gcStats()
print($after["collections"] > $before && $after["bytes_reclaimed"] > 1048576)
print($sum == 4194304 && strlen($keep) == 8200)
$before = $after["collections"]
do {
    try {
        $sum = $sum + churn(1)
    } catch ($error) { throw $error }
    $n = $n - 1
} while ($n > 0)
print(Memory::gcStats()["collections"] > $before && $sum == 8389120)
$before = Memory::gcStats()["collections"]
foreach ([1,2,3,4,5,6,7,8] as $i) {
    string $text = str_repeat("m", 262144)
    $n = $n + strlen($text) + $i
}
print(Memory::gcStats()["collections"] > $before && $n == 2097188)
print($keep == str_repeat("a", 8200))`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true true true true")
}

func TestDifferential_NativeGCPauseMetrics(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("native monotonic clock is covered on Windows, Linux, and macOS")
	}
	const source = `
int $before = Memory::gcStats()["total_pause_ns"]
int $beforeCollections = Memory::gcStats()["collections"]
Memory::gcCollect()
map<string, int> $first = Memory::gcStats()
print($first["collections"] > $beforeCollections)
print($first["last_pause_ns"] > 0)
print($first["total_pause_ns"] > $before)
print($first["max_pause_ns"] >= $first["last_pause_ns"])
int $firstTotal = $first["total_pause_ns"]
int $firstMax = $first["max_pause_ns"]
string $payload = str_repeat("a", 65536)
Memory::gcCollect()
map<string, int> $second = Memory::gcStats()
print($second["total_pause_ns"] > $firstTotal)
print($second["max_pause_ns"] >= $firstMax)
print($second["total_pause_ns"] >= $second["max_pause_ns"])
print($second["bytes_since_collection"] >= strlen($payload))
print($second["mutator_interval_ns"] > 0)
print($second["system_headroom_bytes"] >= 0 || $second["system_headroom_bytes"] == -2 || $second["system_headroom_bytes"] == -3)
`
	workDir := t.TempDir()
	file := filepath.Join(workDir, "gc_pause_metrics.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := wbBuildJossCLI(t)
	binary, output, err := wbBuildWithCLI(t, workDir, file, "gc_pause_metrics", "native")
	if err != nil {
		t.Fatalf("AOT build failed: %v\n%s", err, output)
	}
	for name, args := range map[string][]string{
		"JIT": {joss, "run", file},
		"AOT": {binary},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Dir = workDir
			out, err := cmd.CombinedOutput()
			want := strings.Repeat("true\n", 10)
			if got := strings.ReplaceAll(string(out), "\r\n", "\n"); err != nil || got != want {
				t.Fatalf("output %q, error %v, want %q", got, err, want)
			}
		})
	}
}

func TestDifferential_NativeFutureStartFailure(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("uses Linux x86-64 process address-space and thread stack limits")
	}
	const source = `
var $channel = make_chan()
try {
    var $job = async {
        print(false)
        recv($channel)
    }
    close($channel)
    await($job)
    print(false)
} catch ($failure) {
    print(strval($failure) === "NativeTaskStartError: unable to start a native task")
}
print(Memory::gcStats()["active_threads"] == 0)
print(Memory::gcStats()["thread_handles"] == 0)
`
	exe := buildNativeTestServerExe(t, source, "native_task_start_failure")
	for _, testcase := range []struct {
		name string
		args []string
		want string
	}{
		{"unrestricted", []string{exe}, "false\nfalse\ntrue\ntrue\n"},
		// The executable fits in this address space, but another 8-MiB
		// pthread stack cannot fit. The closure would block if run inline.
		{"constrained", []string{"sh", "-c", `ulimit -s 8192 && ulimit -v 8192 && exec "$1"`, "sh", exe}, "true\ntrue\ntrue\n"},
	} {
		t.Run(testcase.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, testcase.args[0], testcase.args[1:]...).CombinedOutput()
			if err != nil || string(out) != testcase.want {
				t.Fatalf("native task start: output %q, error %v, want %q", out, err, testcase.want)
			}
		})
	}
}

func TestDifferential_MarkdownReadFileUsesCanonicalRenderer(t *testing.T) {
	work := t.TempDir()
	const markdown = "# Guía\r\n\r\n**Texto** con [ejemplo](/guia).\r\n\r\n| A | B |\r\n| --- | --- |\r\n| 1 | 2 |\r\n"
	const source = `
string $path = "guide.md"
string $html = Markdown::readFile($path)
guard ($html == Markdown::toHtml(file_get_contents($path))) : {
    throw "Markdown::readFile and Markdown::toHtml disagree"
}
print(str_contains($html, "<h1 ") && str_contains($html, "<strong>Texto</strong>"))
print(str_contains($html, "<a href=\"/guia\">ejemplo</a>"))
print(str_contains($html, "<table>") && str_contains($html, "<td>2</td>"))
print(strlen(Markdown::readFile("missing.md")))
`
	for name, body := range map[string]string{"main.joss": source, "guide.md": markdown} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cli := wbBuildJossCLI(t)
	main := filepath.Join(work, "main.joss")
	exe, buildOutput, err := wbBuildWithCLI(t, work, main, "markdown", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, buildOutput)
	}
	jit := exec.Command(cli, "run", main)
	jit.Dir = work
	aot := exec.Command(exe)
	aot.Dir = work
	for _, execution := range []struct {
		mode string
		cmd  *exec.Cmd
	}{
		{mode: "JIT", cmd: jit},
		{mode: "AOT", cmd: aot},
	} {
		var stderr bytes.Buffer
		execution.cmd.Stderr = &stderr
		out, err := execution.cmd.Output()
		got := strings.ReplaceAll(string(out), "\r\n", "\n")
		if err != nil || got != "true\ntrue\ntrue\n0\n" || stderr.Len() != 0 {
			t.Fatalf("%s Markdown result: %v, stdout=%q, stderr=%q", execution.mode, err, out, stderr.String())
		}
	}
}

func TestDifferential_ViewAuthFlagsAreBooleans(t *testing.T) {
	work := t.TempDir()
	views := filepath.Join(work, "app", "views")
	if err := os.MkdirAll(views, 0700); err != nil {
		t.Fatal(err)
	}
	const view = `{{ ($auth_check) ? { <b>ACCOUNT</b> } : { <b>VISITOR</b> } }}|{{ ($auth_guest) ? { <b>GUEST</b> } : { <b>MEMBER</b> } }}`
	if err := os.WriteFile(filepath.Join(views, "status.joss.html"), []byte(view), 0600); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(work, "main.joss")
	const source = `
(env("START_TEST_SERVER", "") == "1") ? {
    Server::start()
}
print(view("status", {}))
`
	if err := os.WriteFile(main, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}

	cli := wbBuildJossCLI(t)
	exe, buildOutput, err := wbBuildWithCLI(t, work, main, "view_auth_flags", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, buildOutput)
	}
	for _, args := range [][]string{{cli, "run", main}, {exe}} {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "START_TEST_SERVER=0")
		output, err := cmd.CombinedOutput()
		if err != nil || strings.Join(strings.Fields(string(output)), "") != "<b>VISITOR</b>|<b>GUEST</b>" {
			t.Fatalf("%v: expected visitor and guest branches, got %q (%v)", args, output, err)
		}
	}
}

func TestDifferential_UnusedWarningsStayInTools(t *testing.T) {
	dir := t.TempDir()
	source := `public func answer(): int { return 42 }
public func obsolete(): int { return 0 }
public class Forgotten {}
public class Main {
    private func extra(): void {}
    Init main() { print(answer()) }
}`
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	cli := buildJossCLIBinaryForTest(t)
	artifact := filepath.Join(dir, "example")
	if runtime.GOOS == "windows" {
		artifact += ".exe"
	}
	run := func(program string, args ...string) (string, string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Dir = dir
		var out, errOut bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errOut
		if err := cmd.Run(); err != nil {
			t.Fatalf("%v: %v\n%s\n%s", args, err, out.String(), errOut.String())
		}
		return out.String(), errOut.String()
	}
	analysis, _ := run(cli, "analyze", "main.joss")
	_, build := run(cli, "build", "main.joss", "-o", artifact)
	for _, report := range []string{analysis, build} {
		if strings.Count(report, "JOSS-LINT-009") != 3 || !strings.Contains(report, "main.joss:2:13") || !strings.Contains(report, "obsolete") || !strings.Contains(report, "Forgotten") || !strings.Contains(report, "Main::extra") {
			t.Fatalf("unexpected diagnostics: %s", report)
		}
	}
	jitOut, jitErr := run(cli, "run", "main.joss")
	aotOut, aotErr := run(artifact)
	if jitOut != aotOut || jitErr != aotErr || strings.TrimSpace(jitOut) != "42" || jitErr != "" {
		t.Fatalf("JIT (%q,%q) AOT (%q,%q)", jitOut, jitErr, aotOut, aotErr)
	}
	if err := os.WriteFile(filepath.Join(dir, "joss.yaml"), []byte("keep_symbols:\n  - obsolete\nkeep_classes:\n  - Forgotten\n"), 0600); err != nil {
		t.Fatal(err)
	}
	kept, _ := run(cli, "analyze", "main.joss")
	if strings.Count(kept, "JOSS-LINT-009") != 1 || !strings.Contains(kept, "Main::extra") {
		t.Fatalf("keep overrides ignored: %s", kept)
	}
}

func TestDifferential_InternalMemoryRejectedBeforeEmission(t *testing.T) {
	cli := buildJossCLIBinaryForTest(t)
	dir := filepath.Join(t.TempDir(), "std", "mem")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []string{"__joss_arr_new(8)", "__joss_socket_send_raw(null, 1, 1)", "__joss_socket_receive_into(null, 1, 1)", "__joss_socket_alloc_receive_buffer(1)", "__joss_managed_alloc(8)", "__joss_managed_array_push(1, 2)", "joss_unbox_value(8)", "__joss_word_payload(8)", "__joss_word_present(8)", "__joss_word_truthy(8)", "__joss_word_kind(8)", "__joss_word_is_float(8)", "__joss_word_is_null(8)", "__joss_word_is_int(8)", "__joss_word_is_map(8)", "__joss_word_is_array(8)", "__joss_word_is_string(8)", "fn___joss_decimal_truthy(8)", "joss_raw_byte(1)", "__joss_managed_map_set(1, 2, 3)"} {
		source := `public class Main { Init main() { unsafe { ` + operation + ` } } }`
		if err := os.WriteFile(filepath.Join(dir, "raw.joss"), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"analyze", "raw.joss"}, {"run", "raw.joss"}, {"build", "raw.joss", "-o", "rejected.exe"}} {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			cmd := exec.CommandContext(ctx, cli, args...)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			cancel()
			if err == nil || !bytes.Contains(out, []byte("JOSS-MEM-006")) {
				t.Errorf("%v: %v, %.1024s", args, err, out)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "rejected.exe")); !os.IsNotExist(err) {
		t.Fatalf("unexpected output file: %v", err)
	}
}

func TestDifferential_ResourceAndViewLifetime(t *testing.T) {
	cli := buildJossCLIBinaryForTest(t)
	for _, tc := range []struct{ name, source, want string }{
		{"transfer", `public func main(): int {
    int $i = 0
    string $s = ""
    while ($i < 130) {
        var $buffer = new ByteBuffer(1)
        $buffer->appendString($s)
        $buffer->appendString("é")
        $buffer->appendByte(0)
        string $binary = $buffer->toString()
        $buffer->free()
        guard (strlen($binary) == $i + 3 && __joss_string_byte_at($binary, $i + 2) == 0) : {return 1}
        guard (substr($binary, 0, $i) == $s) : {return 2}
        $s = $s . "a"
        $i++
    }
    echo "transfer-ok"
    return 0
}`, "transfer-ok"},
		{"views", `public func main(): int {
    array<int> $values = [10, 20, 30, 40]
    slice<int> $v = new JossIntView($values, 1, 2)
    print($v[0])
    print($v[1])
    slice<int> $tail = $v->subview(1, 1)
    print($tail[0])
    slice<u8> $bytes = new JossByteView("ñZ", 1, 2)
    print($bytes[0])
    print($bytes[1])
    try { print($v[2]) } catch ($e) { print("bounds") }
    try { print($bytes[-1]) } catch ($e) { print("negative") }
    try { var $bad = $v->subview(1, 9223372036854775807) } catch ($e) { print("overflow") }
    return 0
}`, "20 30 30 177 90 bounds negative overflow"},
		{"owner", `public class Resource {
    public int $id = 0
    public func Init(int $id): void { $this->id = $id }
    public func free(): void { print($this->id) }
}
public func consume(own<Resource> $r): int { return $r->id }
public func test(bool $fail): int {
    own<Resource> $a = new Resource(1)
    defer { print("defer") }
    own<Resource> $b = new Resource(2)
    ($fail) ? { throw "bad" }
    return consume(move $b)
}
public func main(): int {
    print(test(false))
    try { print(test(true)) } catch ($error) { print("caught") }
    return 0
}`, "2 defer 1 2 2 defer 1 caught"},
		{"loop", `public class Resource {
    public int $id = 0
    public func Init(int $id): void { $this->id = $id }
    public func free(): void { print($this->id) }
}
public func main(): int {
    int $i = 0
    while ($i < 4) {
        $i++
        own<Resource> $r = new Resource($i)
        ($i == 1) ? { continue }
        ($i == 3) ? { break }
        print("body")
    }
    print("end")
    return 0
}`, "1 body 2 3 end"},
		{"region", `public func nested(bool $early): void {
    region $outer(16) {
        ArenaHandle $a = $outer->allocChecked(16)
        $outer->writeWord($a, 8, 42)
        defer { print($outer->readWord($a, 8)) }
        region $inner(8) {
            ArenaHandle $b = $inner->allocChecked(8)
            $inner->writeWord($b, 0, 7)
            print($inner->readWord($b, 0))
            ($early) ? { return }
            try { $inner->allocChecked(1) } catch ($error) { print("budget") }
            try { $inner->allocChecked(9223372036854775807) } catch ($error) { print("overflow") }
            try { $inner->readWord($b, 1) } catch ($error) { print("alignment") }
            print($inner->bytesUsed())
        }
        print($outer->bytesUsed())
    }
}
public func main(): int {
    nested(false)
    nested(true)
    try {
        region $invalid(0) { print($invalid->bytesUsed()) }
    } catch ($err) { print("capacity") }
    return 0
}`, "7 budget overflow alignment 8 16 42 7 42 capacity"},
		{"cancel_region", `public func main(): int {
    var $ready = make_chan()
    var $task = async {
        region $scratch(8) {
            ArenaHandle $handle = $scratch->allocChecked(8)
            $scratch->writeWord($handle, 0, 27)
            defer { print($scratch->readWord($handle, 0)) }
            send($ready, true)
            while (true) { check_cancellation() }
        }
    }
    recv($ready)
    cancel($task)
    try { await($task) } catch ($error) { print("cancelled") }
    return 0
}`, "27 cancelled"},
		{"argument_failure", `public class Resource {
    public int $id = 0
    public func Init(int $id): void { $this->id = $id }
    public func free(): void { print($this->id) }
}
public func fail(): int { throw "bad argument" }
public func consume(own<Resource> $first, own<Resource> $second, int $last): void {
    print($last)
}
public func main(): int {
    own<Resource> $first = new Resource(1)
    try {
        consume(move $first, new Resource(2), fail())
    } catch ($error) { print("caught") }
    consume(new Resource(3), new Resource(4), 5)
    return 0
}`, "2 1 caught 5 4 3"},
		{"nested_cleanup", `public class Resource {
    public int $id = 0
    public func Init(int $id): void { $this->id = $id }
    public func free(): void { print($this->id) }
}
public func fail(): int { throw "failed" }
public class Receiver {
    public func Init(own<Resource> $r, int $value = fail()): void { print($value) }
}
public func work(): int {
    own<Resource> $outer = new Resource(11)
    try {
        own<Resource> $inner = new Resource(22)
        defer { print("finally") }
        var $receiver = new Receiver(new Resource(33))
        return 1
    } catch ($e) {
        print("caught")
        return 2
    }
}
public func main(): int {
    print(work())
    return 0
}`, "33 finally 22 caught 11 2"},
		{"partial", `public class Resource {
    public int $id = 0
    public func Init(int $id): void { $this->id = $id }
    public func free(): void { print($this->id) }
}
public func fail(): own<Resource> { throw "failed" }
public func acquire(): void {
    own<Resource> $a = new Resource(11)
    own<Resource> $b = fail()
}
public func main(): int {
    try { acquire() } catch ($err) { print("caught") }
    return 0
}`, "11 caught"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertJITAndAOTOutput(t, cli, tc.source, tc.want)
		})
	}
}

func TestDifferential_CaughtExceptionMethods(t *testing.T) {
	const source = `private func fail(): void { throw new Exception("smoke", 77) }
private func pass(mixed $value): void { throw $value }
public func main(): int {
    try {
        try { fail() } catch ($e) { echo $e->getMessage(); throw $e }
    } catch ($e) { echo $e->getCode() }
    try { pass(new Exception("mixed", 42)) } catch ($e) { echo $e->getMessage(); echo $e->getCode() }
    return 0
}`
	const want = "smoke 77 mixed 42"
	out, ok, diagnostics := runInterpreterWithUnits(t, source+"\nmain();", nil)
	if !ok || diagnostics != "" || strings.Join(strings.Fields(out), " ") != want {
		t.Errorf("core output=%q diagnostics=%s", out, diagnostics)
	}
	cli := wbBuildJossCLI(t)
	assertJITAndAOTOutput(t, cli, source, want)
	assertJITAndAOTOutput(t, cli, `public func main(): int {
    try {
        try { throw "text" } catch ($e) { echo $e->getCode() }
    } catch ($error) { echo $error }
    return 0
}`, "JOSS-MEMBER-001: expected Exception")
}

func TestDifferential_AwaitRepeatedZeroAndThrownZero(t *testing.T) {
	const source = `private func fail(mixed $value): int { throw $value }
public func main(): int {
    mixed $ok = async { return 0 }
    mixed $bad = async { return fail(0) }
    int $i = 0
    while ($i < 2) {
        $i = $i + 1
        echo await($ok) === 0
        try { echo await($bad) } catch ($e) { echo $e === 0 }
        Memory::gcCollect()
    }
    return 0
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true true true")
}

func TestNativeAsyncThrownScalarValues(t *testing.T) {
	const source = `private func fail(mixed $value): int { throw $value }
public func main(): int {
    mixed $a = async { return fail(false) }
    mixed $b = async { return fail(0) }
    try { echo await($a) } catch ($e) { echo is_null($e); echo $e }
    try { echo await($b) } catch ($e) { echo is_int($e); echo $e }
    return 0
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "false false true 0")
}

func TestDifferential_LocalCatchAndRethrow(t *testing.T) {
	const source = `private func nestedThrow(int $i): int {
    try {
        try { throw $i } catch ($inner) {
            echo $inner
            throw "again"
        }
    } catch ($outer) {
        echo $outer
        return $i + 10
    }
}
public func main(): int {
    mixed $job = async { return 42 }
    echo nestedThrow(0)
    echo nestedThrow(3)
    echo await($job)
    return 0
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "0 again 10 3 again 13 42")
}

func TestDifferential_ExceptionLoops(t *testing.T) {
	cli := wbBuildJossCLI(t)
	for _, name := range []string{"try_return", "try_throw"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join("testdata", "phase3", name)
			source, err := os.ReadFile(path + ".joss")
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(path + ".stdout")
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "main.joss"), source, 0600); err != nil {
				t.Fatal(err)
			}
			out, stderr := jitAndAOTStreams(t, cli, dir)
			if out != string(want) || stderr != "" {
				t.Fatalf("stdout=%q stderr=%q expected %q", out, stderr, want)
			}
		})
	}
}

func TestDifferential_ExceptionUnwind(t *testing.T) {
	const source = `private func leaveEarly(): int {
    try {
        try { return 12345 } catch ($inner) { return 12 }
    } catch ($outer) { return 13 }
}
private func unwindLeaf(int $i): void {
    throw $i
}
private func unwindMiddle(int $i): void {
    try { unwindLeaf($i) } catch ($inner) {
        echo $inner
        throw "forwarded"
    }
}
public func main(): int {
    int $i = 0
    while ($i < 3) {
        try { echo leaveEarly(); unwindMiddle($i) } catch ($outer) {
            echo $outer
            try { throw "nested" } catch ($nested) { echo $nested }
            echo $outer
        }
        $i++
    }
    return 0
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "12345 0 forwarded nested forwarded 12345 1 forwarded nested forwarded 12345 2 forwarded nested forwarded")
}

func TestDifferential_ThrownScalarValues(t *testing.T) {
	const source = `private func fail(mixed $value): void { throw $value }
public func main(): int {
    try { throw false } catch ($e) { echo is_null($e); echo $e }
    try { throw 0 } catch ($e) { echo is_null($e); echo is_int($e); echo $e }
    try { throw true } catch ($e) { echo $e }
    try {
        try { throw -42 } catch ($e) { throw $e }
    } catch ($outer) { echo is_int($outer); echo $outer }
    try { fail(9007199254740991) } catch ($e) { echo $e }
    try { throw 1.5 } catch ($e) { echo is_float($e) }
    try { throw 0.125m } catch ($e) { echo is_decimal($e); echo $e }
    return 0
}`
	const want = "false false false true 0 true true -42 9007199254740991 true true 0.125"
	out, ok, diagnostics := runInterpreterWithUnits(t, source+"\nmain();", nil)
	if !ok || diagnostics != "" || strings.Join(strings.Fields(out), " ") != want {
		t.Errorf("core output=%q diagnostics=%s", out, diagnostics)
	}
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, want)
}

func TestDifferential_CatchShadowing(t *testing.T) {
	const source = `public func main(): int {
    var $err = "outer"
    try {
        throw "first"
    } catch ($err) {
        echo $err
        try { throw "second" } catch ($err) { echo $err }
        echo $err
    }
    echo $err
    try { echo "ok" } catch ($err) { echo $err }
    echo $err
    return 0
}`
	const want = "first second first outer ok outer"
	out, ok, diagnostics := runInterpreterWithUnits(t, source+"\nmain();", nil)
	if !ok || diagnostics != "" || strings.Join(strings.Fields(out), " ") != want {
		t.Errorf("core output=%q diagnostics=%s", out, diagnostics)
	}
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, want)
}

func assertJITAndAOTOutput(t *testing.T, cli, source, want string) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr := jitAndAOTStreams(t, cli, dir)
	if stderr != "" || strings.Join(strings.Fields(out), " ") != want {
		t.Fatalf("stdout=%q stderr=%q expected %q", out, stderr, want)
	}
}

func jitAndAOTStreams(t *testing.T, cli, dir string) (string, string) {
	t.Helper()
	file := filepath.Join(dir, "main.joss")
	exe := filepath.Join(dir, "probe")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	run := func(name string, args ...string) (string, string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		var out, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("%v failed: %v (context %v)\nstdout=%q\nstderr=%q", cmd.Args, err, ctx.Err(), out.String(), stderr.String())
		}
		return out.String(), stderr.String()
	}
	run(cli, "build", file, "-o", exe)
	aot, ae := run(exe)
	jit, je := run(cli, "run", file)
	if jit != aot || je != ae {
		t.Fatalf("JIT (%q,%q), AOT (%q,%q)", jit, je, aot, ae)
	}
	return aot, ae
}

func TestDifferential_GeneratorIteration(t *testing.T) {
	const source = `public func values(int $n): mixed {
    int $i = 0
    while ($i < $n) { yield $i * 3; $i++ }
    yield "marker" => 21
    yield 30
}
foreach (values(3) as $key => $value) {
    print($key)
    print($value)
}
`
	const want = "0 0 1 3 2 6 marker 21 3 30"
	out, ok, diagnostics := runInterpreterWithUnits(t, source, nil)
	if !ok || diagnostics != "" || strings.Join(strings.Fields(out), " ") != want {
		t.Errorf("core output=%q diagnostics=%s", out, diagnostics)
	}
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, want)
}

func TestDifferential_GeneratorExpressions(t *testing.T) {
	const source = `public func terms(): mixed {
    var $pair = [(yield 11), (yield 13)]
    print(intval($pair[0]) + intval($pair[1]))
}
public func cycle(): JossGenerator {
    while ((yield true)) { break }
}
foreach (terms() as $term) { print($term) }
foreach (cycle() as $flag) { print($flag) }
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "11 13 24 true")
}

func TestDifferential_GeneratorLifetime(t *testing.T) {
	const source = `private func lazy(): mixed {
    print("started")
    defer { print("clean") }
    yield null
    yield "flag" => false
    yield 0
    yield
    print("unreachable")
}
mixed $unused = lazy()
$unused->close()
var $g = lazy()
print("created")
print($g->valid())
$g->next()
print($g->valid())
print($g->key())
print($g->current() === null)
$g->next()
print($g->key())
print($g->current() === false)
$g->next()
print($g->key())
print($g->current() === 0)
$g->next()
print($g->current() === null)
$g->close()
$g->close()
$g->next()
print($g->valid())
print($g->current() === null)
print(Memory::gcStats()["active_threads"] == 0)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "created false started true 0 true flag true 1 true true clean false true true")
}

func TestDifferential_GeneratorCleanup(t *testing.T) {
	const source = `private func inner(int $n): mixed {
    defer { print("inner") }
    yield $n
    throw "producer"
}
private func outer(int $n): mixed {
    defer { print("outer") }
    foreach (inner($n) as $j) { yield $j }
}
private func first(): mixed {
    foreach (inner(7) as $v) { return $v }
    return null
}
foreach (outer(12) as $value) { print($value); break }
try {
    foreach (inner(1) as $n) { print($n) }
    print("unreachable")
} catch ($ex) { print(strval($ex)) }
try {
    foreach (inner(2) as $m) { throw "consumer" }
} catch ($bad) { print(strval($bad)) }
print(first())
print(Memory::gcStats()["active_threads"] == 0)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "12 inner outer 1 inner producer inner consumer inner 7 true")
}

func TestDifferential_GeneratorCapturesAndMixedInputs(t *testing.T) {
	const source = `private func itemKey(int $n): string { return "k" . $n }
public class SequenceFixture {
    public int $factor = 5
    public func values(int $end): mixed {
        int $i=0
        while ($i < $end) {
            yield itemKey($i) => $i * $this->factor
            $i++
        }
    }
}
private func dump(mixed $data): void {
    foreach ($data as $k => $v) {
        ($v === 5) ? { continue }
        print($k)
        print($v)
    }
}
var $object = new SequenceFixture()
dump($object->values(3))
int $captured = 41
var $factory = func(int $increment): mixed {
    yield $captured + $increment
}
dump($factory(1))
dump([1,2])
dump({"ok":3})
var $ch = make_chan(2)
send($ch,"chan")
close($ch)
dump($ch)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "k0 0 k2 10 0 42 0 1 1 2 ok 3 0 chan")
}

func TestDifferential_GeneratorRetainsPublishedItems(t *testing.T) {
	const source = `private func pairs(): mixed {
    int $i = 0
    while ($i < 256) {
        yield [$i, $i + 1]
        $i++
    }
}
int $total = 0
foreach (pairs() as $key => $pair) {
    ($key % 31 == 0) ? { Memory::gcCollect() }
    $total += intval($pair[1])
}
print($total)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "32896")
}

func TestDifferential_StaticPostfixUsesPropertySlot(t *testing.T) {
	const source = `public class StaticCount {
    public static int $n = 8
}
print(StaticCount::$n++)
print(StaticCount::$n)
print(StaticCount::$n--)
print(StaticCount::$n)
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "8 9 9 8")
}

func TestDifferential_MissingFileIsNotAStream(t *testing.T) {
	// Darwin returns ENOENT (2) with carry set. Treating it as a valid
	// descriptor would let the environment loader read and close stderr.
	t.Setenv("JOSS_PHASE52_ABSENT_STREAM", "")
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), `
int $missing = JossOS::fopenRaw("absent-directory/no-such-file", "r")
print($missing)
print(env("JOSS_PHASE52_ABSENT_STREAM", "fallback"))
int $stream = JossOS::fopenRaw("main.joss", "r")
guard ($stream != 0) : { throw "failed to open existing file" }
print(JossOS::fseekRaw($stream, 1, 0))
print(JossOS::ftellRaw($stream))
JossOS::fcloseRaw($stream)
`, "0 fallback 0 1")
}

func TestDifferential_ArithmeticPlans(t *testing.T) {
	const source = `public func arithmeticInt(int $x, int $y): void {
 echo $x << $y
 echo $x >> $y
 echo -$x
 echo $x % 5
 echo (($x + 128) * 3 - 1)
}
public func arithmeticFloat(float $a, float $b): void {
 echo intval(-($a + $b) * ($a - $b))
 echo intval($a / $b)
}
arithmeticInt(-9, 65)
arithmeticFloat(floatval(7), floatval(2))
echo 3 << 64
echo 3 << 65`
	assertDifferential(t, "arithmetic_plans", source)
}

func TestDifferential_ArithmeticTruth(t *testing.T) {
	const source = `public func truthInt(int $x): void {
 echo !$x ? 1 : 0
 echo $x ? 1 : 0
}
public func truthFloat(float $x): void {
 echo !$x ? 1 : 0
 echo $x ? 1 : 0
}
public func truthString(string $x): void {
 echo !$x ? 1 : 0
 echo $x ? 1 : 0
}
truthInt(0)
truthInt(12345678)
truthInt(-1)
truthFloat(-floatval(0))
truthFloat(floatval(-1))
truthString("")
truthString("0")
truthString("abc")
var $items = []
echo !$items ? 1 : 0
$items[] = 1
echo !$items ? 1 : 0
var $m = {}
echo !$m ? 1 : 0
$m["x"] = 0
echo !$m ? 1 : 0
echo !null ? 1 : 0
public func truthMixed(mixed $x): void {
 echo !$x ? 1 : 0
 echo $x ? 1 : 0
}
truthMixed(0)
truthMixed(1)
truthMixed(false)
truthMixed("")
truthMixed("0")`
	assertDifferential(t, "typed_truth", source)
}

func TestDifferential_TrimEdges(t *testing.T) {
	const src = `echo "[" . ltrim("  hi  ") . "]"
echo "[" . rtrim("  hi  ") . "]"
echo "[" . trim("  hi  ") . "]"
echo rtrim("https://cdn.test///", "/")
echo ltrim("áéñoá", "áé")
echo rtrim("áñoéá", "éá")
echo "[" . ltrim("////", "/") . "]"
echo "[" . rtrim("a  ", "") . "]"`
	assertDifferential(t, "trim_edges", src)
}

func TestDifferential_ManagedMapOrderAndGrowth(t *testing.T) {
	assertDifferential(t, "managed_map_order_growth", `
map $items = {"z": 0, "a": 1, "ñ": 3, "ab": 4, "": 7}
$items["a"] = 42
map_delete($items,"z")
$items["z"] = 99
foreach ($items as $key => $val) {
    print("[" . $key . "]=" . strval($val))
}
int $i = 150
while ($i > 0) {
    $items["k" . strval($i)] = $i
    $i--
}
print(count($items))
map_delete($items,"k25")
print(array_key_exists("k25", $items))
print($items["k26"])
print($items["k150"])
print(count($items))
`)
}

func TestDifferential_DirectoryTree(t *testing.T) {
	root := filepath.ToSlash(t.TempDir())
	file := root + "/file"
	if err := os.WriteFile(file, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	source := fmt.Sprintf(`string $base = "%s"
string $child = $base . "/one/two"
string $file = $base . "/file"
print(mkdir($child))
print(mkdir($child, 0755, true))
print(is_dir($child))
print(is_file($file))
print(mkdir($file))
print(mkdir($file . "/child"))
print(is_dir($file))
print(is_file($child))
print(file_exists($file))
map $entry = {"path":$file, "other":false}
print(file_exists($entry["path"]))
print(file_exists($entry["other"]))
print(file_exists($child))
print(file_exists($child . "/missing"))
print(mkdir(""))
`, root)
	want, ok, why := runInterpreter(t, source)
	if !ok {
		t.Fatal(why)
	}
	nativeRoot := filepath.ToSlash(t.TempDir())
	if err := os.WriteFile(nativeRoot+"/file", []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	out, exit, err := compileAndRunNative(t, strings.Replace(source, root, nativeRoot, 1), "directory_tree")
	if err != nil || exit != 0 || strings.TrimSpace(strings.ReplaceAll(out, "\r\n", "\n")) != want {
		t.Fatalf("directory_tree: %v exit %d got %q want %q", err, exit, out, want)
	}
	root = nativeRoot
	if info, err := os.Stat(root + "/one/two"); err != nil || !info.IsDir() {
		t.Fatal("missing directory", err)
	}
}

func TestDifferential_WindowsClockEpoch(t *testing.T) {
	assertDifferential(t, "clock_epoch", `int $before = time()
float $instant = microtime(true)
int $after = time()
print($before > 0)
print($instant >= floatval($before))
print($instant < floatval($after + 1))`)
}

func TestDifferential_EmptyTypedValues(t *testing.T) {
	const source = `public func checkFloat(float $value): bool {
    return empty($value)
}
echo empty(null)
echo empty(false)
echo empty(0)
echo checkFloat(-0.0)
echo empty("")
echo empty("0")
echo empty([])
echo empty([1])
echo empty(2147483647)
`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "empty_typed")
	if !ok || code != 0 || err != nil || out != observed || out != "true\ntrue\ntrue\ntrue\ntrue\nfalse\ntrue\nfalse\nfalse" {
		t.Fatalf("empty: native=%q code=%d err=%v interpreter=%q stderr=%s", out, code, err, observed, stderr)
	}
}

func TestDifferential_IssetPresence(t *testing.T) {
	const source = `public func observedIndex(): int {
    echo "index"
    return 0
}
var $zero = 0
var $no = false
var $nothing = null
var $values = [0]
var $names = {"entry": false}
echo isset($zero, $no, $nothing)
echo isset($values[0])
echo isset($values[1])
echo isset($values[-1])
echo isset($names["entry"])
echo isset($names["missing"])
echo isset($undefined, $values[observedIndex()])
echo isset($values[observedIndex()])
`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "isset_presence")
	if !ok || code != 0 || err != nil || out != observed || out != "true\ntrue\nfalse\nfalse\ntrue\nfalse\nfalse\nindex\ntrue" {
		t.Fatalf("isset: core=%q stderr=%q native=%q code=%d err=%v", observed, stderr, out, code, err)
	}
}

func TestDifferential_ValueWords(t *testing.T) {
	assertDifferential(t, "value_words", `var $items = {"zero": 0, "no": false, "n": null, "count": 2147483647}
echo $items["zero"] ?? 9
echo $items["no"] ?? true
echo $items["n"] ?? 7
echo $items["missing"] ?? 8
echo intval($items["count"])
var $array = [42, 3]
echo $array[0] + $array[1]
`)
}

func TestDifferential_TruthConversions(t *testing.T) {
	const source = `public func truth(mixed $v): bool {
    return boolval($v)
}
echo boolval("")
echo boolval("0")
echo boolval([])
echo boolval([0])
echo boolval(-0.0)
echo truth(false)
echo truth(2147483647)
echo truth(-0.0)
echo truth("0")
echo truth(0.0m)
echo truth(1.5m)
`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "truth_conversions")
	if !ok || code != 0 || err != nil || out != observed || out != "false\ntrue\nfalse\ntrue\nfalse\nfalse\ntrue\nfalse\ntrue\nfalse\ntrue" {
		t.Fatalf("truth conversions: core=%q stderr=%q native=%q code=%d err=%v", observed, stderr, out, code, err)
	}
}

func TestDifferential_TruthCollections(t *testing.T) {
	assertDifferential(t, "truth_collections", `public func truth(mixed $value): bool {
    return boolval($value)
}
echo truth([])
echo truth(array_fill(256, 0))
echo truth(array_fill(512, 0))
echo truth([1])
echo truth({})
echo truth({"one": 1})
echo truth(null)
echo truth("")
echo truth("a")
echo truth(0)
echo truth(1)
echo truth(0.0)
echo truth(1.5)
`)
}

func TestDifferential_WordPredicates(t *testing.T) {
	const source = `public func inspectValue(mixed $v): int {
    int $mask = 0
    (is_int($v)) ? { $mask = $mask + 1 }
    (is_string($v)) ? { $mask = $mask + 2 }
    (is_array($v)) ? { $mask = $mask + 4 }
    (is_map($v)) ? { $mask = $mask + 8 }
    return $mask
}
echo inspectValue(2147483647)
echo inspectValue(0)
echo inspectValue(false)
echo inspectValue(null)
echo inspectValue("x")
echo inspectValue([])
echo inspectValue([0])
echo inspectValue({})
echo inspectValue({"one": 1})
echo inspectValue(0.25)
echo inspectValue(0.25m)
echo is_string(2147483647)
echo is_int(false)
`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "word_predicates")
	if !ok || code != 0 || err != nil || out != observed || out != "1\n1\n0\n0\n2\n4\n4\n8\n8\n0\n0\nfalse\nfalse" {
		t.Fatalf("word predicates: core=%q stderr=%q native=%q code=%d err=%v", observed, stderr, out, code, err)
	}
}

func TestDifferential_WordAliases(t *testing.T) {
	const source = `public func classify(mixed $value): int {
    int $mask = 0
    (is_float($value)) ? { $mask = $mask + 1 }
    (is_double($value)) ? { $mask = $mask + 2 }
    (is_integer($value)) ? { $mask = $mask + 4 }
    (is_null($value)) ? { $mask = $mask + 8 }
    return $mask
}
echo classify(null)
echo classify(0)
echo classify(-0.0)
echo classify(1.25)
echo classify(0m)
echo classify(false)
echo classify("0")
echo is_null(false)
echo is_float(2.5)
echo is_integer(0)
echo is_double(1)
`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "word_aliases")
	if !ok || code != 0 || err != nil || out != observed || out != "8\n4\n3\n3\n0\n0\n0\nfalse\ntrue\ntrue\nfalse" {
		t.Fatalf("word aliases: core=%q stderr=%q native=%q code=%d err=%v", observed, stderr, out, code, err)
	}
}

func TestNativeLargeArrayKind(t *testing.T) {
	const source = `public func check(mixed $values): void {
    echo is_array($values)
    echo is_string($values)
    echo boolval($values)
}
array<int> $values = [5]
$values[1048575] = 7
check($values)
echo count($values)
echo $values[1048575]
echo $values[0]
`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true false true 1048576 7 5")
}

func TestDifferential_DynamicPresence(t *testing.T) {
	const source = `public func existsAt(mixed $items, mixed $key): bool {
    return isset($items[$key])
}
private func lastIndex(): int {
    echo "index"
    return 1
}
private func noValue(): int {
    echo "empty"
    return 0
}
var $values = [0, 0]
var $names = {"one": false, "2": null}
echo existsAt($values, 0)
echo existsAt($values, 2)
echo existsAt($values, "0")
echo existsAt($names, "one")
echo existsAt($names, 2)
echo existsAt($names, "unknown")
echo isset($values[lastIndex()])
echo empty(noValue())
`
	observed, ok, stderr := runInterpreter(t, source)
	out, code, err := compileAndRunNative(t, source, "dynamic_presence")
	if !ok || code != 0 || err != nil || out != observed || out != "true\nfalse\nfalse\ntrue\ntrue\nfalse\nindex\ntrue\nempty\ntrue" {
		t.Fatalf("dynamic presence: core=%q stderr=%q native=%q code=%d err=%v", observed, stderr, out, code, err)
	}
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true false false true true false index true empty true")
}

func TestDifferential_StreamReaderEOFAndBorrowedCursor(t *testing.T) {
	const source = `var $file = FileStream::open("records.bin", "w")
var $writer = StreamWriter::open($file, false)
print($writer->write("a\rb\r\n\nlast") === 10)
$writer->flush()
$writer->close()
print($file->write("\r") === 1)
$file->close()
var $input = FileStream::open("records.bin", "r")
var $reader = StreamReader::open($input)
print($reader->readLine() === "a\rb")
print($reader->readLine() === "")
print($reader->readLine() === "last\r")
print($reader->readLine() === null)
print($reader->readLine() === null)
$reader->close()
print($input->seek(5, 0) === 5)
print($input->seek(1, 1) === 6)
print($input->seek(-5, 2) === 6)
print($input->read(4) === "last")
$input->close()
file_put_contents("empty.txt", "")
var $empty = StreamReader::open("empty.txt")
print($empty->readLine() === null)
$empty->close()`
	assertManagedOutput(t, []byte(source), strings.Repeat("true\n", 12))
}

func TestDifferential_TCPLineFraming(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan error, 2)
	go func() {
		for i := 0; i < 2; i++ {
			conn, err := ln.Accept()
			if err != nil {
				done <- err
				return
			}
			// One write contains several replies. A two-byte buffer forces
			// CRLF and data to cross reads even on a fast loopback socket.
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, err = conn.Write([]byte("one\r\ntwo\nabc\r\nx\r\nABtoo long\r\n"))
			_ = conn.Close()
			done <- err
		}
	}()
	source := fmt.Sprintf(`mixed $fd = __joss_tcp_connect("127.0.0.1", %d)
guard ($fd != null) : { throw "connect" }
print(__joss_tcp_read_line($fd) === "one")
print(__joss_tcp_read_line($fd) === "two")
Socket $socket = $fd
var $reader = new JossTCPBufferedReader($socket, 2)
print($reader->readLine(5, true) === "abc")
print($reader->readLine(3, true) === "x")
array<int> $pair = $reader->readExact(2)
print(count($pair) === 2 && $pair[0] === 65 && $pair[1] === 66)
print($reader->readLine(3, true) === "")
__joss_tcp_close($fd)`, ln.Addr().(*net.TCPAddr).Port)
	assertManagedOutput(t, []byte(source), strings.Repeat("true\n", 6))
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("TCP line probe did not finish")
		}
	}
}

func TestDifferential_FileBytes(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string][]byte{"sample.bin": {65, 0, 66, 255}, "empty.bin": {}} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	source := strings.ReplaceAll(`var $data = __joss_file_get_bytes("DIR/sample.bin")
echo count($data)
echo $data[0]
echo $data[1]
echo $data[2]
echo $data[3]
echo count(__joss_file_get_bytes("DIR/empty.bin"))
echo count(__joss_file_get_bytes("DIR/missing.bin"))
echo is_null(file_get_contents("DIR/missing.bin"))
echo is_null(file_get_contents("DIR/empty.bin"))
echo strlen(file_get_contents("DIR/sample.bin"))
echo strlen(file_get_contents("DIR/empty.bin"))
echo file_get_contents("DIR/missing.bin") ?? "fallback"
`, "DIR/", filepath.ToSlash(dir)+"/")
	observed, ok, stderr := runInterpreter(t, source)
	if !ok || observed != "4\n65\n0\n66\n255\n0\n0\ntrue\nfalse\n4\n0\nfallback" || stderr != "" {
		t.Fatalf("core file bytes: %q, stderr=%q", observed, stderr)
	}
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "4 65 0 66 255 0 0 true false 4 0 fallback")
}

func TestDifferential_CheckedIntegerDivision(t *testing.T) {
	const source = `private func remainderOf(int $a, int $b): int {
    return $a % $b
}
try {
    echo remainderOf(9, 0)
} catch ($err) {
    echo str_contains(strval($err), "JOSS-ARITH-002")
}
echo remainderOf(- 9223372036854775807 - 1, - 1)
echo remainderOf(-11, 3)
echo remainderOf(11, -3)
private func divideBy(int $a, int $b): int {
    return intval($a / $b)
}
try {
    echo divideBy(15, 0)
} catch ($err) {
    echo str_contains(strval($err), "JOSS-ARITH-002")
}
echo divideBy(-11, 3)
echo divideBy(11, -1)
try {
    echo divideBy(-9223372036854775807 - 1, -1)
} catch ($err) {
    echo str_contains(strval($err), "JOSS-ARITH-001")
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true 0 -2 2 true -3 -11 true")
}

func TestDifferential_IntegerRatio(t *testing.T) {
	const source = `private func ratio(int $a, int $b): float {
    return $a / $b
}
echo 7 / 2
echo ratio(-7, 2)
echo is_float(7 / 2)
echo intval(7 / 2)
try {
    echo ratio(7, 0)
} catch ($err) {
    echo str_contains(strval($err), "JOSS-ARITH-002")
}
try {
    echo ratio(9007199254740993, 2)
} catch ($err) {
    echo str_contains(strval($err), "JOSS-ARITH-003")
}
echo ratio(9007199254740994, 2) == 4503599627370497.0
try {
    int $wide = 9007199254740993
    echo intval($wide / 2)
} catch ($err) {
    echo str_contains(strval($err), "JOSS-ARITH-003")
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "3.5000 -3.5000 true 3 true true true true")
}

func TestDifferential_ScalarExtrema(t *testing.T) {
	const source = `private func magnitude(mixed $x): mixed {
    return abs($x)
}
echo abs(-7)
echo abs(-2.75) == 2.75
echo abs(-0.0) == 0.0
echo magnitude(-4)
float $number = magnitude(-1.5)
echo $number == 1.5
echo magnitude(-1.5) == 1.5
echo 1.25 < magnitude(-1.5)
echo 5.5 > magnitude(-4)
echo floatval(magnitude(-3.25)) == 3.25
echo min(13, -19, 4, -41)
echo max(-3.5, -1.25, -9.0) == -1.25
echo min(10, 3)
echo max(-9, -4)
try {
    int $least = -9223372036854775807 - 1
    echo abs($least)
} catch ($error) {
    echo str_contains(strval($error), "JOSS-ARITH-001")
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "7 true true 4 true true true true true -41 true 3 -4 true")
}

func TestDifferential_ExtremaCollections(t *testing.T) {
	const source = `echo is_null(min())
echo is_null(max())
echo min(7)
echo is_array(max([]))
echo min([8, -3, 2])
echo max([-3.5, 1.75, -2.0]) == 1.75
echo max([false, true])
echo min("zed", "alpha", "bar")
echo max(["z", "aa", "az"])
echo min(4, -1.5, 3) == -1.5
echo is_int(max(2, 2.0))
echo is_float(max(2.0, 2))
echo is_null(min(4, null))
echo max(null, 42)`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true 7 true -3 true true alpha z true true true true 42")
}

func TestDifferential_ExtremaExactAndOrder(t *testing.T) {
	const source = `private func observe(int $x): int {
    echo $x
    return $x
}
echo min(observe(3), observe(1), observe(2))
echo max(9m, 11m) == 11m
echo min(2, 10m) == 2
echo min([12m, 3m]) == 3m
echo min(9007199254740993, 9007199254740992)
echo max("a", "ab")
echo min("é", "z")`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "3 1 2 1 true true true 9007199254740992 ab z")
}

func TestDifferential_RoundingOwners(t *testing.T) {
	const source = `echo floor(-1.25)
echo ceil(-1.25)
echo ceil(1.1)
echo floor(9007199254740993)
echo round(2.5) == 3.0
echo round(-2.5) == -3.0
echo round(1.25, 1) == 1.3
echo round(-125, -1) == -130.0
echo round(0.49999999999999994) == 0.0
echo round(2.5, 0) == 3.0
echo round(15) == 15.0
echo round(1.75, 1) == 1.8
echo round(-1.75, 1) == -1.8
echo Math::ceil(1000000000000000000000.0) == 1000000000000000000000.0
try {
    echo ceil(9223372036854775808.0)
} catch ($error) {
    echo str_contains(strval($error), "JOSS-ARITH-001")
}
try {
    echo round(1.25, 309)
} catch ($error) {
    echo str_contains(strval($error), "JOSS-ARITH-001")
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "-2 -1 2 9007199254740993 true true true true true true true true true true true true")
}

func TestDifferential_TimerUnits(t *testing.T) {
	const source = `sleep(-1)
usleep(-1)
usleep(0)
sleep(0)
echo is_null(usleep(500))
echo is_null(sleep(0.001))
int $i = 0
while ($i < 64) {
    usleep(500)
    $i++
}
echo "timer"`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "true true timer")
}

func TestNativeTimerAndMathTargets(t *testing.T) {
	const source = `public func main(): int {
    echo intval(" +1.5e2 ")
    echo floatval("12.34")
    echo doubleval("-.25")
    echo microtime(true)
    sleep(0.0001)
    usleep(100)
    echo abs(-2)
    echo max(12, 3)
    echo min([2, -1])
    echo round(1.25, 1)
    echo floor(-1.25)
    echo ceil(1.25)
    return 0
}`
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.DashString(), func(t *testing.T) {
			program := lowerTestProgram(t, source, "timer_math", target, true)
			if _, _, err := backend.SelectCodeEmitter(target, false).Compile(program); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Replace only the physical wait. Exercise the production conversions and
// chunking without blocking for weeks or depending on clock resolution.
func TestDifferential_TimerBoundaries(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "std", "date", "timer.joss"))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(data), "}")
	if !ok {
		t.Fatal("missing physical wait declaration")
	}
	body = strings.NewReplacer("__joss_", "probe_", "joss_timer_wait", "captureWait", "unsafe {", "(true) ? {").Replace(body)
	source := body + `
private func captureWait(int $ns, int $s, int $rem, int $ms): int {
    echo $ns
    echo $s
    echo $rem
    echo $ms
    ($ns == 23) ? { return 11 }
    ($ns == 11) ? { return 3 }
    ($ns == 19) ? { return 20 }
    return ($ns == 17) ? -1 : 0
}
echo probe_delay_nanos(9223372037, 1000000000, 9223372036)
echo probe_delay_nanos(9223372036, 1000000000, 9223372036)
probe_sleep_micros(0.5)
probe_sleep_seconds(1.125)
probe_wait_nanos(4294967294000001)
probe_wait_nanos(23)
try {
    probe_wait_nanos(19)
} catch ($e) {
    echo str_contains(strval($e), "Native timer wait failed")
}
try {
    probe_wait_nanos(17)
} catch ($e) {
    echo str_contains(strval($e), "Native timer wait failed")
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "9223372036854775807 9223372036000000000 500 0 500 1 1125000000 1 125000000 1125 4294967294000000 4294967 294000000 4294967294 1 0 1 1 23 0 23 1 11 0 11 1 3 0 3 1 19 0 19 1 true 17 0 17 1 true")
}

func TestDifferential_RandomRange(t *testing.T) {
	const source = `int $i = 0
int $least = -9223372036854775807 - 1
while ($i < 24) {
    int $roll = rand(-3, 2)
    int $usual = rand()
    int $single = rand(1)
    int $negative = rand($least, $least + 2)
    int $wide = rand($least, 9223372036854775807)
    guard ($roll >= -3 && $roll <= 2 && $usual >= 0 && $usual <= 2147483647 && $single >= 0 && $single <= 2147483647 && $negative <= $least + 2 && $wide >= $least) : {
        throw "out of range"
    }
    $i++
}
echo rand(12, 12)
echo rand(11, 4)
echo $i`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "12 11 24")
}

// A nullable parameter can arrive through the direct IR API. Its eventual
// dereference must report a language error, never a host access violation.
func TestNativeStructReceiverCheck(t *testing.T) {
	for _, write := range []bool{false, true} {
		p := ir.NewProgram("struct_check")
		p.ClassLayouts["Pair"] = &ir.ClassLayout{Name: "Pair", IsStruct: true, AllocSize: 32, FieldOffsets: map[string]int32{"__joss_cls": 0, "x": 8, "y": 16}, FieldTypes: map[string]typesystem.Type{"x": typesystem.Parse("int"), "y": typesystem.Parse("int")}}
		typ := ir.PtrType(ir.StructType("Pair", nil))
		access := ir.NewFunction("access", ir.TypeI64)
		obj := access.AddParam("pair", typ)
		if write {
			access.EntryBlock.AddInstruction(&ir.StoreFieldInst{Obj: obj, FieldName: "x", Val: ir.NewConstInt(8, ir.TypeI64)})
			access.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
		} else {
			x := access.NewTemp(ir.TypeI64, "x")
			access.EntryBlock.AddInstruction(&ir.LoadFieldInst{Obj: obj, FieldName: "x", Dest: x})
			access.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: x})
		}
		p.AddFunction(access)
		main := ir.NewFunction("main", ir.TypeI64)
		result := main.NewTemp(ir.TypeI64, "result")
		main.EntryBlock.AddInstruction(&ir.CallInst{Callee: "access", Dest: result, Args: []ir.Value{ir.NewConstNull(typ)}})
		main.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: result})
		p.AddFunction(main)
		image, _, err := backend.SelectCodeEmitter(backend.HostTarget(), false).Compile(p)
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "checked.exe")
		if err = os.WriteFile(file, image, 0700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, file)
		out, err := cmd.CombinedOutput()
		cancel()
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || !bytes.Contains(out, []byte("Invalid or unaligned native word address")) {
			t.Fatalf("write=%v: %v %q", write, err, out)
		}
	}
}

// A checked parameter keeps the identity of the original managed struct.
func TestDifferential_StructParameter(t *testing.T) {
	const source = `struct Pair { int x, int y }
public func bump(Pair $value): int {
    $value->y = $value->y + 1
    return $value->x + $value->y
}
Pair $pair = new Pair(7, 11)
echo bump($pair)
echo bump($pair)
echo $pair->y
`
	interp, ok, diagnostic := runInterpreter(t, source)
	if !ok || interp != "19\n20\n13" {
		t.Fatalf("core=%q error=%s", interp, diagnostic)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr := jitAndAOTStreams(t, wbBuildJossCLI(t), dir)
	if out != interp+"\n" || stderr != "" {
		t.Fatalf("stdout=%q stderr=%q", out, stderr)
	}
}

func TestDifferential_Phase2SystemsSafeBufferAndCollection(t *testing.T) {
	source, err := os.ReadFile("testdata/phase2/systems.joss")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/phase2/systems.stdout")
	if err != nil {
		t.Fatal(err)
	}
	cli := wbBuildJossCLI(t)
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(mainPath, source, 0600); err != nil {
		t.Fatal(err)
	}

	out, stderr := jitAndAOTStreams(t, cli, dir)
	if stderr != "" || out != string(want) {
		t.Fatalf("JIT/AOT mismatch:\nstdout=%q\nstderr=%q\nwant=%q", out, stderr, want)
	}

	coreSource := `
struct ImageHeader {
    explicit u32 width,
    explicit u32 height,
    explicit u16 channels,
    explicit u16 depth
}
explicit i8 $minI8 = -128
explicit i8 $step = 2
explicit u8 $b = 250
explicit u16 $u16v = 65500
explicit u32 $u32v = 4000000000
explicit u64 $u64v = 123456789012
explicit usize $sz = 64
print(sizeof(i8))
print(alignof(u16))
print(sizeof(u32))
print(alignof(usize))
print($minI8 + $step)
print($b)
print($u16v)
print($u32v)
print($u64v)
print($sz)
ImageHeader $hdr = new ImageHeader(1920, 1080, 4, 8)
print($hdr->width)
print($hdr->height)
print($hdr->channels)
print($hdr->depth)
`
	interp, ok, diag := runInterpreter(t, coreSource)
	if !ok || strings.Join(strings.Fields(interp), " ") != "1 2 4 8 -126 250 65500 4000000000 123456789012 64 1920 1080 4 8" {
		t.Fatalf("Core interpreter mismatch ok=%v diag=%s:\nout=%q", ok, diag, interp)
	}

	if qemu, err := exec.LookPath("qemu-aarch64"); err == nil {
		armExe, buildOut, buildErr := wbBuildWithCLI(t, dir, "main.joss", "phase2_arm64", "", "--target", "linux-arm64")
		if buildErr != nil {
			t.Fatalf("linux-arm64 build failed: %v\n%s", buildErr, buildOut)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, qemu, armExe)
		cmd.Dir = dir
		var armOut, armErr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &armOut, &armErr
		if err := cmd.Run(); err != nil {
			t.Fatalf("qemu-aarch64 run failed: %v\nout=%q\nerr=%q", err, armOut.String(), armErr.String())
		}
		if armOut.String() != out || armErr.String() != stderr {
			t.Fatalf("linux-arm64 byte mismatch vs amd64:\narm64=(%q,%q)\namd64=(%q,%q)", armOut.String(), armErr.String(), out, stderr)
		}
	}
}

func TestPhase3_StringByteAtPilotMatrix(t *testing.T) {
	source, err := os.ReadFile("testdata/phase3/bytes.joss")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/phase3/bytes.stdout")
	if err != nil {
		t.Fatal(err)
	}

	cli := wbBuildJossCLI(t)
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(mainPath, source, 0600); err != nil {
		t.Fatal(err)
	}

	out, stderr := jitAndAOTStreams(t, cli, dir)
	if stderr != "" || out != string(want) {
		t.Fatalf("JIT/AOT byte pilot mismatch:\nstdout=%q\nstderr=%q\nwant=%q", out, stderr, want)
	}

	if qemu, err := exec.LookPath("qemu-aarch64"); err == nil {
		armExe, buildOut, buildErr := wbBuildWithCLI(t, dir, "main.joss", "phase3_byte_arm64", "", "--target", "linux-arm64")
		if buildErr != nil {
			t.Fatalf("linux-arm64 build failed: %v\n%s", buildErr, buildOut)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, qemu, armExe)
		cmd.Dir = dir
		var armOut, armErr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &armOut, &armErr
		if err := cmd.Run(); err != nil {
			t.Fatalf("qemu-aarch64 run failed: %v\nout=%q\nerr=%q", err, armOut.String(), armErr.String())
		}
		if armOut.String() != out || armErr.String() != stderr {
			t.Fatalf("linux-arm64 byte mismatch vs amd64:\narm64=(%q,%q)\namd64=(%q,%q)", armOut.String(), armErr.String(), out, stderr)
		}
	}
}

func TestPhase3_SingleJossOwnerPolicyPropagation(t *testing.T) {
	cli := wbBuildJossCLI(t)
	runPolicy := func(tag string, discount int) string {
		source := fmt.Sprintf(`
private func __phase3_policy_rate(int $tier): int {
    ($tier >= 2) ? {
        return %d
    }
    return 10
}

private func runPolicyCheck(): int {
    print(__phase3_policy_rate(1))
    print(__phase3_policy_rate(3))
    print(__joss_string_byte_at("Joss", 1))
    ByteBuffer $buf = new ByteBuffer(4)
    $buf->appendByte(79)
    $buf->appendByte(75)
    print($buf->toString())
    $buf->free()
    map $stats = Memory::gcStats()
    print($stats["live_objects"] >= 0)
    return 0
}
runPolicyCheck()
`, discount)

		dir := t.TempDir()
		mainPath := filepath.Join(dir, "main.joss")
		if err := os.WriteFile(mainPath, []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		out, stderr := jitAndAOTStreams(t, cli, dir)
		if stderr != "" {
			t.Fatalf("%s unexpected stderr: %q", tag, stderr)
		}
		if qemu, err := exec.LookPath("qemu-aarch64"); err == nil {
			armExe, buildOut, buildErr := wbBuildWithCLI(t, dir, "main.joss", "phase3_policy_"+tag, "", "--target", "linux-arm64")
			if buildErr != nil {
				t.Fatalf("%s linux-arm64 build failed: %v\n%s", tag, buildErr, buildOut)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, qemu, armExe)
			cmd.Dir = dir
			var armOut, armErr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &armOut, &armErr
			if err := cmd.Run(); err != nil {
				t.Fatalf("%s qemu-aarch64 run failed: %v\nout=%q\nerr=%q", tag, err, armOut.String(), armErr.String())
			}
			if armOut.String() != out || armErr.String() != stderr {
				t.Fatalf("%s linux-arm64 mismatch vs amd64:\narm64=(%q,%q)\namd64=(%q,%q)", tag, armOut.String(), armErr.String(), out, stderr)
			}
		}
		return strings.Join(strings.Fields(out), " ")
	}

	gotV1 := runPolicy("v1", 25)
	if gotV1 != "10 25 111 OK true" {
		t.Fatalf("policy v1 output mismatch: got=%q", gotV1)
	}
	gotV2 := runPolicy("v2", 42)
	if gotV2 != "10 42 111 OK true" {
		t.Fatalf("policy v2 output mismatch: got=%q", gotV2)
	}
	if gotV1 == gotV2 {
		t.Fatalf("mutating Joss policy did not propagate to native outputs: %q", gotV1)
	}
}

func TestDifferential_BoundsAfterAliasedMutation(t *testing.T) {
	const source = `private func probe(int $i, bool $remove): bool {
    map $entries = {"first": 1, "second": 2}
    var $alias = $entries
    int $old = count($entries)
    ($i >= 0) ? {
        ($i < $old) ? {
            ($remove) ? { map_delete($alias, "second") }
            return $i < count($entries)
        }
    }
    return false
}
print(probe(1, false))
print(probe(1, true))
print(probe(0, true))
print(probe(-1, false))
print(probe(2, false))`
	const want = "true false true false false"
	if out, ok, detail := runInterpreter(t, source); !ok || strings.Join(strings.Fields(out), " ") != want {
		t.Fatalf("core output %q, want %q (%s)", out, want, detail)
	}
	assertJITAndAOTOutput(t, buildJossCLIBinaryForTest(t), source, want)
}

func TestPhase4_OptimizationEquivalenceAndAutoDP(t *testing.T) {
	source := `
struct AccPair {
    int a,
    int b
}

private class Phase4PurityTracker {
    public static int $calls = 0
}

private func pureFib(int $n): int {
    ($n <= 1) ? {
        return $n
    }
    return pureFib($n - 1) + pureFib($n - 2)
}

private func impureFibLike(int $n): int {
    Phase4PurityTracker::$calls = Phase4PurityTracker::$calls + 1
    ($n <= 1) ? {
        return $n
    }
    return impureFibLike($n - 1) + impureFibLike($n - 2)
}

private func runPhase4Check(): int {
    map $s0 = Memory::gcStats()
    map $s1 = Memory::gcStats()
    int $statCost = $s1["total_allocs"] - $s0["total_allocs"]

    int $structSum = 0
    int $i = 0
    while ($i < 1000) {
        AccPair $p = new AccPair($i, $i * 8)
        int $deadVal = ($p->a + $p->b) * 4
        $structSum = $structSum + ($p->a + $p->b - $p->a)
        $i++
    }
    map $s2 = Memory::gcStats()
    int $loopDelta = $s2["total_allocs"] - $s1["total_allocs"]
    print($structSum)
    print($loopDelta == $statCost)

    array<int> $arr = [10, 20, 30, 40, 50]
    int $arrSum = 0
    int $k = 0
    while ($k < count($arr)) {
        ($k >= 0 && $k < count($arr)) ? {
            $arrSum = $arrSum + $arr[$k]
        }
        $k++
    }
    print($arrSum)

    int $neg = -7
    print($neg * 8)
    print($neg + 0)
    print($neg - $neg)
    print($neg * 0)
    int $minI = (-9223372036854775807 - 1)
    print($minI)
    float $negZero = 0.0 * -1.0
    print(1.0 / $negZero < 0.0)

    print(pureFib(22))
    print(impureFibLike(5))
    print(Phase4PurityTracker::$calls)
    return 0
}
runPhase4Check()
`
	const want = "3996000 true 150 -56 -7 0 0 -9223372036854775808 true 17711 5 15"

	cli := wbBuildJossCLI(t)
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(mainPath, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}

	out, stderr := jitAndAOTStreams(t, cli, dir)
	if stderr != "" || strings.Join(strings.Fields(out), " ") != want {
		t.Fatalf("JIT/AOT Phase 4 differential mismatch:\nstdout=%q\nstderr=%q\nwant=%q", out, stderr, want)
	}

	if qemu, err := exec.LookPath("qemu-aarch64"); err == nil {
		armExe, buildOut, buildErr := wbBuildWithCLI(t, dir, "main.joss", "phase4_opt_arm64", "", "--target", "linux-arm64")
		if buildErr != nil {
			t.Fatalf("linux-arm64 build failed: %v\n%s", buildErr, buildOut)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, qemu, armExe)
		cmd.Dir = dir
		var armOut, armErr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &armOut, &armErr
		if err := cmd.Run(); err != nil {
			t.Fatalf("qemu-aarch64 Phase 4 run failed: %v\nout=%q\nerr=%q", err, armOut.String(), armErr.String())
		}
		if armOut.String() != out || armErr.String() != stderr {
			t.Fatalf("linux-arm64 Phase 4 mismatch vs amd64:\narm64=(%q,%q)\namd64=(%q,%q)", armOut.String(), armErr.String(), out, stderr)
		}
	}
}

func TestNativeResourceCleanupParity(t *testing.T) {
	assertDifferential(t, "deferred_binary_cleanup", `
public func snapshotBytes(): string {
    var $b = new ByteBuffer(4)
    defer { $b->free() }
    string $data = base64_decode("QQBC")
    int $i = 0
    while ($i < strlen($data)) {
        $b->appendByte(__joss_string_byte_at($data, $i))
        $i++
    }
    return $b->toString()
}
echo base64_encode(snapshotBytes())
`)
}

func TestSelfHostLexerLongestSymbol(t *testing.T) {
	var symbols []string
	var want strings.Builder
	col := 1
	for _, def := range parser.SymbolDefinitions() {
		symbols = append(symbols, def.Literal)
		fmt.Fprintf(&want, "%d:%s;\n", col, def.Literal)
		col += len(def.Literal) + 1
	}
	source := fmt.Sprintf(`var $lex = new CompilerLexer("%s")
foreach ($lex->tokenize() as $token) {
    ($token->kind == "symbol") ? {
        echo strval($token->column) . ":" . $token->lexeme . ";"
    }
}
`, strings.Join(symbols, " "))
	assertManagedOutput(t, []byte(source), want.String())
}

func TestNativeResourceFunctionParity(t *testing.T) {
	assertManagedOutput(t, []byte(`public func newBytes(): ByteBuffer { return new ByteBuffer(4) }
public func releaseBytes(ByteBuffer $bytes): void { $bytes->free() }
public func readBytes(): string {
    var $b = newBytes()
    defer { releaseBytes($b) }
    $b->appendByte(65)
    $b->appendByte(0)
    $b->appendByte(66)
    return $b->toString()
}
echo base64_encode(readBytes())`), "QQBC\n")
}

func TestNative_CPUWatch(t *testing.T) {
	source := `
var $w = new CPUWatch()
int $start = CPUWatch::micros()
print($start >= 0 && CPUWatch::micros() >= $start)
print($w->observe(-1, 1000000, 1))
int $i = 0
while ($i < 3) {
    print($w->observe(100000, 1000000, 10) == "")
    $i++
}
print($w->baselineMicros())
// Three times the traffic at the same cost, then a single spike.
print($w->observe(300000, 1000000, 30) == "")
print($w->observe(200000, 1000000, 10) == "")
print($w->observe(100000, 1000000, 10) == "")
$i = 0
while ($i < 4) {
    print("cost=" . $w->observe(200000, 1000000, 10))
    $i++
}
$i = 0
while ($i < 2) {
    print("reset=" . $w->observe(0, 1000000, 0))
    print("busy=" . $w->observe(900000, 1000000, 0))
    print("busy=" . $w->observe(900000, 1000000, 0))
    print("busy=" . $w->observe(900000, 1000000, 0))
    $i++
}
`
	stdout, stderr := compileAndRunNativeMemoryProbe(t, "cpu_watch", source)
	want := "true\nJOSS-CPU-003\ntrue\ntrue\ntrue\n10000\ntrue\ntrue\ntrue\ncost=\ncost=\ncost=JOSS-CPU-002\ncost=" + strings.Repeat("\nreset=\nbusy=\nbusy=\nbusy=JOSS-CPU-001", 2)
	if strings.TrimSpace(strings.ReplaceAll(stdout, "\r\n", "\n")) != want || stderr != "" {
		t.Fatalf("CPU observer stdout %q stderr %q", stdout, stderr)
	}
}

func TestNativeRequestCostWarnings(t *testing.T) {
	source := `
var $m = new JossRequestMetrics()
$m->focus(5000,5000,0)
echo $m->warning == ""
$m->focus(499999,99999,49999999)
echo $m->warning == ""
$m->focus(50000,1000,50000000)
echo $m->warning
$m->focus(500000,100000,0)
echo $m->warning
$m->recordJSONCost(true,2239031)
$m->recordJSONCost(false,91207)
$m->focus(3175242,2390124,0)
echo $m->warning
$m->focus(1000,1000,0)
echo $m->warning == ""
var $external = new JossRequestMetrics()
$external->record(true,microtime(true) - 1.0,CPUWatch::micros())
$external->focus(1100000,2000,0)
echo $external->warning
var $db = new JossRequestMetrics()
$db->record(false,microtime(true) - 1.0,CPUWatch::micros())
$db->focus(1100000,2000,0)
echo $db->warning
`
	out, stderr := compileAndRunNativeMemoryProbe(t, "request_cost_warnings", source)
	out = strings.ReplaceAll(out, "\r\n", "\n")
	for _, want := range []string{"true\ntrue\n", "[pausa GC 50 ms]", "[CPU proceso 100 ms, sin atribucion]", "JSONDecoder::decode 2239 ms, JSONEncoder::encode 91 ms", "[duracion 3175 ms, CPU proceso]", "[duracion 1100 ms, HTTP externo", "[duracion 1100 ms, GranDB SQL"} {
		if !strings.Contains(out, want) || strings.Count(out, "[JOSS-CPU-005]") != 5 || strings.Count(out, "true") != 3 || stderr != "" {
			t.Fatalf("missing %q or unexpected warning: %q %q", want, out, stderr)
		}
	}
}

func TestDifferential_RedisFrames(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan struct{})
	defer func() { ln.Close(); <-done }()
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(5 * time.Second))
				args, err := readRESPCommand(bufio.NewReader(c))
				if err != nil || len(args) != 2 || args[0] != "GET" {
					t.Errorf("GET %q: %v", args, err)
					return
				}
				replies := map[string]string{
					"ñ": "$6\r\nñ\r\n\x00x\r\n", "empty": "$0\r\n\r\n", "nil": "$-1\r\n",
					"bad": "$x\r\n\r\n", "end": "$1\r\nx\n\r", "short": "$9\r\nx", "error": "-ERR failure\r\n", "limit": "$536870913\r\n", "type": "+OK\r\n"}
				switch args[1] {
				case "split":
					for _, s := range []string{"$", "5\r", "\nh", "ell", "o\r", "\n"} {
						fmt.Fprint(c, s)
						time.Sleep(2 * time.Millisecond)
					}
				case "big":
					fmt.Fprintf(c, "$80000\r\n%s\r\n", strings.Repeat("abcd", 20000))
				default:
					fmt.Fprint(c, replies[args[1]])
				}
			}()
		}
	}()
	src := fmt.Sprintf(`
Redis::connect(%q)
print(base64_encode(strval(Redis::get("ñ"))))
print(strval(Redis::get("empty") === ""))
print(Redis::get("split"))
print(strval(Redis::get("big") == str_repeat("abcd", 20000)))
foreach (["nil","bad","end","short","error","limit","type"] as $key) {
    print(strval(Redis::get($key) === null))
}
`, ln.Addr().String())
	assertManagedOutput(t, []byte(src), "w7ENCgB4\ntrue\nhello\n"+strings.Repeat("true\n", 8))
}

// ZIP extraction requires a fresh destination, including between JIT and AOT.
func TestDifferential_NativeZipFixture(t *testing.T) {
	cli := wbBuildJossCLI(t)
	for _, mode := range []string{"run", "build"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range []string{"main.joss", "valid.zip", "invalid.zip", "crc.zip"} {
				data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "native_zip", name))
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, cli, "run", "main.joss")
			if mode == "build" {
				exe, out, err := wbBuildWithCLI(t, dir, "main.joss", "archive", "")
				if err != nil {
					t.Fatalf("build: %v %s", err, out)
				}
				cmd = exec.CommandContext(ctx, exe)
			}
			cmd.Dir = dir
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil || stdout.String() != "ZIP OK\n" || stderr.Len() != 0 {
				t.Fatalf("ZIP: %v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
			}
			for _, file := range []string{"stored.txt", "fixed.txt", "nested/data.bin"} {
				if _, err := os.Stat(filepath.Join(dir, "out", file)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestDifferential_AwaitChecksDynamicValue(t *testing.T) {
	const noTask = `public func waitFor(mixed $value): mixed {return await($value)}
public func main(): int {
    print(await(42) === null)
    print(waitFor(4194304) === null)
    print(waitFor("text") === null)
    print(waitFor(null) === null)
    print(waitFor(false) === null)
    print(waitFor([1, 2]) === null)
    print(waitFor({"a": 1}) === null)
    return 0
}`
	const withTask = `public func waitFor(mixed $value): mixed {return await($value)}
public func main(): int {
    var $task = async {return 42}
    print(waitFor(4194304) === null)
    print(waitFor($task) === 42)
    cancel($task)
    print(waitFor($task) === 42)
    print(await($task) === 42)
    var $tasks = [$task]
    print(await($tasks[0]) === 42)
    print(waitFor("text") === null)
    return 0
}`
	cli := wbBuildJossCLI(t)
	assertJITAndAOTOutput(t, cli, noTask, "true true true true true true true")
	assertJITAndAOTOutput(t, cli, withTask, "true true true true true true")
}

// Route data and captured providers expire with the handler. Process-wide
// defaults are readable again after a request excludes or appends a URL.
func TestDifferential_SitemapRequestOwnership(t *testing.T) {
	const source = `
public func visit(int $n): void {
    __joss_http_request_begin()
    JossHTTPContext::bind({"user": $n}, {})
    string $url = "/user-" . strval(Request::input("user"))
    string $before = Sitemap::generate("https://example.test")
    guard (str_contains($before, "/baseline") && !str_contains($before, "/user-") && !str_contains($before, "/private")) : {
        throw "request inherited a previous change"
    }
    Sitemap::add($url, "daily", "0.7")
    Sitemap::exclude("/baseline")
    Sitemap::provider(func() { return ["/private" . $url] })
    string $during = Sitemap::generate("https://example.test")
    guard (!str_contains($during, "/baseline") && str_contains($during, ".test" . $url) && str_contains($during, "/private" . $url)) : {
        throw "request-local entry or closure was lost"
    }
    __joss_http_request_end()
}
public func main(): int {
    Sitemap::add("/baseline", "daily", "0.8")
    Sitemap::exclude("/secret")
    Sitemap::provider(func() { return ["/permanent", "/secret"] })
    int $i = 0
    while ($i < 24) {
        visit($i)
        $i++
    }
    string $xml = Sitemap::generate("https://example.test")
    print(str_contains($xml, "/baseline"))
    print(str_contains($xml, "/permanent"))
    print(str_contains($xml, "/secret"))
    print(str_contains($xml, "/user-"))
    print(str_contains($xml, "/private"))
    return 0
}`
	assertManagedOutput(t, []byte(source), "true\ntrue\nfalse\nfalse\nfalse\n")
}

func TestDifferential_DateTimeZoneOffsets(t *testing.T) {
	const source = `
var $created = DateTime::create(2000, 1, 1)
echo $created->iso()
foreach (["2000-01-01 00:00:00", "2000-01-01T00:00:00Z", "2000-01-01T05:30:00.500+05:30", "1999-12-31T20:30:00-03:30"] as $text) {
    var $dt = DateTime::parse($text)
    echo "|" . strval($dt->timestamp()) . ":" . $dt->iso()
}
var $later = DateTime::parse("1999-12-31T20:30:00-03:30")->add(DateInterval::hours(4))
echo "|" . $later->iso()
foreach (["+24:00", "-03:60", "+1a:00", "+0500", "-02:10x"] as $invalid) {
    try {
        var $bad = DateTime::parse("2000-01-01T00:00:00" . $invalid)
        echo $bad->iso()
    } catch ($error) {
        echo "|invalid"
    }
}
`
	assertManagedOutput(t, []byte(source), "2000-01-01T00:00:00Z\n"+
		"|946684800:2000-01-01T00:00:00Z\n|946684800:2000-01-01T00:00:00Z\n"+
		"|946684800:2000-01-01T05:30:00+05:30\n|946684800:1999-12-31T20:30:00-03:30\n"+
		"|2000-01-01T00:30:00-03:30\n"+strings.Repeat("|invalid\n", 5))
}

func TestDifferential_EmbeddedAssetTable(t *testing.T) {
	cli := wbBuildJossCLI(t)
	for _, embedded := range []bool{false, true} {
		dir := t.TempDir()
		if embedded {
			if err := os.Mkdir(filepath.Join(dir, "public"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "public", "hello.txt"), []byte("hola"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		const source = `public func main(): int {
    print(__joss_get_embedded_asset("/hello.txt") == "hola")
    print(__joss_get_embedded_asset("/absent.txt") == "")
    return 0
}`
		if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
		out, stderr := jitAndAOTStreams(t, cli, dir)
		if got, want := strings.Join(strings.Fields(out), " "), fmt.Sprintf("%t true", embedded); got != want || stderr != "" {
			t.Fatalf("stdout=%q, stderr=%q, want %q", got, stderr, want)
		}
	}
}

func TestDifferential_OwnershipDropOnAllExits(t *testing.T) {
	const source = `public class DropToken {
    public string $id = ""
    public func Init(string $id): void {
        $this->id = $id
    }
    public func free(): void {
        print("free:" . $this->id)
    }
}

public func exitReturn(): string {
    own<DropToken> $first = new DropToken("r1")
    own<DropToken> $second = new DropToken("r2")
    print("body:return")
    return "ok"
}

public func exitThrow(): void {
    own<DropToken> $first = new DropToken("t1")
    own<DropToken> $second = new DropToken("t2")
    print("body:throw")
    throw "boom"
}

public func exitBreak(): void {
    int $i = 0
    while ($i < 3) {
        $i++
        own<DropToken> $outer = new DropToken("b" . strval($i) . "a")
        own<DropToken> $inner = new DropToken("b" . strval($i) . "b")
        ($i == 2) ? {
            print("hit:break")
            break
        }
        print("step:break:" . strval($i))
    }
    print("after:break")
}

public func exitContinue(): void {
    int $i = 0
    while ($i < 3) {
        $i++
        own<DropToken> $outer = new DropToken("c" . strval($i) . "a")
        own<DropToken> $inner = new DropToken("c" . strval($i) . "b")
        ($i == 2) ? {
            print("hit:continue")
            continue
        }
        print("step:continue:" . strval($i))
    }
    print("after:continue")
}

public func main(): int {
    print("ret:" . exitReturn())
    try {
        exitThrow()
    } catch ($err) {
        print("caught:" . strval($err))
    }
    exitBreak()
    exitContinue()
    return 0
}
`
	const want = "body:return free:r2 free:r1 ret:ok body:throw free:t2 free:t1 caught:boom step:break:1 free:b1b free:b1a hit:break free:b2b free:b2a after:break step:continue:1 free:c1b free:c1a hit:continue free:c2b free:c2a step:continue:3 free:c3b free:c3a after:continue"
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, want)
}
