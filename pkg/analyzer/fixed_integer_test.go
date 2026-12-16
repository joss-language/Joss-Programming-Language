package analyzer

import "testing"

func TestFixedIntegerAnalysis(t *testing.T) {
	for _, tt := range []struct{ src, code string }{
		{"explicit i8 $x = -128; $x = 127; echo $x;", ""},
		{"explicit i16 $x = -32768; explicit i16 $y = $x; echo $y;", ""},
		{"explicit i64 $x = 9223372036854775807; echo $x;", ""},
		{"i16 $x = 0;", "JOSS-MEM-005"},
		{"explicit i16 $x = -32769;", "JOSS-TYPE-002"},
		{"explicit i8 $x = 128;", "JOSS-TYPE-002"},
		{"explicit u8 $x = -1;", "JOSS-TYPE-002"},
		{"explicit i8 $x = 1; $x = 128;", "JOSS-TYPE-001"},
		{"int $v = 1; explicit i8 $x = $v;", "JOSS-TYPE-002"},
		{"explicit i8 $x = 1; explicit i16 $y = $x;", "JOSS-TYPE-002"},
	} {
		prep := analyzeMemorySnippet(t, "public func f(): void { "+tt.src+" }")
		if tt.code == "" && prep.HasErrors() || tt.code != "" && !hasDiagCode(prep, tt.code) {
			t.Errorf("%s: expected %q, got %v", tt.src, tt.code, prep.Diagnostics)
		}
	}
}
