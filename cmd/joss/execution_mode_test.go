package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/bytecode"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/pluginpkg"
)

func TestRetiredInterpreterFlagsAreRejected(t *testing.T) {
	args, err := sanitizeNativeExecutionArgs([]string{"main.joss", "--no-watch"})
	if err != nil || len(args) != 2 || args[0] != "main.joss" || args[1] != "--no-watch" {
		t.Fatalf("clean args = (%v, %v); want [main.joss --no-watch], nil", args, err)
	}

	args, err = sanitizeNativeExecutionArgs([]string{"main.joss", "--native"})
	if err != nil || len(args) != 1 || args[0] != "main.joss" {
		t.Fatalf("legacy --native flag = (%v, %v); want [main.joss], nil", args, err)
	}

	for _, retired := range []string{"--anterior", "--go", "--interpret", "--interpreter"} {
		if _, err := sanitizeNativeExecutionArgs([]string{"main.joss", retired}); err == nil || !strings.Contains(err.Error(), "JOSS-EXEC-001") {
			t.Fatalf("expected JOSS-EXEC-001 error for retired flag %s, got %v", retired, err)
		}
	}
}

func TestNativeJITCacheKeysUseAnalyzedSourceAndEmbeddedEnv(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("JOSS_HOT_RELOAD_URL", "http://127.0.0.1:1/events")
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	prepare := func() *semanticanalyzer.PreparedProgram {
		t.Helper()
		units, issues := semanticanalyzer.LoadProject("main.joss", "app")
		if len(issues) > 0 {
			t.Fatal(issues)
		}
		return &semanticanalyzer.PreparedProgram{Units: units}
	}
	key := func(prepared *semanticanalyzer.PreparedProgram) string {
		return computeNativeJITCacheKey("main.joss", prepared, false, nil)
	}
	write("main.joss", `print("original")`)
	write("env.joss", "APP_ENV=local\n")
	compiled := prepare()
	original := key(compiled)
	write("main.joss", `print("edited")`)
	if key(compiled) != original || key(prepare()) == original {
		t.Fatal("cache key must identify the source that was parsed")
	}
	write("env.joss", "APP_ENV=other\n")
	if key(compiled) == original {
		t.Fatal("changing embedded request environment must invalidate the cache")
	}
}

func TestServerChildPreservesNativeModeThroughReload(t *testing.T) {
	got := serverChildArgs("main.joss", []string{"--port=9000"})
	want := []string{"run", "main.joss", "--port=9000"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("native child args = %v, want %v", got, want)
	}
}

func TestServerChildAlwaysSelectsNativeHTTP(t *testing.T) {
	t.Setenv("JOSS_HTTP_BACKEND", "go")
	var backend, serverMode string
	for _, entry := range serverChildEnv(false) {
		if strings.HasPrefix(strings.ToUpper(entry), "JOSS_HTTP_BACKEND=") {
			backend = strings.TrimPrefix(entry, "JOSS_HTTP_BACKEND=")
		}
		if strings.HasPrefix(strings.ToUpper(entry), "JOSS_SERVER_MODE=") {
			serverMode = strings.TrimPrefix(entry, "JOSS_SERVER_MODE=")
		}
	}
	if backend != "native" {
		t.Errorf("child HTTP backend = %q, want native", backend)
	}
	if serverMode != "1" {
		t.Errorf("child server mode = %q, want 1", serverMode)
	}
}

