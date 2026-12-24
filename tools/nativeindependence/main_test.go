package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && (os.Args[1] == "run" || os.Args[1] == "eval") {
		if tmp, err := os.MkdirTemp("", "joss-native-exec-"); err == nil {
			os.Remove(tmp)
			os.Exit(3)
		}
		if os.Getenv("JOSS_BACKEND") != "" || os.Getenv("HOME") == "" {
			os.Exit(4)
		}
		fmt.Println("isolated")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Run a real subprocess with the same environment as the isolated CLI.
func TestProbeEnvironment(t *testing.T) {
	t.Setenv("JOSS_BACKEND", "not-inherited")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"run", "eval"} {
		dir := t.TempDir()
		if out, err := runCommand(dir, exe, "", command); err != nil || out != "isolated\n" {
			t.Fatalf("%s: %q %v", command, out, err)
		}
		if err := os.Mkdir(filepath.Join(dir, "joss-jit-cache"), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := runCommand(dir, exe, "", command); err == nil {
			t.Fatalf("%s allowed cache", command)
		}
	}
}

func TestExportCLI(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "input"), filepath.Join(dir, "output")
	data := []byte("Joss\x00native")
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := exportCLI(src, dst); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := exportCLI(src, dst); !os.IsExist(err) {
		t.Fatalf("replaced existing file: %v", err)
	}
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("exported bytes: %x %v", got, err)
	}
}

