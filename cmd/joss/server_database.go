package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/parser"
)

// prepareServerDatabase initializes the persistent project database before the
// native server is compiled and started. This keeps framework tables and app
// migrations out of the native runtime's emergency in-memory fallback.
func prepareServerDatabase() error {
	detected := core.DetectAndLoadEnv(nil)
	if detected.Err != nil {
		return detected.Err
	}
	driver := strings.ToLower(strings.TrimSpace(detected.EnvMap["DB"]))
	if driver == "" {
		driver = strings.ToLower(strings.TrimSpace(detected.EnvMap["DB_CONNECTION"]))
	}
	if driver == "" && strings.TrimSpace(detected.EnvMap["DB_PATH"]) != "" {
		driver = "sqlite"
	}
	if systemDriver := strings.ToLower(strings.TrimSpace(os.Getenv("DB"))); driver == "" && systemDriver != "" {
		driver = systemDriver
	}
	if systemDriver := strings.ToLower(strings.TrimSpace(os.Getenv("DB_CONNECTION"))); driver == "" && systemDriver != "" {
		driver = systemDriver
	}
	if driver == "" && strings.TrimSpace(os.Getenv("DB_PATH")) != "" {
		driver = "sqlite"
	}
	if driver == "" && strings.TrimSpace(detected.EnvMap["DB_HOST"]) == "" && strings.TrimSpace(os.Getenv("DB_HOST")) == "" {
		driver = "sqlite"
	}
	if driver == "" {
		fmt.Println("[Database] Sin configuración persistente; se omite la inicialización automática.")
		return nil
	}

	rt := core.NewRuntimeWithoutPlugins()
	defer rt.Free()
	if err := rt.LoadEnv(nil); err != nil {
		return err
	}
	// The native schema treats unset or empty PREFIX as DB_PREFIX (or no prefix).
	// Use that same effective value for the host connection and its migration log.
	if rt.Env["PREFIX"] == "" {
		rt.Env["PREFIX"] = rt.Env["DB_PREFIX"]
	}
	if driver == "sqlite" || driver == "sqlite3" {
		rt.Env["DB"] = "sqlite"
		if strings.TrimSpace(rt.Env["DB_PATH"]) == "" {
			rt.Env["DB_PATH"] = "database.sqlite"
		}
	}
	if configured := strings.ToLower(strings.TrimSpace(rt.Env["DB"])); configured != "" {
		driver = configured
	} else if configured = strings.ToLower(strings.TrimSpace(rt.Env["DB_CONNECTION"])); configured != "" {
		driver = configured
	}
	switch driver {
	case "sqlite", "sqlite3", "mysql", "mariadb", "postgres", "postgresql", "pgsql", "pgx",
		"sqlsrv", "sqlserver", "mssql", "mssqlserver", "odbc":
	default:
		return fmt.Errorf("no se pudo abrir la base de datos configurada: motor nativo no soportado (driver=%s)", driver)
	}
	if err := performProjectMigrations(rt, true); err != nil {
		return fmt.Errorf("ejecutando migraciones pendientes: %w", err)
	}

	if driver == "sqlite" || driver == "sqlite3" {
		path := strings.Trim(strings.TrimSpace(rt.Env["DB_PATH"]), "\"'")
		if path == "" {
			path = "database.sqlite"
		}
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		info, err := os.Stat(path)
		if err != nil || info.Size() == 0 {
			return fmt.Errorf("SQLite no creó un archivo persistente válido en %s", path)
		}
		fmt.Printf("[Database] SQLite persistente listo: %s (%d bytes)\n", path, info.Size())
	} else {
		fmt.Printf("[Database] Esquema base y migraciones listos (driver=%s).\n", driver)
	}
	return nil
}

func frameworkSchemaCachePath() (string, bool) {
	exe, err := os.Executable()
	if err != nil {
		return "", false
	}
	info, err := os.Stat(exe)
	if err != nil {
		return "", false
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("framework-schema-v1|%s|%d|%d|%s|%s", exe, info.Size(), info.ModTime().UnixNano(), runtime.GOOS, runtime.GOARCH)))
	cacheBase, err := os.UserCacheDir()
	if err != nil || cacheBase == "" {
		return "", false
	}
	cacheDir := filepath.Join(cacheBase, "joss", "schema-cache")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", false
	}
	name := "framework-schema-" + hex.EncodeToString(sum[:8])
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(cacheDir, name), true
}

func runCachedFrameworkSchema(binPath string, envOverrides map[string]string) (string, int, error) {
	cmd := exec.Command(binPath)
	cmd.Env = os.Environ()
	for k, v := range envOverrides {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
			err = nil
		}
	}
	return stderr.String(), exitCode, err
}

func ensureNativeFrameworkSchema(rt *core.Runtime) error {
	// The analyzer loads the canonical schema through the embedded std units.
	const source = "FrameworkSchema::ensure();"
	if cachePath, ok := frameworkSchemaCachePath(); ok {
		if _, err := os.Stat(cachePath); err == nil {
			stderr, exitCode, runErr := runCachedFrameworkSchema(cachePath, rt.Env)
			if runErr == nil && exitCode == 0 {
				return nil
			}
			// Stale or broken cache entry: remove and rebuild once below.
			_ = os.Remove(cachePath)
			_ = stderr
		}
		l := parser.NewLexer(source)
		p := parser.NewParser(l)
		prog := p.ParseProgram()
		if len(p.Errors()) == 0 {
			report := rt.AnalyzeSourceUnits([]semanticanalyzer.SourceUnit{{
				Path:    "<framework-schema-bootstrap>",
				Program: prog,
			}})
			if !report.HasErrors() {
				if irProg, irErr := lowerPreparedProject(report.Prepared, "<framework-schema-bootstrap>"); irErr == nil {
					target := native.HostTarget()
					if err := native.ValidateAOTCapabilitiesForBackend(irProg, target, native.BackendNative); err == nil {
						tmpOut := cachePath + ".tmp"
						if _, buildErr := native.BuildProgram(irProg, native.BuildOptions{
							Target:     target,
							OutputPath: tmpOut,
						}); buildErr == nil {
							if renameErr := os.Rename(tmpOut, cachePath); renameErr == nil {
								stderr, exitCode, runErr := runCachedFrameworkSchema(cachePath, rt.Env)
								if runErr != nil || exitCode != 0 {
									return fmt.Errorf("bootstrap Joss del esquema framework falló (exit=%d): %v%s", exitCode, runErr, stderr)
								}
								return nil
							}
							_ = os.Remove(tmpOut)
						}
					}
				}
			}
		}
	}
	// Fallback: pass effective project configuration to a fresh native executable.
	_, stderr, exitCode, err := executeInlineSourceNativeAnalyzed("<framework-schema-bootstrap>", source, true, rt.Env, rt.AnalyzeSourceUnits)
	if err != nil || exitCode != 0 {
		return fmt.Errorf("bootstrap Joss del esquema framework falló (exit=%d): %v%s", exitCode, err, stderr)
	}
	return nil
}
