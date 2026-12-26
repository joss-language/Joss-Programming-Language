package analyzer

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/jossecurity/joss/internal/sourceauth"
	"github.com/jossecurity/joss/pkg/parser"
)

func TestMemoryAuthorityIsLocalToEmbeddedUnit(t *testing.T) {
	parse := func(path, source string) SourceUnit {
		t.Helper()
		p := parser.NewParser(parser.NewLexer(source))
		u := SourceUnit{Path: path, Program: p.ParseProgram()}
		if len(p.Errors()) != 0 {
			t.Fatal(p.Errors())
		}
		return u
	}
	provider := parse("<std/sys/host.joss>", `extern "C" library "" { public func hostWord(int $p): int; }
 public func readHost(): int { return hostWord(42) }`)
	provider.Authority = sourceauth.Embedded(provider.Path, provider.Program, true)
	for _, path := range []string{"main.joss", "<plugin/sample.jp>", "<std/sys/host.joss>"} {
		caller := parse(path, `public func unsafeWrapper(): int { unsafe { return hostWord(42) } }`)
		caller.Authority = provider.Authority
		for _, units := range [][]SourceUnit{{provider, caller}, {caller, provider}} {
			ds := Analyze(units, NewEnvironment())
			if countCode(ds, "JOSS-MEM-006") != 1 {
				t.Errorf("%s: expected one unauthorized call, got %v", path, ds)
			}
		}
	}
	consumer := parse("app.joss", `public func consume(): int { return readHost() }`)
	if prep := PrepareProgram([]SourceUnit{provider, consumer}, NewEnvironment()); prep.HasErrors() {
		t.Fatal(prep.Diagnostics)
	}
	provider.Path = "renamed.joss"
	if !hasCode(Analyze([]SourceUnit{provider}, NewEnvironment()), "JOSS-MEM-006") {
		t.Fatal("grant survived path change")
	}
}

func TestSQLiteAdapterPreservesExternAuthority(t *testing.T) {
	unit := func(path, code string) SourceUnit {
		t.Helper()
		p := parser.NewParser(parser.NewLexer(code))
		u := SourceUnit{Path: path, Program: p.ParseProgram()}
		if len(p.Errors()) > 0 {
			t.Fatal(p.Errors())
		}
		return u
	}
	for _, provider := range []SourceUnit{
		unit("<std/sys/sqlite.linux.joss>", `public func sqlite3_close(int $db): int { return $db }`),
		unit("<std/sys/sqlite.darwin+windows.joss>", `extern "C" library "sqlite3" { public func sqlite3_close(int $db): int; }`),
	} {
		provider.Authority = sourceauth.Embedded(provider.Path, provider.Program, true)
		for _, tc := range []struct {
			body   string
			reject bool
		}{
			{"sqlite3_close(0)", true},
			{"unsafe { sqlite3_close(0) }", false},
			{"unsafe { var $fn = sqlite3_close }", true},
		} {
			caller := unit("app.joss", "public func invoke(): void { "+tc.body+" }")
			ds := Analyze([]SourceUnit{provider, caller}, NewEnvironment())
			if hasCode(ds, "JOSS-MEM-004") != tc.reject {
				t.Errorf("%s, %s: %v", provider.Path, tc.body, ds)
			}
		}
	}
}