func TestEmissionInventoryBoundary(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	if err := verifyEmissionInventory(); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{"go_selection", "emission"} {
		for _, source := range []string{"pkg/backend/native/driver.go:build", "pkg/jit/allocator_unix.go:publish", "tools/backendseed/main.go:run", "std/compiler/native/backend_seed_test.go:probe", "pkg/backend/native/machine_code_aarch64.go:emit"} {
			input := fmt.Sprintf(`{"schema":1,"operations":{"test":{"variants":[{"source":%q,%q:{"call":1}}]}}}`, source, scope)
			err := checkEmissionInventory(strings.NewReader(input))
			if (err == nil) != strings.Contains(source, "machine_code_aarch64.go") {
				t.Fatalf("unexpected %s decision for %s: %v", scope, source, err)
			}
		}
	}
	for _, raw := range []string{"", "{}", `{"schema":1,"operations":{}}`, `{"schema":1,"operations":{"test":{}}}{}`} {
		if checkEmissionInventory(strings.NewReader(raw)) == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}

func TestImageFreeBootstrapInputs(t *testing.T) {
	for _, host := range bootstrapHosts() {
		if !bootstrapSource(compilerDir+"image_"+host+".go") ||
			bootstrapSource(compilerDir+"images/"+host+".jbc1.z") ||
			bootstrapSource(compilerDir+"seed_backend_"+host+"_generated.go") {
			t.Fatalf("mixed source and image for %s", host)
		}
	}
	for _, file := range []string{manifest, "cmd/joss/main.go", nativeDir + "machine_code_x86_64.go", nativeDir + "machine_code_aarch64.go", compilerDir + "seed_generated.go", "tools/leafseed/main.go", "pkg/jit/entry.s"} {
		if bootstrapSource(file) {
			t.Errorf("unexpected bootstrap input %s", file)
		}
	}
	for _, file := range bootstrapTools {
		if !bootstrapSource(file) || sourceFile(file) {
			t.Errorf("wrong bootstrap/tool ownership %s", file)
		}
	}
}

func TestCleanTree(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	dir := t.TempDir()
	src, cache := filepath.Join(dir, "src"), filepath.Join(dir, "cache")
	if err := copySources(src, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		hostImage(), hostBinding(), manifest, compilerDir + "image_manifest.go", compilerDir + "source_digest.go", compilerDir + "backend_seed.go", compilerDir + "isa/x86_64.joss",
		nativeDir + "link_libraries.go", nativeDir + "joss_backend_phase52_test.go",
		"tests/native/plugin_native_dispatch_test.go", "ejemplos/tutorial-web/main.joss", "ejemplos/http-websocket/main.joss",
	} {
		data, err := os.ReadFile(filepath.Join(src, name))
		if err != nil || len(data) == 0 {
			t.Fatalf("missing input %s: %v", name, err)
		}
	}
	if _, err := os.Stat(josSecurityDir + ".git"); err == nil {
		if _, err := os.Stat(filepath.Join(src, josSecurityDir, "main.joss")); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{
		josSecurityDir + "env.joss", josSecurityDir + "config/ENV.joss", josSecurityDir + "database.sqlite",
		"go.work", "cmd/joss/joss.exe", "pkg/jit/entry.s", "pkg/jit/block.syso", "pkg/jit/icache_linux_arm64.go",
		"pkg/jit/legacy_helper.go", "tools/backendseed/main.go",
		nativeDir + "machine_code_x86_64.go", nativeDir + "machine_code_aarch64.go",
		nativeDir + "native_scheduler.go", nativeDir + "native_image.go", nativeDir + "register_writer.go",
		nativeDir + "legacy_iat_windows.go", nativeDir + "jit_procs_other.go", nativeDir + "leaf.go",
		nativeDir + "jit_procs_windows.go", nativeDir + "jit_procs_unix.go", nativeDir + "jit_procs_darwin.go",
		nativeDir + "pe_emitter.go", nativeDir + "elf_emitter.go", nativeDir + "macho_emitter.go",
		compilerDir + "seed_generated.go", compilerDir + "seed.go", compilerDir + "values.go",
		compilerDir + "isa/forms.joss", compilerDir + "contract.joss", compilerDir + "encoding.joss",
		compilerDir + "seed_backend_unknown_arm64_generated.go",
	} {
		if _, err := os.Lstat(filepath.Join(src, name)); !os.IsNotExist(err) || sourceFile(name) || suiteInput(name) {
			t.Errorf("undeclared input %s", name)
		}
	}
	for _, name := range []string{"jit_imports.go", "jit_imports_windows.go", "jit_imports_unix.go"} {
		if _, err := os.Stat(filepath.Join(src, nativeDir, name)); err != nil || !sourceFile(nativeDir+name) {
			t.Errorf("missing import adapter %s", name)
		}
	}
	windows, err := os.ReadFile(filepath.Join(src, nativeDir, "jit_imports_windows.go"))
	if err != nil || bytes.Contains(windows, []byte("NewCallback")) || bytes.Contains(windows, []byte("InProcessHostBridge")) {
		t.Fatalf("Windows imports still depend on the host callback: %v", err)
	}
	// Inspect real go:embed expansion, platform selection and transitive dependencies.
	if err := verifyDependencies(src, goCommand(src, cache)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, executable("joss")), []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := isolateCLI(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{src, cache} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Fatalf("residual build input %s", name)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "seed.bin"), []byte("extra"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := isolateCLI(dir); err == nil {
		t.Fatal("accepted a sidecar")
	}
}

func TestDependencyGraphRejectsContamination(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name   string
		change func(*dependency)
	}{
		{"clean", nil},
		{"machine code", func(d *dependency) { d.GoFiles = append(d.GoFiles, "machine_code_extra.go") }},
		{"external source", func(d *dependency) { d.Dir = filepath.Dir(root) }},
		{"object", func(d *dependency) { d.SysoFiles = []string{"hidden.syso"} }},
		{"assembly", func(d *dependency) { d.SFiles = []string{"old.s"} }},
		{"embed", func(d *dependency) { d.EmbedFiles = []string{"seed_generated.go"} }},
		{"no host binding", func(d *dependency) { d.GoFiles = nil }},
		{"no image", func(d *dependency) { d.EmbedFiles = d.EmbedFiles[:1] }},
		{"no manifest", func(d *dependency) { d.EmbedFiles = d.EmbedFiles[1:] }},
		{"image used as source", func(d *dependency) { d.GoFiles = append(d.GoFiles, d.EmbedFiles[1]); d.EmbedFiles = d.EmbedFiles[:1] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var graph bytes.Buffer
			for name, file := range map[string]string{"cmd/joss": "main.go", "pkg/jit": "allocator.go", "pkg/backend/native": "driver.go", "std/compiler/native": filepath.Base(hostBinding())} {
				d := dependency{ImportPath: module + name, Dir: filepath.Join(root, name), GoFiles: []string{file}}
				if name == "std/compiler/native" {
					d.GoFiles = append(d.GoFiles, "image_manifest.go")
					d.EmbedFiles = []string{strings.TrimPrefix(manifest, compilerDir), strings.TrimPrefix(hostImage(), compilerDir)}
					if tc.change != nil {
						tc.change(&d)
					}
				}
				if err := json.NewEncoder(&graph).Encode(d); err != nil {
					t.Fatal(err)
				}
			}
			if err := checkGraph(root, &graph); (err == nil) != (tc.change == nil) {
				t.Fatalf("unexpected graph result: %v", err)
			}
		})
	}
}

func TestLinkedSymbols(t *testing.T) {
	const jit = "/pkg/backend/native.(*JossNativeBackend).CompileInMemory\n"
	const aot = "/pkg/backend/native.(*JossNativeBackend).Compile\n"
	const seed = "/std/compiler/native.LoadBackendSeed\n"
	if err := checkSymbols([]byte(jit + aot + seed)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{jit + seed, aot + seed, jit + aot, jit + aot + seed + "MachineCodeBuilder", jit + aot + seed + "/pkg/jit.InProcessHostBridge", jit + aot + seed + "/std/compiler/native.WordRule"} {
		if err := checkSymbols([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestPrivateFixtureOutputKeepsVerdicts(t *testing.T) {
	for _, action := range []string{"pass", "fail", "skip"} {
		input := `{"Action":"output","Test":"` + josSecurityTest + `","Output":"private-source"}
{"Action":"output","Test":"` + josSecurityTest + `/private-path","Output":"private-response"}
{"Action":"output","Test":"PublicTest","Output":"public-output"}
{"Action":"` + action + `","Test":"` + josSecurityTest + `","Elapsed":1.25}`
		var log strings.Builder
		err := writeSuiteResults(strings.NewReader(input), []string{josSecurityTest}, &log)
		if (err == nil) != (action == "pass") || strings.Contains(log.String(), "private-") ||
			!strings.Contains(log.String(), "public-output") || !strings.Contains(log.String(), strings.ToUpper(action)+": "+josSecurityTest+" (1.25s)") {
			t.Fatalf("unexpected fixture result for %s, error %v", action, err)
		}
	}
}

func TestRequiredSuiteEvidence(t *testing.T) {
	const pass = `{"Action":"pass","Test":"TestProbe"}`
	for _, data := range []string{"", `{"Action":"pass"}`, pass + `{"Action":"skip","Test":"TestProbe/sub"}`, pass + `{"Action":"fail","Test":"TestOther"}`, pass + "{", pass} {
		if err := suiteResults(strings.NewReader(data), []string{"TestProbe"}); (err == nil) != (data == pass) {
			t.Errorf("invalid result for %q: %v", data, err)
		}
	}
}
