package analyzer

import (
	"strings"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func analyzeMemorySnippet(t *testing.T, src string) *PreparedProgram {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(src))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 {
		t.Fatalf("unexpected parse errors: %v", p.Errors())
	}
	return PrepareProgram([]SourceUnit{{Path: "mem_test.joss", Program: prog}}, Environment{})
}

func hasDiagCode(prep *PreparedProgram, code string) bool {
	for _, d := range prep.Diagnostics {
		if d.Code == code {
			return true
		}
	}
	return false
}

func TestMemorySafetyDiagnostics(t *testing.T) {
	t.Run("JOSS-MEM-001_use_after_move", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	own<int> $a = 10
	var $b = move $a
	print($a)
	print($b)
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-001") {
			t.Fatalf("expected JOSS-MEM-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("JOSS-MEM-002_double_move", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	own<int> $a = 10
	var $b = move $a
	var $c = move $a
	print($b)
	print($c)
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-002") {
			t.Fatalf("expected JOSS-MEM-002, got %v", prep.Diagnostics)
		}
	})

	t.Run("branch_ownership", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
			code string
		}{
			{"conditional_move", "($cond) ? { var $b = move $a }; print($a)", "JOSS-MEM-001"},
			{"independent_moves", "($cond) ? { var $b = move $a } : { var $c = move $a }", ""},
			{"guard_returns", "guard ($cond) : { var $b = move $a; return }\nprint($a)", ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				source := "public func f(bool $cond): void { own<int> $a = 10; " + tc.body + " }"
				prep := analyzeMemorySnippet(t, source)
				if tc.code != "" && !hasDiagCode(prep, tc.code) {
					t.Fatalf("expected %s, got %v", tc.code, prep.Diagnostics)
				}
				if tc.code == "" && (hasDiagCode(prep, "JOSS-MEM-001") || hasDiagCode(prep, "JOSS-MEM-002")) {
					t.Fatalf("unexpected ownership error: %v", prep.Diagnostics)
				}
			})
		}
	})

	t.Run("JOSS-MEM-003_region_escape", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): *int {
	region $arena(4096) {
		int $x = 5
		unsafe {
			return &$x
		}
	}
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-003") {
			t.Fatalf("expected JOSS-MEM-003, got %v", prep.Diagnostics)
		}
	})

	t.Run("JOSS-MEM-003_region_escape_through_local", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): *int {
	region $arena(4096) {
		int $x = 5
		unsafe {
			explicit *int $p = &$x
			return $p
		}
	}
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-003") {
			t.Fatalf("expected indirect JOSS-MEM-003, got %v", prep.Diagnostics)
		}
	})

	t.Run("JOSS-MEM-003_region_escape_to_outer_binding", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	explicit *int $outside = 0
	region $arena(4096) {
		int $x = 5
		unsafe {
			$outside = &$x
		}
	}
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-003") {
			t.Fatalf("expected outer-binding JOSS-MEM-003, got %v", prep.Diagnostics)
		}
	})

	t.Run("JOSS-MEM-004_pointer_outside_unsafe", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	int $x = 5
	*int $p = &$x
	print(*$p)
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-004") {
			t.Fatalf("expected JOSS-MEM-004, got %v", prep.Diagnostics)
		}
	})

	t.Run("JOSS-MEM-003_region_container_escape", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(bool $cond): array<mixed> {
	array<mixed> $outside = []
	region $arena(4096) {
		int $x = 5
		unsafe {
			($cond) ? { $outside [] = &$x }
			return [&$x]
		}
	}
	return $outside
}
`)
		if got := countCode(prep.Diagnostics, "JOSS-MEM-003"); got != 2 {
			t.Fatalf("expected two region escape diagnostics, got %d: %v", got, prep.Diagnostics)
		}
	})

	t.Run("JOSS-MEM-005_fixed_width_requires_explicit", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	u8 $b = 65
	print($b)
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-005") {
			t.Fatalf("expected JOSS-MEM-005, got %v", prep.Diagnostics)
		}
	})

	t.Run("valid_explicit_unsafe_region", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	region $arena(4096) {
		explicit u8 $b = 65
		unsafe {
			explicit *u8 $p = &$b;
			(*$p) = 66
		}
	}
}
`)
		for _, d := range prep.Diagnostics {
			if strings.HasPrefix(d.Code, "JOSS-MEM-") {
				t.Fatalf("unexpected JOSS-MEM diagnostic: %v", d)
			}
		}
	})
}