func TestMemoryAuthorityRequiresDirectUnsafeExternCall(t *testing.T) {
	const header = `extern "C" library "sample" { public func probe(): int; }
 public func invoke(): void { `
	for _, tc := range []struct {
		body   string
		reject bool
	}{
		{"probe()", true},
		{"unsafe { probe() }", false},
		{"unsafe { mixed $alias = probe }", true},
		{"unsafe { var $cb = func(): int { return probe() } }", true},
		{"int $probe = 2; int $n = $probe", false},
	} {
		prep := analyzeMemorySnippet(t, header+tc.body+" }")
		if hasDiagCode(prep, "JOSS-MEM-004") != tc.reject || (!tc.reject && prep.HasErrors()) {
			t.Errorf("%s: %v", tc.body, prep.Diagnostics)
		}
	}
	for _, src := range []string{
		`extern "C" library "" { public func host(): int; }`,
		`unsafe { explicit *int $p = 4096 }`,
		`unsafe { __joss_arr_new(1) }`,
		`unsafe { __joss_display_word(1) }`,
		`unsafe { __joss_managed_string_copy(1, 1, 1) }`,
		`unsafe { joss_word_equal(1, 1) }`,
		`unsafe { joss_obj_new(1, 16) }`,
		`unsafe { __joss_managed_map_get(1, 1) }`,
		`unsafe { __joss_managed_map_set(1, 1, 1) }`,
		`unsafe { __joss_managed_string_compare(1, 1) }`,
		`unsafe { joss_storage_base("x") }`,
		`unsafe { __joss_managed_object_get(1, 1) }`,
		`unsafe { __joss_managed_string_header(1) }`,
		`unsafe { __joss_gc_alloc(16) }`,
		`unsafe { __joss_active_arena() }`,
		`unsafe { __joss_managed_leaf_bytes(16) }`,
		`unsafe { __joss_managed_arena_sync(1, 1) }`,
		`unsafe { __joss_managed_arena_switch(1, 1, 1) }`,
		`unsafe { __joss_managed_arena_used(1, 1, 1) }`,
		`unsafe { __joss_managed_arena_begin(1, 1, 1, 1) }`,
		`unsafe { __joss_managed_arena_pause(1, 1, 1) }`,
		`unsafe { __joss_managed_arena_resume(1, 1, 1, 1) }`,
		`unsafe { __joss_managed_arena_scope_begin(1, 1, 1, 1) }`,
		`unsafe { __joss_managed_arena_detach(1, 1, 1, 1) }`,
		`unsafe { __joss_managed_arena_finish(1, 1) }`,
		`unsafe { __joss_managed_arena_scope_end(1, 1, 1, 1) }`,
		`unsafe { __joss_managed_arena_scope_destroy(1, 1, 1, 1) }`,
		`unsafe { __joss_managed_arena_reset(1, 0) }`,
		`unsafe { __joss_os_free_pages(1, 16) }`,
		`unsafe { __joss_os_alloc_pages(16) }`,
		`unsafe { __joss_managed_heap_link(1, 1, 1, 1) }`,
		`unsafe { __joss_managed_request_take(1, 1) }`,
		`unsafe { __joss_managed_heap_promote(1, 1, 1) }`,
		`unsafe { __joss_managed_heap_allocate(16, 0, 0, 4096) }`,
		`unsafe { __joss_managed_arena_allocate(16, 0, 0, 4096) }`,
		`unsafe { __joss_alloc_leaf_text(8) }`,
		`unsafe { __joss_alloc_leaf_bytes(8) }`,
		`unsafe { __joss_managed_string_byte(1) }`,
		`unsafe { __joss_managed_string_binary_length(1) }`,
		`unsafe { __joss_managed_string_length(1) }`,
		`unsafe { __joss_os_write(1, 1, 1) }`,
		`unsafe { __joss_console_line(1, 1) }`,
		`unsafe { __joss_console_string_payload(1, 1) }`,
		`unsafe { __joss_panic_text(1, 2, 3, 4) }`,
		`unsafe { __joss_unwind_exception(1, 2, 3, 4) }`,
		`unsafe { __joss_panic_report(1, 2, 3, 4) }`,
		`unsafe { joss_print_string(1) }`,
		`unsafe { __joss_box_value(1, 42) }`,
		`unsafe { joss_box_value(1, 42) }`,
		`unsafe { __joss_managed_closure_prepare(1, 1) }`,
		`unsafe { __joss_managed_closure_alloc(1, 1) }`,
		`unsafe { joss_closure_alloc(1, 1) }`,
		`unsafe { joss_closure_prepare_call(1, 1) }`,
		`mixed $f = __joss_buffer_destroy`,
		`unsafe { __joss_view_storage("secret") }`,
		`unsafe { __joss_view_has_nul(1, 1) }`,
		`unsafe { __joss_view_init_binary(1, 2, 3) }`,
		`unsafe { joss_stream_read(1, 2, 3) }`,
		`unsafe { joss_raw_zero(1, 2) }`,
		`unsafe { __joss_os_alloc(1) }`,
		`unsafe { __joss_socket_accept_once(1) }`,
		`unsafe { __joss_socket_fcntl(1, 1, 1) }`,
		`unsafe { __joss_socket_close_fd(1) }`,
		`unsafe { __joss_socket_nonblock_mask() }`,
		`unsafe { __joss_socket_flags(1, 1, 1) }`,
		`unsafe { __joss_socket_mode(1, 1) }`,
		`unsafe { __joss_socket_accept_wait(1, 1) }`,
		`unsafe { __joss_linux_accept_once(1) }`,
		`unsafe { __joss_linux_socket_fcntl(1, 1, 1) }`,
		`unsafe { __joss_platform_nonblock_mask() }`,
		`unsafe { fn___joss_tls_step(1, 1, 1, 1) }`,
		`unsafe { __joss_socket_tls_ready(1, 1, 1) }`,
		`unsafe { __joss_socket_tls_retry(1, 1, 1, 1, 1) }`,
		`unsafe { __joss_win_wait_multiple(1) }`,
		`unsafe { __joss_socket_tls_wait(1, 1, 1, 1, 1) }`,
		`unsafe { __joss_socket_connect_once(1, 1, 1) }`,
		`unsafe { __joss_socket_error(1, 1, 1) }`,
		`unsafe { __joss_socket_connect_wait(1, 1, 1, 1) }`,
		`unsafe { __joss_linux_connect_once(1, 1, 1) }`,
		`unsafe { __joss_linux_socket_error(1, 1, 1) }`,
		`unsafe { __joss_socket_poll(1) }`,
		`unsafe { __joss_socket_transfer(1, 2, 3, 4) }`,
		`unsafe { __joss_socket_recv_once(1, 2, 3) }`,
		`unsafe { __joss_socket_send_once(1, 2, 3) }`,
		`unsafe { __joss_linux_recv_once(1, 2, 3) }`,
		`unsafe { __joss_linux_send_once(1, 2, 3) }`,
		`unsafe { __joss_socket_poll_once(1) }`,
		`unsafe { __joss_timer_enqueue(1, 2) }`,
		`unsafe { __joss_timer_cancel(1) }`,
		`unsafe { __joss_future_for_cancel(1, 2) }`,
		`unsafe { __joss_future_io_update(1, 2) }`,
		`unsafe { __joss_future_subscribe(1, 2) }`,
		`unsafe { __joss_future_wait(1, 2) }`,
		`unsafe { __joss_request_publish(1) }`,
		`unsafe { __joss_channel_share(1, 2, 3, 4) }`,
		`unsafe { __joss_channel_validate(1) }`,
		`unsafe { __joss_sched_event_pool(1, 2) }`,
		`unsafe { joss_sched_event_lock() }`,
		`unsafe { joss_sched_event_unlock() }`,
		`unsafe { joss_future_publish(1) }`,
		`unsafe { joss_future_wait_lock() }`,
		`unsafe { joss_future_wait_unlock() }`,
		`unsafe { __joss_channel_wait_event(1) }`,
		`mixed $notify = __joss_future_notify`,
		`unsafe { __joss_future_read(1, 2) }`,
		`unsafe { __joss_future_finish(1, 2, 0) }`,
		`unsafe { __joss_future_wait_update(1, 2) }`,
		`unsafe { __joss_future_unsubscribe(1) }`,
		`unsafe { __joss_future_detach(1) }`,
		`unsafe { __joss_future_report_detached(1) }`,
		`unsafe { joss_file_ring_register(1) }`,
		`mixed $f = joss_file_ring_load32`,
		`unsafe { joss_darwin_file_aio_transfer(1, 2, 3, 4, false) }`,
		`unsafe { __joss_timer_insert(1, 2) }`,
		`unsafe { __joss_timer_remove(1, 2) }`,
		`unsafe { __joss_timer_take_due(1, 2) }`,
		`unsafe { joss_channel_event_register(1) }`,
		`unsafe { joss_socket_tls_send(1, 2, 3) }`,
		`unsafe { joss_socket_read_platform(1, 2, 3) }`,
		`unsafe { joss_tls_connect(1, 2) }`,
		`mixed $f = joss_tls_bind`,
		`unsafe { __joss_dispose_socket(1) }`,
		`unsafe { __joss_tls_handshake(1, 2, "localhost") }`,
	} {
		if prep := analyzeMemorySnippet(t, src); !hasDiagCode(prep, "JOSS-MEM-006") {
			t.Errorf("%s: %v", src, prep.Diagnostics)
		}
	}
}

