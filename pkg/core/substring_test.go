package core

import (
	"math"
	"testing"
)

func TestRuneSubstringBounds(t *testing.T) {
	for _, tc := range []struct {
		s             string
		start, length int
		want          string
	}{
		{"aé🙂z", 1, 2, "é🙂"}, {"aé🙂z", -3, -1, "é🙂"}, {"aé🙂z", -99, 2, "aé"},
		{"aé🙂z", 2, math.MaxInt, "🙂z"}, {"aé🙂z", math.MaxInt, -1, ""},
		{"aé🙂z", 1, math.MinInt, ""}, {"x", 0, 0, ""}, {"a\x00b", 1, 2, "\x00b"},
		{"a\xff\xfeb", 1, 2, "��"}, {"é", 1, 1, ""},
	} {
		if got := runeSubstring(tc.s, tc.start, tc.length); got != tc.want {
			t.Errorf("%+v got %q", tc, got)
		}
	}
}
