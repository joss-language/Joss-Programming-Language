package ir

import "testing"

func TestWordFormatOwners(t *testing.T) {
	for _, tc := range []struct {
		root  string
		count int
		mixed bool
	}{
		{"", 0, false}, {"joss_i64_to_str", 1, false}, {"joss_bool_to_str", 1, false},
		{"joss_print_bool", 5, false}, {"joss_print_string", 3, false}, {"joss_print_i64", 5, false}, {"fn_Console_error", 3, false}, {"joss_print_f64", 5, false},
		{"joss_to_string", 5, true}, {"joss_print_mixed", 8, true},
	} {
		p := NewProgram("format")
		labels := map[string]bool{}
		count := 0
		err := EmitWordFormat(p, func(names ...string) bool {
			for _, s := range names {
				if s == tc.root {
					return true
				}
			}
			return false
		}, func(s string) {
			if labels[s] {
				t.Fatal("duplicate", s)
			}
			labels[s] = true
		}, func(f *Function) error {
			if f.Name == "__joss_view_storage" && f.SourceFile == "<std/mem/byte_view.joss>" {
				return nil
			}
			if f.SourceFile != wordFormatSource || len(f.Blocks) == 0 {
				t.Fatal(f.Name)
			}
			count++
			return nil
		})
		if err != nil || count != tc.count || labels["fn___joss_decimal_format"] != tc.mixed || tc.root != "" && !labels[tc.root] || len(p.Functions) != 0 {
			t.Fatalf("%s: %v count=%d aliases=%v", tc.root, err, count, labels)
		}
	}
	for _, name := range []string{"__joss_view_storage", "fn___joss_view_storage", "__joss_decimal_format", "fn___joss_decimal_format", "fn___joss_display_word", "joss_print_mixed", "__joss_format_bool", "fn_strval"} {
		p := NewProgram("conflict")
		p.AddFunction(NewFunction(name, TypeI64))
		if err := EmitWordFormat(p, func(...string) bool { return true }, func(string) { t.Fatal("published conflicting label") }, func(*Function) error { return nil }); err == nil {
			t.Fatal("accepted", name)
		}
	}
}
