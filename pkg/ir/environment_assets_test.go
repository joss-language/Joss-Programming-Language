package ir

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnvironmentNeverEntersAssetResolver(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("JOSS_HOT_RELOAD_URL", "")
	for _, dir := range []string{".", "assets", "public", "config/nested"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"env.joss", ".env", "env.json", "joss.env", "env.enc", ".env.local", ".env.enc", ".env.json", ".ENV.DEV"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("TEST_CONFIG=runtime-only"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, file := range []string{"assets/server.key", "public/identity.p12", "config/nested/private.txt", "config/nested/server.pem"} {
		if err := os.WriteFile(file, []byte("private material"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	build := func() *Function {
		t.Helper()
		l := &Lowerer{prog: NewProgram("configuration")}
		if err := l.synthesizeEmbeddedAssetsFunction(); err != nil {
			t.Fatal(err)
		}
		return l.prog.Functions["__joss_get_embedded_asset"]
	}
	if build() != nil {
		t.Fatal("environment data generated an asset resolver, including encrypted assets")
	}
	if err := os.WriteFile("public/example.json", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if build() == nil {
		t.Fatal("ordinary JSON asset lost")
	}
}
