package native_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	core "github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

func runGoInterpreter(t *testing.T, source string) string {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(source))
	astProg := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("go parse errors: %v", p.Errors())
	}
	units := append([]analyzer.SourceUnit{{Path: "main.joss", Program: astProg}}, std.GetStdlibUnits()...)
	prep := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prep.HasErrors() {
		t.Fatalf("go analyze errors: %v", prep.Diagnostics)
	}
	rt := core.NewRuntime()
	defer rt.Free()
	var buf bytes.Buffer
	rt.Out = &buf
	rt.ExecutePrepared(prep)
	return strings.TrimSpace(buf.String())
}

func runNativeLLVM(t *testing.T, name, source string, env []string) string {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(source))
	astProg := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("native parse errors: %v", p.Errors())
	}
	units := append([]analyzer.SourceUnit{{Path: name + ".joss", Program: astProg}}, std.GetStdlibUnits()...)
	prep := analyzer.PrepareProgram(units, core.BuildAnalysisEnvironment())
	if prep.HasErrors() {
		t.Fatalf("native analyze errors: %v", prep.Diagnostics)
	}
	irProg, err := ir.NewLowerer(prep, nil).LowerProgram(name)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}
	if err := ir.NewVerifier().Verify(irProg); err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	outExe := filepath.Join(t.TempDir(), name)
	if runtime.GOOS == "windows" {
		outExe += ".exe"
	}
	if _, err := backend.BuildProgram(irProg, backend.BuildOptions{
		Target:     backend.Target{OS: runtime.GOOS, Arch: runtime.GOARCH},
		Backend:    backend.BackendAuto,
		OutputPath: outExe,
	}); err != nil {
		t.Fatalf("BuildProgram failed: %v", err)
	}
	cmd := exec.Command(outExe)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("native exec failed: %v\n%s", err, string(out))
	}
	return strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n"))
}

func TestParity_JSONVerifyUsesPureJossParser(t *testing.T) {
	source := `
print(json_verify("{\"ok\":true,\"items\":[1,2,null]}"));
print(json_verify("null"));
print(json_verify("{\"broken\":}"));
print(json_verify("[1,2] trailing"));
print(json_verify(""));
`
	want := "true\ntrue\nfalse\nfalse\nfalse"
	if got := runGoInterpreter(t, source); got != want {
		t.Fatalf("interpreter json_verify = %q, want %q", got, want)
	}
	if got := runNativeLLVM(t, "json_verify_pure_joss", source, nil); got != want {
		t.Fatalf("native json_verify = %q, want %q", got, want)
	}
}

func TestParity_JSONEncodeUsesPureJossPolicy(t *testing.T) {
	source := `
mixed $payload = {"text": "quote\" slash\\ line\n", "items": [null, true, false, 7, 1.5], "nested": {"ok": "sí"}};
print(__joss_value_kind($payload["items"][2]));
print(json_encode($payload));
print(JSON::stringify(["a", 2]));
`
	want := "3\n{\"items\":[null,true,false,7,1.5],\"nested\":{\"ok\":\"sí\"},\"text\":\"quote\\\" slash\\\\ line\\n\"}\n[\"a\",2]"
	if got := runGoInterpreter(t, source); got != want {
		t.Fatalf("interpreter JSON encode = %q, want %q", got, want)
	}
	if got := runNativeLLVM(t, "json_encode_pure_joss", source, nil); got != want {
		t.Fatalf("native JSON encode = %q, want %q", got, want)
	}
}

func TestParity_StrictEqualityHasNoCoercion(t *testing.T) {
	source := `
mixed $nullValue = null;
mixed $falseValue = false;
mixed $zeroValue = 0;
mixed $emptyValue = "";
mixed $stringValue = "joss";
print($nullValue === null);
print($nullValue !== $falseValue);
print($falseValue !== $zeroValue);
print($zeroValue !== "0");
print($emptyValue !== false);
print($stringValue === "joss");
print(1 !== 1.0);
print([1, "x", false] === [1, "x", false]);
print({"a": 1, "b": false} === {"b": false, "a": 1});
print([1, 2] !== [1, 3]);
print(__joss_value_kind($falseValue));
mixed $boxedValues = [null, true, false];
print(__joss_value_kind($boxedValues[2]));
print($boxedValues[2] === null);
print($boxedValues[2] === false);
`
	want := "true\ntrue\ntrue\ntrue\ntrue\ntrue\ntrue\ntrue\ntrue\ntrue\n3\n3\nfalse\ntrue"
	if got := runGoInterpreter(t, source); got != want {
		t.Fatalf("interpreter strict equality = %q, want %q", got, want)
	}
	if got := runNativeLLVM(t, "strict_equality_no_coercion", source, nil); got != want {
		t.Fatalf("native strict equality = %q, want %q", got, want)
	}
}

