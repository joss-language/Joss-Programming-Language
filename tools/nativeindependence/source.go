package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

const nativeDir = "pkg/backend/native/"
const compilerDir = "std/compiler/native/"

// Positive list: an emitter or helper added to the backend cannot enter the
// independent build just by avoiding a particular file name or build tag.
func backendSource(name string) bool {
	switch name {
	case "adapter_policy.go", "capability_gaps.go", "compare_branch.go",
		"driver.go", "host_contract.go",
		"jit_imports.go", "jit_imports_windows.go", "jit_imports_unix.go",
		"joss_backend.go", "joss_wire.go", "link_libraries.go", "seed_export.go",
		"jit_process.go", "process_signal_linux.go", "process_signal_other.go",
		"standalone.go", "target.go", "value_instructions.go":
		return true
	}
	return false
}

const manifest = compilerDir + "images/manifest.json"

func hostImage() string {
	return compilerDir + "images/" + runtime.GOOS + "_" + runtime.GOARCH + ".jbc1.z"
}
func hostBinding() string {
	return compilerDir + "image_" + runtime.GOOS + "_" + runtime.GOARCH + ".go"
}

func sourceFile(name string) bool {
	if !fs.ValidPath(name) || strings.Contains(name, "\\") || strings.HasPrefix(path.Base(name), "machine_code_") {
		return false
	}
	if name == "go.mod" || name == "go.sum" || name == "cmd/joss/default_logo.png" ||
		name == "pkg/tester/tests/native_prelude.joss" {
		return true
	}
	if rel, ok := strings.CutPrefix(name, "pkg/jit/"); ok {
		switch rel {
		case "allocator.go", "allocator_unix.go", "allocator_windows.go", "allocator_darwin.go",
			"executor_other.go", "executor_unix.go", "executor_windows.go", "icache_darwin.go",
			"host_bridge.go", "host_bridge_platform_stub.go", "host_bridge_platform_windows_amd64.go":
			return true
		}
		return false
	}
	if strings.HasPrefix(name, nativeDir) {
		return backendSource(strings.TrimPrefix(name, nativeDir))
	}
	if rel, ok := strings.CutPrefix(name, compilerDir); ok {
		// Match the JBC1 source set in backend_seed.go. isa/forms.joss is
		// explicitly excluded there. No scalar leaf driver or table is input.
		switch rel {
		case "backend_seed.go", "source_digest.go", "image_manifest.go", "backend.joss", "instruction.joss",
			"verifier.joss", "encoder.joss", "layout.joss", "relocation.joss",
			"image.joss", "regalloc.joss", "linker.joss", "selector.joss":
			return true
		case "isa/forms.joss":
			return false
		}
		switch path.Dir(rel) {
		case "abi", "formats", "host", "isa":
			return path.Ext(rel) == ".joss"
		}
		return name == hostImage() || name == hostBinding() || name == manifest
	}
	if strings.HasPrefix(name, "std/") && path.Ext(name) == ".joss" {
		return true
	}
	if strings.HasPrefix(name, "pkg/i18n/locales/") && path.Ext(name) == ".arb" {
		return true
	}
	return (strings.HasPrefix(name, "cmd/joss/") || strings.HasPrefix(name, "internal/sourceauth/") || strings.HasPrefix(name, "pkg/") || strings.HasPrefix(name, "std/")) &&
		path.Ext(name) == ".go" && !strings.HasSuffix(name, "_test.go")
}

// Use only tracked files. In particular an untracked image, replacement
// binding or test overlay must never enter a clean build.
func copySources(dst string, suites bool) error {
	return copyInputs(dst, suites, false)
}

func copyInputs(dst string, suites, bootstrap bool) error {
	args := []string{"-c", "core.fsmonitor=false", "ls-files", "--cached", "-z", "--", "go.mod", "go.sum", "cmd/joss", "internal/sourceauth", "pkg", "std"}
	if bootstrap {
		args = append(args, "tools/backendseed", "migration/native-reference.json", "tools/nativeinventory/testdata/probe.joss")
	}
	if suites {
		args = append(args, "tests/native", "ejemplos/tutorial-web", "ejemplos/http-websocket/main.joss")
	}
	files, err := exec.Command("git", args...).Output()
	if err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	if err := os.Mkdir(dst, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return err
	}
	defer root.Close()
	names := bytes.Split(files, []byte{0})
	if suites {
		if _, err := root.Lstat(filepath.FromSlash(josSecurityDir + ".git")); err == nil {
			// JosSecurity is a separate checkout ignored by the parent repository.
			cmd := exec.Command("git", "-C", josSecurityDir, "-c", "core.fsmonitor=false", "ls-files", "--cached", "-z", "--", "app", "assets", "config", "public", "main.joss", "api.joss", "routes.joss", "joss.yaml", "joss.lock")
			fixtures, err := cmd.Output()
			if err != nil {
				return fmt.Errorf("list JosSecurity inputs: %w", err)
			}
			for _, fixture := range bytes.Split(fixtures, []byte{0}) {
				names = append(names, []byte(josSecurityDir+string(fixture)))
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	copied := map[string]bool{}
	for _, raw := range names {
		name := string(raw)
		eligible := sourceFile(name) || suites && suiteInput(name)
		if bootstrap {
			eligible = bootstrapSource(name)
		}
		if copied[name] || !eligible {
			continue
		}
		local, err := filepath.Localize(name)
		if err != nil {
			return err
		}
		info, err := root.Lstat(local)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("non-regular input %s", name)
		}
		data, err := root.ReadFile(local)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, local)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0600); err != nil {
			return err
		}
		copied[name] = true
	}
	inputs := []string{"go.mod", "go.sum", hostBinding(), compilerDir + "image_manifest.go", nativeDir + "joss_backend.go", compilerDir + "source_digest.go"}
	if bootstrap {
		inputs = append(inputs, bootstrapTools...)
	} else {
		inputs = append(inputs, "cmd/joss/main.go", hostImage(), manifest)
	}
	for _, required := range inputs {
		if !copied[required] {
			return fmt.Errorf("missing tracked input %s", required)
		}
	}
	if bootstrap {
		fmt.Printf("clean bootstrap: %d inputs without compiler images or legacy emitters\n", len(copied))
	} else {
		fmt.Printf("clean tree: %d inputs, image %s\n", len(copied), hostImage())
	}
	return nil
}
