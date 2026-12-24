package native_test

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	backend "github.com/jossecurity/joss/pkg/backend/native"
)

// A server without a route table can still serve a raw WebSocket endpoint.
// Its bootstrap and ordinary HTTP requests carry maps, never sockets.
func TestNativeHTTPWithoutRoutes(t *testing.T) {
	const source = `
public func main(): int {
    string $metadata = __joss_http_dispatch("__bootstrap__", "/", {}, {}, "")
    guard ($metadata == "") : { return 1 }
    string $result = __joss_http_dispatch("GET", "/missing", {"name": "Ada"}, {}, "")
    guard ($result == "") : { return 2 }
    return 0
}`
	target := backend.HostTarget()
	program := lowerTestProgram(t, source, "no_routes", target, true)
	if program.Functions["__joss_http_without_routes"] == nil || program.Functions["joss_ws_run_loop"] == nil {
		t.Fatal("the no-routes HTTP dispatcher and WebSocket loop must be reachable through ordinary Joss calls")
	}
	assertNativeProbeSuccess(t, program)
}

func TestNativeWebSocketConnectionCallbacks(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "..", "ejemplos", "http-websocket", "main.joss"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.joss"), source, 0600); err != nil {
		t.Fatal(err)
	}
	// A full web image places the shared float formatter beyond the range
	// of a conditional ARM64 branch. Tiny numeric probes cannot catch this.
	t.Run("linux-arm64", func(t *testing.T) {
		if _, out, err := wbBuildWithCLI(t, dir, "main.joss", "ws_arm64", "", "--target", "linux-arm64"); err != nil {
			t.Fatalf("cross-build: %v %s", err, out)
		}
	})
	t.Run("run", func(t *testing.T) {
		cmd := exec.Command(wbBuildJossCLI(t), "run", "main.joss")
		cmd.Dir = dir
		checkWebSocketServer(t, cmd)
	})
	t.Run("build", func(t *testing.T) {
		exe, out, err := wbBuildWithCLI(t, dir, "main.joss", "ws_callbacks", "")
		if err != nil {
			t.Fatalf("build: %v %s", err, out)
		}
		cmd := exec.Command(exe)
		cmd.Dir = dir
		checkWebSocketServer(t, cmd)
	})
}

