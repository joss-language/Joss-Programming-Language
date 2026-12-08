package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/std"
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
	db, err := core.OpenConfiguredDatabase(driver, rt.Env)
	if err != nil || db == nil {
		return fmt.Errorf("no se pudo abrir la base de datos configurada (driver=%s)", driver)
	}
	rt.DB = db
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

	if err := bootstrapFrameworkSchema(rt); err != nil {
		return err
	}
	if err := verifyFrameworkSchema(db, rt.Env); err != nil {
		return err
	}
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

func bootstrapFrameworkSchema(rt *core.Runtime) error {
	source := std.FrameworkSchemaSource()
	if strings.TrimSpace(source) == "" {
		return fmt.Errorf("no se pudo cargar std/database/framework_schema.joss")
	}
	source += "\nFrameworkSchema::bootstrap();\n"
	// Pass the effective project configuration, including SQLite defaults, to
	// the native executable that initializes the same database we verify below.
	_, stderr, exitCode, err := executeInlineSourceNativeWithEnv("<std/database/framework_schema.joss>", source, true, rt.Env)
	if err != nil || exitCode != 0 {
		return fmt.Errorf("bootstrap Joss del esquema framework falló (exit=%d): %v%s", exitCode, err, stderr)
	}
	return nil
}

func verifyFrameworkSchema(db *sql.DB, env map[string]string) error {
	prefix := strings.TrimSpace(env["PREFIX"])
	if prefix == "" {
		prefix = strings.TrimSpace(env["DB_PREFIX"])
	}
	if prefix != "" && !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(prefix) {
		return fmt.Errorf("prefijo de tablas inválido: %q", prefix)
	}
	driver := strings.ToLower(strings.TrimSpace(env["DB"]))
	quote := func(name string) string {
		if driver == "mysql" || driver == "mariadb" {
			return "`" + name + "`"
		}
		if driver == "sqlserver" || driver == "mssql" {
			return "[" + name + "]"
		}
		return `"` + name + `"`
	}
	for _, table := range []string{"migration", "roles", "users", "password_resets", "user_social_accounts", "cron", "user_mfa_methods", "user_recovery_codes", "security_logs", "user_mfa_challenges"} {
		query := "SELECT 1 FROM " + quote(prefix+table) + " LIMIT 0"
		if driver == "sqlserver" || driver == "mssql" {
			query = "SELECT TOP 0 1 FROM " + quote(prefix+table)
		}
		rows, err := db.Query(query)
		if err != nil {
			return fmt.Errorf("el bootstrap Joss no creó %s%s: %w", prefix, table, err)
		}
		_ = rows.Close()
	}
	return nil
}
