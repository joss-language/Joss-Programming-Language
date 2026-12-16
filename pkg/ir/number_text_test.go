package ir

import "testing"

func TestNumberTextLinkIsolation(t *testing.T) {
	p := NewProgram("direct")
	for _, tc := range []struct{ integer, floating bool }{{}, {true, false}, {false, true}, {true, true}} {
		linked, err := LinkNumberText(p, tc.integer, tc.floating)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Functions) != 0 || (linked.Functions["intval"] != nil) != tc.integer || (linked.Functions["__joss_parse_integer"] != nil) != tc.integer || (linked.Functions["__joss_parse_float"] != nil) != (tc.integer || tc.floating) {
			t.Fatalf("wrong reachability for %+v", tc)
		}
	}
	for _, name := range []string{"fn_intval", "intval", "fn___joss_decimal_to_int", "__joss_decimal_to_int", "__joss_view_byte", "__joss_parse_float", "__joss_integer_value"} {
		p.Functions[name] = &Function{Name: name}
		if _, err := LinkNumberText(p, true, true); err == nil {
			t.Errorf("accepted conflicting symbol %s", name)
		}
		delete(p.Functions, name)
	}
}
