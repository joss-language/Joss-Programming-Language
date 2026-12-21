package native_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jossecurity/joss/internal/sourceauth"
	"github.com/jossecurity/joss/pkg/analyzer"
	backend "github.com/jossecurity/joss/pkg/backend/native"
	"github.com/jossecurity/joss/pkg/core"
	"github.com/jossecurity/joss/pkg/ir"
	"github.com/jossecurity/joss/pkg/parser"
)

// A selected handler may return an empty body. It must still stop the
// search. Later routes may have side effects or reject the request.
func TestNativeCompiledRouteSelection(t *testing.T) {
	const source = `Router::get("/empty", func(): string { return "" })
Router::any("/empty", func(): string { throw "fell through the first handler" })
Router::get("/items/{id}", func(string $id): string { return "get/" . $id })
Router::post("/items/{id}", func(string $id): string { return "post/" . $id })
Router::any("/all", func(): string { return "any" })
Router::match("GET|PUT", "/same", func(): string { return "matched" })
Router::api("/api/item", func(): string { return "api" })
public func main(): int {
    string $summary = __joss_http_dispatch("__debug_summary__", "/", {}, {}, "")
    print(str_contains($summary, "Web: 7, API: 2, WS: 0"))
    print(str_contains(__joss_http_dispatch("__debug_routes__", "/", {}, {}, ""), "/api/item"))
    print(__joss_http_dispatch("GET", "/empty", {}, {}, "") == "")
    print(__joss_http_dispatch("POST", "/items/42", {}, {}, ""))
    print(__joss_http_dispatch("GET", "/items/7", {}, {}, ""))
    print(__joss_http_dispatch("GET", "/items/", {}, {}, "") == "")
    print(__joss_http_dispatch("PATCH", "/all", {}, {}, ""))
    print(__joss_http_dispatch("PUT", "/same", {}, {}, ""))
    print(__joss_http_dispatch("PATCH", "/same", {}, {}, "") == "")
    print(__joss_http_dispatch("POST", "/api/item", {}, {}, ""))
    print(__joss_http_dispatch("GET", "/api/item", {}, {}, ""))
    print(__joss_http_dispatch("DELETE", "/api/item", {}, {}, "") == "")
    return 0
}`
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	out, stderr := jitAndAOTStreams(t, wbBuildJossCLI(t), dir)
	const want = "true\ntrue\ntrue\npost/42\nget/7\ntrue\nany\nmatched\ntrue\napi\napi\ntrue\n"
	if strings.ReplaceAll(out, "\r\n", "\n") != want || stderr != "" {
		t.Fatalf("stdout=%q stderr=%q", out, stderr)
	}
}

