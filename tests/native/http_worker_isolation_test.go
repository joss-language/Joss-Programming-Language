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
	for _, driver := range []string{"file", "memory"} {
		t.Run(driver, func(t *testing.T) { checkHTTPWorkerIsolation(t, driver) })
	}
}

func checkHTTPWorkerIsolation(t *testing.T, driver string) {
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
Router::post("/second", "Hello@second")
`
	if err := os.WriteFile(filepath.Join(dir, "routes.joss"), []byte(routes), 0600); err != nil {
		t.Fatal(err)
	}
	executable, out, err := wbBuildWithCLI(t, dir, source, "isolation", "native")
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	port := allocFreePort(t)
	cmd, _ := startBuiltServer(t, executable, port, []string{"SESSION_DRIVER=" + driver})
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

	response, err := client.Get(base + "/second?owner=csrf")
	if err != nil {
		t.Fatal(err)
	}
	csrfBody, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("get CSRF field: status=%d err=%v", response.StatusCode, err)
	}
	field, found := strings.CutPrefix(string(csrfBody), "csrf:second:"+csrfPrefix)
	token, _, closed := strings.Cut(field, `"`)
	if !found || !closed || token == "" || len(response.Cookies()) == 0 {
		t.Fatal("CSRF form did not contain a token and session cookie")
	}
	for _, tc := range []struct {
		name, form, header string
		want               int
	}{
		{name: "header", header: token, want: http.StatusOK},
		{name: "form", form: "_token=" + token, want: http.StatusOK},
		{name: "missing", want: http.StatusNotFound},
		{name: "wrong header", header: "wrong", want: http.StatusNotFound},
		{name: "wrong explicit form token", form: "_token=wrong", header: token, want: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, base+"/second?owner=csrf", strings.NewReader(tc.form))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("X-CSRF-Token", tc.header)
			for _, cookie := range response.Cookies() {
				req.AddCookie(cookie)
			}
			post, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer post.Body.Close()
			if post.StatusCode != tc.want {
				t.Errorf("status=%d want=%d", post.StatusCode, tc.want)
			}
		})
	}
}

func TestNativeHTTPWorkersSeparateTransactions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(`
public class Ledger {
    public func writer(): string {
        __joss_db_execute("CREATE TABLE ledger (id INTEGER)", [])
        __joss_db_execute("BEGIN", [])
        __joss_db_execute("INSERT INTO ledger VALUES (1)", [])
        file_put_contents("writer.ready", "ok")
        while (!file_exists("release")) {
            usleep(1000)
        }
        __joss_db_execute("ROLLBACK", [])
        return "done"
    }
    public func reader(): string {
        array $rows = __joss_db_query("SELECT COUNT(*) AS n FROM ledger", [])
        return strval($rows [0]["n"] ?? "missing")
    }
}
public class Main { Init main() { Server::start() } }
`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "routes.joss"), []byte(`
Router::get("/writer", "Ledger@writer")
Router::get("/reader", "Ledger@reader")
`), 0600); err != nil {
		t.Fatal(err)
	}
	exe, out, err := wbBuildWithCLI(t, dir, "main.joss", "ledger", "native")
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	port := allocFreePort(t)
	cmd, logs := startBuiltServer(t, exe, port, []string{"SESSION_DRIVER=memory", "DB_CONNECTION=sqlite", "DB_DRIVER=sqlite", "DB_DATABASE=" + filepath.Join(dir, "ledger.sqlite")})
	defer func() {
		stopTestServer(t, cmd)
		if t.Failed() {
			t.Log(logs.String())
		}
	}()
	client := &http.Client{Timeout: 10 * time.Second}
	get := func(path string) string {
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/%s", port, path))
		if err != nil {
			return err.Error()
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return err.Error()
		}
		return string(body)
	}
	done := make(chan string, 1)
	go func() { done <- get("writer") }()
	for deadline := time.Now().Add(5 * time.Second); ; {
		if _, err := os.Stat(filepath.Join(dir, "writer.ready")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("writer did not start")
		}
		time.Sleep(15 * time.Millisecond)
	}
	got := get("reader")
	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if writer := <-done; writer != "done" || got != "0" {
		t.Fatalf("writer=%q reader=%q, expected concurrent read of committed data only", writer, got)
	}
}
