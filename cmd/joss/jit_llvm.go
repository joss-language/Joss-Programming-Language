package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/viewtemplate"
)

func nativeHotReloadEnabled() bool {
	return strings.TrimSpace(os.Getenv("JOSS_HOT_RELOAD_URL")) != ""
}

func computeNativeJITCacheKey(filename string, prepared *semanticanalyzer.PreparedProgram, enableGUI bool, viewHashes map[string]string) string {
	h := sha256.New()

	// Invalidate cache automatically whenever the joss CLI binary itself changes.
	if selfExe, err := os.Executable(); err == nil && selfExe != "" {
		if info, statErr := os.Stat(selfExe); statErr == nil {
			h.Write([]byte("cli:" + selfExe + ":" + strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "\n"))
		}
	}

	absFile, err := filepath.Abs(filename)
	if err != nil {
		absFile = filename
	}
	h.Write([]byte("entry:" + absFile + ":gui=" + strconv.FormatBool(enableGUI) + "\n"))
	if workingDir, err := os.Getwd(); err == nil {
		h.Write([]byte("project:" + workingDir + "\n"))
	}
	if complexityOptimizationsDisabled() {
		h.Write([]byte("complexity_opt=off\n"))
	}
	if autoDPDisabled() {
		h.Write([]byte("autodp=off\n"))
	}

	if prepared != nil {
		units := append([]semanticanalyzer.SourceUnit(nil), prepared.Units...)
		sort.Slice(units, func(i, j int) bool { return units[i].Path < units[j].Path })
		for _, u := range units {
			h.Write([]byte("unit:" + u.Path + "\n"))
			if u.SourceHash != ([32]byte{}) {
				h.Write(u.SourceHash[:])
				continue
			}
			if strings.HasPrefix(u.Path, "<") {
				continue
			}
			if data, readErr := os.ReadFile(u.Path); readErr == nil {
				h.Write(data)
			}
			h.Write([]byte("\n"))
		}
	}

	// Include views (structure hash in dev hot-reload mode so static HTML edits
	// reuse the JIT binary without recompiling), plugins, and manifest metadata.
	isHotReloadDev := nativeHotReloadEnabled()
	h.Write([]byte("hotreload_dev=" + strconv.FormatBool(isHotReloadDev) + "\n"))

	if isHotReloadDev {
		keys := make([]string, 0, len(viewHashes))
		for k := range viewHashes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			h.Write([]byte("view_struct:" + k + ":" + viewHashes[k] + "\n"))
		}
	} else {
		_ = filepath.Walk(filepath.Join("app", "views"), func(path string, info os.FileInfo, walkErr error) error {
			if walkErr != nil || info == nil || info.IsDir() {
				return nil
			}
			h.Write([]byte("asset:" + filepath.ToSlash(path) + ":" + strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "\n"))
			return nil
		})
	}
	_ = filepath.Walk("plugins", func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil || info == nil || info.IsDir() {
			return nil
		}
		h.Write([]byte("asset:" + filepath.ToSlash(path) + ":" + strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "\n"))
		return nil
	})
	for _, extra := range []string{"joss.yaml", "joss.lock", "routes.joss", "api.joss"} {
		if info, statErr := os.Stat(extra); statErr == nil && !info.IsDir() {
			h.Write([]byte("file:" + extra + ":" + strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10) + "\n"))
		}
	}
	for _, config := range []string{"env.joss", ".env", "env.enc", ".env.enc"} {
		if data, err := os.ReadFile(filepath.Join(filepath.Dir(filename), config)); err == nil {
			value := sha256.Sum256(data)
			fmt.Fprintf(h, "config:%s:%x\n", config, value)
		}
	}

	return hex.EncodeToString(h.Sum(nil))
}

func nativeJITCachePath(cacheKey string) (string, error) {
	cacheDir := filepath.Join(os.TempDir(), "joss-jit-cache")
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return "", err
	}
	name := "joss-jit-" + cacheKey[:16]
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(cacheDir, name), nil
}