func TestProjectHTTPServerDetectionUsesPreparedCallFacts(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	source := `public func main(): int {
    Server::start()
    return 0
}`
	if err := os.WriteFile("main.joss", []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if !projectUsesHTTPServer("main.joss") {
		t.Fatal("project with resolved Server::start should be detected as an HTTP server")
	}
	if err := os.WriteFile("main.joss", []byte(`public func main(): int {
    return 0
}`), 0600); err != nil {
		t.Fatal(err)
	}
	if projectUsesHTTPServer("main.joss") {
		t.Fatal("the Standard Library's own server definitions must not mark a CLI project as an HTTP server")
	}
}

func TestHTTPBuildIsStrictlyNative(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile("main.joss", []byte(`public func main(): int {
    Server::start()
    return 0
}`), 0600); err != nil {
		t.Fatal(err)
	}
	hostTarget := native.HostTarget()
	targetStr := hostTarget.DashString()
	ext := ""
	if hostTarget.OS == "windows" {
		ext = ".exe"
	}

	nativeOutput, err := buildNativeProgram("main.joss", filepath.Join("build", "native_http"+ext), targetStr, false, false, false, false, "auto")
	if err != nil {
		t.Fatalf("native HTTP build failed: %v", err)
	}
	contents, err := os.ReadFile(nativeOutput)
	if err != nil {
		t.Fatal(err)
	}
	validMagic := false
	switch hostTarget.OS {
	case "windows":
		validMagic = len(contents) >= 2 && string(contents[:2]) == "MZ"
	case "linux":
		validMagic = len(contents) >= 4 && string(contents[:4]) == "\x7fELF"
	case "darwin":
		validMagic = len(contents) >= 4 && (bytes.Equal(contents[:4], []byte{0xcf, 0xfa, 0xed, 0xfe}) || bytes.Equal(contents[:4], []byte{0xca, 0xfe, 0xba, 0xbe}))
	default:
		validMagic = len(contents) > 0
	}
	if !validMagic {
		t.Fatalf("native HTTP build did not emit a native %s executable", hostTarget.OS)
	}
	if bytes.Contains(contents, []byte("JOSS_RUNNER_DATA")) {
		t.Fatal("native HTTP build must never embed legacy runner data")
	}

	if err := os.WriteFile("broken.joss", []byte(`public func main(): int {
    Server::start()
    return "wrong-type"
}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := buildNativeProgram("broken.joss", filepath.Join("build", "broken"+ext), targetStr, false, false, false, false, "auto"); err == nil {
		t.Fatal("build must fail on static semantic errors")
	}
}

func TestNativeCapabilityGapDetection(t *testing.T) {
	if !isNativeCapabilityGap(errors.New("JOSS-NATIVE-001: unsupported call")) {
		t.Fatal("native capability diagnostic should be detected")
	}
	if !isNativeCapabilityGap(errors.New("capacidades AOT no disponibles: Socket::listen")) {
		t.Fatal("AOT capability validation error should be detected")
	}
	for _, err := range []error{
		nil,
		errors.New("syntax error"),
		errors.New("IR verifier internal failure"),
	} {
		if isNativeCapabilityGap(err) {
			t.Errorf("%v must not be classified as a capability gap", err)
		}
	}
}

func TestBuildAcceptsPureJossServicesAndPreparesProjectAssets(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)

	if err := os.WriteFile("main.joss", []byte(`public func main(): int {
    Cache::get("probe")
    return 0
}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join("assets", "css"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("assets", "css", "probe.scss"), []byte("body { color: red; }"), 0600); err != nil {
		t.Fatal(err)
	}

	// Cache is implemented in pure Joss (std/*.joss), so the AOT preflight must accept it.
	if _, err := buildNativeProgram("main.joss", "", "windows-amd64", false, false, false, false, "native"); err != nil {
		t.Fatalf("pure-Joss Cache service must build natively, got %v", err)
	}
}

func TestBuildUsesCompactAOTWhenNoHostCapabilityIsNeeded(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	if err := os.WriteFile("main.joss", []byte(`public func main(): int {
    return 0
}`), 0600); err != nil {
		t.Fatal(err)
	}

	output, err := buildNativeProgram("main.joss", "", "windows-amd64", true, false, false, false, "native")
	if err != nil {
		t.Fatalf("native build should select AOT for a pure program: %v", err)
	}
	contents, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(contents) < 2 || string(contents[:2]) != "MZ" {
		t.Fatalf("pure native build is not a PE executable: prefix=%q", contents[:min(2, len(contents))])
	}
	if bytes.Contains(contents, []byte("JOSS_RUNNER_DATA")) {
		t.Fatal("pure native build unexpectedly embeds a Go compatibility runner")
	}
	if len(contents) > 80*1024 {
		t.Fatalf("pure native build size = %d bytes, exceeds the 80 KiB compact profile goal", len(contents))
	}
}

func buildTestJPArchive(t *testing.T, pluginName, source string) []byte {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(source))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("plugin parse errors: %v", p.Errors())
	}
	bcBytes, err := bytecode.Encode(prog)
	if err != nil {
		t.Fatalf("bytecode.Encode failed: %v", err)
	}
	jpBytes, err := pluginpkg.Build(pluginpkg.Metadata{
		Name:     pluginName,
		Version:  "1.0.0",
		Bytecode: "bytecode/main.jbc",
	}, map[string][]byte{
		"bytecode/main.jbc": bcBytes,
	})
	if err != nil {
		t.Fatalf("pluginpkg.Build failed: %v", err)
	}
	return jpBytes
}

func TestAppendProjectPluginUnitsFindsSubdirPluginsAndDeduplicates(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)

	jpBytes := buildTestJPArchive(t, "math_ext", `public func plugin_double(int $x): int {
    return $x * 2
}`)

	subDir := filepath.Join(root, "subapp")
	subPluginDir := filepath.Join(subDir, "plugins", "math_ext", "latest")
	if err := os.MkdirAll(subPluginDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subPluginDir, "math_ext.jp"), jpBytes, 0644); err != nil {
		t.Fatal(err)
	}
	// Also place the same plugin at the workspace root to verify Path deduplication.
	rootPluginDir := filepath.Join(root, "plugins", "math_ext", "latest")
	if err := os.MkdirAll(rootPluginDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPluginDir, "math_ext.jp"), jpBytes, 0644); err != nil {
		t.Fatal(err)
	}

	entryPath := filepath.Join("subapp", "main.joss")
	if err := os.WriteFile(entryPath, []byte(`public func main(): int { return 0 }`), 0644); err != nil {
		t.Fatal(err)
	}

	units := appendProjectPluginUnits([]semanticanalyzer.SourceUnit{{Path: entryPath}}, entryPath)
	pluginCount := 0
	for _, u := range units {
		if strings.HasPrefix(u.Path, "<plugin:math_ext/") {
			pluginCount++
		}
	}
	if pluginCount != 1 {
		t.Fatalf("expected exactly 1 deduplicated math_ext plugin unit, got %d (%+v)", pluginCount, units)
	}
}

