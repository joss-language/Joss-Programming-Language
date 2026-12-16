package ir

import "testing"

func TestValueWordOwners(t *testing.T) {
	for _, tc := range []struct {
		unbox, present, truth bool
		count                 int
	}{{false, false, false, 0}, {true, false, false, 1}, {false, true, false, 1}, {true, true, false, 2}, {false, false, true, 2}, {true, true, true, 4}} {
		p := NewProgram("direct")
		labels := map[string]bool{}
		emitted := 0
		err := EmitValueWords(p, func(names ...string) bool {
			for _, name := range names {
				if (name == "joss_unbox_value" && tc.unbox) || (name == "joss_is_not_null" && tc.present) || (name == "joss_is_truthy" && tc.truth) {
					return true
				}
			}
			return false
		}, func(s string) {
			if labels[s] {
				t.Fatal("duplicate", s)
			}
			labels[s] = true
		}, func(fn *Function) error {
			if fn.SourceFile != wordSource || len(fn.Blocks) == 0 {
				t.Fatal(fn.Name)
			}
			emitted++
			return nil
		})
		if err != nil || labels["joss_unbox_value"] != tc.unbox || labels["joss_is_not_null"] != tc.present || labels["fn_is_not_null"] != tc.present || labels["joss_is_truthy"] != tc.truth || labels["fn___joss_value_kind"] || labels["fn___joss_decimal_truthy"] != tc.truth || emitted != tc.count || len(p.Functions) != 0 {
			t.Fatalf("%+v labels=%v emitted=%v err=%v", tc, labels, emitted, err)
		}
	}
	for _, name := range []string{"__joss_word_payload", "fn___joss_word_present", "is_not_null", "fn_is_not_null", "joss_is_not_null", "joss_unbox_value", "fn_is_map", "__joss_word_kind", "fn_boolval", "joss_is_truthy", "__joss_decimal_truthy"} {
		p := NewProgram("collision")
		p.AddFunction(NewFunction(name, TypeI64))
		if err := EmitValueWords(p, func(...string) bool { return true }, func(string) { t.Fatal("label published") }, nil); err == nil {
			t.Fatal(name)
		}
	}
}

func TestWordPredicateDependencies(t *testing.T) {
	for _, kind := range []string{"int", "float", "null", "string", "array", "map"} {
		labels := map[string]bool{}
		emitted := map[string]bool{}
		err := EmitValueWords(NewProgram("direct"), func(names ...string) bool {
			for _, name := range names {
				if name == "fn_is_"+kind {
					return true
				}
			}
			return false
		}, func(s string) { labels[s] = true }, func(fn *Function) error { emitted[fn.Name] = true; return nil })
		if err != nil || !labels["fn_is_"+kind] || !labels["fn___joss_value_kind"] || !emitted["__joss_word_kind"] || !emitted["__joss_word_is_"+kind] || len(emitted) != 2 {
			t.Fatalf("%s: %v %v %v", kind, err, labels, emitted)
		}
	}
}
