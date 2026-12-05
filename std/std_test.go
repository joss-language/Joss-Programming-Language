package std_test

import (
	"strings"
	"testing"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/mobile"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/std"
)

func TestStdlib_LoadsCanonicalUnits(t *testing.T) {
	units := std.GetStdlibUnits()
	if len(units) == 0 {
		t.Fatalf("Se esperaba al menos una unidad en la biblioteca estándar, obtenido 0")
	}

	foundGranDB := false
	foundMemMap := false
	foundMemArr := false
	foundMemBox := false
	foundMemNominal := false
	foundCompilerIR := false
	for _, u := range units {
		if u.Path == "<std/database/grandb.joss>" {
			foundGranDB = true
			if u.Program == nil || len(u.Program.Statements) == 0 {
				t.Fatalf("El programa parseado de <std/database/grandb.joss> está vacío")
			}
		}
		if u.Path == "<std/mem/map.joss>" {
			foundMemMap = true
			if u.Program == nil || len(u.Program.Statements) == 0 {
				t.Fatalf("El programa parseado de <std/mem/map.joss> está vacío")
			}
		}
		if u.Path == "<std/mem/array.joss>" {
			foundMemArr = true
			if u.Program == nil || len(u.Program.Statements) == 0 {
				t.Fatalf("El programa parseado de <std/mem/array.joss> está vacío")
			}
		}
		if u.Path == "<std/mem/box.joss>" {
			foundMemBox = true
			if u.Program == nil || len(u.Program.Statements) == 0 {
				t.Fatalf("El programa parseado de <std/mem/box.joss> está vacío")
			}
		}
		if u.Path == "<std/mem/nominal.joss>" {
			foundMemNominal = true
			if u.Program == nil || len(u.Program.Statements) == 0 {
				t.Fatalf("El programa parseado de <std/mem/nominal.joss> está vacío")
			}
		}
		if u.Path == "<std/compiler/ir.joss>" {
			foundCompilerIR = true
			if u.Program == nil || len(u.Program.Statements) == 0 {
				t.Fatalf("El programa parseado de <std/compiler/ir.joss> está vacío")
			}
		}
	}

	if !foundGranDB {
		t.Fatalf("No se encontró la unidad <std/database/grandb.joss> en la biblioteca estándar")
	}
	if !foundMemMap {
		t.Fatalf("No se encontró la unidad <std/mem/map.joss> en la biblioteca estándar")
	}
	if !foundMemArr {
		t.Fatalf("No se encontró la unidad <std/mem/array.joss> en la biblioteca estándar")
	}
	if !foundMemBox {
		t.Fatalf("No se encontró la unidad <std/mem/box.joss> en la biblioteca estándar")
	}
	if !foundMemNominal {
		t.Fatalf("No se encontró la unidad <std/mem/nominal.joss> en la biblioteca estándar")
	}
	if !foundCompilerIR {
		t.Fatalf("No se encontró la unidad <std/compiler/ir.joss> en la biblioteca estándar")
	}
}

func TestMiniClass(t *testing.T) {
	code := `
public class Box {
    public string $name = "default";
    public func setName(string $n): Box {
        $this->name = $n;
        return $this;
    }
}
public func main(): int {
    var $b = new Box();
    $b->setName("test");
    return 0;
}
`
	l := parser.NewLexer(code)
	p := parser.NewParser(l)
	prog := p.ParseProgram()
	report := core.AnalyzeSourceUnits([]semanticanalyzer.SourceUnit{{Path: "test.joss", Program: prog}})
	if report.HasErrors() {
		report.PrintReport()
		t.Fatalf("MiniClass falló con %d errores", report.Count(diagnostics.SeverityError))
	}
}

func TestStdlib_GranDB_SemanticAnalysis(t *testing.T) {
	units := std.GetStdlibUnits()
	testCode := `
public func main(): int {
    var $q = GranDB::table("users")->where("active", 1)->orderBy("id", "desc")->limit(10)
    var $sql = $q->toSql()
    print($sql)
    return 0
}
`
	l := parser.NewLexer(testCode)
	p := parser.NewParser(l)
	mainProg := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("Error de parser en mainProg: %v", p.Errors())
	}

	allUnits := append(units, semanticanalyzer.SourceUnit{
		Path:    "main.joss",
		Program: mainProg,
	})

	report := core.AnalyzeSourceUnits(allUnits)
	if report.HasErrors() {
		report.PrintReport()
		t.Fatalf("AnalyzeSourceUnits falló con errores en stdlib: %d errores", report.Count(diagnostics.SeverityError))
	}
}