func TestPluginDispatchIRAndNativeAOTExecution(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)

	pluginSrc := `public func plugin_double(int $x): int {
    return $x * 2
}

public func add_offset(int $x, int $offset = 10): int {
    return $x + $offset
}

public class Greeter {
    private string $prefix = "Hello "
    public func hello(string $name): string {
        return $this->prefix . $name
    }
}`
	jpBytes := buildTestJPArchive(t, "math_ext", pluginSrc)
	pluginDir := filepath.Join("sub", "plugins", "math_ext", "latest")
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginDir, "math_ext.jp"), jpBytes, 0644); err != nil {
		t.Fatal(err)
	}

	entryPath := filepath.Join("sub", "main.joss")
	mainSrc := `public func main(): int {
    int $a = intval(Plugin::call("math_ext", "plugin_double", [21]))
    int $b = intval(Plugin::call("math_ext", "add_offset", [5]))
    string $c = strval(Plugin::call("math_ext", "Greeter::hello", ["Ana"]))
    string $d = strval(Plugin::call("math_ext", "hello", ["Bob"]))
    print($a)
    print($b)
    print($c)
    print($d)
    return 0
}`
	if err := os.WriteFile(entryPath, []byte(mainSrc), 0644); err != nil {
		t.Fatal(err)
	}

	units, parseDiags := semanticanalyzer.LoadProject(entryPath, "app")
	if len(parseDiags) > 0 {
		t.Fatalf("unexpected parse diagnostics: %v", parseDiags)
	}
	units = appendProjectPluginUnits(units, entryPath)
	report := core.AnalyzeSourceUnits(units)
	if report.HasErrors() {
		report.PrintReport()
		t.Fatal("semantic analysis failed")
	}
	irProg, err := lowerPreparedProject(report.Prepared, entryPath)
	if err != nil {
		t.Fatalf("lowerPreparedProject failed: %v", err)
	}
	if irProg.Functions["__joss_plugin_dispatch"] == nil {
		t.Fatal("expected __joss_plugin_dispatch to be synthesized and retained")
	}
	for _, fnName := range []string{"plugin_double", "add_offset", "Greeter_hello"} {
		if irProg.Functions[fnName] == nil {
			t.Fatalf("expected plugin function %q to be lowered and retained", fnName)
		}
	}
	mainFn := irProg.Functions["main"]
	if mainFn == nil || mainFn.EntryBlock == nil {
		t.Fatal("expected main function in IR")
	}
	foundReg := false
	for _, inst := range mainFn.EntryBlock.Instructions {
		if cr, ok := inst.(*ir.CallRuntimeInst); ok && cr.Func == "joss_register_plugin_dispatcher" {
			if len(cr.Args) == 1 {
				if fp, okFp := cr.Args[0].(*ir.ConstFnPtr); okFp && fp.FnName == "__joss_plugin_dispatch" {
					foundReg = true
				}
			}
		}
	}
	if !foundReg {
		t.Fatalf("expected main entry block to register __joss_plugin_dispatch via joss_register_plugin_dispatcher")
	}

	outBin, err := buildNativeProgram(entryPath, filepath.Join("build", "plugin_test"), native.HostTarget().DashString(), false, false, false, false, "auto")
	if err != nil {
		t.Fatalf("native build with plugins failed: %v", err)
	}
	if runtime.GOOS == "windows" && !strings.HasSuffix(strings.ToLower(outBin), ".exe") {
		outBin += ".exe"
	}
	outBytes, err := exec.Command(outBin).CombinedOutput()
	if err != nil {
		t.Fatalf("native plugin binary execution failed: %v\noutput:\n%s", err, string(outBytes))
	}
	got := strings.ReplaceAll(strings.TrimSpace(string(outBytes)), "\r\n", "\n")
	want := "42\n15\nHello Ana\nHello Bob"
	if got != want {
		t.Fatalf("native plugin binary stdout = %q, want %q", got, want)
	}
}