func checkWebSocketServer(t *testing.T, server *exec.Cmd) {
	t.Helper()
	port := allocFreePort(t)
	cmd, logs := startServerCommand(t, server, port, nil)
	defer func() {
		stopTestServer(t, cmd)
		if t.Failed() {
			t.Log(logs.String())
		}
	}()
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	client := &http.Client{Timeout: 4 * time.Second}
	defer client.CloseIdleConnections()
	for _, test := range []struct {
		method, key, version string
		status               int
	}{
		{"POST", "dGhlIHNhbXBsZSBub25jZQ==", "13", 400},
		{"GET", "short", "13", 400},
		{"GET", "!GhlIHNhbXBsZSBub25jZQ==", "13", 400},
		{"GET", "dGhlIHNhbXBsZSBub25jZQ==", "12", 426},
	} {
		req, err := http.NewRequest(test.method, "http://"+addr+"/chat/rejected", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Sec-WebSocket-Key", test.key)
		req.Header.Set("Sec-WebSocket-Version", test.version)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != test.status || (test.status == 426 && resp.Header.Get("Sec-WebSocket-Version") != "13") {
			t.Fatalf("upgrade %+v: %s %v", test, resp.Status, resp.Header)
		}
	}
	connect := func(room string) (net.Conn, *bufio.Reader) {
		conn, reader := wsHandshakeClient(t, addr, "/chat/"+room, "dGhlIHNhbXBsZSBub25jZQ==")
		t.Cleanup(func() { _ = conn.Close() })
		return conn, reader
	}
	exchange := func(conn net.Conn, reader *bufio.Reader, opcode byte, payload, want string) {
		t.Helper()
		if err := wsWriteMaskedFrame(conn, opcode, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		got, data, err := wsReadFrame(reader)
		if err != nil || got != opcode || string(data) != want {
			t.Fatalf("expected %d %q, got %d %q, error %v", opcode, want, got, data, err)
		}
	}
	// No implicit quota after 60 requests from the same address.
	for i := 0; i < 65; i++ {
		response, err := client.Get("http://" + addr + "/ready")
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != http.StatusOK {
			t.Fatalf("default request %d returned %d", i+1, response.StatusCode)
		}
	}
	// Force poll table growth while preserving split frame headers
	// and partial HTTP requests. Each peer must later resume its own callback.
	var parked []net.Conn
	var readers []*bufio.Reader
	for i := 0; i < 32; i++ {
		c, r := connect(fmt.Sprintf("idle%d", i))
		if _, err := c.Write([]byte{0x81}); err != nil {
			t.Fatal(err)
		}
		parked = append(parked, c)
		readers = append(readers, r)
		slow, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer slow.Close()
		if _, err := io.WriteString(slow, "GET /ready HTTP/1.1\r\nHost: localhost\r\n"); err != nil {
			t.Fatal(err)
		}
	}
	a, ra := connect("alpha")
	b, rb := connect("beta")
	exchange(a, ra, 1, "one", "alpha:1:one")
	// HTTP must remain available while both upgraded connections are live.
	resp, err := client.Get("http://" + addr + "/ready")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ready" {
		t.Fatalf("HTTP while upgraded: %d %q %v", resp.StatusCode, body, err)
	}
	for i, c := range parked {
		if err := c.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write([]byte{0x81, 1, 2, 3, 4, 'x' ^ 1}); err != nil {
			t.Fatal(err)
		}
		op, msg, err := wsReadFrame(readers[i])
		if err != nil || op != 1 || string(msg) != fmt.Sprintf("idle%d:1:x", i) {
			t.Fatalf("parked %d: %q %v", i, msg, err)
		}
		c.Close()
	}
	exchange(b, rb, 1, "two", "beta:1:two")
	exchange(a, ra, 1, "three", "alpha:2:three")
	// Split a UTF-8 sequence across fragments and interleave a binary ping.
	var wire bytes.Buffer
	for _, frame := range []struct {
		op   byte
		data string
	}{{1, "caf\xc3"}, {9, "\x00\xff"}, {0, "\xa9"}} {
		if err := wsWriteMaskedFrame(&wire, frame.op, []byte(frame.data)); err != nil {
			t.Fatal(err)
		}
	}
	wire.Bytes()[0] &^= 0x80
	if _, err := a.Write(wire.Next(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := wire.WriteTo(a); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		op   byte
		data string
	}{{10, "\x00\xff"}, {1, "alpha:3:café"}} {
		op, data, err := wsReadFrame(ra)
		if err != nil || op != want.op || string(data) != want.data {
			t.Fatalf("fragment response %d %q: %v", op, data, err)
		}
	}
	// Keep a partial next frame in the same receive as a complete frame.
	// The reply to the first must not depend on the missing payload.
	var batch bytes.Buffer
	if err := wsWriteMaskedFrame(&batch, 1, []byte("first")); err != nil {
		t.Fatal(err)
	}
	split := batch.Len() + 3
	if err := wsWriteMaskedFrame(&batch, 1, []byte(strings.Repeat("z", 2050))); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Write(batch.Next(split)); err != nil {
		t.Fatal(err)
	}
	if op, data, err := wsReadFrame(ra); err != nil || op != 1 || string(data) != "alpha:4:first" {
		t.Fatalf("first coalesced reply %d %q: %v", op, data, err)
	}
	if err := wsWriteMaskedFrame(b, 9, []byte("live")); err != nil {
		t.Fatal(err)
	}
	if op, data, err := wsReadFrame(rb); err != nil || op != 10 || string(data) != "live" {
		t.Fatalf("interleaved ping %d %q: %v", op, data, err)
	}
	if _, err := batch.WriteTo(a); err != nil {
		t.Fatal(err)
	}
	if op, data, err := wsReadFrame(ra); err != nil || op != 1 || string(data) != "alpha:5:"+strings.Repeat("z", 2050) {
		t.Fatalf("second coalesced reply %d length %d: %v", op, len(data), err)
	}
	exchange(a, ra, 8, "", "")
	// End the TCP stream inside a frame. The pending message must never
	// reach onMessage, and the other client must keep its own sequence.
	interrupted, pending := connect("partial")
	var unfinished bytes.Buffer
	if err := wsWriteMaskedFrame(&unfinished, 1, []byte("unfinished")); err != nil {
		t.Fatal(err)
	}
	unfinished.Truncate(unfinished.Len() - 1)
	if _, err := unfinished.WriteTo(interrupted); err != nil {
		t.Fatal(err)
	}
	if err := interrupted.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := pending.ReadByte(); err != io.EOF {
		t.Fatalf("expected EOF after partial frame, got %v", err)
	}
	exchange(b, rb, 1, "four", "beta:2:four")
	exchange(b, rb, 8, "", "")
	for _, reader := range []*bufio.Reader{ra, rb} {
		if _, err := reader.ReadByte(); err == nil {
			t.Fatal("connection remained open")
		}
	}
	for _, tc := range []struct {
		room    string
		opcode  byte
		payload string
		code    string
	}{
		{"badutf", 1, "\xed\xa0\x80", "\x03\xef"},
		{"stray", 0, "extra", "\x03\xea"},
		{"badclose", 8, "\x00", "\x03\xea"},
		{"control", 9, strings.Repeat("x", 126), "\x03\xea"},
		{"binary", 2, "binary", "\x03\xeb"},
	} {
		conn, reader := connect(tc.room)
		if err := wsWriteMaskedFrame(conn, tc.opcode, []byte(tc.payload)); err != nil {
			t.Fatal(err)
		}
		op, data, err := wsReadFrame(reader)
		if err != nil || op != 8 || string(data) != tc.code {
			t.Fatalf("%s close %d %x: %v", tc.room, op, data, err)
		}
		if _, err := reader.ReadByte(); err == nil {
			t.Fatal("protocol error left connection open")
		}
	}
	// Drain both output pipes before inspecting callback counts.
	stopTestServer(t, cmd)
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		_ = c.Close()
		t.Fatal("server still listening after shutdown")
	}
	for _, room := range []string{"alpha", "beta", "partial", "badutf", "stray", "badclose", "control", "binary"} {
		if strings.Count(logs.String(), "closed-"+room) != 1 {
			t.Errorf("expected one close notification for %s", room)
		}
	}
}

// Both users POST to exactly the same synchronous handler. Keep the first
// inside its handler until the second has received its response and both
// subscribers have received their notifications. No timing race can pass
// this check with serial dispatch.
func TestNativeHTTPConcurrentSameRouteWebSocketPublish(t *testing.T) {
	const source = `Router::ws("/chat/{room}", "ChatController@connect")
Router::post("/api/notify", "ChatController@notify")

public class ChatController {
    public func connect(WebSocket $ws, string $room): void {
        $ws->subscribe($room)
        $ws->onClose(func(): void { file_put_contents("left.flag", "ok") })
        $ws->onMessage(func(string $next): void {
            guard ($ws->unsubscribe($room) && $ws->subscribe($next)) : {
                throw "room change failed"
            }
            $ws->send("moved:" . $next)
        })
        $ws->send("ready:" . $room)
    }

    public func notify(): string {
        (Request::input("message") == "first") ? {
            file_put_contents("first.ready", "ok")
            while (!file_exists("first.release")) { usleep(1000) }
        }
        string $room = strval(Request::input("room"))
        string $message = strval(Request::input("message"))
        int $sent = WebSocket::publish($room, $message)
        return $message . ":" . strval($sent) . ":" . strval(WebSocket::subscriberCount($room))
    }
}
public class Main { Init main() { Server::start() } }
`
	for _, mode := range []string{"run", "build"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "main.joss"), []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			var server *exec.Cmd
			if mode == "run" {
				server = exec.Command(wbBuildJossCLI(t), "run", "main.joss")
			} else {
				exe, out, err := wbBuildWithCLI(t, dir, "main.joss", "notify", "")
				if err != nil {
					t.Fatalf("build: %v\n%s", err, out)
				}
				server = exec.Command(exe)
			}
			server.Dir = dir
			port := allocFreePort(t)
			cmd, logs := startServerCommand(t, server, port, []string{"SESSION_DRIVER=memory"})
			defer func() {
				stopTestServer(t, cmd)
				if t.Failed() {
					t.Log(logs.String())
				}
			}()
			checkConcurrentPublish(t, dir, fmt.Sprintf("127.0.0.1:%d", port))
		})
	}
}

