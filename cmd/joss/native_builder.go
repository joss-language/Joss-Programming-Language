package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jossecurity/joss/pkg/core"
)

const (
	sqliteDbFile  = "database.sqlite"
	sqliteShmFile = "database.sqlite-shm"
	sqliteWalFile = "database.sqlite-wal"
)

// Retain only packaging decisions, never credentials or the plaintext.
type buildMetadata struct{ skipSQLite bool }

func (m *buildMetadata) read(name string, plain []byte) {
	if m == nil {
		return
	}
	values, _ := core.ParseEnvironmentContent(name, plain)
	m.skipSQLite = !usesDefaultSQLite(values)
}

// An unconfigured project may use the existing local database. Never export
// it if either the package or the build environment specifies another store.
func (m buildMetadata) includeSQLite() bool { return !m.skipSQLite && usesDefaultSQLite(nil) }

func usesDefaultSQLite(values map[string]string) bool {
	get := func(key string) string {
		if values == nil {
			return strings.TrimSpace(os.Getenv(key))
		}
		return strings.TrimSpace(values[key])
	}
	driver := ""
	for _, key := range []string{"DB", "DB_MOTOR", "DB_CONNECTION", "DB_DRIVER"} {
		if driver = strings.ToLower(get(key)); driver != "" {
			break
		}
	}
	if driver != "" && driver != "sqlite" && driver != "sqlite3" {
		return false
	}
	if driver == "" && get("DB_HOST") != "" {
		return false
	}
	path := get("DB_DATABASE")
	if path == "" {
		path = get("DB_PATH")
	}
	return path == "" || filepath.Clean(path) == sqliteDbFile
}

func sqliteSidecar(name string) bool {
	switch strings.ToLower(name) {
	case sqliteDbFile, sqliteShmFile, sqliteWalFile, "database.sqlite-journal":
		return true
	}
	return false
}

func copyDatabaseFiles(sourceDir, buildDir, message string) error {
	for _, name := range []string{sqliteDbFile, sqliteShmFile, sqliteWalFile} {
		src := filepath.Join(sourceDir, name)
		info, err := os.Lstat(src)
		if os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
			if name == sqliteDbFile {
				return nil
			}
			continue
		}
		if err != nil {
			return err
		}
		if err := os.MkdirAll(buildDir, 0755); err != nil {
			return err
		}
		if err := copyFile(src, filepath.Join(buildDir, name)); err != nil {
			return err
		}
	}
	fmt.Println(message)
	return nil
}
