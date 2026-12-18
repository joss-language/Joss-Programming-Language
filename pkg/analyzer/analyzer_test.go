package analyzer

import (
	"github.com/jossecurity/joss/internal/sourceauth"
	"testing"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

func analyzeSource(t *testing.T, source string, environment Environment) []diagnostics.Diagnostic {
	t.Helper()
	p := parser.NewParser(parser.NewLexer(source))
	program := p.ParseProgram()
	if errors := p.Errors(); len(errors) > 0 {
		t.Fatalf("parse errors: %v", errors)
	}
	return Analyze([]SourceUnit{{Path: "test.joss", Program: program}}, environment)
}

func hasCode(items []diagnostics.Diagnostic, code string) bool {
	for _, item := range items {
		if item.Code == code {
			return true
		}
	}
	return false
}

func countCode(items []diagnostics.Diagnostic, code string) int {
	count := 0
	for _, item := range items {
		if item.Code == code {
			count++
		}
	}
	return count
}

func TestEmptyProducesBool(t *testing.T) {
	items := analyzeSource(t, `bool $zero = empty(-0.0)
bool $text = empty("0")
bool $absent = empty($undefined)
int $wrong = empty([1])`, NewEnvironment())
	if countCode(items, "JOSS-TYPE-002") != 1 {
		t.Fatalf("expected only the int initializer to reject bool, got %v", items)
	}
}

func TestInferredVariableKeepsFirstConcreteType(t *testing.T) {
	items := analyzeSource(t, `$age = 20
$age = 30
$age = "twenty"`, NewEnvironment())
	if !hasCode(items, "JOSS-TYPE-001") {
		t.Fatalf("expected inferred assignment error, got %#v", items)
	}
}

func TestExplicitDynamicVariableMayChangeType(t *testing.T) {
	items := analyzeSource(t, `let $value = 20
$value = "twenty"
echo $value`, NewEnvironment())
	if hasCode(items, "JOSS-TYPE-001") || hasCode(items, "JOSS-TYPE-002") {
		t.Fatalf("mixed variable should stay dynamic, got %#v", items)
	}
}

func TestVarDeclarationInfersAndTypedDeclarationChecks(t *testing.T) {
	items := analyzeSource(t, `var $age = 20
$age = "twenty"
string $name = 42`, NewEnvironment())
	if !hasCode(items, "JOSS-TYPE-001") || !hasCode(items, "JOSS-TYPE-002") {
		t.Fatalf("expected assignment and initializer diagnostics, got %#v", items)
	}
}

func TestModernDeclarationMigrationDiagnostics(t *testing.T) {
	environment := NewEnvironment()
	items := analyzeSource(t, `$implicit = 2
echo $implicit`, environment)
	if !hasCode(items, "JOSS-SYM-001") {
		t.Fatalf("expected JOSS-SYM-001 for undeclared variable, got %#v", items)
	}
}

func TestNullIsTheOnlyAbsenceLiteral(t *testing.T) {
	valid := analyzeSource(t, `public func absent(): int? { return null }`, NewEnvironment())
	if len(valid) != 0 {
		t.Fatalf("nullable return rejected: %#v", valid)
	}

	invalid := analyzeSource(t, `public func absent(): int? { return nil }`, NewEnvironment())
	if !hasCode(invalid, "JOSS-SYM-001") {
		t.Fatalf("expected undefined symbol for nil, got %#v", invalid)
	}

	invalidType := analyzeSource(t, `public func absent(): nil { return null }`, NewEnvironment())
	if !hasCode(invalidType, "JOSS-TYPE-009") {
		t.Fatalf("expected unknown type for nil, got %#v", invalidType)
	}
}

func TestNamedCallableReturnContractAndVoid(t *testing.T) {
	environment := NewEnvironment()
	environment.MigrationWarnings = true
	missing := analyzeSource(t, `public func oldStyle() { return; }`, environment)
	if !hasCode(missing, "JOSS-TYPE-014") {
		t.Fatalf("expected omitted return warning, got %#v", missing)
	}

	valid := analyzeSource(t, `public func save(): void { return; }`, NewEnvironment())
	if hasCode(valid, "JOSS-TYPE-008") || hasCode(valid, "JOSS-TYPE-010") || hasCode(valid, "JOSS-TYPE-009") {
		t.Fatalf("valid void callable produced diagnostics: %#v", valid)
	}

	invalid := analyzeSource(t, `public func save(): void { return 10; }`, NewEnvironment())
	if !hasCode(invalid, "JOSS-TYPE-008") {
		t.Fatalf("expected value-return-from-void error, got %#v", invalid)
	}
}

func TestClosureInfersCallableReturnAndChecksArguments(t *testing.T) {
	items := analyzeSource(t, `var $format = func(User $user) { return $user }
User $user = new User()
User $same = $format($user)`, Environment{Classes: map[string]Class{"User": {Name: "User", Methods: map[string]Callable{}, Fields: map[string]Field{}}}, Builtins: map[string]Callable{}, Interfaces: map[string]Interface{}, Enums: map[string]Enum{}, Globals: map[string]typesystem.Type{}})
	for _, code := range []string{"JOSS-TYPE-002", "JOSS-TYPE-003", "JOSS-SYM-003"} {
		if hasCode(items, code) {
			t.Fatalf("closure contract produced %s: %#v", code, items)
		}
	}
}

func TestTypedNumericStringLiteralUsesRuntimeCoercionPolicy(t *testing.T) {
	items := analyzeSource(t, `int $age = "20"
echo $age`, NewEnvironment())
	if hasCode(items, "JOSS-TYPE-002") {
		t.Fatalf("lossless numeric string should be accepted consistently: %#v", items)
	}
}

func TestCallableScopesDoNotLeak(t *testing.T) {
	items := analyzeSource(t, `public class Example {
  public func first(mixed $value) { var $local = $value echo $local }
  public func second(mixed $value) { var $local = $value echo $local }
}`, NewEnvironment())
	if hasCode(items, "JOSS-SYM-002") || hasCode(items, "JOSS-SYM-001") {
		t.Fatalf("method-local symbols leaked across scopes: %#v", items)
	}
}

func TestTypedFunctionArgumentsAndArity(t *testing.T) {
	items := analyzeSource(t, `public func add(int $a, int $b) { return $a + $b }
add(1, "two")
add(1)`, NewEnvironment())
	if !hasCode(items, "JOSS-TYPE-003") || !hasCode(items, "JOSS-CALL-001") {
		t.Fatalf("expected argument type and arity diagnostics, got %#v", items)
	}
}

func TestParametersRequireExplicitTypeOrMixed(t *testing.T) {
	items := analyzeSource(t, `public func invalid($value) { return $value }
public func dynamic(mixed $value) { return $value }`, NewEnvironment())
	if countCode(items, "JOSS-TYPE-011") != 1 {
		t.Fatalf("diagnostics = %#v, want one implicit parameter type error", items)
	}
}

func TestUnknownNativeSignatureDoesNotCreateArityFalsePositive(t *testing.T) {
	environment := NewEnvironment()
	environment.Classes["Native"] = Class{Name: "Native", Methods: map[string]Callable{
		"call": {Name: "call", Variadic: true, ReturnType: typesystem.Type{Kind: typesystem.Unknown}},
	}}
	items := analyzeSource(t, `Native::call(1, 2, 3)`, environment)
	if hasCode(items, "JOSS-CALL-001") {
		t.Fatalf("unknown native signature must not report arity: %#v", items)
	}
}

func TestStandardLibraryClassPreservesUnshadowedNativeMethods(t *testing.T) {
	environment := NewEnvironment()
	environment.Classes["Auth"] = Class{Name: "Auth", Methods: map[string]Callable{
		"id":     {Name: "id", ReturnType: typesystem.Type{Kind: typesystem.Mixed}},
		"logout": {Name: "logout", ReturnType: typesystem.Type{Kind: typesystem.Bool}},
	}}
	environment.Builtins["intval"] = Callable{Name: "intval", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	p := parser.NewParser(parser.NewLexer(`public class Auth {
    public static func check(): bool {
        mixed $userId = Auth::id()
        return $userId != null && intval($userId) > 0
    }
}`))
	program := p.ParseProgram()
	if errors := p.Errors(); len(errors) > 0 {
		t.Fatalf("parse errors: %v", errors)
	}
	prepared := PrepareProgram([]SourceUnit{{Path: "<std/auth/auth.joss>", Program: program}}, environment)
	if prepared.HasErrors() {
		t.Fatalf("standard Auth override failed analysis: %#v", prepared.Diagnostics)
	}
	class := prepared.Environment.Classes["Auth"]
	for _, methodName := range []string{"check", "id", "logout"} {
		if _, exists := class.Methods[methodName]; !exists {
			t.Errorf("Auth method %q was lost while merging standard and native contracts", methodName)
		}
	}
}

func TestIssetDoesNotTreatUnknownAsInvalid(t *testing.T) {
	items := analyzeSource(t, `isset($optional)`, NewEnvironment())
	if hasCode(items, "JOSS-SYM-001") {
		t.Fatalf("isset is an existence probe, got %#v", items)
	}
}

func TestForeachBindingCanBeReused(t *testing.T) {
	items := analyzeSource(t, `$one = []
$two = []
foreach ($one as $item) { echo $item }
foreach ($two as $item) { echo $item }`, NewEnvironment())
	if hasCode(items, "JOSS-SYM-002") {
		t.Fatalf("foreach reuse should be assignment-like, got %#v", items)
	}
}

func TestCatchBindingScope(t *testing.T) {
	for _, tc := range []struct {
		prefix    string
		undefined bool
	}{{`var $err = "outer"`, false}, {"", true}} {
		items := analyzeSource(t, `public func readError(): string {
			`+tc.prefix+`
			try { throw "inner" } catch ($err) { echo $err }
			return $err
		}`, NewEnvironment())
		if hasCode(items, "JOSS-SYM-001") != tc.undefined {
			t.Fatalf("prefix=%q diagnostics=%v", tc.prefix, items)
		}
	}
}

func TestLocalReceiverShadowsSameNamedClassAndCountsAsUse(t *testing.T) {
	items := analyzeSource(t, `public class repository {
  public func first() { return 1 }
}
public func load() {
  $repository = new repository()
  return $repository->first()
}`, NewEnvironment())
	if hasCode(items, "JOSS-LINT-001") || hasCode(items, "JOSS-MEMBER-001") {
		t.Fatalf("instance receiver was mistaken for its same-named class: %#v", items)
	}
}

func TestDiagnosticsRetainFileAndPosition(t *testing.T) {
	items := analyzeSource(t, "\n echo $missing", NewEnvironment())
	if len(items) == 0 || items[0].File != "test.joss" || items[0].Range.Start.Line != 2 || items[0].Range.Start.Column == 0 {
		t.Fatalf("missing source location: %#v", items)
	}
}

func TestUnreachableStatementIsWarning(t *testing.T) {
	items := analyzeSource(t, `public func stop() { return 1 echo "never" }`, NewEnvironment())
	if !hasCode(items, "JOSS-FLOW-001") {
		t.Fatalf("expected unreachable warning, got %#v", items)
	}
}

func TestRecursiveFunctionUsesPredeclaredReturnType(t *testing.T) {
	items := analyzeSource(t, `public func factorial(int $n): int {
  ($n <= 1) ? { return 1 } : {}
  return $n * factorial($n - 1)
}
$result = factorial(5)
echo $result`, NewEnvironment())
	if hasCode(items, "JOSS-SYM-003") || hasCode(items, "JOSS-TYPE-004") || hasCode(items, "JOSS-TYPE-008") {
		t.Fatalf("valid recursive signature was not resolved: %#v", items)
	}
}

func TestRecursiveMethodUsesPredeclaredReturnType(t *testing.T) {
	items := analyzeSource(t, `public class Calculator {
    public func factorial(int $value): int {
        ($value <= 1) ? { return 1 } : { return $value * $this->factorial($value - 1) }
    }
}`, NewEnvironment())
	for _, code := range []string{"JOSS-MEMBER-001", "JOSS-TYPE-004", "JOSS-TYPE-008"} {
		if hasCode(items, code) {
			t.Fatalf("valid recursive method produced %s: %#v", code, items)
		}
	}
}

func TestDeclaredReturnTypeIsChecked(t *testing.T) {
	items := analyzeSource(t, `public func invalid(): int { return "wrong" }`, NewEnvironment())
	if !hasCode(items, "JOSS-TYPE-008") {
		t.Fatalf("expected return type diagnostic, got %#v", items)
	}
}

func TestUnannotatedReturnDoesNotInventATypeContract(t *testing.T) {
	items := analyzeSource(t, `public func flexible() { return "value" }`, NewEnvironment())
	if hasCode(items, "JOSS-TYPE-008") {
		t.Fatalf("unannotated return produced a type error: %#v", items)
	}
}

func TestConstantReassignmentIsRejected(t *testing.T) {
	items := analyzeSource(t, `const $limit = 10
$limit = 20
echo $limit`, NewEnvironment())
	if !hasCode(items, "JOSS-SYM-006") {
		t.Fatalf("expected immutable constant diagnostic, got %#v", items)
	}
}

func TestConstantAndTypedPropertiesAreChecked(t *testing.T) {
	items := analyzeSource(t, `public class Limits {
    public const int $maximum = 10
    private string $label = "safe"
    public func invalid() {
        $this->maximum = 20
        $this->label = false
    }
}`, NewEnvironment())
	if !hasCode(items, "JOSS-SYM-006") || !hasCode(items, "JOSS-TYPE-001") {
		t.Fatalf("property diagnostics = %#v", items)
	}
}

func TestRemovedTypeAliasesAreReportedAsUnknownTypes(t *testing.T) {
	items := analyzeSource(t, `integer $age = 20
public func enabled(boolean $value): boolean { return $value }`, NewEnvironment())
	if countCode(items, "JOSS-TYPE-009") != 3 {
		t.Fatalf("diagnostics = %#v, want three JOSS-TYPE-009 errors", items)
	}
}

func TestDeclaredClassNamesRemainValidTypes(t *testing.T) {
	items := analyzeSource(t, `public class User {}
public func identity(User $user): User { return $user }`, NewEnvironment())
	if countCode(items, "JOSS-TYPE-009") != 0 {
		t.Fatalf("declared class type diagnostics = %#v", items)
	}
}

func TestNullableAndUnionAssignments(t *testing.T) {
	items := analyzeSource(t, `int? $count = null
$count = 2
$count = "wrong"
public func normalize(int|string $value): string|null {
    ($value == 0) ? { return null } : { return "ok" }
}`, NewEnvironment())
	if countCode(items, "JOSS-TYPE-001") != 1 || hasCode(items, "JOSS-TYPE-008") || hasCode(items, "JOSS-TYPE-010") {
		t.Fatalf("union diagnostics = %#v", items)
	}
}

func TestDeclaredReturnRequiresEveryPath(t *testing.T) {
	items := analyzeSource(t, `public func incomplete(bool $ok): int {
    $ok ? { return 1 } : {}
}
public func complete(bool $ok): int {
    $ok ? { return 1 } : { return 2 }
}`, NewEnvironment())
	if countCode(items, "JOSS-TYPE-010") != 1 {
		t.Fatalf("return-path diagnostics = %#v", items)
	}
}

func TestGuardRequiresElseExitDiagnostic(t *testing.T) {
	itemsInvalid := analyzeSource(t, `public func test(int $x): int {
    guard ($x > 0) : {
        $a = 1
    }
    return $x
}`, NewEnvironment())
	if !hasCode(itemsInvalid, "JOSS-FLOW-005") {
		t.Fatalf("expected JOSS-FLOW-005 when guard else does not exit, got %#v", itemsInvalid)
	}

	itemsValid := analyzeSource(t, `public func test(int $x): int {
    guard ($x > 0) : {
        return 0
    }
    return $x
}`, NewEnvironment())
	if hasCode(itemsValid, "JOSS-FLOW-005") {
		t.Fatalf("did not expect JOSS-FLOW-005 for valid guard, got %#v", itemsValid)
	}
}

func TestSmartCastNarrowing(t *testing.T) {
	itemsGuard := analyzeSource(t, `public func test(int|null $x): int {
    guard ($x != null) : {
        return 0
    }
    return $x
}`, NewEnvironment())
	if hasCode(itemsGuard, "JOSS-TYPE-008") {
		t.Fatalf("guard should narrow $x to int, got %#v", itemsGuard)
	}

	itemsTernary := analyzeSource(t, `public func test(int|null $x): int {
    ($x == null) ? { return 0 }
    return $x
}`, NewEnvironment())
	if hasCode(itemsTernary, "JOSS-TYPE-008") {
		t.Fatalf("terminating null-check should narrow $x to int, got %#v", itemsTernary)
	}
}

func TestAnalyzerRejectsRawOSMemoryInUserCode(t *testing.T) {
	p := parser.NewParser(parser.NewLexer(`public func main(): int {
    int $p = JossOS::allocRaw(64)
    JossOS::zeroRaw($p, 64)
    JossOS::copyRaw($p, $p, 64)
    int $next = JossOS::reallocRaw($p, 128)
    JossOS::freeRaw($next)
    ($p > 0) ? {
        __joss_mem_read_word($p)
    }
    mixed $allocate = JossOS::allocRaw
    var $arena = new JossRawArena(4096)
    joss_channel_event_destroy($p)
    mixed $signal = joss_channel_event_signal
    __joss_sched_queue_push($p, $p, $p, 1)
    __joss_sched_stack_pool($p, $p, $p)
    mixed $pop = __joss_sched_queue_pop
    joss_task_cancel_address()
    mixed $progress = joss_atomic_i32_load_callback
    __joss_gc_pace_native(0, 0, 0, 4096, $p)
    mixed $threshold = __joss_gc_pace_native
    return $p
}`))
	program := p.ParseProgram()
	if errors := p.Errors(); len(errors) > 0 {
		t.Fatalf("parse errors: %v", errors)
	}
	for _, path := range []string{"test.joss", "std/user.joss", "project/std/user.joss"} {
		items := Analyze([]SourceUnit{{Path: path, Program: program}}, NewEnvironment())
		if got := countCode(items, "JOSS-MEM-006"); got != 17 {
			t.Errorf("%s: expected seventeen raw-memory diagnostics, got %d", path, got)
		}
	}
	unit := SourceUnit{Path: "<std/mem/raw.joss>", Program: program}
	if got := countCode(Analyze([]SourceUnit{unit}, NewEnvironment()), "JOSS-MEM-006"); got != 17 {
		t.Fatalf("untrusted virtual path granted raw access: %d", got)
	}
	unit.Authority = sourceauth.Embedded(unit.Path, program, true)
	items := Analyze([]SourceUnit{unit}, NewEnvironment())
	if hasCode(items, "JOSS-MEM-006") {
		t.Errorf("embedded stdlib source must be able to use raw memory")
	}
}

func TestAnalyzerRejectsInvalidChannelSelectCases(t *testing.T) {
	items := analyzeSource(t, `public func invalid(): void {
	select {
		case strlen("data"): print(false)
		default: print(true)
		default: print(false)
	}
}`, NewEnvironment())
	if count := countCode(items, "JOSS-SELECT-001"); count != 2 {
		t.Fatalf("expected diagnostics for the invalid case and duplicate default, got %v", items)
	}
}
func TestClosureReferenceArguments(t *testing.T) {
	const decl = "var $f = func(int $a, ref int $b): int { $b = $a; return $b; }; int $x = 1; "
	for _, tc := range []struct{ call, code string }{
		{"$f(2, ref $x);", ""},
		{"$f(2, $x);", "JOSS-REF-001"},
		{"$f(ref $x, ref $x);", "JOSS-REF-001"},
		{"string $s = \"a\"; $f(2, ref $s);", "JOSS-REF-004"},
	} {
		items := analyzeSource(t, decl+tc.call, NewEnvironment())
		if tc.code == "" && len(items) != 0 || tc.code != "" && !hasCode(items, tc.code) {
			t.Errorf("%s: %v", tc.call, items)
		}
	}
}
