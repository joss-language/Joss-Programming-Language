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
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/viewtemplate"
)

func computeNativeJITCacheKey(filename string, prepared *semanticanalyzer.PreparedProgram, enableGUI bool) string {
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
	isHotReloadDev := strings.TrimSpace(os.Getenv("JOSS_HOT_RELOAD_URL")) != ""
	h.Write([]byte("hotreload_dev=" + strconv.FormatBool(isHotReloadDev) + "\n"))

	if isHotReloadDev {
		if structHashes, err := viewtemplate.ComputeProjectViewStructureHashes("app/views"); err == nil {
			keys := make([]string, 0, len(structHashes))
			for k := range structHashes {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				h.Write([]byte("view_struct:" + k + ":" + structHashes[k] + "\n"))
			}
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

// executeViaNativeLLVMJIT provides Tier-2 native JIT execution for programs
// whose IR requires the C11 runtime (HTTP server, GranDB, TLS/crypto, views,
// plugins) beyond the Tier-1 in-memory machine-code emitter.
func executeViaNativeLLVMJIT(irProg *ir.Program, prepared *semanticanalyzer.PreparedProgram, filename string) (bool, int, error) {
	target := native.HostTarget()
	if err := native.ValidateAOTCapabilitiesForBackend(irProg, target, native.BackendNative); err != nil {
		return false, 0, err
	}

	enableGUI := strings.EqualFold(strings.TrimSpace(os.Getenv("JOSS_GUI")), "true")
	cacheKey := computeNativeJITCacheKey(filename, prepared, enableGUI)
	cachePath, err := nativeJITCachePath(cacheKey)
	if err != nil {
		return false, 0, err
	}

	cacheHit := false
	if info, statErr := os.Stat(cachePath); statErr == nil && !info.IsDir() && info.Size() > 0 {
		cacheHit = true
	}

	if !cacheHit {
		buildStart := time.Now()
		if os.Getenv("JOSS_SERVER_MODE") == "1" {
			fmt.Println("⚡ [JIT] Compilando binario nativo de desarrollo (Joss Native + caché)...")
		}
		var seedTables map[string][]map[string]string
		envDetect := core.DetectAndLoadEnv(nil)
		if len(envDetect.EnvMap) > 0 {
			dbDriver := strings.ToLower(strings.TrimSpace(envDetect.EnvMap["DB"]))
			if dbDriver == "" {
				dbDriver = strings.ToLower(strings.TrimSpace(envDetect.EnvMap["DB_CONNECTION"]))
			}
			if dbDriver != "" {
				seedTables = extractGranDBSeedTables(dbDriver, envDetect.EnvMap, false)
			}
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
			SeedTables: seedTables,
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
	} else if os.Getenv("JOSS_SERVER_MODE") == "1" {
		fmt.Println("⚡ [JIT] Binario cargado al instante desde caché.")
	}

	cmd := exec.Command(cachePath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	cmd.Env = os.Environ()

	if startErr := cmd.Start(); startErr != nil {
		return true, 1, startErr
	}
	if os.Getenv("JOSS_SERVER_MODE") == "1" {
		// This process now supervises only the native child. Return the heap
		// pages used during parsing, lowering and emission to the OS once.
		debug.FreeOSMemory()
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigChan)

	select {
	case waitErr := <-done:
		if waitErr == nil {
			return true, 0, nil
		}
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			return true, exitErr.ExitCode(), nil
		}
		return true, 1, waitErr
	case <-sigChan:
		killChildProcess(cmd)
		<-done
		return true, 0, nil
	}
}