func TestParity_GoVsNative_JWTAndRFC6238TOTP(t *testing.T) {
	source := `
string $jwt = jwt_sign("{\"sub\":42,\"role\":\"admin\"}", "super-secret-key-2026");
print($jwt);
print(jwt_verify($jwt, "super-secret-key-2026"));
print(jwt_verify($jwt, "wrong-key"));
print(jwt_verify($jwt . "x", "super-secret-key-2026"));

string $code = totp_generate("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", 59);
print($code);
print(totp_verify("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", "287082", 59));
print(totp_verify("GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", "000000", 59));

string $h = Auth::hash("JossSecret#99");
print(Auth::verifyHash($h, "JossSecret#99"));
print(Auth::verifyHash($h, "WrongPassword"));

string $tok = Auth::issueToken(7, "dev@joss.dev", "dev", "admin");
print(Auth::verify($tok));
print(Auth::verify($tok . "tampered"));
`
	goOut := runGoInterpreter(t, source)
	nativeOut := runNativeLLVM(t, "auth_totp_parity", source, []string{"JWT_SECRET=parity-test-secret"})

	if goOut != nativeOut {
		// Auth::issueToken embeds time() which may cross a 1-second boundary between runs;
		// check deterministic lines (JWT, TOTP RFC 6238, PBKDF2 verify, Auth::verify).
		goLines := strings.Split(goOut, "\n")
		natLines := strings.Split(nativeOut, "\n")
		if len(goLines) != len(natLines) {
			t.Fatalf("line count mismatch:\nGo:\n%s\nNative:\n%s", goOut, nativeOut)
		}
		for i := range goLines {
			if goLines[i] != natLines[i] {
				t.Fatalf("line %d mismatch:\nGo:     %q\nNative: %q", i, goLines[i], natLines[i])
			}
		}
	}
	if !strings.Contains(nativeOut, "287082") {
		t.Fatalf("expected RFC 6238 test vector 287082, got:\n%s", nativeOut)
	}
	t.Logf("Go & Native 100%% byte-for-byte identical on HS256 JWT, RFC 6238 TOTP (287082), PBKDF2-HMAC-SHA256 Auth:\n%s", nativeOut)
}

func TestNative_GranDB_ExtendedQueryBuilderAndRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("real SQLite3 C driver and POSIX setjmp test runs on Linux/macOS")
	}
	tmpDir := t.TempDir()
	dbFile := filepath.Join(tmpDir, "grandb_ext.sqlite")

	source := `
__joss_db_execute("CREATE TABLE products (id INTEGER PRIMARY KEY AUTOINCREMENT, category TEXT, name TEXT, price INTEGER)", []);
GranDB::table("products")->insert({"category": "books", "name": "Compiler", "price": 50});
GranDB::table("products")->insert({"category": "books", "name": "Systems", "price": 70});
GranDB::table("products")->insert({"category": "tools", "name": "Linker", "price": 30});

print(GranDB::table("products")->where("name", "Compiler")->value("price"));
print(count(GranDB::table("products")->whereNot("category", "tools")->get()));
print(GranDB::table("products")->where("name", "Linker")->sole()["name"]);
print(count(GranDB::table("products")->findMany([1, 3])));

GranDB::table("products")->updateOrInsert({"name": "Linker"}, {"price": 35});
print(GranDB::table("products")->where("name", "Linker")->value("price"));
GranDB::table("products")->updateOrInsert({"name": "Assembler"}, {"category": "tools", "price": 45});
print(GranDB::table("products")->where("name", "Assembler")->value("price"));

var $pg = GranDB::table("products")->orderBy("id", "asc")->simplePaginate(2, 1);
print(count($pg["data"]));
($pg["has_more"]) ? { print("has_more_yes"); } : { print("has_more_no"); }

var $groups = GranDB::table("products")->select("category")->groupBy("category")->having("category", "!=", "none")->get();
print(count($groups));

try {
	GranDB::transaction(func(mixed $db): mixed {
		GranDB::table("products")->insert({"category": "temp", "name": "ShouldRollback", "price": 1});
		throw "abort_tx";
	});
} catch ($e) {
	print("rolled_back");
}
print(GranDB::table("products")->where("name", "ShouldRollback")->exists());

GranDB::table("products")->deleteAll();
print(GranDB::table("products")->count());
`
	t.Setenv("DB_CONNECTION", "sqlite")
	t.Setenv("DB_DATABASE", dbFile)
	nativeOut := runNativeLLVM(t, "grandb_extended", source, []string{"DB_CONNECTION=sqlite", "DB_DATABASE=" + dbFile})
	expected := strings.Join([]string{
		"50",
		"2",
		"Linker",
		"2",
		"35",
		"45",
		"2",
		"has_more_yes",
		"2",
		"rolled_back",
		"false",
		"0",
	}, "\n")
	if nativeOut != expected {
		t.Fatalf("GranDB extended mismatch:\ngot:\n%s\nwant:\n%s", nativeOut, expected)
	}
	t.Logf("GranDB native extended Query Builder + ROLLBACK verified:\n%s", nativeOut)
}