func buildTestJossCLIBinary(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	cliExe := filepath.Join(binDir, "joss")
	if runtime.GOOS == "windows" {
		cliExe += ".exe"
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	buildCmd := exec.Command("go", "build", "-o", cliExe, ".")
	buildCmd.Dir = wd
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to build joss CLI binary: %v\n%s", err, string(out))
	}
	return cliExe
}

func TestCLI_RunAndEvalExecuteStrictlyViaJIT(t *testing.T) {
	cliExe := buildTestJossCLIBinary(t)
	project := t.TempDir()

	mainPath := filepath.Join(project, "main.joss")
	src := `public func main(): int {
    int $x = 20 + 22
    print("jit_res:" . strval($x))
    return 0
}`
	if err := os.WriteFile(mainPath, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}

	runCmd := exec.Command(cliExe, "run", "--no-watch", mainPath)
	runCmd.Dir = project
	runOut, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("joss run --no-watch failed: %v\n%s", err, string(runOut))
	}
	if !strings.Contains(string(runOut), "jit_res:42") {
		t.Fatalf("joss run output = %q, want jit_res:42", string(runOut))
	}

	evalCmd := exec.Command(cliExe, "eval", `print("jit_ok")`)
	evalCmd.Dir = project
	evalOut, err := evalCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("joss eval failed: %v\n%s", err, string(evalOut))
	}
	if !strings.Contains(string(evalOut), "jit_ok") {
		t.Fatalf("joss eval output = %q, want jit_ok", string(evalOut))
	}

	for _, retired := range []string{"--go", "--anterior"} {
		badCmd := exec.Command(cliExe, "run", retired, mainPath)
		badCmd.Dir = project
		badOut, err := badCmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected non-zero exit for joss run %s, got success: %s", retired, string(badOut))
		}
		if !strings.Contains(string(badOut), "JOSS-EXEC-001") {
			t.Fatalf("expected JOSS-EXEC-001 for joss run %s, got: %s", retired, string(badOut))
		}
	}
}

