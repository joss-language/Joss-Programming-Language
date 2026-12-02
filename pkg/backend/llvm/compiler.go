package llvm

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jossecurity/joss/pkg/backend/native"
)

func init() {
	RegisterAvailableToolchain()
}

// RegisterAvailableToolchain registra el compilador LLVM opcional si hay un toolchain
// bundled, gestionado por Joss (~/.joss/toolchain) o instalado en el sistema.
func RegisterAvailableToolchain() {
	if ResolveToolchain().Available() {
		native.RegisterExternalLLVMCompiler(func(llvmIR string, outputPath string, opts native.BuildOptions) error {
			tc, err := EnsureToolchain()
			if err != nil {
				return err
			}
			return compileLLVMWithToolchain(tc, llvmIR, outputPath, opts)
		})
	}
}

func llvmTargetTriple(t native.Target) string {
	switch t.OS {
	case "linux":
		if t.Arch == "arm64" {
			return "aarch64-linux-gnu"
		}
		return "x86_64-linux-gnu"
	case "darwin":
		if t.Arch == "arm64" {
			return "arm64-apple-darwin"
		}
		return "x86_64-apple-darwin"
	case "windows":
		if t.Arch == "arm64" {
			return "aarch64-w64-mingw32"
		}
		return "x86_64-w64-mingw32"
	case "android":
		return "aarch64-linux-android21"
	}
	return ""
}

func zigTargetTriple(t native.Target) string {
	switch t.OS {
	case "linux":
		if t.Arch == "arm64" {
			return "aarch64-linux-gnu"
		}
		return "x86_64-linux-gnu"
	case "darwin":
		if t.Arch == "arm64" {
			return "aarch64-macos"
		}
		return "x86_64-macos"
	case "windows":
		if t.Arch == "arm64" {
			return "aarch64-windows-gnu"
		}
		return "x86_64-windows-gnu"
	case "android":
		return "aarch64-linux-android"
	}
	return ""
}

func compileLLVMWithToolchain(tc ToolchainInfo, llvmIR, outputPath string, opts native.BuildOptions) error {
	if opts.Target.OS == "" {
		opts.Target.OS = runtime.GOOS
	}
	if opts.Target.Arch == "" {
		opts.Target.Arch = runtime.GOARCH
	}
	tmpDir, err := os.MkdirTemp("", "joss-llvm-*")
	if err != nil {
		return fmt.Errorf("llvm compiler: crear directorio temporal: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	llPath := filepath.Join(tmpDir, "program.ll")
	progObjPath := filepath.Join(tmpDir, "program.o")
	if err := os.WriteFile(llPath, []byte(llvmIR), 0644); err != nil {
		return fmt.Errorf("llvm compiler: escribir LLVM IR: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return err
	}

	progOptLevel := "-O3"
	if opts.Debug || opts.FastJIT {
		progOptLevel = "-O0"
	}
	triple := llvmTargetTriple(opts.Target)
	zigTriple := zigTargetTriple(opts.Target)

	runCC := func(args ...string) error {
		var stderr bytes.Buffer
		var cmd *exec.Cmd
		if tc.UseZigCC {
			zigArgs := append([]string{"cc"}, args...)
			cmd = exec.Command(tc.CompilerPath, zigArgs...)
		} else {
			cmd = exec.Command(tc.CompilerPath, args...)
		}
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s %v failed: %w\n%s", tc.Kind, args, err, stderr.String())
		}
		return nil
	}

	var bundledLib string
	if tc.RootDir != "" {
		if fi, statErr := os.Stat(filepath.Join(tc.RootDir, "lib")); statErr == nil && fi.IsDir() {
			bundledLib = filepath.Join(tc.RootDir, "lib")
		}
	}

	compileArgs := []string{"-c", progOptLevel, "-ffunction-sections", "-fdata-sections", "-Wno-override-module"}
	if tc.UseZigCC {
		if zigTriple != "" {
			compileArgs = append(compileArgs, "-target", zigTriple)
		}
	} else if triple != "" {
		compileArgs = append(compileArgs, "--target="+triple)
	}
	compileArgs = append(compileArgs, "-o", progObjPath, llPath)
	if err := runCC(compileArgs...); err != nil {
		return err
	}

	linkArgs := []string{"-o", outputPath, progObjPath}
	if bundledLib != "" {
		linkArgs = append(linkArgs, "-L"+bundledLib)
	}
	for _, lib := range opts.StaticLibs {
		if lib != "" && lib != "c" && lib != "libc" {
			linkArgs = append(linkArgs, lib)
		}
	}
	effectiveOS := opts.Target.OS
	if effectiveOS == "" {
		effectiveOS = runtime.GOOS
	}
	if effectiveOS == "linux" || effectiveOS == "android" {
		linkArgs = append(linkArgs, "-Wl,--as-needed", "-lm")
	}

	needsThreads := strings.Contains(llvmIR, "@joss_async") || strings.Contains(llvmIR, "@joss_make_chan") ||
		strings.Contains(llvmIR, "@fn_Mutex_") || strings.Contains(llvmIR, "@fn_RWMutex_") || strings.Contains(llvmIR, "@fn_WaitGroup_")
	if needsThreads && (effectiveOS == "linux" || effectiveOS == "android") {
		linkArgs = append(linkArgs, "-pthread")
	}
	if opts.GUI && effectiveOS == "windows" {
		linkArgs = append(linkArgs, "-Wl,--subsystem,windows")
	}
	if !tc.UseZigCC && tc.LLDPath != "" && effectiveOS != "darwin" {
		linkArgs = append(linkArgs, "-fuse-ld=lld")
	}
	switch effectiveOS {
	case "linux", "android":
		linkArgs = append(linkArgs, "-Wl,--gc-sections")
		if !opts.Debug {
			linkArgs = append(linkArgs, "-Wl,--strip-all", "-Wl,--build-id=none")
			if tc.LLDPath != "" && !tc.UseZigCC {
				linkArgs = append(linkArgs, "-Wl,--icf=safe")
			}
		}
	case "windows":
		linkArgs = append(linkArgs, "-Wl,--gc-sections")
		if !opts.Debug {
			linkArgs = append(linkArgs, "-s")
		}
	case "darwin":
		linkArgs = append(linkArgs, "-Wl,-dead_strip")
	}
	if tc.UseZigCC {
		if zigTriple != "" {
			linkArgs = append(linkArgs, "-target", zigTriple)
		}
	} else if triple != "" {
		linkArgs = append(linkArgs, "--target="+triple)
	}
	return runCC(linkArgs...)
}
