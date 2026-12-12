package native_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires a Linux or macOS native runner")
	}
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
