package native_test

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNativeHTTPWorkersIsolateOverlappingRequests(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(source, []byte(`
public class Hello {
    public func first(): string {
        __joss_flash_put("message", "first")
        file_put_contents("first.ready", "ready")
        while (!file_exists("first.release")) {
            usleep(1000)
        }
        return strval(Request::input("owner", "")) . ":" . __joss_flash_get("message") . ":" . csrf_field()
    }
    public func second(): string {
        __joss_flash_put("message", "second")
        return strval(Request::input("owner", "")) . ":" . __joss_flash_get("message") . ":" . csrf_field()
    }
}
public class Main { Init main() { Server::start() } }
`), 0600); err != nil {
		t.Fatal(err)
	}
	routes := `
Router::get("/first", "Hello@first")
Router::get("/second", "Hello@second")
`
	if err := os.WriteFile(filepath.Join(dir, "routes.joss"), []byte(routes), 0600); err != nil {
		t.Fatal(err)
	}
	executable, out, err := wbBuildWithCLI(t, dir, source, "isolation", "native")
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	port := allocFreePort(t)
	cmd, _ := startBuiltServer(t, executable, port, []string{"SESSION_DRIVER=memory"})
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	client := &http.Client{Timeout: 7 * time.Second}
	get := func(path string) (string, error) {
		response, err := client.Get(base + path)
		if err != nil {
			return "", err
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != 200 {
			return "", fmt.Errorf("status=%d body=%q err=%v", response.StatusCode, body, err)
		}
		return string(body), nil
	}
	type result struct {
		body string
		err  error
	}
	first := make(chan result, 1)
	go func() { body, err := get("/first?owner=one"); first <- result{body, err} }()
	for deadline := time.Now().Add(4 * time.Second); ; {
		if _, err := os.Stat(filepath.Join(dir, "first.ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first request never reached its handler")
		}
		time.Sleep(20 * time.Millisecond)
	}
	second, err := get("/second?owner=two")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "first.release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	f := <-first
	const csrfPrefix = "<input type=\"hidden\" name=\"_token\" value=\""
	const onePrefix = "one:first:" + csrfPrefix
	const twoPrefix = "two:second:" + csrfPrefix
	if f.err != nil || !strings.HasPrefix(f.body, onePrefix) || !strings.HasPrefix(second, twoPrefix) {
		t.Fatalf("first=%q error=%v second=%q", f.body, f.err, second)
	}
	if strings.TrimPrefix(f.body, onePrefix) == strings.TrimPrefix(second, twoPrefix) {
		t.Fatalf("requests shared the CSRF token: first=%q second=%q", f.body, second)
	}
}
