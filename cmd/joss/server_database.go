package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jossecurity/joss/pkg/core"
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
	if err := ensureNativeFrameworkSchema(rt); err != nil {
		return err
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

func ensureNativeFrameworkSchema(rt *core.Runtime) error {
	// The analyzer loads the canonical schema through the embedded std units.
	const source = "FrameworkSchema::ensure();"
	// Pass the effective project configuration, including SQLite defaults, to
	// the native executable that initializes the same database we verify below.
	_, stderr, exitCode, err := executeInlineSourceNativeAnalyzed("<framework-schema-bootstrap>", source, true, rt.Env, rt.AnalyzeSourceUnits)
	if err != nil || exitCode != 0 {
		return fmt.Errorf("bootstrap Joss del esquema framework falló (exit=%d): %v%s", exitCode, err, stderr)
	}
	return nil
}
