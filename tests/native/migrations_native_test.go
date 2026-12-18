package native_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/core"
)

func TestNativeMigrationChecksTablesCreatedByUp(t *testing.T) {
	dir := t.TempDir()
	migrations := filepath.Join(dir, "app", "database", "migrations")
	if err := os.MkdirAll(migrations, 0755); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(dir, "selected.sqlite")
	if err := os.WriteFile(filepath.Join(dir, "env.joss"), []byte("DB=sqlite\nDB_PATH="+filepath.ToSlash(database)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	source := `
public class CreateSync extends Migration {
    public func up(): void {
        Schema::create("playlists", func(mixed $table) {
            $table->id()
            $table->integer("user_id")
            $table->foreign("user_id")->references("id")->on("users")->onDelete("cascade")
        })
        Schema::create("artists", func(mixed $table) { $table->id() })
        Schema::table("artists", func(mixed $table) {
            $table->integer("user_id")->nullable()->after("id")
        })
    }
}
`
	first := filepath.Join(migrations, "20260101000000_create_sync_tables.joss")
	if err := os.WriteFile(first, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	joss := filepath.Join(dir, "joss")
	if runtime.GOOS == "windows" {
		joss += ".exe"
	}
	build := exec.Command("go", "build", "-o", joss, "./cmd/joss")
	build.Dir = wbRepoRoot(t)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build migration CLI: %v\n%s", err, out)
	}
	migrate := func() (string, error) {
		t.Helper()
		started := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, joss, "migrate")
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatalf("joss migrate after %s: %v (process: %v)\n%s", time.Since(started), ctx.Err(), err, out)
		}
		t.Logf("joss migrate completed in %s (process: %v)", time.Since(started), err)
		return string(out), err
	}
	if out, err := migrate(); err != nil {
		t.Fatalf("initial migration: %v\n%s", err, out)
	}
	if out, err := migrate(); err != nil || strings.Contains(out, filepath.Base(first)) {
		t.Fatalf("rerun migration: %v\n%s", err, out)
	}
	db, err := core.OpenConfiguredDatabase("sqlite", map[string]string{"DB_PATH": database})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT user_id FROM artists UNION ALL SELECT id FROM playlists")
	if err != nil {
		t.Fatalf("tables or column not created in selected SQLite database: %v", err)
	}
	rows.Close()
	var foreignKeys int
	err = db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list('playlists')
		WHERE "table"='users' AND "from"='user_id' AND "to"='id' AND on_delete='CASCADE'`).Scan(&foreignKeys)
	if err != nil || foreignKeys != 1 {
		t.Fatalf("SQLite CREATE TABLE foreign key: got %d, err %v", foreignKeys, err)
	}
	bad := `
public class EmptyDefinition extends Migration {
    public func up(): void {
        Schema::create("invalid_definition", func(mixed $table) {})
    }
}
`
	failed := filepath.Join(migrations, "20260102000000_empty_definition.joss")
	if err := os.WriteFile(failed, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := migrate(); err == nil || !strings.Contains(out, "invalid_definition") {
		t.Fatalf("invalid migration was not reported: %v\n%s", err, out)
	}
	foreign := `
public class AddForeignConstraint extends Migration {
    public func up(): void {
        Schema::table("artists", func(mixed $table) {
            $table->foreign("user_id", "artists_user_fk")->references("id")->on("users")->onDelete("cascade")
        })
    }
}
`
	if err := os.WriteFile(failed, []byte(foreign), 0600); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"CREATE INDEX artists_user_idx ON artists(user_id)",
		"CREATE TABLE audit(artist INTEGER)",
		"CREATE TRIGGER artists_audit AFTER INSERT ON artists BEGIN INSERT INTO audit VALUES(new.id); END",
		"CREATE VIEW artists_view AS SELECT id FROM artists",
		"INSERT INTO artists(id,user_id) VALUES (3,99999),(40,NULL)",
		"DELETE FROM artists WHERE id=40",
	} {
		if _, err := db.Exec(sql); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := migrate(); err == nil || !strings.Contains(out, "incumplen las claves foráneas de artists") {
		t.Fatalf("orphaned row was not rejected: %v\n%s", err, out)
	}
	var oldUser int
	if err := db.QueryRow("SELECT user_id FROM artists WHERE id=3").Scan(&oldUser); err != nil || oldUser != 99999 {
		t.Fatalf("rollback lost the original row: %d, %v", oldUser, err)
	}
	if _, err := db.Exec("UPDATE artists SET user_id=NULL"); err != nil {
		t.Fatal(err)
	}
	if out, err := migrate(); err != nil {
		t.Fatalf("add foreign key: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(migrations, "20260103000000_repeat_foreign.joss"), []byte(strings.Replace(foreign, "AddForeignConstraint", "RepeatForeignConstraint", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := migrate(); err != nil {
		t.Fatalf("reapply foreign key: %v\n%s", err, out)
	}
	for _, check := range []struct {
		query string
		want  int
	}{
		{`SELECT COUNT(*) FROM pragma_foreign_key_list('artists') WHERE "table"='users' AND "from"='user_id' AND "to"='id' AND on_delete='CASCADE'`, 1},
		{"SELECT id FROM artists_view", 3},
		{"SELECT count(*) FROM sqlite_master WHERE name IN ('artists_user_idx', 'artists_audit')", 2},
		{"SELECT count(*) FROM audit", 2},
		{"SELECT seq FROM sqlite_sequence WHERE name='artists'", 40},
	} {
		var got int
		if err := db.QueryRow(check.query).Scan(&got); err != nil || got != check.want {
			t.Fatalf("%s: got %d, want %d, err %v", check.query, got, check.want, err)
		}
	}
}

func TestNativeChangeDatabaseCopiesRowsAndPreservesActiveConfigOnError(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"env.joss": "DB=sqlite\nDB_DATABASE=source.sqlite\nDB_PATH=source.sqlite\nDEST_DB=sqlite\nDEST_DB_PATH=target.sqlite\nPREFIX=js_\n",
		"app/database/migrations/20260101000000_create_copy_fixture.joss": `
public class CreateCopyFixture extends Migration {
    public func up(): void {
        Schema::create("entries", func(Blueprint $columns): void {
            $columns->id()
            $columns->text("title")
            $columns->text("amount")
        })
        __joss_db_execute("ALTER TABLE js_entries ADD COLUMN payload BLOB")
    }
}
`,
		"seed.joss": `__joss_db_execute("INSERT INTO js_entries (id, title, amount, payload) VALUES (?, ?, ?, X'0001FF000102030400AABBCCDDEEFF807F'), (42, '', '', X''), (43, '', '', NULL)", [41, "Otoño 日本語", "999.1234567890123456789"])`,
		"verify.joss": `
mixed $row = GranDB::table("entries")->find(41)
guard (is_map($row) && $row["title"] === "Otoño 日本語" && $row["amount"] === "999.1234567890123456789" && GranDB::table("roles")->count() == 2) : {
    throw "The copied rows do not match the source"
}
array $blobs = __joss_db_query("SELECT typeof(payload) AS kind, hex(payload) AS bytes FROM js_entries ORDER BY id")
guard (count($blobs) == 3 && $blobs[0]["kind"] === "blob" && $blobs[0]["bytes"] === "0001FF000102030400AABBCCDDEEFF807F" && $blobs[1]["kind"] === "blob" && $blobs[1]["bytes"] === "" && $blobs[2]["kind"] === "null") : {
    throw "The migration did not preserve SQLite binary values"
}
print("NATIVE_CHANGE_DB_OK")
`,
	}
	for name, contents := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	joss := wbBuildJossCLI(t)
	run := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, joss, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, args := range [][]string{{"migrate"}, {"run", "seed.joss"}, {"change", "db", "migrate"}, {"run", "verify.joss"}} {
		if out, err := run(args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	envFile := filepath.Join(dir, "env.joss")
	cfg, err := os.ReadFile(envFile)
	if err != nil || !strings.Contains(string(cfg), "DB_DATABASE=target.sqlite\n") {
		t.Fatalf("successful migration did not select the destination: %v", err)
	}
	bad := strings.Replace(string(cfg), "DEST_DB_PATH=target.sqlite", "DEST_DB_PATH=source.sqlite", 1)
	if err := os.WriteFile(envFile, []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := run("change", "db", "migrate"); err == nil || !strings.Contains(out, "UNIQUE constraint failed") {
		t.Fatalf("duplicate row did not stop the migration: %v\n%s", err, out)
	}
	after, err := os.ReadFile(envFile)
	if err != nil || string(after) != bad {
		t.Fatalf("failed migration changed the active configuration: %v", err)
	}
}