func TestCanonicalPrivilegedSymbolRegistryDomains(t *testing.T) {
	validDomains := map[privilegedDomain]bool{
		domainMem:       true,
		domainGC:        true,
		domainArena:     true,
		domainSocket:    true,
		domainTLS:       true,
		domainFile:      true,
		domainScheduler: true,
		domainFuture:    true,
		domainChannel:   true,
		domainTimer:     true,
		domainProcess:   true,
		domainOS:        true,
	}
	if len(internalPrivilegedSymbols) == 0 {
		t.Fatal("internalPrivilegedSymbols registry must not be empty")
	}
	for sym, dom := range internalPrivilegedSymbols {
		if !validDomains[dom] {
			t.Errorf("symbol %q has invalid domain %q", sym, dom)
		}
	}
	for member, dom := range internalPrivilegedMembers {
		if !validDomains[dom] {
			t.Errorf("member %q has invalid domain %q", member, dom)
		}
		if !strings.Contains(member, "::") {
			t.Errorf("member %q must use Owner::Method format", member)
		}
	}
	for className, dom := range internalPrivilegedClasses {
		if !validDomains[dom] {
			t.Errorf("class %q has invalid domain %q", className, dom)
		}
	}
}

func TestUnauthorizedUnitsRejectAllRegisteredPrivilegedSymbols(t *testing.T) {
	symbols := make([]string, 0, len(internalPrivilegedSymbols))
	for sym := range internalPrivilegedSymbols {
		symbols = append(symbols, sym)
	}
	sort.Strings(symbols)

	for _, sym := range symbols {
		// Unauthorized direct call (even inside unsafe).
		directSrc := fmt.Sprintf("unsafe { %s() }", sym)
		if prep := analyzeMemorySnippet(t, directSrc); !hasDiagCode(prep, "JOSS-MEM-006") {
			t.Errorf("direct call %q: expected JOSS-MEM-006, got %v", directSrc, prep.Diagnostics)
		}

		// Unauthorized indirect reference / wrapper exposure.
		wrapperSrc := fmt.Sprintf("public func expose_%s(): mixed { return %s }\n", sym, sym)
		p := parser.NewParser(parser.NewLexer(wrapperSrc))
		prog := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatalf("parse error for %s: %v", sym, p.Errors())
		}
		ds := Analyze([]SourceUnit{{Path: "app.joss", Program: prog}}, NewEnvironment())
		if !hasCode(ds, "JOSS-MEM-006") {
			t.Errorf("wrapper exposure %q: expected JOSS-MEM-006, got %v", sym, ds)
		}
	}

	members := make([]string, 0, len(internalPrivilegedMembers))
	for member := range internalPrivilegedMembers {
		members = append(members, member)
	}
	sort.Strings(members)

	for _, member := range members {
		for _, src := range []string{
			fmt.Sprintf("unsafe { %s() }", member),
			fmt.Sprintf("mixed $fn = %s", member),
		} {
			if prep := analyzeMemorySnippet(t, src); !hasDiagCode(prep, "JOSS-MEM-006") {
				t.Errorf("member %q: expected JOSS-MEM-006, got %v", src, prep.Diagnostics)
			}
		}
	}

	classes := make([]string, 0, len(internalPrivilegedClasses))
	for cls := range internalPrivilegedClasses {
		classes = append(classes, cls)
	}
	sort.Strings(classes)

	for _, cls := range classes {
		src := fmt.Sprintf("unsafe { var $x = new %s(1) }", cls)
		if prep := analyzeMemorySnippet(t, src); !hasDiagCode(prep, "JOSS-MEM-006") {
			t.Errorf("class %q: expected JOSS-MEM-006, got %v", src, prep.Diagnostics)
		}
	}
}

