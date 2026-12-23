package native_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsEnvironmentLeafIsolation(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(source, []byte(`
var $driver = env("DB_CONNECTION", "missing")
var $path = env("DB_DATABASE", "missing")
print($driver)
print($path)
`), 0600); err != nil {
		t.Fatal(err)
	}
	cli := wbBuildJossCLI(t)
	binary, output, err := wbBuildWithCLI(t, dir, source, "environment_leaf", "native")
	if err != nil {
		t.Fatalf("build: %v %s", err, output)
	}
	t.Setenv("DB_CONNECTION", "sqlite")
	t.Setenv("DB_DATABASE", "datos/niño.sqlite")
	for mode, command := range map[string]*exec.Cmd{"jit": exec.Command(cli, "run", source), "aot": exec.Command(binary)} {
		command.Dir = dir
		out, err := command.CombinedOutput()
		if got := strings.ReplaceAll(string(out), "\r\n", "\n"); err != nil || got != "sqlite\ndatos/niño.sqlite\n" {
			t.Errorf("%s: %q, %v", mode, got, err)
		}
	}
}
