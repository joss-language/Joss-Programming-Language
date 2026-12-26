package native_test

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
)

func httpGetLocal(addr, path string) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	_, err = conn.Write([]byte("GET " + path + " HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"))
	if err != nil {
		return "", err
	}
	var resp bytes.Buffer
	buf := make([]byte, 4096)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, rerr := conn.Read(buf)
		if n > 0 {
			resp.Write(buf[:n])
		}
		if rerr != nil {
			if resp.Len() == 0 {
				return "", rerr
			}
			break
		}
	}
	return resp.String(), nil
}

func TestNativeEmbeddedBinaryImage(t *testing.T) {
	t.Setenv("JOSS_HOT_RELOAD_URL", "")
	t.Setenv("JOSS_SERVER_MODE", "0")
	dir := t.TempDir()
	images := filepath.Join(dir, "public", "images")
	if err := os.MkdirAll(images, 0700); err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("\x89PNG\r\n\x1a\n\x00\xff\x00"), 7000)
	if err := os.WriteFile(filepath.Join(images, "cover.png"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	src := `string $response = HttpServer::handle("GET /images/cover.png HTTP/1.1\r\nHost: localhost\r\n\r\n")
file_put_contents("response.bin", $response)
`
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(src), 0600); err != nil {
		t.Fatal(err)
	}
	exe, log, err := wbBuildWithCLI(t, dir, "main.joss", "image", "")
	if err != nil {
		t.Fatalf("build: %v %s", err, log)
	}
	// Run away from public/ so disk fallback cannot hide a broken embedded image.
	runDir := t.TempDir()
	if out, code, err := wbRunBinary(t, exe, runDir, nil); err != nil || code != 0 {
		t.Fatalf("run: %v exit %d %s", err, code, out)
	}
	response, err := os.ReadFile(filepath.Join(runDir, "response.bin"))
	if err != nil {
		t.Fatal(err)
	}
	headers, body, ok := bytes.Cut(response, []byte("\r\n\r\n"))
	if !ok || !bytes.HasPrefix(headers, []byte("HTTP/1.1 200 ")) || !bytes.Contains(headers, []byte("Content-Type: image/png")) || !bytes.Equal(body, payload) {
		t.Fatalf("invalid embedded image: response=%d bytes, body=%d, want=%d", len(response), len(body), len(payload))
	}
}

