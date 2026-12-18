package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestPrepareServerDatabaseCreatesPersistentFrameworkSchema(t *testing.T) {
	project := t.TempDir()
	oldCWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldCWD) })

	t.Setenv("DB", "sqlite")
	t.Setenv("DB_CONNECTION", "")
	t.Setenv("DB_DRIVER", "")
	t.Setenv("DB_PATH", "database.sqlite")
	t.Setenv("DB_DATABASE", "")
	t.Setenv("PREFIX", "js_")
	t.Setenv("DB_PREFIX", "js_")
	env := `APP_ENV="testing"
DB="sqlite"
DB_PATH="database.sqlite"
PREFIX="js_"
JWT_SECRET="01234567890123456789012345678901"
APP_KEY="01234567890123456789012345678901"
`
	if err := os.WriteFile(filepath.Join(project, "env.joss"), []byte(env), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, "app", "database", "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	migration := filepath.Join(project, "app", "database", "migrations", "20261210180000_create_items.joss")
	const source = `
public class CreateItems extends Migration {
    public func up(): void {
        Schema::create("items", func(Blueprint $table): void {
            $table->id()
        })
    }
}
`
	if err := os.WriteFile(migration, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := prepareServerDatabase(); err != nil {
		t.Fatalf("prepareServerDatabase() error = %v", err)
	}
	dbPath := filepath.Join(project, "database.sqlite")
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("SQLite file was not created: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("SQLite file is empty")
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, table := range []string{
		"js_migration", "js_roles", "js_users", "js_password_resets",
		"js_user_social_accounts", "js_cron", "js_user_mfa_methods",
		"js_user_recovery_codes", "js_security_logs", "js_user_mfa_challenges",
	} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&count); err != nil {
			t.Fatalf("querying table %s: %v", table, err)
		}
		if count != 1 {
			t.Errorf("expected framework table %s to exist", table)
		}
	}
	if _, err := db.Exec("DELETE FROM js_roles WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	if err := prepareServerDatabase(); err != nil {
		t.Fatalf("repairing incomplete framework schema: %v", err)
	}
	var role string
	if err := db.QueryRow("SELECT name FROM js_roles WHERE id = 2").Scan(&role); err != nil || role != "client" {
		t.Fatalf("expected the missing client role to be restored, got %q (%v)", role, err)
	}
	var logged int
	if err := db.QueryRow("SELECT COUNT(*) FROM js_migration WHERE migration = ? AND batch = 1", filepath.Base(migration)).Scan(&logged); err != nil || logged != 1 {
		t.Fatalf("expected one native migration ledger row after two starts, got %d (%v)", logged, err)
	}
}

func TestPrepareServerDatabaseDefaultsToSQLite(t *testing.T) {
	project := t.TempDir()
	oldCWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(project); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldCWD) })
	for _, key := range []string{"DB", "DB_CONNECTION", "DB_DRIVER", "DB_PATH", "DB_DATABASE", "DB_HOST", "PREFIX", "DB_PREFIX"} {
		t.Setenv(key, "")
	}
	if err := os.WriteFile(filepath.Join(project, "env.joss"), []byte("APP_ENV=\"testing\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := prepareServerDatabase(); err != nil {
		t.Fatalf("default SQLite bootstrap failed: %v", err)
	}
	if info, err := os.Stat(filepath.Join(project, "database.sqlite")); err != nil || info.Size() == 0 {
		t.Fatalf("default SQLite database was not persisted: err=%v info=%v", err, info)
	}
}

func TestMigrationBatchStopsAndResumes(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("DB", "sqlite")
	t.Setenv("DB_PATH", "batch.sqlite")
	t.Setenv("PREFIX", "")
	t.Setenv("DB_PREFIX", "")
	migrations := filepath.Join("app", "database", "migrations")
	if err := os.MkdirAll(migrations, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		source := "public class " + name + " extends Migration { public func up(): void { " + body + " } }"
		if err := os.WriteFile(filepath.Join(migrations, name+".joss"), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("FirstStep", `Schema::create("first_step", func(mixed $t) { $t->id() })`)
	write("MiddleStep", `throw "stop here"`)
	write("ThirdStep", `Schema::create("third_step", func(mixed $t) { $t->id() })`)
	if err := prepareServerDatabase(); err == nil || !strings.Contains(err.Error(), "MiddleStep.joss") {
		t.Fatalf("expected named failure: %v", err)
	}
	db, err := sql.Open("sqlite", "batch.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	check := func(expected string) {
		t.Helper()
		var got string
		if err := db.QueryRow("SELECT group_concat(migration || ':' || batch, ',') FROM (SELECT migration,batch FROM migration ORDER BY id)").Scan(&got); err != nil || got != expected {
			t.Fatalf("ledger %q, err %v", got, err)
		}
	}
	check("FirstStep.joss:1")
	write("MiddleStep", `Schema::create("middle_step", func(mixed $t) { $t->id() })`)
	if err := prepareServerDatabase(); err != nil {
		t.Fatal(err)
	}
	check("FirstStep.joss:1,MiddleStep.joss:2,ThirdStep.joss:2")
}
