package typesystem

import "testing"

func TestSubstituteNestedTypes(t *testing.T) {
	for _, pair := range [][2]string{{"T|null", "string|null"}, {"array<T>", "array<string>"}, {"Pair<Box<T, int>, T>", "Pair<Box<string, int>, string>"}, {"Result<T, int>", "Result<string, int>"}, {"own<T>", "own<string>"}} {
		original := Parse(pair[0])
		before := original.String()
		got := original.Substitute(map[string]Type{"T": Parse("string")})
		if got.String() != Parse(pair[1]).String() || original.String() != before {
			t.Errorf("%s became %s (original now %s)", pair[0], got.String(), original.String())
		}
	}
}