func TestNative_EjemploTestNativoSuite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("real SQLite3 C driver and POSIX setjmp suite runs on Linux/macOS")
	}
	suitePath := filepath.Join("..", "..", "ejemplos", "test-nativo-suite", "main.joss")
	data, err := os.ReadFile(suitePath)
	if err != nil {
		t.Fatalf("read %s: %v", suitePath, err)
	}
	dbFile := filepath.Join(t.TempDir(), "suite.sqlite")
	t.Setenv("DB_CONNECTION", "sqlite")
	t.Setenv("DB_DATABASE", dbFile)

	out := runNativeLLVM(t, "test_nativo_suite", string(data), []string{"DB_CONNECTION=sqlite", "DB_DATABASE=" + dbFile})
	for _, want := range []string{"9227465", "500500", "2001000", "287082", "10", "rollback_ok", "=== SUITE COMPLETADA ==="} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in output, got:\n%s", want, out)
		}
	}
	t.Logf("ejemplos/test-nativo-suite/main.joss native execution PASSED:\n%s", out)
}

func TestNative_CrossFunctionTryCatchThrow(t *testing.T) {
	source := `
public func risky_divide(int $a, int $b): int {
	($b == 0) ? {
		throw "div_by_zero";
	}
	return intval($a / $b);
}

try {
	print(risky_divide(10, 2));
	print(risky_divide(10, 0));
	print("unreachable");
} catch ($e) {
	print("caught_exception");
}
print("after_try_catch");
`
	goOut := runGoInterpreter(t, source)
	nativeOut := runNativeLLVM(t, "cross_fn_try_catch", source, nil)
	if goOut != nativeOut {
		t.Fatalf("try/catch parity mismatch:\nGo:\n%s\nNative:\n%s", goOut, nativeOut)
	}
	expected := "5\ncaught_exception\nafter_try_catch"
	if nativeOut != expected {
		t.Fatalf("unexpected try/catch output:\ngot:\n%s\nwant:\n%s", nativeOut, expected)
	}
}

func TestNative_FullHostServices_CacheMarkdownResponseWS(t *testing.T) {
	source := `
Cache::put("k1", "v1", 60);
print(Cache::has("k1"));
print(strval(Cache::get("k1", "miss")));
Cache::forget("k1");
print(Cache::has("k1"));
string $short = substr("v1extra", 0, 2);
print(is_map($short));
Cache::put("short", $short, 60);
print(strval(Cache::get("short", "miss")));
Cache::forget("short");
Cache::put("nested", {"name": "joss", "values": [1, 2]}, 60);
mixed $nested = Cache::get("nested", {});
print(strval($nested["name"]));
print(strval($nested["values"][1]));
Cache::forget("nested");
Cache::put("expires", "gone", 1);
sleep(2);
print(Cache::has("expires"));

print(Math::abs(-42.5) > 42.0);
print(JSON::encode({"ok": true}));
print(count(MFA::generateRecoveryCodes(4)));
print(Markdown::toHtml("# Hola"));
print(Markdown::toHtml("| A | B |\n|---|---|\n| 1 | 2 |"));
print(WebSocket::publish("news", "ping"));
print(WebSocket::subscriberCount("news"));
`
	out := runNativeLLVM(t, "full_host_services_native", source, nil)
	if want := "true\nv1\nfalse\nfalse\nv1\njoss\n2\n"; !strings.HasPrefix(out, want) {
		t.Fatalf("cache output mismatch: got %q, want prefix %q", out, want)
	}
	for _, want := range []string{`"ok":`, "4", `<h1 id="hola">Hola</h1>`, "<table>", "<th>A</th>", "<td>1</td>", "1"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in native output, got:\n%s", want, out)
		}
	}
}