func TestMemoryLifetimeAcrossBoundaries(t *testing.T) {
	for _, tc := range []struct{ body, code string }{
		{"unsafe { int $x = 1; return &$x }", "JOSS-MEM-003"},
		{"unsafe { int $x = 1; explicit *int $p = &$x; return *$p }", ""},
		{"unsafe { int $x = 1; var $p = &$x; var $f = func(): int { unsafe { return *$p } } }", "JOSS-MEM-003"},
		{"unsafe { int $x = 1; throw &$x }", "JOSS-MEM-003"},
		{"own<int> $o = 4; defer { print($o) }\nvar $v = move $o", "JOSS-MEM-001"},
		{"own<int> $o = 4; try { var $v = move $o } catch ($err) { print($o) }", "JOSS-MEM-001"},
		{"unsafe { mixed $n = 4096; explicit *int $p = $n }", "JOSS-TYPE-002"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			p := analyzeMemorySnippet(t, "public func f(): mixed { "+tc.body+"\nreturn 0 }")
			if tc.code != "" && !hasDiagCode(p, tc.code) || tc.code == "" && p.HasErrors() {
				t.Fatalf("want %q, got %v", tc.code, p.Diagnostics)
			}
		})
	}
}

func TestLoopOwnershipAndBorrowChecker(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		code string
	}{
		{
			name: "while_moves_outer_owner_repeats",
			src:  "public func f(bool $c): void { own<int> $r = 1; while ($c) { var $v = move $r; print($v) } }",
			code: "JOSS-MEM-002",
		},
		{
			name: "while_moves_outer_owner_with_break",
			src:  "public func f(bool $c): void { own<int> $r = 1; while ($c) { ($c) ? { var $v = move $r; print($v); break } } }",
			code: "",
		},
		{
			name: "foreach_moves_outer_owner",
			src:  "public func f(array<int> $items): void { own<int> $r = 1; foreach ($items as $x) { var $v = move $r; print($v) } }",
			code: "JOSS-MEM-002",
		},
		{
			name: "dowhile_moves_outer_owner",
			src:  "public func f(bool $c): void { own<int> $r = 1; do { var $v = move $r; print($v) } while ($c) }",
			code: "JOSS-MEM-002",
		},
		{
			name: "async_rejects_outer_owner_capture",
			src:  "public func f(): void { own<int> $r = 1; var $t = async { print($r) }; print($t) }",
			code: "JOSS-MEM-003",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := analyzeMemorySnippet(t, tc.src)
			if tc.code != "" && !hasDiagCode(p, tc.code) {
				t.Fatalf("expected %s, got %v", tc.code, p.Diagnostics)
			}
			if tc.code == "" && p.HasErrors() {
				t.Fatalf("unexpected diagnostics: %v", p.Diagnostics)
			}
		})
	}
}

func TestCheckedByteViewPrimitivesRequireTrustedModule(t *testing.T) {
	for _, name := range []string{"__joss_view_load", "__joss_view_copy", "__joss_checked_view_load", "__joss_checked_view_copy"} {
		prep := analyzeMemorySnippet(t, `public func bad(): void { `+name+`("a", 42) }`)
		if !hasDiagCode(prep, "JOSS-MEM-006") {
			t.Errorf("%s allowed: %v", name, prep.Diagnostics)
		}
	}
}

