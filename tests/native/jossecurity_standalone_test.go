package native_test

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/pluginpkg"
)

// TestNativeGranDBQueriesRejectMissingStandaloneDatabaseRuntime ensures a
// standalone build reports the missing DB runtime instead of emitting a
// HostBridge stub that silently returns zero for GranDB queries.
func TestNativeGranDBQueriesRejectMissingStandaloneDatabaseRuntime(t *testing.T) {
	src := `
		// 1. Insert rows into 'users' table using GranDB::table()->insert() and insertGetId()
		int $id1 = GranDB::table("users")->insert({
			"username": "joss_admin",
			"role": "admin",
			"score": 95
		});
		int $id2 = GranDB::table("users")->insertGetId({
			"username": "ada_sec",
			"role": "admin",
			"score": 88
		});
		int $id3 = GranDB::table("users")->insert({
			"username": "temp_guest",
			"role": "guest",
			"score": 10
		});

		echo "IDs:" . $id1 . "-" . $id2 . "-" . $id3;

		// 2. Count total and filtered rows
		int $total = GranDB::table("users")->count();
		int $adminCount = GranDB::table("users")->where("role", "admin")->count();
		echo "Counts:" . $total . "/" . $adminCount;

		// 3. Query single row with where()->first()
		var $firstAdmin = GranDB::table("users")->where("username", "joss_admin")->first();
		echo "First:" . $firstAdmin["username"] . ":" . $firstAdmin["role"] . ":" . $firstAdmin["score"];

		// 4. Update a row and verify updated field
		GranDB::table("users")->where("username", "ada_sec")->update({
			"score": 999
		});
		var $ada = GranDB::table("users")->where("username", "ada_sec")->first();
		echo "UpdatedAda:" . $ada["score"];

		// 5. Retrieve multiple rows with where()->get() and iterate with foreach + postfix ++ + match
		var $admins = GranDB::table("users")->where("role", "admin")->get();
		int $sumScores = 0;
		int $iterCount = 0;
		foreach ($admins as $idx => $row) {
			$iterCount++;
			int $sc = $row["score"];
			$sumScores = $sumScores + $sc;
		}
		string $tier = match ($iterCount) {
			1 => "single",
			2 => "pair",
			default => "many"
		};
		echo "Admins:" . $iterCount . ":" . $tier . ":" . $sumScores;

		// 6. Delete guest row and verify count after deletion
		int $deleted = GranDB::table("users")->where("username", "temp_guest")->delete();
		int $remaining = GranDB::table("users")->count();
		echo "AfterDelete:" . $deleted . ":" . $remaining;
	`

	irProg := prepareGranDBStdlibTestProgram(t, src, "test_grandb_insert_query")
	_, err := backend.BuildProgram(irProg, backend.BuildOptions{Backend: backend.BackendStandalone, OutputPath: filepath.Join(t.TempDir(), "grandb_insert_query.exe")})
	if err == nil || !strings.Contains(err.Error(), "JOSS-NATIVE-001") || !strings.Contains(err.Error(), "__joss_db_query") {
		t.Fatalf("AOT must reject DB queries without a standalone database implementation, got %v", err)
	}
}

