package main

import (
	"bytes"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

const module = "github.com/jossecurity/joss/"

type dependency struct {
	ImportPath, Dir                                  string
	GoFiles, EmbedFiles, SFiles, SysoFiles, CgoFiles []string
	Module                                           *struct{ Replace *json.RawMessage }
}

func checkGraph(src string, graph io.Reader) error {
	decoder := json.NewDecoder(graph)
	required := map[string]bool{"cmd/joss": false, "pkg/backend/native": false, "pkg/jit": false, "std/compiler/native": false}
	count := 0
	for {
		var dep dependency
		err := decoder.Decode(&dep)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		count++
		if dep.Module != nil && dep.Module.Replace != nil {
			return fmt.Errorf("replaced module in %s", dep.ImportPath)
		}
		name, local := strings.CutPrefix(dep.ImportPath, module)
		if !local {
			continue
		}
		want := filepath.Join(src, filepath.FromSlash(name))
		if dep.Dir != want {
			// On macOS the temporary directory may be reached via /var or /private/var.
			physical, err := filepath.EvalSymlinks(want)
			if err != nil || dep.Dir != physical {
				return fmt.Errorf("unexpected directory for %s: %s", name, dep.Dir)
			}
		}
		if len(dep.SFiles)+len(dep.SysoFiles)+len(dep.CgoFiles) > 0 {
			return fmt.Errorf("unexpected package inputs: %s at %s", name, dep.Dir)
		}
		if _, ok := required[name]; ok {
			required[name] = true
		}
		for _, file := range append(dep.GoFiles, dep.EmbedFiles...) {
			input := name + "/" + filepath.ToSlash(file)
			if !sourceFile(input) || strings.HasSuffix(file, "_test.go") {
				return fmt.Errorf("undeclared dependency %s", input)
			}
		}
		if name == "std/compiler/native" {
			if !slices.Contains(dep.GoFiles, filepath.Base(hostBinding())) || !slices.Contains(dep.GoFiles, "image_manifest.go") {
				return fmt.Errorf("missing active image binding %s", hostBinding())
			}
			for _, file := range []string{hostImage(), manifest} {
				if !slices.Contains(dep.EmbedFiles, strings.TrimPrefix(file, compilerDir)) {
					return fmt.Errorf("missing embedded JBC1 input %s", file)
				}
			}
		}
		if name == "pkg/backend/native" {
			fmt.Printf("backend inputs: %v\n", dep.GoFiles)
		}
	}
	for name, seen := range required {
		if !seen {
			return fmt.Errorf("missing CLI dependency %s", name)
		}
	}
	fmt.Printf("%d packages verified\n", count)
	return nil
}

func checkSymbols(symbols []byte) error {
	for _, symbol := range []string{
		"MachineCodeBuilder", "ARM64Builder", "EmitBackendSeedPayload", "CompileBootstrapRequest",
		"emitSeedLeaf", "nativeImage).", "registerWriter).", "EmitPE32PlusExecutable", "EmitMachO64", "EmitELF64",
		"/std/compiler/native.Lookup", "/std/compiler/native.WordRule", "/std/compiler/native.artifact",
		"/pkg/jit.InProcessHostBridge", "/pkg/backend/native.procHostBridgePtr", "/pkg/backend/native.getPlatformIATPointers",
		"/pkg/backend/native.resolveDynamicImportAddress",
	} {
		if bytes.Contains(symbols, []byte(symbol)) {
			return fmt.Errorf("forbidden CLI symbol %s", symbol)
		}
	}
	for _, symbol := range []string{"/pkg/backend/native.(*JossNativeBackend).CompileInMemory", "/pkg/backend/native.(*JossNativeBackend).Compile", "/std/compiler/native.LoadBackendSeed"} {
		if !bytes.Contains(symbols, []byte(symbol+"\n")) {
			return fmt.Errorf("missing CLI symbol %s", symbol)
		}
	}
	return nil
}

type goRunner func(...string) *exec.Cmd

func goCommand(src, cache string) goRunner {
	// No workspace, persistent Go settings, overlays, local replacements, or
	// precompiled objects. The module cache holds go.sum-verified sources only.
	return func(args ...string) *exec.Cmd {
		cmd := exec.Command("go", args...)
		cmd.Dir = src
		cmd.Env = append(os.Environ(), "GOENV=off", "GOWORK=off", "GOFLAGS=-mod=readonly -buildvcs=false", "GOEXPERIMENT=",
			"GOCACHE="+cache, "GOCACHEPROG=", "GOTOOLCHAIN=local", "CGO_ENABLED=0",
			"GOOS="+runtime.GOOS, "GOARCH="+runtime.GOARCH)
		cmd.Stderr = os.Stderr
		return cmd
	}
}

func verifyDependencies(src string, goCmd goRunner) error {
	graph, err := goCmd("list", "-mod=readonly", "-deps", "-json=ImportPath,Dir,GoFiles,EmbedFiles,SFiles,SysoFiles,CgoFiles,Module", "./cmd/joss").Output()
	if err != nil {
		return fmt.Errorf("list CLI dependencies: %w", err)
	}
	return checkGraph(src, bytes.NewReader(graph))
}

func build(src, cli string, goCmd goRunner) error {
	if err := verifyDependencies(src, goCmd); err != nil {
		return err
	}
	if err := goCmd("build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", cli, "./cmd/joss").Run(); err != nil {
		return fmt.Errorf("build CLI: %w", err)
	}
	info, err := buildinfo.ReadFile(cli)
	if err != nil {
		return err
	}
	if info.Path != module+"cmd/joss" {
		return fmt.Errorf("unexpected binary %s", info.Path)
	}
	for _, mod := range info.Deps {
		if mod.Replace != nil {
			return fmt.Errorf("replaced binary dependency %s", mod.Path)
		}
	}
	symbols, err := goCmd("tool", "nm", cli).Output()
	if err != nil {
		return fmt.Errorf("inspect CLI: %w", err)
	}
	return checkSymbols(symbols)
}
