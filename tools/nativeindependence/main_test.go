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

func TestCleanTree(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))
	dir := t.TempDir()
	src, cache := filepath.Join(dir, "src"), filepath.Join(dir, "cache")
	if err := copySources(src, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		hostSeed(), compilerDir + "source_digest.go", compilerDir + "backend_seed.go", compilerDir + "isa/x86_64.joss",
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
		"go.work", "cmd/joss/joss.exe", "pkg/jit/entry.s", "pkg/jit/block.syso", "tools/backendseed/main.go",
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
		{"no host seed", func(d *dependency) { d.GoFiles = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var graph bytes.Buffer
			for name, file := range map[string]string{"cmd/joss": "main.go", "pkg/jit": "allocator.go", "pkg/backend/native": "driver.go", "std/compiler/native": filepath.Base(hostSeed())} {
				d := dependency{ImportPath: module + name, Dir: filepath.Join(root, name), GoFiles: []string{file}}
				if name == "std/compiler/native" && tc.change != nil {
					tc.change(&d)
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

func TestRequiredSuiteEvidence(t *testing.T) {
	const pass = `{"Action":"pass","Test":"TestProbe"}`
	for _, data := range []string{"", `{"Action":"pass"}`, pass + `{"Action":"skip","Test":"TestProbe/sub"}`, pass + `{"Action":"fail","Test":"TestOther"}`, pass + "{", pass} {
		if err := suiteResults(strings.NewReader(data), []string{"TestProbe"}); (err == nil) != (data == pass) {
			t.Errorf("invalid result for %q: %v", data, err)
		}
	}
}