func TestStdlib_PureJossWebStack_SemanticAnalysis(t *testing.T) {
	units := std.GetStdlibUnits()
	testCode := `
public func main(): int {
    // 1. MIME types
    string $cssMime = Mime::type("css");
    bool $cached = Mime::isCacheable("js");

    // 2. Session
    var $sess = Session::start("JOSS_SESSION=abc");
    $sess->put("user_id", 42);
    mixed $uid = $sess->get("user_id");
    bool $hasUser = $sess->has("user_id");

    // 3. CSRF
    string $csrfTok = Csrf::token($sess);
    string $field = Csrf::field($csrfTok);
    bool $valid = Csrf::verify($csrfTok, $csrfTok);

    // 4. Rate Limiter
    bool $allowed = RateLimiter::check("127.0.0.1", 60, 60);
    RateLimiter::hit("127.0.0.1", 60);
    int $rem = RateLimiter::remaining("127.0.0.1", 60);

    // 5. Error Pages
    string $err404 = ErrorPages::render404("/not-found");
    string $err500 = ErrorPages::render500("Database offline");

    // 6. Hot-Reload
    string $injected = HotReload::inject("<!DOCTYPE html><html><body><h1>App</h1></body></html>");

    // 7. WebSockets
    string $accept = WebSocketProtocol::computeAcceptKey("dGhlIHNhbXBsZSBub25jZQ==");
    string $handshake = WebSocketProtocol::handshakeResponse("dGhlIHNhbXBsZSBub25jZQ==");
    string $frame = WebSocketProtocol::encodeTextFrame("hello");
    WebSocketHub::subscribe("chat", "conn_1");
    int $count = WebSocketHub::subscriberCount("chat");

    // 8. HttpServer & HotReload liveJs
    string $liveJs = HotReload::liveJs();
    string $mockReq = "GET /__joss_health HTTP/1.1\r\nHost: localhost\r\n\r\n";
    string $mockResp = HttpServer::handle($mockReq);

    return 0;
}
`
	l := parser.NewLexer(testCode)
	p := parser.NewParser(l)
	mainProg := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("Error de parser en mainProg: %v", p.Errors())
	}

	allUnits := append(units, semanticanalyzer.SourceUnit{
		Path:    "main.joss",
		Program: mainProg,
	})

	report := core.AnalyzeSourceUnits(allUnits)
	if report.HasErrors() {
		report.PrintReport()
		t.Fatalf("Pure Joss Web Stack Semantic Analysis falló con %d errores", report.Count(diagnostics.SeverityError))
	}
}

func TestPureJossHTTPParserParsesFormQueryAndCookies(t *testing.T) {
	source := `
string $raw = "POST /login?next=%2Fdashboard HTTP/1.1\r\nHost: example.test\r\nCookie: joss_session=sid-1; theme=dark\r\nContent-Type: application/x-www-form-urlencoded\r\n\r\nemail=ada%40example.test&password=a+b";
var $request = HttpRequestParser::parse($raw);
print(json_encode({
    "method": $request["_method"],
    "path": $request["_path"],
    "next": $request["next"],
    "email": $request["email"],
    "password": $request["password"],
    "session": $request["_cookies"]["joss_session"],
    "host": $request["_host"]
}));
`
	result := mobile.RunDirect(source, 5000)
	if !result.Success {
		t.Fatalf("Joss HTTP parser failed: %s; diagnostics: %#v", result.Error, result.Diagnostics)
	}
	want := `{"email":"ada@example.test","host":"example.test","method":"POST","next":"/dashboard","password":"a b","path":"/login","session":"sid-1"}`
	if strings.TrimSpace(result.Stdout) != want {
		t.Fatalf("parsed request = %s, want %s", result.Stdout, want)
	}
}

func TestPureJossHTTPParserRejectsMalformedRequest(t *testing.T) {
	source := `
var $request = HttpRequestParser::parse("POST /login HTTP/1.1");
print($request["_error"]);
`
	result := mobile.RunDirect(source, 5000)
	if !result.Success {
		t.Fatalf("malformed request handling failed: %s; diagnostics: %#v", result.Error, result.Diagnostics)
	}
	if strings.TrimSpace(result.Stdout) != "malformed_request" {
		t.Fatalf("malformed request error = %q, want malformed_request", result.Stdout)
	}
}

