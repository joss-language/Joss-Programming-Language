package ir

import "testing"

func TestConsolePayloadOwner(t *testing.T) {
	const name = "__joss_console_string_payload"
	p := NewProgram("payload")
	count := 0
	emit := func(f *Function) error {
		count++
		if f.Name != name || f.SourceFile != wordFormatSource || len(f.Params) != 2 || !f.ReturnType.Equal(TypeI64) {
			t.Fatalf("unexpected payload ABI: %s", f.Name)
		}
		return nil
	}
	if err := EmitConsolePayload(p, emit); err != nil || count != 1 || len(p.Functions) != 0 {
		t.Fatalf("payload linkage: %v, count=%d", err, count)
	}
	for _, symbol := range []string{name, "fn_" + name} {
		p.AddFunction(NewFunction(symbol, TypeI64))
		if err := EmitConsolePayload(p, emit); err == nil || count != 1 {
			t.Fatal("accepted", symbol)
		}
		delete(p.Functions, symbol)
	}
}

func TestMixedPanicReportLinksTextOnce(t *testing.T) {
	p := NewProgram("mixed_panic")
	p.RequireRuntime("mixed_throw")
	counts := map[string]int{}
	emit := func(f *Function) error {
		counts[f.Name]++
		return nil
	}
	if err := EmitWordFormat(p, func(...string) bool { return false }, func(string) {}, emit); err != nil {
		t.Fatal(err)
	}
	if err := EmitPanicReport(p, emit); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"__joss_panic_report", "__joss_panic_text", "__joss_display_word"} {
		if counts[name] != 1 {
			t.Fatalf("expected one %s, got %v", name, counts)
		}
	}
	if len(p.Functions) != 0 {
		t.Fatal("linking modified the input program")
	}
}

func TestExceptionUnwindOwner(t *testing.T) {
	const name = "__joss_unwind_exception"
	p := NewProgram("unwind")
	count := 0
	emit := func(f *Function) error {
		count++
		if f.Name != name || f.SourceFile != wordFormatSource || len(f.Params) != 4 || !f.ReturnType.Equal(TypeI64) {
			t.Fatalf("unexpected unwind ABI: %s", f.Name)
		}
		for _, block := range f.Blocks {
			for _, inst := range block.Instructions {
				switch inst.(type) {
				case *CallInst, *ExternCallInst:
					t.Fatalf("unwind must remain a leaf, found %T", inst)
				}
			}
		}
		return nil
	}
	if err := EmitExceptionUnwind(p, emit); err != nil || count != 1 || len(p.Functions) != 0 {
		t.Fatalf("unwind linkage: %v, count=%d", err, count)
	}
	for _, symbol := range []string{name, "fn_" + name} {
		p.AddFunction(NewFunction(symbol, TypeI64))
		if err := EmitExceptionUnwind(p, emit); err == nil || count != 1 {
			t.Fatalf("accepted forged %s", symbol)
		}
		delete(p.Functions, symbol)
	}
}

func TestPanicReportOwner(t *testing.T) {
	const name = "__joss_panic_report"
	p := NewProgram("panic")
	count := 0
	emit := func(f *Function) error {
		count++
		if f.Name != name || f.SourceFile != wordFormatSource || len(f.Params) != 4 || !f.ReturnType.Equal(TypeVoid) {
			t.Fatalf("unexpected panic ABI: %s", f.Name)
		}
		return nil
	}
	if err := EmitPanicReport(p, emit); err != nil || count != 1 || len(p.Functions) != 0 {
		t.Fatalf("panic linkage: %v, count=%d", err, count)
	}
	for _, symbol := range []string{name, "fn_" + name, "__joss_panic_text", "fn___joss_panic_text"} {
		p.AddFunction(NewFunction(symbol, TypeVoid))
		if err := EmitPanicReport(p, emit); err == nil || count != 1 {
			t.Fatalf("accepted forged %s", symbol)
		}
		delete(p.Functions, symbol)
	}
}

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