// TestNativeGranDBToSqlMultiDialect verifies dynamic SQL generation (toSql) across dialects (MySQL, Postgres, SQLite, SQL Server)
// including SELECT TOP N, OFFSET ... ROWS FETCH NEXT ... ROWS ONLY, LIMIT/OFFSET, and dynamic table prefix PREFIX.
func TestNativeGranDBToSqlMultiDialect(t *testing.T) {
	src := `
		// 1. Default dialect toSql() with select, where, orderBy, limit, offset
		var $q1 = GranDB::table("users")->select("id, name")->where("role", "admin")->orderBy("id", "ASC")->limit(10)->offset(5);
		string $sql1 = $q1->toSql();
		echo "SQL1:" . $sql1;

		// 2. Simple query without limit or offset
		var $q2 = GranDB::table("logs")->where("level", "error");
		string $sql2 = $q2->toSql();
		echo "SQL2:" . $sql2;
	`
	irProg := lowerTestProgram(t, src, "test_grandb_tosql", backend.HostTarget(), true)
	for _, target := range []backend.Target{
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		targetIR := lowerTestProgram(t, src, "test_grandb_tosql", target, true)
		if _, _, err := backend.SelectCodeEmitter(target, false).Compile(targetIR); err != nil {
			t.Errorf("GranDB::toSql AOT compilation for %s failed: %v", target.DashString(), err)
		}
	}
	tempDir := t.TempDir()
	outExe := filepath.Join(tempDir, "grandb_tosql.exe")

	_, err := backend.BuildProgram(irProg, backend.BuildOptions{
		Backend:    backend.BackendStandalone,
		OutputPath: outExe,
	})
	if err != nil {
		t.Fatalf("BuildProgram failed for GranDB toSql test: %v", err)
	}

	cmd := exec.Command(outExe)
	cmd.Dir = tempDir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("GranDB toSql executable failed: %v\nOutput:\n%s", err, string(out))
	}
	outStr := string(out)
	expectedSQL1 := "SQL1:SELECT id, name FROM users WHERE role = ? ORDER BY id ASC LIMIT 10 OFFSET 5"
	expectedSQL2 := "SQL2:SELECT * FROM logs WHERE level = ?"
	if !strings.Contains(outStr, expectedSQL1) {
		t.Errorf("Expected %q in output, got:\n%s", expectedSQL1, outStr)
	}
	if !strings.Contains(outStr, expectedSQL2) {
		t.Errorf("Expected %q in output, got:\n%s", expectedSQL2, outStr)
	}

	// Test dynamic SQL Server dialect & table prefix loading from .env.
	envFile := filepath.Join(tempDir, ".env")
	if err := os.WriteFile(envFile, []byte("DB=sqlserver\nPREFIX=sec_\n"), 0644); err != nil {
		t.Fatalf("Failed to write .env: %v", err)
	}
	cmdSS := exec.Command(outExe)
	cmdSS.Dir = tempDir
	outSS, err := cmdSS.CombinedOutput()
	if err != nil {
		t.Fatalf("GranDB toSql with sqlserver failed: %v\nOutput:\n%s", err, string(outSS))
	}
	outSSStr := string(outSS)
	expectedSS1 := "SQL1:SELECT id, name FROM sec_users WHERE role = ? ORDER BY id ASC OFFSET 5 ROWS FETCH NEXT 10 ROWS ONLY"
	expectedSS2 := "SQL2:SELECT * FROM sec_logs WHERE level = ?"
	if !strings.Contains(outSSStr, expectedSS1) {
		t.Errorf("Expected SQL Server %q in output, got:\n%s", expectedSS1, outSSStr)
	}
	if !strings.Contains(outSSStr, expectedSS2) {
		t.Errorf("Expected SQL Server %q in output, got:\n%s", expectedSS2, outSSStr)
	}

	for _, driver := range []string{"sqlite", "mysql", "postgres"} {
		contents := []byte("DB=" + driver + "\nPREFIX=sec_\n")
		if err := os.WriteFile(envFile, contents, 0644); err != nil {
			t.Fatalf("write %s dialect config: %v", driver, err)
		}
		cmdDialect := exec.Command(outExe)
		cmdDialect.Dir = tempDir
		outDialect, err := cmdDialect.CombinedOutput()
		if err != nil {
			t.Fatalf("GranDB toSql with %s failed: %v\nOutput:\n%s", driver, err, string(outDialect))
		}
		dialectOutput := string(outDialect)
		expectedSQL := "SQL1:SELECT id, name FROM sec_users WHERE role = ? ORDER BY id ASC LIMIT 10 OFFSET 5"
		if !strings.Contains(dialectOutput, expectedSQL) || !strings.Contains(dialectOutput, "SQL2:SELECT * FROM sec_logs WHERE level = ?") {
			t.Errorf("GranDB AOT SQL for %s did not use its configured dialect/prefix: %s", driver, dialectOutput)
		}
	}
}

