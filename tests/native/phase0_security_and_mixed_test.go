package native_test

import (
	"bytes"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/crypto"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestPhase0_MixedLargeIntegerAndTypesDifferentialParity(t *testing.T) {
	src := `
		mixed $x = 100000;
		echo $x;
		$x = "hello";
		echo $x;
		$x = true;
		echo $x;
		var $m = {};
		$m["count"] = 250000;
		$m["name"] = "Ada";
		echo $m["count"];
		echo $m["name"];
	`
	interpOut, ok, errInfo := runInterpreterWithUnits(t, src, nil)
	if !ok {
		t.Fatalf("interpreter failed: %s", errInfo)
	}

	nativeOut, exitCode, err := compileAndRunNative(t, src, "phase0_mixed")
	if err != nil {
		t.Fatalf("native compile/run error: %v", err)
	}
	if exitCode != 0 {
		t.Fatalf("native exit code = %d, output = %q", exitCode, nativeOut)
	}

	if interpOut != nativeOut {
		t.Fatalf("differential mismatch:\ninterpreter:\n%s\nnative:\n%s", interpOut, nativeOut)
	}
}

func TestPhase0_NoBuildTimeEnvSecretEmbedding(t *testing.T) {
	tmpDir := t.TempDir()
	secret := "SUPER_SECRET_API_KEY_987654321"
	if err := os.WriteFile(filepath.Join(tmpDir, ".env"), []byte("API_KEY="+secret+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	origDir, _ := os.Getwd()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origDir)

	src := `echo "ok";`
	p := parser.NewParser(parser.NewLexer(src))
	prog := p.ParseProgram()
	prep := analyzer.PrepareProgram([]analyzer.SourceUnit{{Path: "env_test.joss", Program: prog}}, core.BuildAnalysisEnvironment())
	if prep.HasErrors() {
		t.Fatalf("analyzer errors: %v", prep.Diagnostics)
	}
	irProg, err := ir.LowerAndVerify(prep, "env_test", nil)
	if err != nil {
		t.Fatal(err)
	}
	outBin := filepath.Join(tmpDir, "env_test")
	res, err := native.BuildProgram(irProg, native.BuildOptions{
		Target:     native.HostTarget(),
		Backend:    native.BackendNative,
		OutputPath: outBin,
	})
	if err != nil {
		t.Fatal(err)
	}
	binBytes, err := os.ReadFile(res.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(binBytes, []byte(secret)) {
		t.Fatalf("security regression: build-time .env secret was embedded into native executable")
	}
}

func TestPhase0_NoHardcodedEnvMasterSecret(t *testing.T) {
	t.Setenv("JOSS_ENV_KEY", "")
	t.Setenv("JOSS_MASTER_KEY", "")
	if _, err := crypto.ResolveEnvEncryptionKey(); err == nil {
		t.Fatalf("expected ResolveEnvEncryptionKey to fail when JOSS_ENV_KEY and JOSS_MASTER_KEY are unset")
	}
}

func TestNative_UnixProcessEnvironmentParity(t *testing.T) {
	t.Setenv("JOSS_ENV_KEY", rand.Text())
	dir := t.TempDir()
	source := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(source, []byte(`
echo env("JOSS_TEST_DOCKER_VALUE", "missing")
echo env("JOSS_TEST_DOCKER_FALLBACK", "missing")
`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "env.joss"), []byte("JOSS_TEST_DOCKER_VALUE=\"file\"\nJOSS_TEST_DOCKER_FALLBACK=\"fallback\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	joss := buildJossCLIBinaryForTest(t)
	t.Setenv("JOSS_TEST_DOCKER_VALUE_OTHER", "wrong key")
	t.Setenv("JOSS_TEST_DOCKER_VALUE", "runtime # \"one\"=two\nlast line")
	t.Setenv("JOSS_TEST_DOCKER_FALLBACK", "")
	binary := filepath.Join(dir, "native")
	build := exec.Command(joss, "build", source, "-o", binary)
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for mode, command := range map[string]*exec.Cmd{
		"jit": exec.Command(joss, "run", source),
		"aot": exec.Command(binary),
	} {
		t.Run(mode, func(t *testing.T) {
			command.Dir = dir
			out, err := command.CombinedOutput()
			const want = "runtime # \"one\"=two\nlast line\nfallback"
			if err != nil || strings.TrimSpace(string(out)) != want {
				t.Fatalf("%s output %q, want %q (error: %v)", mode, out, want, err)
			}
		})
	}
}

func TestPhase0_ARM64RejectsSilentStubs(t *testing.T) {
	program := ir.NewProgram("arm64_stub_check")
	fn := ir.NewFunction("main", ir.TypeI64)
	dst := fn.NewTemp(ir.TypeBool, "exists")
	fn.EntryBlock.AddInstruction(&ir.CallBuiltinInst{
		Dest:      dst,
		BuiltinID: "redirect",
		Args:      []ir.Value{ir.NewConstString("/login")},
	})
	fn.EntryBlock.SetTerminator(&ir.ReturnTerminator{Val: ir.NewConstInt(0, ir.TypeI64)})
	program.AddFunction(fn)

	emitter := native.SelectCodeEmitter(native.Target{OS: "linux", Arch: "arm64"}, false)
	if _, _, err := emitter.Compile(program); err == nil || !strings.Contains(err.Error(), "JOSS-NATIVE-001") {
		t.Fatalf("expected ARM64 to reject unimplemented file_exists with JOSS-NATIVE-001, got %v", err)
	}
}

func TestNative_EnvironmentRuntimeFiles(t *testing.T) {
	cli := buildJossCLIBinaryForTest(t)
	dir := t.TempDir()
	work := filepath.Join(dir, "app")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(file, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("main.joss", `
print(env("JOSS_TEST_PARENT","fallback"))
print(env("JOSS_TEST_RUNTIME","fallback"))
print(env("JOSS_TEST_UTF8"))
print(env("JOSS_TEST_EMPTY","bad") . "end")
print(env("JOSS_TEST_MISSING",42))
print(env("JOSS_TEST_DUPLICATE"))
print(env("JOSS_TEST_EQUALS"))
print(env("JOSS_TEST_MISSING") . "end")
print(env("JOSS_TEST_QUOTED"))
`)
	// This binary is intentionally built without configuration to test runtime-only lookup.
	binary := filepath.Join(work, "lookup.exe")
	build := exec.Command(cli, "build", "main.joss", "-o", binary)
	build.Dir = work
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	longValue := strings.Repeat("value", 160)
	t.Setenv("JOSS_TEST_RUNTIME", longValue)
	for _, key := range []string{"PARENT", "UTF8", "EMPTY", "MISSING", "DUPLICATE", "EQUALS", "QUOTED"} {
		t.Setenv("JOSS_TEST_"+key, "")
	}
	config := "# header\r\n JOSS_TEST_UTF8 = \"café mañana\"\r\nJOSS_TEST_EMPTY=\nJOSS_TEST_DUPLICATE=first\nJOSS_TEST_DUPLICATE=second\nbad line\nJOSS_TEST_EQUALS=x=y=z\nJOSS_TEST_QUOTED=\"a b#c\""
	check := func(first string) {
		t.Helper()
		want := first + "\n" + longValue + "\ncafé mañana\nend\n42\nsecond\nx=y=z\nend\na b#c\n"
		for mode, cmd := range map[string]*exec.Cmd{"jit": exec.Command(cli, "run", "main.joss"), "aot": exec.Command(binary)} {
			cmd.Dir = work
			var stdout, stderr bytes.Buffer
			cmd.Stdout = &stdout
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil || stdout.String() != want || stderr.Len() != 0 {
				t.Fatalf("%s: %v stdout=%q stderr=%q", mode, err, stdout.String(), stderr.String())
			}
		}
	}
	write("../env.joss", "JOSS_TEST_PARENT=parent\n"+config)
	write(".env", "JOSS_TEST_PARENT='local'\n"+config)
	check("local")
	write("env.joss", "JOSS_TEST_PARENT=preferred\n"+config)
	check("preferred")
	write("env.joss", "")
	write(".env", "")
	check("parent")
}

func TestNative_EnvironmentOwnerReachability(t *testing.T) {
	for _, target := range []native.Target{{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"}, {OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}, {OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"}, {OS: "android", Arch: "arm64"}} {
		t.Run(target.OS+"_"+target.Arch, func(t *testing.T) {
			p := lowerTestProgram(t, `print(env("JOSS_TEST_RUNTIME", "default"))`, "env_owner", target, true)
			owner := p.Functions["__joss_builtin_env"]
			if owner == nil || owner.SourceFile != "<std/system/environment.joss>" {
				t.Fatal("missing shared environment owner")
			}
			adapter := p.Functions["__joss_process_environment"]
			suffix := "posix"
			if target.OS == "windows" {
				suffix = "windows"
			}
			if adapter == nil || adapter.SourceFile != "<std/sys/environment."+suffix+".joss>" {
				t.Fatal("incorrect process adapter")
			}
			warm, ok := p.Functions["main"].EntryBlock.Instructions[0].(*ir.CallInst)
			if !ok || warm.Callee != "JossEnvironment_initialize" {
				t.Fatal("environment not initialized before application code")
			}
			if _, err := native.BuildProgram(p, native.BuildOptions{Target: target, Backend: native.BackendNative, OutputPath: filepath.Join(t.TempDir(), "env_probe")}); err != nil {
				t.Fatal(err)
			}
		})
	}
	unused := lowerTestProgram(t, `print(123)`, "no_environment", native.HostTarget(), true)
	for _, name := range []string{"__joss_builtin_env", "JossEnvironment_initialize", "__joss_process_environment"} {
		if unused.Functions[name] != nil {
			t.Fatalf("unexpected environment dependency %s", name)
		}
	}
}

func TestNative_EncryptedEnvironmentStartup(t *testing.T) {
	cli := buildJossCLIBinaryForTest(t)
	t.Setenv("JOSS_ENV_KEY", "")
	t.Setenv("JOSS_MASTER_KEY", "")
	t.Setenv("JOSS_PACKAGE_PROBE", "")
	dir := t.TempDir()
	source := filepath.Join(dir, "main.joss")
	binary := filepath.Join(dir, "app.exe")
	secret := rand.Text()
	key := rand.Text() + "ñ🔐"
	if err := os.WriteFile(source, []byte(`print("reached-main")
print(env("JOSS_PACKAGE_PROBE", "missing"))`), 0600); err != nil {
		t.Fatal(err)
	}
	writeEnv := func(value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("JOSS_PACKAGE_PROBE="+value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeEnv(secret)
	run := func(command string, args ...string) (string, error) {
		cmd := exec.Command(command, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(cli, "build", source, "-o", binary); err == nil || !strings.Contains(out, "JOSS_ENV_KEY") {
		t.Fatalf("build without key: %v %q", err, out)
	}
	if _, err := os.Stat(binary); !os.IsNotExist(err) {
		t.Fatal("published executable despite missing key")
	}
	t.Setenv("JOSS_ENV_KEY", key)
	if out, err := run(cli, "build", source, "-o", binary); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	data, err := os.ReadFile(binary)
	if err != nil || bytes.Contains(data, []byte(secret)) || bytes.Contains(data, []byte(key)) {
		t.Fatal("plaintext or key present in native package")
	}
	writeEnv("changed-after-build")
	t.Setenv("JOSS_ENV_KEY", "")
	for _, password := range []string{"", rand.Text()} {
		t.Setenv("JOSS_MASTER_KEY", password)
		out, err := run(binary)
		if err == nil || strings.Contains(out, "reached-main") || strings.Contains(out, secret) {
			t.Fatalf("startup without valid key: %v", err)
		}
	}
	t.Setenv("JOSS_MASTER_KEY", key)
	if out, err := run(binary); err != nil || out != "reached-main\n"+secret+"\n" {
		t.Fatalf("package not restored: %v (%d bytes)", err, len(out))
	}
}

func TestNative_WebPackageRequiresKeyBeforeMain(t *testing.T) {
	cli := buildJossCLIBinaryForTest(t)
	dir := t.TempDir()
	t.Setenv("JOSS_ENV_KEY", "")
	t.Setenv("JOSS_MASTER_KEY", rand.Text())
	t.Setenv("JOSS_WEB_PROBE", "")
	for _, folder := range []string{"app", "config"} {
		if err := os.Mkdir(filepath.Join(dir, folder), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for file, body := range map[string]string{
		"main.joss": `print(env("JOSS_WEB_PROBE","wrong"))`,
		"api.joss":  "", "routes.joss": "", "env.joss": "JOSS_WEB_PROBE=from-package\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(cli, "build", "web")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("web: %v %s", err, out)
	}
	work := filepath.Join(dir, "build")
	if _, err := os.Stat(filepath.Join(work, "env.enc")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "env.joss"), []byte("JOSS_WEB_PROBE=wrong"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func() (string, error) {
		cmd := exec.Command(cli, "run", "main.joss")
		cmd.Dir = work
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(); err != nil || out != "from-package\n" {
		t.Fatalf("packaged JIT: %v %s", err, out)
	}
	t.Setenv("JOSS_MASTER_KEY", "")
	if out, err := run(); err == nil || strings.Contains(out, "from-package") {
		t.Fatal("missing key did not stop packaged JIT")
	}
}

func TestNative_EncryptedEnvironmentBeforeStaticsWithoutEnvCall(t *testing.T) {
	cli := buildJossCLIBinaryForTest(t)
	dir := t.TempDir()
	t.Setenv("JOSS_ENV_KEY", rand.Text())
	t.Setenv("JOSS_MASTER_KEY", "")
	binary := filepath.Join(dir, "probe.exe")
	source := `public func markStartup(): int {
    print("reached-static")
    return 42
}
public class Probe {
    public static int $value = markStartup()
}
print("reached-main")
print(Probe::$value)`
	for name, body := range map[string]string{"main.joss": source, "env.joss": "PROBE=on"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	build := exec.Command(cli, "build", "main.joss", "-o", binary)
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v %s", err, out)
	}
	run := func() (string, error) {
		cmd := exec.Command(binary)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run(); err != nil || out != "reached-static\nreached-main\n42\n" {
		t.Fatalf("authenticated: %v %q", err, out)
	}
	t.Setenv("JOSS_ENV_KEY", "")
	if out, err := run(); err == nil || strings.Contains(out, "reached-") || !strings.Contains(out, "JOSS_ENV_KEY") {
		t.Fatalf("unauthenticated: %v %q", err, out)
	}
}

func TestNative_LocalEnvironmentKey(t *testing.T) {
	cli := buildJossCLIBinaryForTest(t)
	dir, home := t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("JOSS_ENV_KEY", "")
	t.Setenv("JOSS_MASTER_KEY", "")
	secret := rand.Text()
	for name, body := range map[string]string{"main.joss": `print("reached-main")
print(env("LOCAL_ENV_PROBE","missing"))`, "env.joss": "LOCAL_ENV_PROBE=" + secret} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(bin string, args ...string) (string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	var key []byte
	var path string
	for _, name := range []string{"first.exe", "second.exe"} {
		if output, err := run(cli, "build", "main.joss", "-o", name); err != nil {
			t.Fatalf("automatic build: %v %s", err, output)
		}
		paths, err := filepath.Glob(filepath.Join(home, ".joss-env-keys", "*.key"))
		if err != nil || len(paths) != 1 {
			t.Fatalf("expected one external key, got %d", len(paths))
		}
		path = paths[0]
		data, err := os.ReadFile(path)
		if err != nil || len(data) != 64 || key != nil && !bytes.Equal(key, data) {
			t.Fatal("invalid or replaced key")
		}
		key = data
		image, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || bytes.Contains(image, key) || bytes.Contains(image, []byte(secret)) {
			t.Fatal("key or configuration leaked into binary")
		}
	}
	if err := os.Remove(filepath.Join(dir, "env.joss")); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(dir, "first.exe")
	if out, err := run(binary); err != nil || out != "reached-main\n"+secret+"\n" {
		t.Fatalf("local startup failed: %v", err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("0"), 64), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(binary); err == nil || strings.Contains(out, "reached-main") {
		t.Fatal("accepted wrong key")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if out, err := run(binary); err == nil || strings.Contains(out, "reached-main") {
		t.Fatal("accepted missing key")
	}
}