func TestGoTaskSendSafety(t *testing.T) {
	t.Run("rejects_ref_capture", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func worker(int $v): void {
	print($v)
}
public func f(ref int $x): void {
	go worker($x)
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-SEND-001") {
			t.Fatalf("expected JOSS-MEM-SEND-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("rejects_ref_expression_in_go", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func takeRef(ref int $v): void {
	print($v)
}
public func f(): void {
	int $x = 10
	go takeRef(ref $x)
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-SEND-001") {
			t.Fatalf("expected JOSS-MEM-SEND-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("rejects_loan_source_capture", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	int $x = 10
	unsafe {
		var $p = &$x
		go {
			print($p)
		}
	}
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-SEND-001") {
			t.Fatalf("expected JOSS-MEM-SEND-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("rejects_shared_loan_source_capture", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	string $buf = "abc"
	var $view = new JossByteView($buf, 0, 1)
	go {
		print($view)
	}
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-SEND-001") {
			t.Fatalf("expected JOSS-MEM-SEND-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("rejects_shared_loan_source_even_with_move", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func consumeAny(mixed $v): void {
	print($v)
}
public func f(): void {
	string $buf = "abc"
	var $view = new JossByteView($buf, 0, 1)
	go consumeAny(move $view)
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-SEND-001") {
			t.Fatalf("expected JOSS-MEM-SEND-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("rejects_raw_pointer_capture_and_usage_even_in_unsafe", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	int $x = 7
	unsafe {
		explicit *int $p = &$x
		go {
			unsafe {
				print(*$p)
			}
		}
	}
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-SEND-001") {
			t.Fatalf("expected JOSS-MEM-SEND-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("rejects_raw_pointer_param_capture", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(explicit *int $p): void {
	go {
		print($p)
	}
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-SEND-001") {
			t.Fatalf("expected JOSS-MEM-SEND-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("rejects_raw_pointer_declared_inside_go_unsafe", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	go {
		unsafe {
			int $x = 7
			explicit *int $p = &$x
			print(*$p)
		}
	}
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-SEND-001") {
			t.Fatalf("expected JOSS-MEM-SEND-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("rejects_own_capture_without_move", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	own<int> $owner = 42
	go {
		print($owner)
	}
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-SEND-001") {
			t.Fatalf("expected JOSS-MEM-SEND-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("allows_explicit_move_of_own_into_go", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func consume(own<int> $value): void {
	print($value)
}
public func f(): void {
	own<int> $owner = 42
	go consume(move $owner)
}
`)
		for _, d := range prep.Diagnostics {
			if strings.HasPrefix(d.Code, "JOSS-MEM-") {
				t.Fatalf("unexpected JOSS-MEM diagnostic: %v", d)
			}
		}
	})

	t.Run("rejects_use_after_move_into_go", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func consume(own<int> $value): void {
	print($value)
}
public func f(): void {
	own<int> $owner = 42
	go consume(move $owner)
	print($owner)
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-001") {
			t.Fatalf("expected JOSS-MEM-001, got %v", prep.Diagnostics)
		}
	})

	t.Run("rejects_double_move_after_go", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func consume(own<int> $value): void {
	print($value)
}
public func f(): void {
	own<int> $owner = 42
	go consume(move $owner)
	var $b = move $owner
	print($b)
}
`)
		if !hasDiagCode(prep, "JOSS-MEM-002") {
			t.Fatalf("expected JOSS-MEM-002, got %v", prep.Diagnostics)
		}
	})

	t.Run("allows_plain_go_block_and_call", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func fn(int $n): void {
	print($n)
}
public func f(): void {
	go {
		print(1)
	}
	go fn(42)
}
`)
		for _, d := range prep.Diagnostics {
			if strings.HasPrefix(d.Code, "JOSS-MEM-") {
				t.Fatalf("unexpected JOSS-MEM diagnostic: %v", d)
			}
		}
	})
}

func TestAnalyzer_OwnershipFieldMovesAndLifetimeEscape(t *testing.T) {
	assertNoMemDiag := func(t *testing.T, prep *PreparedProgram) {
		t.Helper()
		for _, d := range prep.Diagnostics {
			if strings.HasPrefix(d.Code, "JOSS-MEM-") {
				t.Fatalf("unexpected JOSS-MEM diagnostic: %v", d)
			}
		}
	}
	assertDiagWithLine := func(t *testing.T, prep *PreparedProgram, code, wantLine string) {
		t.Helper()
		for _, d := range prep.Diagnostics {
			if d.Code == code {
				if wantLine != "" && !strings.Contains(d.Message, wantLine) {
					t.Fatalf("expected %s message to mention line %s, got %q", code, wantLine, d.Message)
				}
				return
			}
		}
		t.Fatalf("expected %s, got %v", code, prep.Diagnostics)
	}

	const pairDecl = `public class Pair {
	public int $a = 1
	public int $b = 2
	public func free(): void {}
}
`

	t.Run("field_move_use_after_move_reports_line", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, pairDecl+`public func f(): void {
	own<Pair> $obj = new Pair()
	var $x = move $obj->a
	print($obj->a)
	print($x)
}
`)
		assertDiagWithLine(t, prep, "JOSS-MEM-001", "8")
	})

	t.Run("field_move_double_move_reports_line", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, pairDecl+`public func f(): void {
	own<Pair> $obj = new Pair()
	var $x = move $obj->a
	var $y = move $obj->a
	print($x)
	print($y)
}
`)
		assertDiagWithLine(t, prep, "JOSS-MEM-002", "8")
	})

	t.Run("field_move_sibling_field_read_allowed", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, pairDecl+`public func f(): void {
	own<Pair> $obj = new Pair()
	var $x = move $obj->a
	print($obj->b)
	print($x)
}
`)
		assertNoMemDiag(t, prep)
	})

	t.Run("field_move_reinit_allows_read", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, pairDecl+`public func f(): void {
	own<Pair> $obj = new Pair()
	var $x = move $obj->a
	$obj->a = 99
	print($obj->a)
	print($x)
}
`)
		assertNoMemDiag(t, prep)
	})

	t.Run("field_move_self_assign_rejected", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, pairDecl+`public func f(): void {
	own<Pair> $obj = new Pair()
	var $x = move $obj->a
	$obj->a = $obj->a
	print($x)
}
`)
		assertDiagWithLine(t, prep, "JOSS-MEM-001", "8")
	})

	t.Run("field_move_whole_object_use_rejected", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, pairDecl+`public func f(): void {
	own<Pair> $obj = new Pair()
	var $x = move $obj->a
	print($obj)
	print($x)
}
`)
		assertDiagWithLine(t, prep, "JOSS-MEM-001", "8")
	})

	t.Run("field_move_in_loop_without_break_rejected", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, pairDecl+`public func f(bool $cond): void {
	own<Pair> $obj = new Pair()
	while ($cond) {
		var $x = move $obj->a
		print($x)
	}
}
`)
		assertDiagWithLine(t, prep, "JOSS-MEM-002", "9")
	})

	t.Run("lifetime_escape_return_byte_view_of_local", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): mixed {
	string $local = "abc"
	return new JossByteView($local, 0, 1)
}
`)
		assertDiagWithLine(t, prep, "JOSS-MEM-LIFE-001", "$local")
	})

	t.Run("lifetime_escape_return_int_view_of_local", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): mixed {
	array<int> $local = [1, 2, 3]
	return new JossIntView($local, 0, 1)
}
`)
		assertDiagWithLine(t, prep, "JOSS-MEM-LIFE-001", "$local")
	})

	t.Run("lifetime_escape_return_chained_subview_of_local", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): mixed {
	string $local = "abcd"
	var $view = new JossByteView($local, 0, 3)
	return $view->subview(1, 1)
}
`)
		assertDiagWithLine(t, prep, "JOSS-MEM-LIFE-001", "$local")
	})

	t.Run("lifetime_escape_assign_inner_local_view_to_outer_var", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(bool $cond): void {
	mixed $outer = null
	($cond) ? {
		string $inner = "abc"
		$outer = new JossByteView($inner, 0, 1)
	}
	print($outer)
}
`)
		assertDiagWithLine(t, prep, "JOSS-MEM-LIFE-001", "$inner")
	})

	t.Run("lifetime_valid_return_view_of_param", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(string $param): mixed {
	return new JossByteView($param, 0, 1)
}
`)
		assertNoMemDiag(t, prep)
	})

	t.Run("lifetime_valid_use_view_inside_block_and_return_copy", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): string {
	string $local = "abc"
	var $view = new JossByteView($local, 0, 1)
	print($view)
	return $local
}
`)
		assertNoMemDiag(t, prep)
	})

	t.Run("shared_loan_blocks_mutating_methods_and_move", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			src  string
		}{
			{
				name: "writeU8",
				src: `public func f(): void {
	string $buf = "abc"
	var $view = new JossByteView($buf, 0, 1)
	$buf->writeU8(1)
	print($view)
}`,
			},
			{
				name: "appendByte",
				src: `public func f(): void {
	string $buf = "abc"
	var $view = new JossByteView($buf, 0, 1)
	$buf->appendByte(1)
	print($view)
}`,
			},
			{
				name: "move_owner",
				src: `public func f(): void {
	own<string> $buf = "abc"
	var $view = new JossByteView($buf, 0, 1)
	var $moved = move $buf
	print($view)
	print($moved)
}`,
			},
			{
				name: "mutating_builtin_array_push",
				src: `public func f(): void {
	array<int> $arr = [1, 2]
	var $view = new JossIntView($arr, 0, 1)
	array_push($arr, 3)
	print($view)
}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				prep := analyzeMemorySnippet(t, tc.src)
				assertDiagWithLine(t, prep, "JOSS-MEM-003", "")
			})
		}
	})

	t.Run("shared_loan_allows_mutation_after_inner_block_closes", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(bool $cond): void {
	string $buf = "abc"
	($cond) ? {
		var $view = new JossByteView($buf, 0, 1)
		print($view)
	}
	$buf->writeU8(1)
}
`)
		assertNoMemDiag(t, prep)
	})

	t.Run("manual_resource_early_exits", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			src  string
			code string
		}{
			{
				name: "conditional_return_without_defer",
				src: `public func f(bool $cond): void {
	var $b = new ByteBuffer(8)
	($cond) ? { return }
	$b->free()
}`,
				code: "JOSS-MEM-010",
			},
			{
				name: "conditional_throw_without_defer",
				src: `public func f(bool $cond): void {
	var $b = new ByteBuffer(8)
	($cond) ? { throw "err" }
	$b->free()
}`,
				code: "JOSS-MEM-010",
			},
			{
				name: "conditional_break_without_defer",
				src: `public func f(bool $cond): void {
	while ($cond) {
		var $b = new ByteBuffer(8)
		($cond) ? { break }
		$b->free()
	}
}`,
				code: "JOSS-MEM-010",
			},
			{
				name: "conditional_continue_without_defer",
				src: `public func f(bool $cond): void {
	while ($cond) {
		var $b = new ByteBuffer(8)
		($cond) ? { continue }
		$b->free()
	}
}`,
				code: "JOSS-MEM-010",
			},
			{
				name: "defer_after_break_does_not_protect",
				src: `public func f(bool $cond): void {
	while ($cond) {
		var $b = new ByteBuffer(8)
		break
		defer { $b->free() }
	}
}`,
				code: "JOSS-MEM-008",
			},
			{
				name: "defer_after_continue_does_not_protect",
				src: `public func f(bool $cond): void {
	while ($cond) {
		var $b = new ByteBuffer(8)
		continue
		defer { $b->free() }
	}
}`,
				code: "JOSS-MEM-008",
			},
			{
				name: "guard_continue_in_loop_without_defer",
				src: `public func f(bool $cond): void {
	while ($cond) {
		var $b = new ByteBuffer(8)
		guard ($cond) : { continue }
		$b->free()
	}
}`,
				code: "JOSS-MEM-010",
			},
			{
				name: "defer_before_return_and_throw_ok",
				src: `public func f(bool $cond): void {
	var $b = new ByteBuffer(8)
	defer { $b->free() }
	($cond) ? { return }
	($cond) ? { throw "err" }
}`,
				code: "",
			},
			{
				name: "defer_before_break_and_continue_ok",
				src: `public func f(bool $cond): void {
	while ($cond) {
		var $b = new ByteBuffer(8)
		defer { $b->free() }
		($cond) ? { break }
		($cond) ? { continue }
	}
}`,
				code: "",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				prep := analyzeMemorySnippet(t, tc.src)
				if tc.code == "" {
					assertNoMemDiag(t, prep)
					return
				}
				assertDiagWithLine(t, prep, tc.code, "")
			})
		}
	})
}

func TestAnalyzer_CheckedUnsafeKeepsBorrowRules(t *testing.T) {
	assertNoMemDiag := func(t *testing.T, prep *PreparedProgram) {
		t.Helper()
		for _, d := range prep.Diagnostics {
			if strings.HasPrefix(d.Code, "JOSS-MEM-") {
				t.Fatalf("unexpected JOSS-MEM diagnostic: %v", d)
			}
		}
	}
	assertCodes := func(t *testing.T, prep *PreparedProgram, codes ...string) {
		t.Helper()
		for _, code := range codes {
			if !hasDiagCode(prep, code) {
				t.Fatalf("expected %s, got %v", code, prep.Diagnostics)
			}
		}
	}

	t.Run("use_after_move_in_unsafe", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	unsafe {
		own<int> $a = 10
		var $b = move $a
		print($a)
		print($b)
	}
}
`)
		assertCodes(t, prep, "JOSS-MEM-001")
	})

	t.Run("double_move_in_unsafe", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	unsafe {
		own<int> $a = 10
		var $b = move $a
		var $c = move $a
		print($b)
		print($c)
	}
}
`)
		assertCodes(t, prep, "JOSS-MEM-002")
	})

	t.Run("use_after_free_in_unsafe", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	unsafe {
		var $b = new ByteBuffer(8)
		$b->free()
		$b->appendByte(1)
	}
}
`)
		assertCodes(t, prep, "JOSS-MEM-009")
	})

	t.Run("double_free_in_unsafe", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	unsafe {
		var $p = JossOS::allocRaw(16)
		JossOS::freeRaw($p)
		JossOS::freeRaw($p)
	}
}
`)
		assertCodes(t, prep, "JOSS-MEM-009")
	})

	t.Run("mutable_borrow_conflict_in_unsafe", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		$x = 2
		print(*$p)
	}
}
`)
		assertCodes(t, prep, "JOSS-MEM-003")
	})

	t.Run("null_pointer_deref_null_literal", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	unsafe {
		explicit *int $p = null
		print(*$p)
	}
}
`)
		assertCodes(t, prep, "JOSS-MEM-011")
	})

	t.Run("null_pointer_deref_zero_literal", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): void {
	unsafe {
		explicit *int $p = 0
		print(*$p)
	}
}
`)
		assertCodes(t, prep, "JOSS-MEM-011")
	})

	t.Run("non_null_refinement_guard", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): int {
	unsafe {
		explicit *int $p = null
		guard ($p != 0) : { return 0 }
		return *$p
	}
}
`)
		assertNoMemDiag(t, prep)
	})

	t.Run("non_null_refinement_ternary", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): int {
	unsafe {
		explicit *int $p = null
		return ($p != 0) ? (*$p) : 0
	}
}
`)
		assertNoMemDiag(t, prep)
	})

	for _, tc := range []struct {
		name  string
		src   string
		codes []string
	}{
		{
			name: "escape_return",
			src: `
public func f(): mixed {
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		return $p
	}
}
`,
			codes: []string{"JOSS-MEM-UNSAFE-001"},
		},
		{
			name: "escape_throw",
			src: `
public func f(): void {
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		throw $p
	}
}
`,
			codes: []string{"JOSS-MEM-UNSAFE-001"},
		},
		{
			name: "escape_static_property",
			src: `
public class Box {
	public static mixed $saved = null
}
public func f(): void {
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		Box::$saved = $p
	}
}
`,
			codes: []string{"JOSS-MEM-UNSAFE-001"},
		},
		{
			name: "escape_object_field",
			src: `
public class Box {
	public mixed $saved = null
}
public func f(Box $obj): void {
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		$obj->saved = $p
	}
}
`,
			codes: []string{"JOSS-MEM-UNSAFE-001"},
		},
		{
			name: "escape_container",
			src: `
public func f(): void {
	array<mixed> $arr = []
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		$arr[] = $p
	}
	print($arr)
}
`,
			codes: []string{"JOSS-MEM-UNSAFE-001"},
		},
		{
			name: "escape_outer_variable",
			src: `
public func f(): void {
	mixed $outer = null
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		$outer = $p
	}
	print($outer)
}
`,
			codes: []string{"JOSS-MEM-UNSAFE-001"},
		},
		{
			name: "escape_closure_capture",
			src: `
public func f(): void {
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		var $fn = func(): int {
			unsafe {
				return *$p
			}
		}
		print($fn)
	}
}
`,
			codes: []string{"JOSS-MEM-UNSAFE-001"},
		},
		{
			name: "escape_go_task_capture",
			src: `
public func f(): void {
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		go {
			unsafe {
				print(*$p)
			}
		}
	}
}
`,
			codes: []string{"JOSS-MEM-UNSAFE-001", "JOSS-MEM-SEND-001"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prep := analyzeMemorySnippet(t, tc.src)
			assertCodes(t, prep, tc.codes...)
		})
	}

	t.Run("valid_local_unsafe_load_store", func(t *testing.T) {
		prep := analyzeMemorySnippet(t, `
public func f(): int {
	unsafe {
		int $x = 1
		explicit *int $p = &$x
		(*$p) = 42
		return *$p
	}
}
`)
		assertNoMemDiag(t, prep)
	})
}