func TestCLI_ServerAndProgramRejectRetiredInterpreterFlags(t *testing.T) {
	cliExe := buildTestJossCLIBinary(t)
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "main.joss"), []byte(`public func main(): int { return 0 }`), 0600); err != nil {
		t.Fatal(err)
	}

	cases := [][]string{
		{"server", "start", "--go"},
		{"program", "start", "--anterior"},
	}
	for _, argv := range cases {
		cmd := exec.Command(cliExe, argv...)
		cmd.Dir = project
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected non-zero exit for joss %v, got success: %s", argv, string(out))
		}
		if !strings.Contains(string(out), "JOSS-EXEC-001") {
			t.Fatalf("expected JOSS-EXEC-001 for joss %v, got: %s", argv, string(out))
		}
	}
}

func TestCLI_BuildExecutesStrictlyViaAOT(t *testing.T) {
	cliExe := buildTestJossCLIBinary(t)
	project := t.TempDir()

	mainPath := filepath.Join(project, "main.joss")
	src := `public func main(): int {
    print("aot_ok")
    return 0
}`
	if err := os.WriteFile(mainPath, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}

	outExe := filepath.Join(project, "app_aot")
	if runtime.GOOS == "windows" {
		outExe += ".exe"
	}

	buildCmd := exec.Command(cliExe, "build", mainPath, "-o", outExe)
	buildCmd.Dir = project
	buildOut, err := buildCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("joss build failed: %v\n%s", err, string(buildOut))
	}

	execOut, err := exec.Command(outExe).CombinedOutput()
	if err != nil {
		t.Fatalf("AOT binary execution failed: %v\n%s", err, string(execOut))
	}
	if strings.TrimSpace(string(execOut)) != "aot_ok" {
		t.Fatalf("AOT binary output = %q, want aot_ok", string(execOut))
	}
}

