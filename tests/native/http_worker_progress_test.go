package native_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeHTTPProgressWithPartialRequest(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "main.joss")
	if err := os.WriteFile(source, []byte(`
public class Hello {
    public func index(): string { return "independent" }
}
public class Main { Init main() { Server::start() } }
`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "routes.joss"), []byte(`Router::get("/", "Hello@index")`), 0600); err != nil {
		t.Fatal(err)
	}
	executable, out, err := wbBuildWithCLI(t, dir, source, "partial", "native")
	if err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	port := allocFreePort(t)
	cmd, _ := startBuiltServer(t, executable, port, []string{"SESSION_DRIVER=memory"})
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	address := fmt.Sprintf("127.0.0.1:%d", port)
	normal, err := (&http.Client{Timeout: 2 * time.Second}).Get("http://" + address + "/")
	if err != nil {
		t.Fatalf("baseline request: %v", err)
	}
	baseline, err := io.ReadAll(normal.Body)
	_ = normal.Body.Close()
	if err != nil || normal.StatusCode != 200 || string(baseline) != "independent" {
		t.Fatalf("baseline response: status=%d body=%q err=%v", normal.StatusCode, baseline, err)
	}
	slow, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	if _, err := io.WriteString(slow, "GET / HTTP/1.1\r\nHost: localhost\r\n"); err != nil {
		t.Fatal(err)
	}

	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Get("http://" + address + "/")
	if err != nil {
		t.Fatalf("independent request stalled behind partial request: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != 200 || string(body) != "independent" {
		t.Fatalf("independent request: status=%d body=%q err=%v", response.StatusCode, body, err)
	}
}