// TestNativeJosSecurityFullProjectCompilationAndExecution compiles the entire
// ejemplos/Joss-Red-JosSecurity application into standalone Windows PE32+ and Linux ELF64
// native binaries, verifies zero Go runtime / zero AST interpreter embedding, and executes it.
func TestNativeJosSecurityFullProjectCompilationAndExecution(t *testing.T) {
	src := filepath.Join(wbRepoRoot(t), "ejemplos", "Joss-Red-JosSecurity")
	if _, err := os.Stat(filepath.Join(src, "main.joss")); os.IsNotExist(err) {
		t.Skip("JosSecurity example absent from checkout")
	} else if err != nil {
		t.Fatal(err)
	}
	josSecurityDir := t.TempDir()
	copyJosSecurityFixture(t, src, josSecurityDir)
	t.Setenv("HOST", "127.0.0.1")
	t.Setenv("DB", "sqlite")
	t.Setenv("DB_PATH", "database.sqlite")
	t.Setenv("APP_ENV", "testing")

	origWd, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd failed: %v", err)
	}
	if err := os.Chdir(josSecurityDir); err != nil {
		t.Fatalf("os.Chdir(%s) failed: %v", josSecurityDir, err)
	}
	defer func() { _ = os.Chdir(origWd) }()

	core.CompileStyles()
	defer core.CleanupAssetCache()
	tempDir := t.TempDir()
	var hostExe string
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"}, {OS: "linux", Arch: "amd64"}, {OS: "darwin", Arch: "amd64"},
		{OS: "windows", Arch: "arm64"}, {OS: "linux", Arch: "arm64"}, {OS: "darwin", Arch: "arm64"},
	} {
		// Load fresh units so platform stdlib bindings and semantic annotations
		// cannot leak across targets.
		t.Logf("building JosSecurity for %s", target.DashString())
		units, loadDiags := analyzer.LoadProject("main.joss", "app")
		if len(loadDiags) > 0 {
			t.Fatalf("LoadProject diagnostics on Joss-Red-JosSecurity: %v", loadDiags)
		}

		units = append(units, pluginpkg.ExtractPluginSourceUnits(".")...)
		report := core.AnalyzeSourceUnitsForTarget(units, target.OS, target.Arch)
		if report.Prepared == nil {
			t.Fatalf("AnalyzeSourceUnits returned nil PreparedProgram")
		}
		if report.Prepared.HasErrors() {
			t.Fatalf("Joss-Red-JosSecurity semantic errors: %v", report.Prepared.Diagnostics)
		}

		graph := analyzer.BuildReachabilityGraph(report.Prepared, analyzer.ReachabilityOptions{
			Entrypoint: "main.joss", RouteFiles: []string{"routes.joss", "api.joss"},
		})
		irProg, err := ir.LowerAndVerify(report.Prepared, "JosSecurity", graph)
		if err != nil {
			t.Fatalf("Lowering Joss-Red-JosSecurity failed: %v", err)
		}
		if irProg.Functions["__joss_host_SEO_render"] == nil {
			t.Fatal("compiled HTTP templates must retain the Pure Joss SEO render owner")
		}
		for functionName, function := range irProg.Functions {
			for _, block := range function.Blocks {
				for _, instruction := range block.Instructions {
					if call, ok := instruction.(*ir.CallInst); ok && (call.Callee == "SEO_render" || call.Callee == "SEO::render") {
						t.Fatalf("template function %s kept unresolved SEO call %q instead of lowering to Pure Joss", functionName, call.Callee)
					}
				}
			}
		}

		verifier := ir.NewVerifier()
		if err := verifier.Verify(irProg); err != nil {
			t.Fatalf("IR Verification of Joss-Red-JosSecurity failed: %v", err)
		}

		// Verify that controllers, models, and main were lowered into IR functions
		if len(irProg.Functions) < 50 {
			t.Fatalf("expected at least 50 lowered IR functions in Joss-Red-JosSecurity, got %d", len(irProg.Functions))
		}

		name := "JosSecurity-" + target.DashString()
		if target.OS == "windows" {
			name += ".exe"
		}
		buildRes, err := backend.BuildProgram(irProg, backend.BuildOptions{
			Backend: backend.BackendStandalone, Target: target, OutputPath: filepath.Join(tempDir, name),
		})
		if err != nil {
			t.Fatalf("build %s: %v", target, err)
		}
		image, err := os.ReadFile(buildRes.OutputPath)
		if err != nil || len(image) < 4096 {
			t.Fatalf("invalid %s image (%d bytes): %v", target, len(image), err)
		}
		magic := map[string][]byte{"windows": {'M', 'Z'}, "linux": {0x7f, 'E', 'L', 'F'}, "darwin": {0xcf, 0xfa, 0xed, 0xfe}}
		if !bytes.HasPrefix(image, magic[target.OS]) {
			t.Fatalf("invalid %s image header: %x", target, image[:4])
		}
		for _, forbidden := range []string{"JOSS_RUNNER_DATA", "go.buildid", "runtime.main", "github.com/jossecurity/joss/pkg/core"} {
			if bytes.Contains(image, []byte(forbidden)) {
				t.Fatalf("%s contains forbidden non-standalone marker %q", target, forbidden)
			}
		}
		if target.OS == runtime.GOOS && target.Arch == runtime.GOARCH {
			hostExe = buildRes.OutputPath
		}
	}
	if hostExe == "" {
		t.Skipf("no native execution on %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	port := allocFreePort(t)
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	checkCmd := exec.Command(hostExe)
	checkCmd.Dir = josSecurityDir
	checkCmd.Env = append(os.Environ(), "JOSS_NATIVE_CHECK_ONLY=1", fmt.Sprintf("PORT=%d", port))
	out, err := checkCmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), fmt.Sprintf(":%d", port)) {
		t.Fatalf("JosSecurity check-only startup: %v %s", err, out)
	}
	srvCmd := exec.Command(hostExe)
	srvCmd.Dir = josSecurityDir
	srvCmd, logs := startServerCommand(t, srvCmd, port, []string{"RATE_LIMIT_REQUESTS=0"})
	defer func() {
		_ = srvCmd.Process.Kill()
		_ = srvCmd.Wait()
		if t.Failed() {
			t.Log(logs.String())
		}
	}()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	resp, err := client.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("failed reading HTTP response body: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200 OK from native JosSecurity server, got %d", resp.StatusCode)
	}
	homeHTML := string(bodyBytes)
	for _, expectedFragment := range []string{
		"Astriom | Productos, software e infraestructura",
		"Imagina. Construye. <em>Permanece.</em>",
		"Joss Language",
		"/assets/css/landing.css",
	} {
		if !strings.Contains(homeHTML, expectedFragment) {
			t.Fatalf("expected %q in GET / response body, got (len=%d):\n%.600s", expectedFragment, len(homeHTML), homeHTML)
		}
	}

	// Verify /creador route dynamically dispatches CreatorController::index and renders creator.joss.html
	creatorResp, err := client.Get(base + "/creador")
	if err != nil {
		t.Fatalf("live HTTP GET to /creador failed: %v", err)
	}
	creatorBytes, _ := io.ReadAll(creatorResp.Body)
	creatorResp.Body.Close()
	if !strings.Contains(string(creatorBytes), "José Luis Melchor Estrada") {
		t.Fatalf("expected creator view content on GET /creador, got (len=%d):\n%.500s", len(creatorBytes), string(creatorBytes))
	}

	// Verify /docs route dynamically dispatches DocsController::index and reads Markdown from disk
	docsResp, err := client.Get(base + "/docs")
	if err != nil {
		t.Fatalf("live HTTP GET to /docs failed: %v", err)
	}
	docsBytes, _ := io.ReadAll(docsResp.Body)
	docsResp.Body.Close()
	docsHTML := string(docsBytes)
	if !strings.Contains(docsHTML, "Documentación Joss | Guía completa") || !strings.Contains(docsHTML, "Documentación de Joss") {
		t.Fatalf("expected Markdown documentation content on GET /docs, got (len=%d):\n%.500s", len(docsHTML), docsHTML)
	}

	// Verify /login route dynamically dispatches AuthController::showLogin and renders auth/login.joss.html
	loginResp, err := client.Get(base + "/login")
	if err != nil {
		t.Fatalf("live HTTP GET to /login failed: %v", err)
	}
	loginBytes, _ := io.ReadAll(loginResp.Body)
	loginResp.Body.Close()
	if !strings.Contains(string(loginBytes), "Iniciar Sesión") {
		t.Fatalf("expected login view content on GET /login, got (len=%d):\n%.500s", len(loginBytes), string(loginBytes))
	}

	var csrf string
	for _, route := range []struct {
		path    string
		content string
	}{
		{path: "/register", content: "Crear una cuenta"},
		{path: "/password/forgot", content: "Recuperar Contraseña"},
		{path: "/password/reset?token=smoke-test", content: "Restablecer Contraseña"},
	} {
		authResp, err := client.Get(base + route.path)
		if err != nil {
			t.Fatalf("live HTTP GET to %s failed: %v", route.path, err)
		}
		authBytes, _ := io.ReadAll(authResp.Body)
		authResp.Body.Close()
		if strings.HasPrefix(route.path, "/password/reset?") {
			_, rest, found := strings.Cut(string(authBytes), `name="_token" value="`)
			token, _, closed := strings.Cut(rest, `"`)
			if !found || !closed || token == "" {
				t.Fatal("reset form did not issue a CSRF token")
			}
			csrf = token
		}
		if authResp.StatusCode != http.StatusOK || !strings.Contains(string(authBytes), route.content) {
			t.Fatalf("expected auth page %s to contain %q, status=%d body (len=%d):\n%.500s", route.path, route.content, authResp.StatusCode, len(authBytes), string(authBytes))
		}
	}

	resetReq, err := http.NewRequest(http.MethodPost, base+"/password/reset", strings.NewReader("_token="+url.QueryEscape(csrf)+"&token=smoke-test&password=strong-password-123&password_confirmation=different-password"))
	if err != nil {
		t.Fatalf("failed to create password-reset request: %v", err)
	}
	resetReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resetResp, err := client.Do(resetReq)
	if err != nil {
		t.Fatalf("live HTTP POST to /password/reset failed: %v", err)
	}
	resetBytes, _ := io.ReadAll(resetResp.Body)
	resetResp.Body.Close()
	if resetResp.StatusCode != http.StatusOK || !strings.Contains(string(resetBytes), "Las contraseñas no coinciden") {
		t.Fatalf("password-reset validation did not receive the submitted form: status=%d body (len=%d):\n%.500s", resetResp.StatusCode, len(resetBytes), string(resetBytes))
	}

	// Verify compiled CSS is served under /assets/css/ (not /public/css/)
	cssResp, err := client.Get(base + "/assets/css/landing.css")
	if err != nil {
		t.Fatalf("live HTTP GET to /assets/css/landing.css failed: %v", err)
	}
	cssBytes, _ := io.ReadAll(cssResp.Body)
	cssResp.Body.Close()
	if cssResp.StatusCode != http.StatusOK || len(cssBytes) < 100 {
		t.Fatalf("expected valid CSS response on GET /assets/css/landing.css, status=%d len=%d", cssResp.StatusCode, len(cssBytes))
	}

	// Verify public/ files are served directly at web root "/" without /public/ prefix
	favResp, err := client.Get(base + "/favicon.svg")
	if err != nil {
		t.Fatalf("live HTTP GET to /favicon.svg failed: %v", err)
	}
	favBytes, _ := io.ReadAll(favResp.Body)
	favResp.Body.Close()
	if favResp.StatusCode != http.StatusOK || len(favBytes) == 0 {
		t.Fatalf("expected 200 OK on GET /favicon.svg, status=%d len=%d", favResp.StatusCode, len(favBytes))
	}

	// Verify legacy /public/ prefix is no longer resolved
	legacyResp, err := client.Get(base + "/public/favicon.svg")
	if err != nil {
		t.Fatalf("live HTTP GET to /public/favicon.svg failed: %v", err)
	}
	legacyResp.Body.Close()
	if legacyResp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 Not Found on legacy GET /public/favicon.svg, got %d", legacyResp.StatusCode)
	}
}
