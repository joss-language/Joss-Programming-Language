package native_test

import (
	envrand "crypto/rand"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

func TestNativeSessionContextFlowsThroughCompiledHTTPDispatcher(t *testing.T) {
	sources := []struct {
		path string
		code string
	}{
		{
			path: "main.joss",
			code: `print(__joss_http_dispatch("GET", "/session", {}, {"user_id": 42}, ""));`,
		},
		{
			path: "routes.joss",
			code: `Router::get("/session", "SessionController@show");`,
		},
		{
			path: "SessionController.joss",
			code: `public class SessionController { public func show(): string { Session::put("user_id", 42); echo Session::get("user_id"); echo Session::has("user_id"); Session::forget("user_id"); echo Session::has("user_id"); return "ok"; } }`,
		},
	}
	units := make([]analyzer.SourceUnit, 0, len(sources)+1)
	for _, source := range sources {
		p := parser.NewParser(parser.NewLexer(source.code))
		program := p.ParseProgram()
		if parseErrors := p.Errors(); len(parseErrors) > 0 {
			t.Fatalf("parse %s: %v", source.path, parseErrors)
		}
		units = append(units, analyzer.SourceUnit{Path: source.path, Program: program})
	}
	for _, unit := range std.GetStdlibUnits() {
		if unit.Path == "<std/http/session_host.joss>" {
			units = append(units, unit)
			break
		}
	}
	if len(units) != len(sources)+1 {
		t.Fatal("canonical Joss Session host-service implementation is missing from embedded Standard Library")
	}

	prepared := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prepared.HasErrors() {
		t.Fatalf("semantic analysis failed: %v", prepared.Diagnostics)
	}
	lowerer := ir.NewLowerer(prepared, nil)
	program, err := lowerer.LowerProgram("session_context")
	if err != nil {
		t.Fatalf("lowering failed: %v", err)
	}
	if err := ir.NewVerifier().Verify(program); err != nil {
		t.Fatalf("IR verification failed: %v", err)
	}
	if program.Functions["__joss_http_dispatch"] == nil || program.Globals["__joss_request_session"] != nil {
		t.Fatal("request session context must be passed through dispatcher arguments, not a process global")
	}
	if controller := program.Functions["SessionController_show"]; controller == nil || controller.Attributes["request_session_context"] != "true" {
		t.Fatal("route controller did not receive the hidden request-local session parameter")
	}
	if sessionPolicy := program.Functions["__joss_host_Session_get"]; sessionPolicy == nil {
		t.Fatal("lowering dropped the Joss-owned Session::get policy")
	} else {
		foundMapGet := false
		for _, block := range sessionPolicy.Blocks {
			for _, instruction := range block.Instructions {
				if _, ok := instruction.(*ir.MapGetInst); ok {
					foundMapGet = true
				}
				if call, ok := instruction.(*ir.CallBuiltinInst); ok && call.BuiltinID == "session" {
					t.Fatal("native session context read remained a backend-specific session builtin instead of generic IR")
				}
			}
		}
		if !foundMapGet {
			t.Fatal("Joss Session policy was not lowered to generic MapGet IR")
		}
	}
	if sessionPut := program.Functions["__joss_host_Session_put"]; sessionPut == nil {
		t.Fatal("lowering dropped the Joss-owned Session::put policy")
	} else {
		foundMapSet := false
		for _, block := range sessionPut.Blocks {
			for _, instruction := range block.Instructions {
				if _, ok := instruction.(*ir.MapSetInst); ok {
					foundMapSet = true
				}
			}
		}
		if !foundMapSet {
			t.Fatal("Joss Session::put policy was not lowered to generic MapSet IR")
		}
	}
	for _, target := range []backend.Target{
		{OS: "linux", Arch: "amd64"},
		{OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"},
		{OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		if _, _, err := backend.SelectCodeEmitter(target, false).Compile(program); err != nil {
			t.Errorf("native session dispatch compilation failed for %s: %v", target.DashString(), err)
		}
	}

	outPath := filepath.Join(t.TempDir(), "session_context")
	if backend.HostTarget().OS == "windows" {
		outPath += ".exe"
	}
	if _, err := backend.BuildProgram(program, backend.BuildOptions{Target: backend.HostTarget(), OutputPath: outPath}); err != nil {
		t.Fatalf("native build failed: %v", err)
	}
	output, err := exec.Command(outPath).CombinedOutput()
	if err != nil {
		t.Fatalf("native executable failed: %v, output=%q", err, output)
	}
	got := strings.ReplaceAll(strings.TrimSpace(string(output)), "\r\n", "\n")
	if got != "42\ntrue\nfalse\nok" {
		t.Fatalf("native request session output = %q, want %q", got, "42\ntrue\nfalse\nok")
	}
}

func TestNativeDatabaseSessionsPersistAcrossJITAndAOT(t *testing.T) {
	t.Setenv("JOSS_ENV_KEY", envrand.Text())
	const source = `
Session::useDatabase()
JossDatabaseSessions::initialize()

(file_exists("session-id.txt")) ? {
    string $id = strval(file_get_contents("session-id.txt"))
    var $restored = Session::start("joss_session=" . $id)
    mixed $data = $restored->get("payload")
    guard ($restored->getId() == $id && $data["nested"][0] === 42 && $data["nested"][1] === false && $data["nested"][2] === null) : {
        throw "session was not restored"
    }
    guard ($data["text"] === "José '🙂'\n42" && $data["money"] === decimal("0.10") && $data["ratio"] === 0.5) : {
        throw "session value types changed"
    }
    GranDB::table("http_sessions")->where("session_key", $id)->update({"expires_at": time() - 1})
    var $expired = Session::start("joss_session=" . $id)
    guard ($expired->getId() != $id && !$expired->has("payload")) : {
        throw "expired session was accepted"
    }
    JossDatabaseSessions::initialize()
    guard (!GranDB::table("http_sessions")->where("session_key", $id)->exists()) : {
        throw "startup did not remove the expired session"
    }
    string $resetId = $expired->getId()
    GranDB::table("http_sessions")->where("session_key", $resetId)->update({"payload": "unreadable"})
    var $recovered = Session::start("joss_session=" . $resetId)
    guard ($recovered->getId() != $resetId && !$recovered->has("payload")) : {
        throw "unreadable session was not renewed"
    }
    print("RESTORED")
} : {
    var $newSession = Session::start("")
    $newSession->put("payload", {"nested": [42, false, null], "text": "José '🙂'\n42", "money": decimal("0.10"), "ratio": 0.5})
    guard (strlen(__joss_session_last_error()) == 0) : {
        throw "session save failed"
    }
    file_put_contents("session-id.txt", $newSession->getId())
    print("SAVED")
}
`
	work := t.TempDir()
	main := filepath.Join(work, "main.joss")
	if err := os.WriteFile(main, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "env.joss"), []byte("DB=sqlite\nDB_DATABASE=sessions.sqlite\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DB", "sqlite")
	t.Setenv("DB_DATABASE", filepath.Join(work, "sessions.sqlite"))
	t.Setenv("SESSION_DRIVER", "file")
	jit := exec.Command(wbBuildJossCLI(t), "run", main)
	jit.Dir = work
	if output, err := jit.CombinedOutput(); err != nil || strings.TrimSpace(string(output)) != "SAVED" {
		t.Fatalf("JIT save: %v\n%s", err, output)
	}
	binary, buildOutput, err := wbBuildWithCLI(t, work, main, "session", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, buildOutput)
	}
	output, exit, err := wbRunBinary(t, binary, work, nil)
	if err != nil || exit != 0 || strings.TrimSpace(output) != "RESTORED" {
		t.Fatalf("AOT restore: %v (exit %d)\n%s", err, exit, output)
	}
	if _, err := os.Stat(filepath.Join(work, "Storage", "sessions")); !os.IsNotExist(err) {
		t.Fatalf("database sessions created a filesystem store: %v", err)
	}
}

func TestNativeDatabaseSessionReplacesUnknownBrowserCookie(t *testing.T) {
	t.Setenv("JOSS_ENV_KEY", envrand.Text())
	const secret = "local-session-regression-secret"
	const source = `
public class SessionProbe {
    public func show(): string {
        return strval(Session::get("user_id", 0)) . ":" . strval(Request::cookie("joss_token", "none") == "none")
    }
}

Session::useDatabase()
Server::start()
`
	work := t.TempDir()
	main := filepath.Join(work, "main.joss")
	if err := os.WriteFile(main, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "routes.joss"), []byte("Router::get(\"/\", \"SessionProbe@show\")\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "env.joss"), []byte("DB=sqlite\nDB_DATABASE=sessions.sqlite\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DB", "sqlite")
	t.Setenv("DB_DATABASE", filepath.Join(work, "sessions.sqlite"))
	binary, buildOutput, err := wbBuildWithCLI(t, work, main, "session_server", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, buildOutput)
	}
	port := allocFreePort(t)
	cmd, _ := startBuiltServer(t, binary, port, []string{"JWT_SECRET=" + secret})
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	client := &http.Client{Timeout: 8 * time.Second}
	jwt := makeTestHS256JWT(secret, fmt.Sprintf(`{"user_id":42,"role":"user","exp":%d}`, time.Now().Add(time.Hour).Unix()))
	const oldID = "3ccab66a-253f-4610-a6d1-d8187ea01487"
	req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "joss_session", Value: oldID})
	req.AddCookie(&http.Cookie{Name: "joss_token", Value: jwt})
	reply, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer reply.Body.Close()
	body, err := io.ReadAll(reply.Body)
	if err != nil {
		t.Fatal(err)
	}
	if reply.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "0:true" {
		t.Fatalf("stale session was not handled as an anonymous request: HTTP %d %s", reply.StatusCode, body)
	}
	var newSession, tokenCleared bool
	for _, cookie := range reply.Cookies() {
		if cookie.Name == "joss_session" && cookie.Value != "" && cookie.Value != oldID {
			newSession = true
		}
		if cookie.Name == "joss_token" && cookie.Value == "" && cookie.MaxAge < 0 {
			tokenCleared = true
		}
	}
	if !newSession || !tokenCleared {
		t.Fatalf("expected a fresh session cookie and a discarded authentication cookie")
	}
}