func TestPureJossHTTPParserPreservesJSONBody(t *testing.T) {
	source := `
string $raw = "POST /api/login HTTP/1.1\r\nContent-Type: application/json\r\n\r\n{\"email\":\"ada@example.test\",\"remember\":true}";
var $request = HttpRequestParser::parse($raw);
print($request["_body"]);
`
	result := mobile.RunDirect(source, 5000)
	if !result.Success {
		t.Fatalf("JSON/malformed HTTP handling failed: %s; diagnostics: %#v", result.Error, result.Diagnostics)
	}
	if !strings.Contains(result.Stdout, `{"email":"ada@example.test","remember":true}`) {
		t.Fatalf("JSON body was not preserved in the parsed request: %q", result.Stdout)
	}
}

func TestPureJossSessionUsesCanonicalCookieAndAcceptsLegacyCase(t *testing.T) {
	source := `
var $canonical = Session::parseCookies("joss_session=canonical-id")
var $legacy = Session::parseCookies("JOSS_SESSION=legacy-id")
print(json_encode({
    "canonical": $canonical["joss_session"],
    "legacy": $legacy["JOSS_SESSION"],
    "cookie_header": Session::start("joss_session=expired-id")->getCookieHeader()
}))
`
	result := mobile.RunDirect(source, 5000)
	if !result.Success {
		t.Fatalf("session cookie parsing failed: %s; diagnostics: %#v", result.Error, result.Diagnostics)
	}
	if !strings.Contains(result.Stdout, `"canonical":"canonical-id"`) || !strings.Contains(result.Stdout, `"legacy":"legacy-id"`) {
		t.Fatalf("parsed session cookies = %s", result.Stdout)
	}
	if !strings.Contains(result.Stdout, `"cookie_header":"Set-Cookie: joss_session=`) {
		t.Fatalf("session did not emit the canonical cookie name: %s", result.Stdout)
	}
}

func TestPureJossAuthCheckAndGuestShareSessionIdentity(t *testing.T) {
	source := `
print(Auth::check());
print(Auth::guest());
`
	result := mobile.RunDirect(source, 5000)
	if !result.Success {
		t.Fatalf("Auth check/guest failed: %s; diagnostics: %#v", result.Error, result.Diagnostics)
	}
	if got, want := strings.TrimSpace(result.Stdout), "false\ntrue"; got != want {
		t.Fatalf("Auth check/guest = %q, want %q", got, want)
	}
}

func TestPureJossJSONDecoderParsesNestedValuesAndEscapes(t *testing.T) {
	source := `
var $decoded = json_decode("{\"name\":\"Jos\\u0073\\u0021\",\"items\":[1,true,null,{\"emoji\":\"\\uD83D\\uDE80\"}],\"ratio\":1.25e2}");
print(json_encode($decoded));
print(json_encode(JSON::parse("{\"shared\":true}")));
print(JSONDecoder::decode("[1,]") == null);
print(JSONDecoder::decode("\"raw\ncontrol\"") == null);
print(json_encode(json_decode(123)));
`
	result := mobile.RunDirect(source, 5000)
	if !result.Success {
		t.Fatalf("Pure Joss JSON decoder failed: %s; diagnostics: %#v", result.Error, result.Diagnostics)
	}
	if !strings.Contains(result.Stdout, `"name":"Joss!"`) || !strings.Contains(result.Stdout, `"emoji":"🚀"`) || !strings.Contains(result.Stdout, `"ratio":125`) {
		t.Fatalf("decoded JSON did not preserve nested values/escapes: %s", result.Stdout)
	}
	if !strings.Contains(result.Stdout, `{"shared":true}`) {
		t.Fatalf("JSON::parse did not use the shared Joss decoder: %s", result.Stdout)
	}
	if !strings.Contains(result.Stdout, "true") {
		t.Fatalf("malformed JSON should decode to null: %s", result.Stdout)
	}
	if !strings.Contains(result.Stdout, "null") {
		t.Fatalf("json_decode(non-string) should return null: %s", result.Stdout)
	}
}
