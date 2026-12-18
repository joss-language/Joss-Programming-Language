package main

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/crypto"
)

func TestWebBuildRequiresAuthenticatedEnvironment(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("JOSS_ENV_KEY", "")
	t.Setenv("JOSS_MASTER_KEY", "")
	for _, dir := range []string{"app", "config", "build"} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	source := []byte("DEPLOY_VALUE=" + rand.Text() + "\n")
	for _, path := range []string{"main.joss", "api.joss", "routes.joss", ".env", "config/.env", "build/previous"} {
		if err := os.WriteFile(path, source, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := buildWeb(); err == nil || !strings.Contains(err.Error(), "JOSS_ENV_KEY") {
		t.Fatalf("missing key: %v", err)
	}
	if _, err := os.Stat("build/previous"); err != nil {
		t.Fatal("failed encryption removed previous build")
	}
	password := rand.Text()
	t.Setenv("JOSS_MASTER_KEY", password)
	if err := buildWeb(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{".env", "config/.env"} {
		if _, err := os.Stat(filepath.Join("build", path)); !os.IsNotExist(err) {
			t.Fatalf("plaintext %s in build", path)
		}
	}
	envelope, err := os.ReadFile("build/env.enc")
	if err != nil || len(envelope) != len(source)+44 || bytes.Contains(envelope, source) || bytes.Contains(envelope, []byte(password)) {
		t.Fatal("invalid encrypted package")
	}
	plain, err := crypto.DecryptAES(envelope[16:], crypto.DeriveKey([]byte(password), envelope[:16]))
	if err != nil || !bytes.Equal(plain, source) {
		t.Fatal("env.enc did not round-trip")
	}
	second, err := buildEnvironment(".")
	if err != nil || bytes.Equal(second, envelope) {
		t.Fatal("repeated build must use fresh salt and nonce")
	}
	envelope[len(envelope)-1] ^= 1
	if err := os.WriteFile("build/env.enc", envelope, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := buildEnvironment("build"); err == nil {
		t.Fatal("tampered env.enc accepted")
	}
}

func TestEnvironmentRejectsUnauthenticatedConfigBeforeDatabase(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("JOSS_ENV_KEY", "")
	t.Setenv("JOSS_MASTER_KEY", "")
	if err := os.WriteFile(".env", []byte("DB=sqlite"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"", "DB=sqlite", strings.Repeat("DB=sqlite\n", 8)} {
		if err := os.WriteFile("env.enc", []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"", rand.Text()} {
			t.Setenv("JOSS_ENV_KEY", key)
			res := core.DetectAndLoadEnv(nil)
			if !res.IsEncrypted || res.Err == nil || len(res.EnvMap) != 0 {
				t.Fatal("ciphertext consumed as configuration")
			}
			if err := prepareServerDatabase(); err == nil {
				t.Fatal("started database without authentication")
			}
		}
	}
	key := rand.Text()
	t.Setenv("JOSS_ENV_KEY", key)
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, ".env"), []byte("PACKAGE_ONLY=ok\nPORT=9051"), 0600); err != nil {
		t.Fatal(err)
	}
	blob, err := buildEnvironment(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("env.enc", blob, 0600); err != nil {
		t.Fatal(err)
	}
	rt := core.NewRuntimeWithoutPlugins()
	defer rt.Free()
	if err := rt.LoadEnv(nil); err != nil || rt.Env["PACKAGE_ONLY"] != "ok" {
		t.Fatal("authenticated load failed", err)
	}
	if _, err := os.Stat("env.joss"); !os.IsNotExist(err) {
		t.Fatal("generated plaintext environment alongside package")
	}
	if core.UpdateEnvFile("env.enc", "KEY", "value") == nil || core.RemoveEnvKey("env.enc", "KEY") == nil {
		t.Fatal("modified encrypted file")
	}
}

func TestWebPortFromAuthenticatedEnvelope(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JOSS_ENV_KEY", rand.Text())
	src := t.TempDir()
	path := filepath.Join(src, "env.joss")
	if err := os.WriteFile(path, []byte("JOSS_PORT='9051'"), 0600); err != nil {
		t.Fatal(err)
	}
	blob, err := buildEnvironment(src)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "env.enc"), blob, 0600); err != nil {
		t.Fatal(err)
	}
	var port string
	got, err := packageEnvironment(dir, &port)
	if err != nil || port != "9051" || !bytes.Equal(got, blob) {
		t.Fatal("lost authenticated web settings", err)
	}
	if err = os.WriteFile(path, []byte("PORT=80;unexpected"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = packageEnvironment(src, &port); err == nil {
		t.Fatal("accepted invalid port")
	}
}

func TestBuildSQLiteSelection(t *testing.T) {
	for _, key := range []string{"DB", "DB_CONNECTION", "DB_DRIVER", "DB_MOTOR", "DB_HOST", "DB_DATABASE", "DB_PATH"} {
		t.Setenv(key, "")
	}
	for _, tc := range []struct {
		data    string
		include bool
	}{
		{"", true}, {"DB=sqlite3\nDB_PATH=./database.sqlite", true}, {"DB=sqlite\nDB_PATH=:memory:", false},
		{"DB_DATABASE=elsewhere.sqlite", false}, {"DB_HOST=127.0.0.1", false}, {"DB=sqlite\nDB=mysql", false},
		{"DB_MOTOR='PostgreSQL'", false}, {"DB_CONNECTION=sqlserver", false}, {"DB_DRIVER=pgx", false},
		{"DB=unknown", false}, {"DB=sqlite\nDB_HOST=localhost", true}, {"{\"DB\":\"mysql\"}", false},
	} {
		var m buildMetadata
		m.read("env.joss", []byte(tc.data))
		if got := m.includeSQLite(); got != tc.include {
			t.Errorf("%q included SQLite=%v", tc.data, got)
		}
	}
	t.Setenv("DB", "mysql")
	if (buildMetadata{}).includeSQLite() {
		t.Fatal("process selected remote database")
	}
}

func TestBuildDatabaseSidecars(t *testing.T) {
	for _, tc := range []struct {
		driver           string
		encrypted, local bool
	}{
		{"mysql", false, false}, {"postgresql", true, false}, {"sqlsrv", false, false}, {"sqlite", true, true},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			t.Chdir(t.TempDir())
			for _, key := range []string{"DB", "DB_CONNECTION", "DB_DRIVER", "DB_MOTOR", "DB_HOST", "DB_DATABASE", "DB_PATH"} {
				t.Setenv(key, "")
			}
			t.Setenv("JOSS_ENV_KEY", rand.Text())
			for _, dir := range []string{"app", "config", "Storage"} {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			put := func(path string, data []byte) {
				t.Helper()
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			put("main.joss", []byte("print(123)\n"))
			put("config/database.sqlite", []byte("unused local database"))
			put("api.joss", nil)
			put("routes.joss", nil)
			put(".env", []byte("DB="+tc.driver+"\n"))
			if tc.encrypted {
				envelope, err := buildEnvironment(".")
				if err != nil {
					t.Fatal(err)
				}
				put("env.enc", envelope)
				if err := os.Remove(".env"); err != nil {
					t.Fatal(err)
				}
			}
			marker := []byte(rand.Text())
			for _, name := range []string{sqliteDbFile, sqliteShmFile, sqliteWalFile} {
				put(name, marker)
				put(filepath.Join("Storage", name), marker)
			}
			exe, err := buildNativeProgram("main.joss", "", "", false, false, false, false, "auto")
			if err != nil {
				t.Fatal(err)
			}
			blob, err := os.ReadFile(exe)
			if err != nil || bytes.Contains(blob, marker) {
				t.Fatalf("database marker in executable or read failure: %v", err)
			}
			check := func(dir string, want bool) {
				t.Helper()
				for _, name := range []string{sqliteDbFile, sqliteShmFile, sqliteWalFile} {
					path := filepath.Join(dir, name)
					data, err := os.ReadFile(path)
					if want && (err != nil || !bytes.Equal(data, marker)) || !want && !os.IsNotExist(err) {
						t.Fatalf("%s expected copy=%v, err=%v", path, want, err)
					}
				}
			}
			check(filepath.Join("build", "Storage"), tc.local)
			if err := buildWeb(); err != nil {
				t.Fatal(err)
			}
			check("build", tc.local)
			check(filepath.Join("build", "config"), false)
			check(filepath.Join("build", "Storage"), false)
			check(".", true)
		})
	}
}