func TestNativeDatabasePersistsOnlyAuthenticatedBrowserSessions(t *testing.T) {
	t.Setenv("JOSS_ENV_KEY", envrand.Text())
	const source = `
public class SessionProbe {
    public func show(): string {
        return strval(GranDB::table("http_sessions")->count()) . ":" . strval(Session::get("user_id", 0)) . ":" . strval(Session::get("csrf_token", ""))
    }
    public func challenge(): string {
        Session::put("pending_login", "complete")
        return "pending"
    }
    public func finish(): string {
        guard (Session::get("pending_login", "") == "complete") : { return "missing" }
        Session::forget("pending_login")
        Session::put("user_id", 42)
        return "logged in"
    }
    public func logout(): string {
        Auth::logout()
        return "logged out"
    }
}
Session::useDatabase()
Server::start()
`
	work := t.TempDir()
	main := filepath.Join(work, "main.joss")
	for name, content := range map[string]string{
		"main.joss": source,
		"env.joss":  "DB=sqlite\nDB_DATABASE=sessions.sqlite\n",
		"routes.joss": `
Router::get("/", "SessionProbe@show")
Router::post("/challenge", "SessionProbe@challenge")
Router::post("/finish", "SessionProbe@finish")
Router::post("/logout", "SessionProbe@logout")
`,
	} {
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DB", "sqlite")
	t.Setenv("DB_DATABASE", filepath.Join(work, "sessions.sqlite"))
	binary, buildOutput, err := wbBuildWithCLI(t, work, main, "session_lifecycle", "native")
	if err != nil {
		t.Fatalf("AOT build: %v\n%s", err, buildOutput)
	}
	port := allocFreePort(t)
	cmd, _ := startBuiltServer(t, binary, port, []string{"JWT_SECRET=local-session-lifecycle-secret"})
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 8 * time.Second}
	base, err := url.Parse(fmt.Sprintf("http://127.0.0.1:%d/", port))
	if err != nil {
		t.Fatal(err)
	}
	request := func(path, token string) string {
		t.Helper()
		endpoint := base.ResolveReference(&url.URL{Path: path}).String()
		var resp *http.Response
		var requestErr error
		if token == "" {
			resp, requestErr = client.Get(endpoint)
		} else {
			resp, requestErr = client.PostForm(endpoint, url.Values{"_token": {token}})
		}
		if requestErr != nil {
			t.Fatal(requestErr)
		}
		defer resp.Body.Close()
		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: HTTP %d, %v, %s", path, resp.StatusCode, readErr, body)
		}
		return strings.TrimSpace(string(body))
	}
	sessionID := func() string {
		for _, c := range jar.Cookies(base) {
			if c.Name == "joss_session" {
				return c.Value
			}
		}
		t.Fatal("no browser session cookie")
		return ""
	}
	assertState := func(want string) string {
		t.Helper()
		result := strings.Split(request("/", ""), ":")
		if len(result) != 3 || strings.Join(result[:2], ":") != want || result[2] == "" {
			t.Fatalf("browser state does not match %q", want)
		}
		return result[2]
	}
	guestCsrf := assertState("0:0")
	guestID := sessionID()
	for i := 0; i < 4; i++ {
		if assertState("0:0") != guestCsrf || sessionID() != guestID {
			t.Fatal("ordinary navigation changed the guest's CSRF state")
		}
	}
	if request("/challenge", guestCsrf) != "pending" {
		t.Fatal("could not start pre-login flow")
	}
	assertState("0:0")
	if request("/finish", guestCsrf) != "logged in" {
		t.Fatal("pre-login state was lost")
	}
	authCsrf := assertState("1:42")
	if strings.HasPrefix(guestID, "s2_") || !strings.HasPrefix(sessionID(), "s2_") || authCsrf == guestCsrf {
		t.Fatal("login did not change the session identity and CSRF token")
	}
	if request("/logout", authCsrf) != "logged out" {
		t.Fatal("could not end session")
	}
	assertState("0:0")
}