func TestNativeRouteVerbBindings(t *testing.T) {
	const source = `public class Contact {
    public func first(): string { return "first" }
    public func next(): string { return "next" }
}
Router::head("/head", "Contact@first")
Router::query("/query", "Contact@next")
Router::any("/any", "Contact@first@next")
Router::match("GET|POST", "/match", "Contact@first@next")
Router::match("GET", "/one", "Contact@first@next")
public func main(): int {
    print(__joss_http_dispatch("HEAD", "/head", {}, {}, ""))
    print(__joss_http_dispatch("QUERY", "/query", {}, {}, ""))
    print(__joss_http_dispatch("GET", "/any", {}, {}, ""))
    print(__joss_http_dispatch("POST", "/any", {}, {}, ""))
    print(__joss_http_dispatch("PATCH", "/any", {}, {}, ""))
    print(__joss_http_dispatch("GET", "/match", {}, {}, ""))
    print(__joss_http_dispatch("POST", "/match", {}, {}, ""))
    print(__joss_http_dispatch("PATCH", "/one", {}, {}, "") == "")
    return 0
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "first next first next next first next true")
}

func TestNativeCompiledRouteOrderAcrossRequests(t *testing.T) {
	// Candidates can come from the path index or a parameterized route.
	// The earlier one has priority, even after an arena reset or a GC.
	const source = `Router::get("/members/me", func(): string {return "literal"})
Router::get("/members/{name}",func(string $name): string {return "member-" . $name})
Router::get("/members/special", func(): string {throw "late literal"})
Router::post("/members/special",func(): string {return "post"})
Router::any("/members/{name}",func(string $name): string {return "other-" . $name})
public func main(): int {
    int $i=0
    while ($i < 3) {
        __joss_http_request_begin()
        print(__joss_http_dispatch("GET", "/members/me", {}, {}, ""))
        print(__joss_http_dispatch("GET", "/members/special", {}, {}, ""))
        print(__joss_http_dispatch("POST", "/members/special", {}, {}, ""))
        print(__joss_http_dispatch("PATCH", "/members/José", {}, {}, ""))
        __joss_http_request_end()
        Memory::gcCollect()
        $i++
    }
    return 0
}`
	const want = "literal member-special post other-José"
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, strings.TrimSpace(strings.Repeat(want+" ", 3)))
}

func TestNativeRoutePolicyOwner(t *testing.T) {
	const source = `Router::get("/users/{name}",func(string $name): string {return $name})
Router::post("/users/me",func(): string {return "ok"})
public func main(): int {
    string $name = __joss_http_dispatch("GET", "/users/ada", {}, {}, "")
    guard ($name == "ada") : {return 1}
    return 0
}`
	for _, target := range []backend.Target{
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "android", Arch: "arm64"},
	} {
		t.Run(target.DashString(), func(t *testing.T) {
			prog := lowerTestProgram(t, source, "routes", target, true)
			dispatcher := prog.Functions["__joss_http_dispatch"]
			if dispatcher == nil || len(dispatcher.Blocks) != 1 {
				t.Fatal("application adapter must not select routes")
			}
			handler := prog.Functions["__joss_http_route_request"]
			if handler == nil || handler.SourceFile != "<std/http/route_dispatch.joss>" {
				t.Fatal("missing Joss-owned request selector")
			}
			if prog.Functions["__joss_route_matches"] == nil || prog.Functions["__joss_route_param"] == nil {
				t.Fatal("route matching must preserve the canonical path matcher and extractor")
			}
			if prog.Functions["__joss_ws_route_request"] != nil || prog.Functions["__joss_http_check_middleware"] != nil {
				t.Fatal("unrelated service retained for a route with neither middleware nor upgrade")
			}
			if _, _, err := backend.SelectCodeEmitter(target, false).Compile(prog); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The route throws before the event loop takes ownership. A real local
// socket is sufficient because registration must never enter that loop.
func TestNativeWebSocketRegistrationCleanup(t *testing.T) {
	const source = `Router::ws("/chat/{room}", "ChatController@connect")
public class ChatController {
    public func connect(WebSocket $ws, string $room): void {
        $ws->onClose(func(): void { print("closed-" . $room) })
        $ws->subscribe($room)
        print(WebSocket::subscriberCount($room))
        ($room == "explicit") ? { $ws->close() }
        throw "registration failed"
    }
}
public func main(): int {
    foreach (["error", "explicit"] as $room) {
        var $socket = Socket::listen("127.0.0.1", "0")
        guard ($socket != null) : {return 1}
        try {
            __joss_http_dispatch("__websocket__", "/chat/" . $room, $socket, {}, "")
            return 2
        } catch ($error) {
            print($error)
        }
        print(WebSocket::subscriberCount($room))
        $socket->close()
    }
    return 0
}`
	assertJITAndAOTOutput(t, wbBuildJossCLI(t), source, "1 closed-error registration failed 0 1 closed-explicit registration failed 0")
}

// Recompile the same project after changing only the precedence decision
// in a fresh copy of the real Joss selector. Never mutate a shared AST.
func TestNativeRoutePolicyPropagation(t *testing.T) {
	const fixture = `Router::get("/users/{id}",func(string $id): string {return "pattern"})
Router::get("/users/me",func(): string {return "literal"})
public func main(): int {
    string $selected = __joss_http_dispatch("GET", "/users/me", {}, {}, "")
    guard ($selected == env("JOSS_ROUTE_EXPECT", "")) : {return 1}
    return 0
}`
	raw, err := os.ReadFile(filepath.Join("..", "..", "std", "http", "route_dispatch.joss"))
	if err != nil {
		t.Fatal(err)
	}
	original := string(raw)
	reversed := strings.Replace(original, "$pattern < $literal", "$pattern > $literal", 1)
	if reversed == original {
		t.Fatal("missing precedence decision")
	}
	parse := func(path, source string) analyzer.SourceUnit {
		t.Helper()
		p := parser.NewParser(parser.NewLexer(source))
		ast := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatalf("parse %s: %v", path, p.Errors())
		}
		return analyzer.SourceUnit{Path: path, Program: ast}
	}
	for _, tc := range []struct{ expected, policy string }{{"pattern", original}, {"literal", reversed}} {
		t.Run(tc.expected, func(t *testing.T) {
			t.Setenv("JOSS_ROUTE_EXPECT", tc.expected)
			unit := parse("<std/http/route_dispatch.joss>", tc.policy)
			unit.Authority = sourceauth.Embedded(unit.Path, unit.Program, false)
			units := []analyzer.SourceUnit{parse("routes.joss", fixture), unit}
			prepared := core.AnalyzeSourceUnits(units).Prepared
			if prepared.HasErrors() {
				t.Fatal(prepared.Diagnostics)
			}
			graph := analyzer.BuildReachabilityGraph(prepared, analyzer.ReachabilityOptions{Entrypoint: "routes.joss"})
			program, err := ir.LowerAndVerify(prepared, "route_policy", graph)
			if err != nil {
				t.Fatal(err)
			}
			assertNativeProbeSuccess(t, program)
		})
	}
}
