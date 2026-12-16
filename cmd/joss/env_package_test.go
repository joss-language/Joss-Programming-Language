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
