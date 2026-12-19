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