// prepareNativeJITCache resolves the same native artifact used by the linked
// fallback. The hot-reload caller can reuse it after analysis without lowering
// the program again, since static view chunks can be regenerated independently.
func prepareNativeJITCache(filename string, prepared *semanticanalyzer.PreparedProgram, enableGUI bool) (string, map[string]string, error) {
	var viewHashes map[string]string
	if nativeHotReloadEnabled() {
		var err error
		viewHashes, err = viewtemplate.ComputeProjectViewStructureHashes(filepath.Join("app", "views"))
		if err != nil {
			return "", nil, err
		}
	}
	cachePath, err := nativeJITCachePath(computeNativeJITCacheKey(filename, prepared, enableGUI, viewHashes))
	return cachePath, viewHashes, err
}

func nativeJITCacheHit(cachePath string) bool {
	info, err := os.Stat(cachePath)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// executeViaNativeLLVMJIT builds a linked native executable when a program
// cannot execute in memory, then runs it with the same streams and exit status.
func executeViaNativeLLVMJIT(irProg *ir.Program, prepared *semanticanalyzer.PreparedProgram, filename, cachePath string, enableGUI bool) (bool, int, error) {
	target := native.HostTarget()
	if err := native.ValidateAOTCapabilitiesForBackend(irProg, target, native.BackendNative); err != nil {
		return false, 0, err
	}

	if cachePath == "" {
		var err error
		cachePath, _, err = prepareNativeJITCache(filename, prepared, enableGUI)
		if err != nil {
			return false, 0, err
		}
	}

	if !nativeJITCacheHit(cachePath) {
		buildStart := time.Now()
		if os.Getenv("JOSS_SERVER_MODE") == "1" {
			fmt.Println("⚡ [JIT] Compilando binario nativo de desarrollo (Joss Native + caché)...")
		}
		tmpPath := fmt.Sprintf("%s.tmp-%d", cachePath, os.Getpid())
		if runtime.GOOS == "windows" {
			tmpPath = strings.TrimSuffix(cachePath, ".exe") + fmt.Sprintf(".tmp-%d.exe", os.Getpid())
		}
		if _, buildErr := native.BuildProgram(irProg, native.BuildOptions{
			Target:     target,
			Backend:    native.BackendNative,
			OutputPath: tmpPath,
			FastJIT:    true,
			GUI:        enableGUI,
		}); buildErr != nil {
			_ = os.Remove(tmpPath)
			return false, 0, buildErr
		}
		if renameErr := os.Rename(tmpPath, cachePath); renameErr != nil {
			// Another process may have populated the same cache entry concurrently.
			if info, statErr := os.Stat(cachePath); statErr == nil && !info.IsDir() && info.Size() > 0 {
				_ = os.Remove(tmpPath)
			} else {
				cachePath = tmpPath
				defer os.Remove(tmpPath)
			}
		}
		if os.Getenv("JOSS_SERVER_MODE") == "1" {
			fmt.Printf("⚡ [JIT] Binario listo en %dms.\n", time.Since(buildStart).Milliseconds())
		}
	} else {
		announceNativeJITCacheHit()
	}
	exitCode, err := executeLinkedNativeJIT(cachePath)
	return true, exitCode, err
}

func announceNativeJITCacheHit() {
	if os.Getenv("JOSS_SERVER_MODE") == "1" {
		fmt.Println("⚡ [JIT] Binario cargado desde caché.")
	}
}

// A server can stay in native code for hours without another Go allocation.
// Reclaim transient compilation data once, before entering the request loop.
func releaseServerCompilerMemory() {
	if os.Getenv("JOSS_SERVER_MODE") == "1" {
		debug.FreeOSMemory()
	}
}

func executeLinkedNativeJIT(cachePath string) (int, error) {
	cmd := exec.Command(cachePath)
	release := bindNativeChildLifetime(cmd)
	defer release()
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	cmd.Env = os.Environ()

	if startErr := cmd.Start(); startErr != nil {
		return 1, startErr
	}
	releaseServerCompilerMemory()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigChan)

	select {
	case waitErr := <-done:
		if waitErr == nil {
			return 0, nil
		}
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			return exitErr.ExitCode(), nil
		}
		return 1, waitErr
	case <-sigChan:
		killChildProcess(cmd)
		<-done
		return 0, nil
	}
}