func TestNativeWebApp_TutorialWeb_LiveHTTP(t *testing.T) {
	t.Setenv("JOSS_HOT_RELOAD_URL", "http://127.0.0.1:19000")
	origWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	webDir := filepath.Clean(filepath.Join(origWd, "..", "..", "ejemplos", "tutorial-web"))
	if err := os.Chdir(webDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWd)
	defer os.RemoveAll(filepath.Join(webDir, "assets", ".joss_cache", "views"))

	target := backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	var irProg *ir.Program
	// The standard library chooses system adapters during analysis. Compile
	// each architecture from its own prepared program, just like joss build.
	for _, arch := range []string{"amd64", "arm64"} {
		candidate := backend.Target{OS: target.OS, Arch: arch}
		units, parseDiags := analyzer.LoadProject("main.joss", "app")
		if len(parseDiags) > 0 {
			t.Fatalf("parse diags: %v", parseDiags)
		}
		report := core.AnalyzeSourceUnitsForTarget(units, candidate.OS, candidate.Arch)
		if report.Prepared == nil || report.HasErrors() {
			t.Fatalf("analysis errors for %s/%s: %v", candidate.OS, candidate.Arch, report.Diagnostics)
		}
		reach := analyzer.BuildReachabilityGraph(report.Prepared, analyzer.ReachabilityOptions{
			Entrypoint: "main.joss",
			RouteFiles: []string{"routes.joss", "api.joss"},
		})
		program, err := ir.LowerAndVerify(report.Prepared, "tutorial_web", reach)
		if err != nil {
			t.Fatalf("LowerAndVerify failed for %s/%s: %v", candidate.OS, candidate.Arch, err)
		}
		if program.Functions["__joss_dev_view_chunk"] == nil {
			t.Fatal("hot-reload build did not retain the Pure-Joss view chunk loader")
		}
		chunkPath := filepath.Join(webDir, "assets", ".joss_cache", "views", "welcome.0.chunk")
		if chunk, readErr := os.ReadFile(chunkPath); readErr != nil || !bytes.Contains(chunk, []byte("<!DOCTYPE html>")) {
			t.Fatalf("hot-reload static view chunk was not written correctly at %s (err=%v, bytes=%d)", chunkPath, readErr, len(chunk))
		}
		if _, _, compileErr := backend.SelectCodeEmitter(candidate, false).Compile(program); compileErr != nil {
			t.Fatalf("hot-reload view compilation failed for %s/%s: %v", candidate.OS, candidate.Arch, compileErr)
		}
		if candidate.Arch == target.Arch {
			irProg = program
		}
	}
	if irProg == nil {
		t.Fatalf("missing tutorial program for %s/%s", target.OS, target.Arch)
	}
	if err := backend.ValidateAOTCapabilitiesForBackend(irProg, target, backend.BackendAuto); err != nil {
		t.Fatalf("ValidateAOTCapabilitiesForBackend(BackendAuto) failed:\n%v", err)
	}

	outExe := filepath.Join(t.TempDir(), "tutorial_web_native")
	if runtime.GOOS == "windows" {
		outExe += ".exe"
	}
	res, err := backend.BuildProgram(irProg, backend.BuildOptions{
		Target:     target,
		Backend:    backend.BackendAuto,
		OutputPath: outExe,
	})
	if err != nil {
		t.Fatalf("BuildProgram(BackendAuto) failed:\n%v", err)
	}
	t.Logf("Compiled standalone web app binary: %d bytes (zero Go runtime)", res.ExecutableSize)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, outExe)
	port := strconv.Itoa(allocFreePort(t))
	addr := net.JoinHostPort("127.0.0.1", port)
	cmd.Env = append(os.Environ(), "HOST=127.0.0.1", "PORT="+port, "JOSS_VERBOSE_METRICS=1")
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start native web server: %v", err)
	}
	exited := make(chan struct{})
	var serverErr error
	go func() {
		serverErr = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})

	var homeResp string
	var homeErr error
	for i := 0; i < 20; i++ {
		time.Sleep(50 * time.Millisecond)
		homeResp, homeErr = httpGetLocal(addr, "/")
		dialErr, dialing := homeErr.(*net.OpError)
		if !dialing || dialErr.Op != "dial" {
			break
		}
	}
	if !strings.Contains(homeResp, "HTTP/1.1 200 OK") ||
		!strings.Contains(homeResp, "<!DOCTYPE html>") ||
		!strings.Contains(homeResp, "<html lang=\"es\"") ||
		!strings.Contains(homeResp, "Bienvenido a") ||
		!strings.Contains(homeResp, "Joss Compiler v") {
		select {
		case <-exited:
		case <-time.After(200 * time.Millisecond):
			_ = cmd.Process.Kill()
			<-exited
		}
		t.Fatalf("first GET / failed (request: %v, server: %v):\n%s\nserver logs:\n%s", homeErr, serverErr, homeResp, outBuf.String())
	}

	saludoResp, err := httpGetLocal(addr, "/saludo/Joss")
	if err != nil || !strings.Contains(saludoResp, "HTTP/1.1 200 OK") || !strings.Contains(saludoResp, "Joss") {
		t.Fatalf("unexpected GET /saludo/Joss response (err=%v):\n%s", err, saludoResp)
	}

	loginResp, err := httpGetLocal(addr, "/login")
	if err != nil || !strings.Contains(loginResp, "HTTP/1.1 200 OK") {
		t.Fatalf("unexpected GET /login response (err=%v):\n%s", err, loginResp)
	}
	_ = cmd.Process.Kill()
	<-exited
	log := outBuf.String()
	for _, part := range []string{"process_us_at_listen=", "[Metodo: GET] [CPU: ", "%] [RAM: ", " MiB] / [process wall_us=", "cpu_us=", "cpu_pct=", "rss_before=", "rss_after=", "rss_delta=", "cpu_focus=", "wall_focus=", "gc_attempts=", "gc_runs=", "gc_pause_ns=", "sql_count=", "http_count=", "json_decode_cpu_us=", "json_encode_cpu_us="} {
		if !strings.Contains(log, part) {
			t.Errorf("missing %q in request metrics: %s", part, log)
		}
	}
}
