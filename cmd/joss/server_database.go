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

	rt := core.NewRuntime()
	rt.LoadEnv(nil)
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
	db := rt.GetDB()
	if db == nil {
		return fmt.Errorf("no se pudo abrir la base de datos configurada (driver=%s)", driver)
	}
	// This short-lived bootstrap runtime owns this connection. It is not returned
	// to the Runtime pool because pooled request runtimes deliberately do not own DB.
	defer func() {
		_ = db.Close()
		rt.DB = nil
		rt.Free()
	}()
	if err := db.Ping(); err != nil {
		return fmt.Errorf("la base de datos configurada no respondió (driver=%s): %w", driver, err)
	}

	if err := rt.EnsureMigrationTable(); err != nil {
		return fmt.Errorf("creando la tabla de migraciones: %w", err)
	}
	rt.EnsureAuthTables()
	rt.EnsureCronTable()
	rt.EnsureMFATables()
	if err := performMigrations(rt); err != nil {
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