func TestCLI_NativeMemoryGCAndArenaZeroLeaks(t *testing.T) {
	cliExe := buildTestJossCLIBinary(t)
	project := t.TempDir()

	mainPath := filepath.Join(project, "main.joss")
	src := `public func main(): int {
    JossGC $gc = new JossGC()
    defer { $gc->freeAll() }
    $gc->setGOGC(100)
    $gc->setSoftMemLimit(16777216)
    int $a = $gc->alloc(64)
    int $b = $gc->alloc(64)
    ($a == 0 || $b == 0) ? { return 10 }
    $gc->addRoot($a)
    $gc->addEdge($a, $b)
    $gc->addEdge($b, $a)
    int $freed1 = $gc->collect()
    (($freed1 != 0) || ($gc->liveCount() != 2)) ? { return 11 }

    $gc->removeRoot($a)
    int $freed2 = $gc->collect()
    (($freed2 != 2) || !$gc->assertZeroLeaks()) ? { return 12 }

    JossArena $arena = new JossArena(4096)
    defer { $arena->destroy() }
    ArenaHandle $h1 = $arena->allocChecked(64)
    (!$arena->isHandleValid($h1)) ? { return 13 }
    (!$arena->writeWord($h1, 0, 123456)) ? { return 14 }
    ($arena->readWord($h1, 0) != 123456) ? { return 15 }

    ArenaHandle $h2 = $arena->moveHandle($h1)
    ($arena->isHandleValid($h1) || !$arena->isHandleValid($h2)) ? { return 24 }
    ($arena->writeWord($h1, 0, 999)) ? { return 25 }
    ($arena->readWord($h2, 0) != 123456) ? { return 26 }

    JossBytes? $promoted = $arena->snapshot($h2)
    guard ($promoted != null) : { return 16 }
    $arena->reset()
    ($arena->isHandleValid($h2)) ? { return 17 }
    ($arena->writeWord($h2, 0, 999)) ? { return 18 }
    ($promoted->readU32LE(0) != 123456) ? { return 27 }

    $arena->setMaxBytes(8192)
    ArenaHandle $overBudget = $arena->allocChecked(16384)
    ($arena->isHandleValid($overBudget)) ? { return 19 }

    mixed $scopeRes = JossArena::withScope(4096, 8192, func(JossArena $sc): int {
        ArenaHandle $hs = $sc->allocChecked(32)
        ($sc->writeWord($hs, 0, 777)) ? {
            return $sc->readWord($hs, 0)
        }
        return 0
    })
    (intval($scopeRes) != 777) ? { return 20 }
    (__joss_arena_is_active()) ? { return 21 }

    bool $caught = false
    try {
        JossArena::withScope(4096, 8192, func(JossArena $outer): void {
            ArenaHandle $outerWord = $outer->allocChecked(8)
            $outer->writeWord($outerWord, 0, 12345)
            try {
                JossArena::withScope(4096, 8192, func(JossArena $inner): void {
                    ArenaHandle $innerWord = $inner->allocChecked(8)
                    $inner->writeWord($innerWord, 0, 67890)
                    throw "inner"
                })
            } catch ($error) {
                guard (__joss_arena_is_active() && $outer->readWord($outerWord, 0) == 12345) : {
                    throw "outer scope corrupted"
                }
                throw "outer"
            }
        })
    } catch ($error) {
        $caught = ($error == "outer")
    }
    (!$caught || __joss_arena_is_active()) ? { return 28 }

    int $i = 0
    while ($i < 200) {
        int $tmp = $gc->alloc(128)
        ($tmp == 0) ? { return 22 }
        $i = $i + 1
    }
    $gc->freeAll()
    $arena->destroy()
    (!JossMemDiagnostics::assertZeroLeaks($gc, $arena)) ? { return 23 }

    print("mem_safety_zero_leaks_ok")
    return 0
}`
	if err := os.WriteFile(mainPath, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}

	runCmd := exec.Command(cliExe, "run", mainPath)
	runCmd.Dir = project
	runOut, err := runCmd.CombinedOutput()
	if got := strings.TrimSpace(string(runOut)); err != nil || got != "mem_safety_zero_leaks_ok" {
		t.Fatalf("joss run memory probe: %v, output %q", err, got)
	}

	outExe := filepath.Join(project, "mem_safe_aot")
	if runtime.GOOS == "windows" {
		outExe += ".exe"
	}

	buildCmd := exec.Command(cliExe, "build", mainPath, "-o", outExe)
	buildCmd.Dir = project
	buildOut, err := buildCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("joss build failed: %v\n%s", err, string(buildOut))
	}

	execOut, err := exec.Command(outExe).CombinedOutput()
	if err != nil {
		t.Fatalf("mem_safe_aot execution failed: %v\n%s", err, string(execOut))
	}
	if strings.TrimSpace(string(execOut)) != "mem_safety_zero_leaks_ok" {
		t.Fatalf("mem_safe_aot output = %q, want mem_safety_zero_leaks_ok", string(execOut))
	}
}