func checkConcurrentPublish(t *testing.T, dir, addr string) {
	t.Helper()
	frame := func(reader *bufio.Reader, opcode byte, want string) {
		t.Helper()
		op, data, err := wsReadFrame(reader)
		if err != nil || op != opcode || string(data) != want {
			t.Fatalf("want frame %d %q, got %d %q, err=%v", opcode, want, op, data, err)
		}
	}
	connect := func(room string) (net.Conn, *bufio.Reader) {
		t.Helper()
		conn, reader := wsHandshakeClient(t, addr, "/chat/"+room, "dGhlIHNhbXBsZSBub25jZQ==")
		t.Cleanup(func() { _ = conn.Close() })
		frame(reader, 1, "ready:"+room)
		return conn, reader
	}
	waitFor := func(name string) {
		t.Helper()
		for deadline := time.Now().Add(4 * time.Second); ; {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("handler failed to reach %s", name)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	moving, a := connect("alpha")
	leaving, b := connect("beta")
	_, c := connect("beta")
	client := &http.Client{Timeout: 7 * time.Second}
	defer client.CloseIdleConnections()
	notify := func(form string) string {
		resp, err := client.Post("http://"+addr+"/api/notify", "application/x-www-form-urlencoded", strings.NewReader(form))
		if err != nil {
			return err.Error()
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != http.StatusOK {
			return fmt.Sprintf("status=%d body=%q err=%v", resp.StatusCode, body, err)
		}
		return string(body)
	}
	first := make(chan string, 1)
	go func() { first <- notify("room=alpha&message=first") }()
	waitFor("first.ready")
	if got := notify("room=beta&message=second"); got != "second:2:2" {
		t.Fatalf("second request while first is paused: %s", got)
	}
	frame(b, 1, "second")
	frame(c, 1, "second")
	select {
	case got := <-first:
		t.Fatalf("first request returned before release: %s", got)
	default:
	}
	if err := os.WriteFile(filepath.Join(dir, "first.release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got := <-first; got != "first:1:1" {
		t.Fatalf("first request after release: %s", got)
	}
	frame(a, 1, "first")
	if err := wsWriteMaskedFrame(leaving, 8, nil); err != nil {
		t.Fatal(err)
	}
	frame(b, 8, "")
	waitFor("left.flag")
	if got := notify("room=beta&message=third"); got != "third:1:1" {
		t.Fatalf("post after close: %s", got)
	}
	frame(c, 1, "third")
	if err := wsWriteMaskedFrame(moving, 1, []byte("beta")); err != nil {
		t.Fatal(err)
	}
	frame(a, 1, "moved:beta")
	if got := notify("room=beta&message=shared"); got != "shared:2:2" {
		t.Fatalf("publish after resubscribe: %s", got)
	}
	frame(a, 1, "shared")
	frame(c, 1, "shared")
	_, fresh := connect("alpha")
	if got := notify("room=alpha&message=private"); got != "private:1:1" {
		t.Fatalf("old room still has a subscriber: %s", got)
	}
	frame(fresh, 1, "private")
	if err := wsWriteMaskedFrame(moving, 9, []byte("check")); err != nil {
		t.Fatal(err)
	}
	frame(a, 10, "check")
}

func TestNativeHTTPChunkBytes(t *testing.T) {
	const source = `public func main(): int {
        string $text = __joss_http_decode_chunks("2;name=value\r\né\r\n4\r\n🍓\r\n0\r\nX-Trace: a\r\n\r\n")
        guard ($text == "é🍓") : { return 1 }
        guard (__joss_http_decode_chunks("0\r\n\r\n") == "") : { return 2 }
        array<string> $broken = ["", "1\r\nA", "Z\r\n\r\n", "1\r\nA\r\n", "0\r\n", "ffffffffffffffff\r\n"]
        int $caught = 0
        foreach ($broken as $wire) {
            try {
                __joss_http_decode_chunks($wire)
            } catch ($failure) {
                $caught++
            }
        }
        guard ($caught == count($broken)) : {return 3}
        return 0
    }`
	assertNativeProbeSuccess(t, lowerTestProgram(t, source, "chunks", backend.HostTarget(), true))
}

func TestNativeHTTPStreamCallbackIsNotAWebSocket(t *testing.T) {
	const source = `public func main(): int {
        var $response = Response::stream(func(mixed $writer): void {
            $writer->send({"event": "first"})
            $writer->close()
            $writer->send({"event": "second"})
        })
        string $wire = strval($response)
        guard (str_contains($wire, "text/event-stream")) : {return 1}
        guard (str_contains($wire, "first") && !str_contains($wire, "second")) : {return 2}
        return 0
    }`
	program := lowerTestProgram(t, source, "response_events", backend.HostTarget(), true)
	if program.Functions["__joss_response_events"] == nil || program.Functions["JossResponseEvents_send"] == nil {
		t.Fatal("response event owner missing")
	}
	assertNativeProbeSuccess(t, program)
}

func TestNativeHTTPMiddlewareRegistry(t *testing.T) {
	const source = `Router::registerMiddleware("gate", func(string $name) {
    return Response::redirect("/old")
})
string $prefix = "/members/"
mixed $dynamicName = "gate"
Router::registerMiddleware($dynamicName, func(string $name) {
    return Response::redirect($prefix . $name)
})
Router::registerMiddleware("pass", func(string $name) {
    return true
})
Router::registerMiddleware("silent", func() {})
Router::middleware("silent")
Router::middleware("pass")
Router::get("/open", func() { return Response::raw("open") })
Router::middleware("gate")
Router::get("/private", func() { throw "rejected route executed" })
Router::end()
Router::end()
Router::end()
public func main(): int {
    string $names = __joss_http_dispatch("__bootstrap__", "/", {}, {}, "")
    guard ($names == "gate, pass, silent") : { return 1 }
    string $blocked = __joss_http_dispatch("GET", "/private", {}, {}, "")
    guard (str_contains($blocked, "Location: /members/gate")) : { return 2 }
    string $open = __joss_http_dispatch("GET", "/open", {}, {}, "")
    guard (str_contains($open, "open")) : { return 3 }
    string $second = __joss_http_dispatch("GET", "/private", {}, {}, "")
    guard ($second == $blocked) : { return 4 }
    return 0
}`
	program := lowerTestProgram(t, source, "routes", backend.HostTarget(), true)
	assertNativeProbeSuccess(t, program)
}

func TestNativeHTTPMiddlewareRegistryErrors(t *testing.T) {
	const source = `Router::registerMiddleware("invalid", func() { return false })
Router::middleware("invalid")
Router::get("/invalid", func() { return Response::raw("unexpected") })
Router::end()
Router::middleware("missing")
Router::get("/missing", func() { return Response::raw("unexpected") })
Router::end()
public func main(): int {
    __joss_http_dispatch("__bootstrap__", "/", {}, {}, "")
    try {
        __joss_http_dispatch("GET", "/invalid", {}, {}, "")
        return 1
    } catch ($e) {
        guard (str_contains(strval($e), "Invalid HTTP middleware response")) : { return 2 }
    }
    try {
        __joss_http_dispatch("GET", "/missing", {}, {}, "")
        return 3
    } catch ($e) {
        guard (str_contains(strval($e), "Unregistered HTTP middleware")) : { return 4 }
    }
    return 0
}`
	program := lowerTestProgram(t, source, "routes", backend.HostTarget(), true)
	assertNativeProbeSuccess(t, program)
}

func TestNativeHTTPTaskRequestContext(t *testing.T) {
	const source = `Router::get("/context", func() {
    guard (strval(request("user", "missing")) == "Ada") : { throw "request read" }
    guard (strval(Request::input("user")) == "Ada") : { throw "input read" }
    guard (Request::input("absent") === null) : { throw "implicit null" }
    guard (Request::input("empty", 42) === null) : { throw "explicit null" }
    guard (Request::input("zero", 42) === 0) : { throw "integer zero" }
    guard (Request::input("flag", true) === false) : { throw "boolean false" }
    guard (Request::input("absent", 42) === 42) : { throw "default" }
    guard (strval(Session::get("token")) == "first") : { throw "session read" }
    guard (strval(session("token", "fallback")) == "first") : { throw "session helper" }
    guard (session("absent", 42) === 42) : { throw "session default" }
    map $bound = session()
    guard (strval($bound["token"]) == "first") : { throw "session map" }
    return "ok"
})
public func main(): int {
    guard (Request::input("user", "none") == "none") : { return 1 }
    __joss_http_request_begin()
    JossSessionRuntimeState::$activeCsrf = "unit-token"
    guard (str_contains(csrf_field(), "unit-token")) : { return 6 }
    guard (html_escape("<a&>") == "&lt;a&amp;&gt;") : { return 7 }
    string $result = __joss_http_dispatch("GET", "/context", {"user":"Ada", "empty":null, "zero":0, "flag":false}, {"token":"first"}, "")
    guard ($result == "ok") : { return 2 }
    __joss_http_request_end()
    guard (Request::input("user", "none") == "none") : { return 3 }
    guard (Session::get("token", "none") == "none") : { return 4 }
    guard (session() === null) : { return 9 }
    guard (session("token", "none") == "none") : { return 10 }
    guard (count(Request::all()) == 0) : { return 5 }
    guard (!str_contains(csrf_field(), "unit-token")) : { return 8 }
    return 0
}`
	program := lowerTestProgram(t, source, "routes", backend.HostTarget(), true)
	for _, owner := range []string{"JossHTTPContext_bind", "JossHTTPContext_input", "JossHTTPContext_clear", "__joss_builtin_csrf_field", "__joss_builtin_html_escape", "__joss_builtin_request", "__joss_builtin_session", "__joss_native_Request_input"} {
		if program.Functions[owner] == nil {
			t.Errorf("missing %s", owner)
		}
	}
	assertNativeProbeSuccess(t, program)
}

func TestNativeHTTPIndirectMiddlewareResults(t *testing.T) {
	const source = `string $scope = "deny"
var $deny = func(string $name): bool { return $name != $scope }
var $allow = func(): bool { return true }
var $zero = func(): int { return 0 }
var $nothing = func(): void {}
Router::registerMiddleware("deny", $deny)
Router::registerMiddleware("allow", $allow)
Router::registerMiddleware("zero", $zero)
Router::registerMiddleware("nothing", $nothing)
Router::middleware("allow")
Router::middleware("nothing")
Router::get("/open", func() { return Response::raw("open") })
Router::end()
Router::end()
Router::middleware("deny")
Router::get("/denied", func() { return Response::raw("unexpected") })
Router::end()
Router::middleware("zero")
Router::get("/invalid", func() { return Response::raw("unexpected") })
Router::end()
public func main(): int {
    __joss_http_dispatch("__bootstrap__", "/", {}, {}, "")
    try {
        __joss_http_dispatch("GET", "/denied", {}, {}, "")
        return 1
    } catch ($e) {
        guard (str_contains(strval($e), "Invalid HTTP middleware response")) : { return 2 }
    }
    try {
        __joss_http_dispatch("GET", "/invalid", {}, {}, "")
        return 3
    } catch ($e) {
        guard (str_contains(strval($e), "Invalid HTTP middleware response")) : { return 4 }
    }
    string $open = __joss_http_dispatch("GET", "/open", {}, {}, "")
    guard (str_contains($open, "open")) : { return 5 }
    return 0
}`
	program := lowerTestProgram(t, source, "routes", backend.HostTarget(), true)
	assertNativeProbeSuccess(t, program)
}
