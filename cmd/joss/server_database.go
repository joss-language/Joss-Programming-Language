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

	rt := core.NewRuntimeWithoutPlugins()
	defer rt.Free()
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
	nativeLedger := false
	switch driver {
	case "sqlite", "sqlite3", "mysql", "mariadb", "postgres", "postgresql", "pgsql", "pgx":
		if err := ensureNativeFrameworkSchema(rt); err != nil {
			return err
		}
		nativeLedger = true
	default:
		db, err := core.OpenConfiguredDatabase(driver, rt.Env)
		if err != nil || db == nil {
			return fmt.Errorf("no se pudo abrir la base de datos configurada (driver=%s)", driver)
		}
		rt.DB = db
		defer func() {
			_ = db.Close()
			rt.DB = nil
		}()
		if err := db.Ping(); err != nil {
			return fmt.Errorf("la base de datos configurada no respondió (driver=%s): %w", driver, err)
		}
		if err := verifyFrameworkSchema(db, rt.Env); err != nil {
			return err
		}
	}
	if err := performProjectMigrations(rt, nativeLedger); err != nil {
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
	source := std.FrameworkSchemaSource()
	if strings.TrimSpace(source) == "" {
		return fmt.Errorf("no se pudo cargar std/database/framework_schema.joss")
	}
	source += "\nFrameworkSchema::ensure();\n"
	// Pass the effective project configuration, including SQLite defaults, to
	// the native executable that initializes the same database we verify below.
	_, stderr, exitCode, err := executeInlineSourceNativeAnalyzed("<std/database/framework_schema.joss>", source, true, rt.Env, rt.AnalyzeSourceUnits)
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
	tables := []string{"migration", "users", "password_resets", "user_social_accounts", "cron", "user_mfa_methods", "user_recovery_codes", "security_logs", "user_mfa_challenges"}
	checks := make([]string, 0, len(tables)+1)
	for _, table := range tables {
		checks = append(checks, "SELECT 1 FROM "+quote(prefix+table)+" WHERE 1=0")
	}
	checks = append(checks, "SELECT 1 FROM "+quote(prefix+"roles")+" WHERE id IN (1, 2)")
	rows, err := db.Query(strings.Join(checks, " UNION ALL "))
	if err != nil {
		return fmt.Errorf("no se pudo verificar el esquema base de Joss: %w", err)
	}
	defer rows.Close()
	roles := 0
	for rows.Next() {
		roles++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("no se pudo leer el esquema base de Joss: %w", err)
	}
	if roles != 2 {
		return fmt.Errorf("el esquema base de Joss requiere los roles 1 y 2")
	}
	return nil
}
