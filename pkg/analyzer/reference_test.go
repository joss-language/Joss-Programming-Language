package analyzer

import (
	"slices"
	"testing"

	"github.com/jossecurity/joss/pkg/parser"
)

func analyzeReferenceSource(t *testing.T, source string) []string {
	t.Helper()
	languageParser := parser.NewParser(parser.NewLexer(source))
	program := languageParser.ParseProgram()
	issues := languageParser.Diagnostics()
	if len(issues) != 0 {
		t.Fatalf("parser diagnostics: %+v", issues)
	}
	diagnostics := Analyze([]SourceUnit{{Path: "ref.joss", Program: program}}, NewEnvironment())
	codes := make([]string, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		codes = append(codes, diagnostic.Code)
	}
	return codes
}

func TestGeneratorLifetimeAndReturnType(t *testing.T) {
	for _, tc := range []struct {
		source, code string
		reject       bool
	}{
		{`public func values(ref int $n): mixed { yield $n }`, "JOSS-REF-005", true},
		{`public func values(int $n): mixed { yield $n }`, "JOSS-REF-005", false},
		{`public func values(): int { yield 7 }`, "JOSS-TYPE-008", true},
		{`public func values(): mixed { yield 7 }`, "JOSS-TYPE-008", false},
		{`public func values(): int { var $xs = [yield 1] }`, "JOSS-TYPE-008", true},
		{`public func values(): int { var $xs = {"x": yield 1} }`, "JOSS-TYPE-008", true},
		{`public func values(): int { while ((yield true)) { break } }`, "JOSS-TYPE-008", true},
		{`public func values(): int { var $ok = !(yield false) }`, "JOSS-TYPE-008", true},
		{`public func values(): int { try { throw 0 } catch ($e) { yield $e } }`, "JOSS-TYPE-008", true},
		{`public func outer(): int { var $child = func(): mixed { yield 7 } return 1 }`, "JOSS-TYPE-008", false},
		{`public func outer(): int { var $child = func(): mixed { yield 7 } }`, "JOSS-TYPE-010", true},
	} {
		codes := analyzeReferenceSource(t, tc.source)
		if slices.Contains(codes, tc.code) != tc.reject {
			t.Errorf("%s: got %v, want %s present=%v", tc.source, codes, tc.code, tc.reject)
		}
	}
}

func TestReferenceCallIsAccepted(t *testing.T) {
	codes := analyzeReferenceSource(t, `public func increment(ref int $value): int { $value = $value + 1 return $value }
$age = 20
$result = increment(ref $age)`)
	for _, code := range codes {
		if code == "JOSS-REF-001" || code == "JOSS-REF-002" || code == "JOSS-REF-003" || code == "JOSS-REF-004" {
			t.Fatalf("unexpected reference diagnostic: %v", codes)
		}
	}
}

func TestReferenceRejectsMissingMarkerConstantAndDifferentType(t *testing.T) {
	tests := []struct {
		source string
		code   string
	}{
		{`public func increment(ref int $value): int { return $value }
$age = 20
increment($age)`, "JOSS-REF-001"},
		{`public func increment(ref int $value): int { return $value }
const $age = 20
increment(ref $age)`, "JOSS-REF-003"},
		{`public func increment(ref int $value): int { return $value }
float $age = 20.5
increment(ref $age)`, "JOSS-REF-004"},
	}
	for _, test := range tests {
		codes := analyzeReferenceSource(t, test.source)
		found := false
		for _, code := range codes {
			found = found || code == test.code
		}
		if !found {
			t.Fatalf("codes %v do not contain %s", codes, test.code)
		}
	}
}
