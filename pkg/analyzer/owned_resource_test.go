package analyzer

import "testing"

func TestOwnerTransfers(t *testing.T) {
	const header = `
public class Resource {
    public func free(): void {}
    public func value(): int { return 42 }
}
public func consume(own<Resource> $item): int { return $item->value() }
public func create(): own<Resource> {
    own<Resource> $r = new Resource()
    return move $r
}
public func work(): void {
    own<Resource> $a = new Resource()
`
	for _, tc := range []struct{ body, code string }{
		{"own<Resource> $b = move $a; int $v = $b->value()", ""},
		{"int $v = consume(move $a)", ""},
		{"own<Resource> $b = create()", ""},
		{"int $v = consume(move $a); int $n = $a->value()", "JOSS-MEM-001"},
		{"$a->free()", "JOSS-MEM-002"},
		{"mixed $copy = $a", "JOSS-MEM-003"},
		{"var $copy = move $a", "JOSS-MEM-003"},
		{"own<Resource> $copy = $a", "JOSS-MEM-003"},
		{"$a = new Resource()", "JOSS-MEM-003"},
		{"var $items = [$a]", "JOSS-MEM-003"},
		{"int $v = consume($a)", "JOSS-MEM-003"},
		{"create()", "JOSS-MEM-003"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			p := analyzeMemorySnippet(t, header+tc.body+"\n}")
			if tc.code == "" && p.HasErrors() || tc.code != "" && !hasDiagCode(p, tc.code) {
				t.Fatalf("expected %q, got %v", tc.code, p.Diagnostics)
			}
		})
	}
}
func TestMutableLoanExclusivity(t *testing.T) {
	for _, body := range []string{"var $q = &$x", "$x = 9", "$x++", "var $q = $p", "mixed $q = $p"} {
		p := analyzeMemorySnippet(t, "public func f(): void { int $x = 1; unsafe { explicit *int $p = &$x; "+body+" } }")
		if !hasDiagCode(p, "JOSS-MEM-003") {
			t.Errorf("%s: %v", body, p.Diagnostics)
		}
	}
}

func TestRegionOwnerLifetime(t *testing.T) {
	const header = `public class ArenaHandle {}
 public class JossRegion {
    public func allocChecked(int $size): ArenaHandle { return new ArenaHandle() }
    public func free(): void {}
    public func readWord(ArenaHandle $h,int $offset): int { return 0 }
 }
 public func accept(mixed $value): void {}
 public func f(): mixed {
    mixed $outside = null
    region $r(16) {
        ArenaHandle $h = $r->allocChecked(8)
 `
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{"return $r->readWord($h,0)", true},
		{"return $h", false},
		{"$outside = $h", false},
		{"return $r->allocChecked(4)", false},
		{"accept($h)", false},
		{"accept($r)", false},
		{"var $other = $r", false},
		{"var $capture = func(): int { return $r->readWord($h,0) }", false},
		{"$r->free()", false},
		{"region $inner(8) { print($inner->readWord($h,0)) }", false},
	} {
		t.Run(tc.body, func(t *testing.T) {
			p := analyzeMemorySnippet(t, header+tc.body+"\n }\n return $outside }")
			if tc.valid && p.HasErrors() || !tc.valid && !hasDiagCode(p, "JOSS-MEM-003") {
				t.Fatal(p.Diagnostics)
			}
		})
	}
}

func TestTypedViewContracts(t *testing.T) {
	const header = `public class JossIntView { public func get(int $idx): int { return 0 } }
 public func f(slice<int> $numbers): void { `
	for _, tc := range []struct{ body, code string }{
		{"int $ok = $numbers[0]", ""},
		{"$numbers[1] = 2", "JOSS-TYPE-001"},
		{"int $bad = $numbers[\"1\"]", "JOSS-TYPE-006"},
		{"slice<u8> $bad = $numbers", "JOSS-TYPE-002"},
		{"slice<string> $bad", "JOSS-TYPE-002"},
	} {
		p := analyzeMemorySnippet(t, header+tc.body+" }")
		if tc.code == "" && p.HasErrors() || tc.code != "" && !hasDiagCode(p, tc.code) {
			t.Fatalf("%s: %v", tc.body, p.Diagnostics)
		}
	}
}

func TestSharedAndExclusiveBorrowRules(t *testing.T) {
	const header = `
public class JossIntView {
    public func Init(array<int> $owner, int $start, int $length): void {}
    public func get(int $idx): int { return 0 }
    public func subview(int $start, int $length): JossIntView { return new JossIntView([], 0, 0) }
}
public func array_push(array<int> $arr, int $val): void {}
public func mutate(ref array<int> $arr): void {}
`
	for _, tc := range []struct {
		name string
		body string
		code string
	}{
		{
			name: "multiple_shared_readers_allowed",
			body: `array<int> $values = [1, 2, 3]
slice<int> $a = new JossIntView($values, 0, 2)
slice<int> $b = new JossIntView($values, 1, 2)
slice<int> $c = $a->subview(0, 1)
print($a->get(0) + $b->get(0) + $c->get(0))`,
			code: "",
		},
		{
			name: "reject_reassignment_while_view_borrowed",
			body: `array<int> $values = [1, 2, 3]
slice<int> $v = new JossIntView($values, 0, 2)
$values = [9]
print($v->get(0))`,
			code: "JOSS-MEM-003",
		},
		{
			name: "reject_element_write_while_view_borrowed",
			body: `array<int> $values = [1, 2, 3]
slice<int> $v = new JossIntView($values, 0, 2)
$values[0] = 99
print($v->get(0))`,
			code: "JOSS-MEM-003",
		},
		{
			name: "reject_array_push_while_view_borrowed",
			body: `array<int> $values = [1, 2, 3]
slice<int> $v = new JossIntView($values, 0, 2)
array_push($values, 4)
print($v->get(0))`,
			code: "JOSS-MEM-003",
		},
		{
			name: "reject_exclusive_ref_while_view_borrowed",
			body: `array<int> $values = [1, 2, 3]
slice<int> $v = new JossIntView($values, 0, 2)
mutate(ref $values)
print($v->get(0))`,
			code: "JOSS-MEM-003",
		},
		{
			name: "reject_shared_view_while_exclusive_pointer_active",
			body: `array<int> $values = [1, 2, 3]
unsafe {
    explicit *array<int> $p = &$values
    slice<int> $v = new JossIntView($values, 0, 2)
    print($v->get(0))
}`,
			code: "JOSS-MEM-003",
		},
		{
			name: "mutation_allowed_after_view_block_ends",
			body: `array<int> $values = [1, 2, 3]
{
    slice<int> $v = new JossIntView($values, 0, 2)
    print($v->get(0))
}
array_push($values, 4)
$values[0] = 99`,
			code: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := analyzeMemorySnippet(t, header+"public func f(): void {\n"+tc.body+"\n}")
			if tc.code == "" && p.HasErrors() || tc.code != "" && !hasDiagCode(p, tc.code) {
				t.Fatalf("expected %q, got %v", tc.code, p.Diagnostics)
			}
		})
	}
}