func TestAuthorizedEmbeddedUnitAllowsRegisteredPrivilegedSymbols(t *testing.T) {
	const src = `
extern "C" library "" {
	public func __joss_gc_allocate(int $size): int;
	public func __joss_timer_enqueue(int $a, int $b): void;
}
public func allocAndTimer(): int {
	unsafe {
		__joss_timer_enqueue(1, 2)
		return __joss_gc_allocate(64)
	}
}
`
	p := parser.NewParser(parser.NewLexer(src))
	prog := p.ParseProgram()
	if len(p.Errors()) != 0 {
		t.Fatal(p.Errors())
	}
	unit := SourceUnit{
		Path:      "<std/runtime/mem.joss>",
		Program:   prog,
		Authority: sourceauth.Embedded("<std/runtime/mem.joss>", prog, true),
	}
	ds := Analyze([]SourceUnit{unit}, NewEnvironment())
	if hasCode(ds, "JOSS-MEM-006") {
		t.Fatalf("authorized embedded unit unexpectedly failed with JOSS-MEM-006: %v", ds)
	}
}

func TestTransitiveDependencyPrivilegeIsolation(t *testing.T) {
	parse := func(path, src string) SourceUnit {
		t.Helper()
		p := parser.NewParser(parser.NewLexer(src))
		u := SourceUnit{Path: path, Program: p.ParseProgram()}
		if len(p.Errors()) != 0 {
			t.Fatalf("%s parse errors: %v", path, p.Errors())
		}
		return u
	}

	app := parse("app.joss", `public func main(): int { return helper() }`)
	dep := parse("dep.joss", `public func helper(): int { unsafe { return __joss_gc_allocate(8) } }`)
	ds := Analyze([]SourceUnit{app, dep}, NewEnvironment())
	if !hasCode(ds, "JOSS-MEM-006") {
		t.Fatalf("expected dependency call to __joss_gc_allocate to fail with JOSS-MEM-006, got %v", ds)
	}

	// Unsafe struct fields and raw pointer expressions must not leak outside unsafe blocks.
	unsafeLib := parse("unsafe_lib.joss", `unsafe {
		struct UnsafeBox {
			explicit *int $ptr
		}
	}`)
	caller := parse("main.joss", `public func useBox(UnsafeBox $box): void {
		var $x = $box->ptr
		print($x)
	}`)
	ds = Analyze([]SourceUnit{unsafeLib, caller}, NewEnvironment())
	if !hasCode(ds, "JOSS-MEM-004") && !hasCode(ds, "JOSS-MEM-006") {
		t.Fatalf("expected raw pointer field read outside unsafe to be rejected, got %v", ds)
	}
}

func TestCompoundAndIndirectPrivilegedRestrictions(t *testing.T) {
	for _, tc := range []struct {
		name, src, code string
	}{
		{"array_raw_ptr_outside_unsafe", `public func f(): void { explicit array<*int> $a = [] }`, "JOSS-MEM-004"},
		{"map_raw_ptr_outside_unsafe", `public func f(): void { explicit map<string, *int> $m = {} }`, "JOSS-MEM-004"},
		{"own_raw_ptr_outside_unsafe", `public func f(): void { own<*int> $o = 0 }`, "JOSS-MEM-004"},
		{"indirect_ternary_extern", "extern \"C\" library \"sample\" { public func probe(): int; }\npublic func f(bool $c): int { unsafe { return ($c ? probe : probe)() } }", "JOSS-MEM-004"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if prep := analyzeMemorySnippet(t, tc.src); !hasDiagCode(prep, tc.code) {
				t.Fatalf("expected %s, got %v", tc.code, prep.Diagnostics)
			}
		})
	}
}