func TestCLI_Stage1SelfHostedCompilerAndStdlibNativeAOT(t *testing.T) {
	cliExe := buildTestJossCLIBinary(t)
	project := t.TempDir()

	mainPath := filepath.Join(project, "main.joss")
	src := `public func main(): int {
    JossGC $gc = new JossGC()
    defer { $gc->freeAll() }
    JossArena $arena = new JossArena(4096)
    defer { $arena->destroy() }
    SelfHostedCLI $cli = new SelfHostedCLI()
    string $progSrc = "int $i = 0\nint $s = 0\nwhile ($i < 10) { $s = $s + $i; $i = $i + 1 }\nreturn $s"
    bool $fixed = $cli->verifyStage1Stage2FixedPoint($progSrc, "pe", "amd64")
    (!$fixed) ? { return 31 }

    SelfHostedCompiler $comp = new SelfHostedCompiler()
    array<int> $pe = $comp->compile($progSrc, "pe", "amd64")
    (($comp->error != "") || (count($pe) < 512)) ? { return 32 }

    $gc->freeAll()
    $arena->destroy()
    (!JossMemDiagnostics::assertZeroLeaks($gc, $arena)) ? { return 33 }

    print("stage1_native_bootstrap_ok")
    return 0
}`
	if err := os.WriteFile(mainPath, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}

	stage1Exe := filepath.Join(project, "stage1_joss")
	if runtime.GOOS == "windows" {
		stage1Exe += ".exe"
	}

	buildCmd := exec.Command(cliExe, "build", mainPath, "-o", stage1Exe)
	buildCmd.Dir = project
	buildOut, err := buildCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("joss build stage1_joss failed: %v\n%s", err, string(buildOut))
	}

	execOut, err := exec.Command(stage1Exe).CombinedOutput()
	if err != nil {
		t.Fatalf("stage1_joss execution failed: %v\n%s", err, string(execOut))
	}
	if strings.TrimSpace(string(execOut)) != "stage1_native_bootstrap_ok" {
		t.Fatalf("stage1_joss output = %q, want stage1_native_bootstrap_ok", string(execOut))
	}
}

func TestCLI_Stage2SelfHostedCLIBootstrapFixedPoint(t *testing.T) {
	cliExe := buildTestJossCLIBinary(t)
	project := t.TempDir()

	mainPath := filepath.Join(project, "main.joss")
	src := `public func main(): int {
    Stage2CLI $cli = new Stage2CLI()
    string $ver = $cli->dispatch("version", "")
    ($ver != "joss-stage2 native") ? { return 41 }

    string $progSrc = "int $i = 0\nint $acc = 0\nwhile ($i < 8) { $acc = $acc + $i; $i = $i + 1 }\nreturn $acc"
    string $chk = $cli->dispatch("check", $progSrc)
    ($chk != "ok") ? { return 42 }

    string $bld = $cli->dispatch("build", $progSrc, "pe", "amd64")
    ($bld != "built") ? { return 43 }

    string $fp = $cli->dispatch("stage2-verify", $progSrc, "pe", "amd64")
    ($fp != "stage2==stage3") ? { return 44 }

    print("stage2_cli_fixed_point_ok")
    return 0
}`
	if err := os.WriteFile(mainPath, []byte(src), 0600); err != nil {
		t.Fatal(err)
	}

	stage2Exe := filepath.Join(project, "stage2_joss")
	if runtime.GOOS == "windows" {
		stage2Exe += ".exe"
	}

	buildCmd := exec.Command(cliExe, "build", mainPath, "-o", stage2Exe)
	buildCmd.Dir = project
	buildOut, err := buildCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("joss build stage2_joss failed: %v\n%s", err, string(buildOut))
	}

	execOut, err := exec.Command(stage2Exe).CombinedOutput()
	if err != nil {
		t.Fatalf("stage2_joss execution failed: %v\n%s", err, string(execOut))
	}
	if strings.TrimSpace(string(execOut)) != "stage2_cli_fixed_point_ok" {
		t.Fatalf("stage2_joss output = %q, want stage2_cli_fixed_point_ok", string(execOut))
	}
}
