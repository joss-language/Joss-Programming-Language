package ir

import "testing"

func TestFloatFormatOwner(t *testing.T) {
	p := NewProgram("float")
	var labels, owners []string
	err := EmitFloatFormat(p, func(label string) { labels = append(labels, label) }, func(f *Function) error {
		if f.SourceFile != floatFormatSource || len(f.Blocks) == 0 {
			t.Fatalf("unexpected formatter %s", f.Name)
		}
		owners = append(owners, f.Name)
		return nil
	})
	if err != nil || len(labels) != 1 || labels[0] != "joss_f64_to_string" || len(owners) != 2 || owners[0] != "__joss_format_f64" || owners[1] != "__joss_format_wide_f64" {
		t.Fatalf("labels=%v owners=%v err=%v", labels, owners, err)
	}
	for _, name := range []string{"__joss_format_f64", "fn___joss_format_f64", "__joss_format_wide_f64", "fn___joss_format_wide_f64", "joss_f64_to_string"} {
		p.Functions[name] = NewFunction(name, TypeI64)
		if err := EmitFloatFormat(p, func(string) { t.Fatal("published an invalid formatter") }, nil); err == nil {
			t.Fatalf("accepted %s", name)
		}
		delete(p.Functions, name)
	}
}

func TestOrdinalFloatOwner(t *testing.T) {
	p := NewProgram("ordinal")
	var labels []string
	label := func(name string) { labels = append(labels, name) }
	var count int
	emit := func(f *Function) error {
		count++
		if f.Name != "__joss_ordinal_float" || f.SourceFile != floatFormatSource || len(f.Blocks) == 0 || len(f.Params) != 1 || !f.Params[0].Type().Equal(TypeI64) || !f.ReturnType.Equal(TypeF64) {
			t.Fatalf("unexpected owner %+v", f)
		}
		return nil
	}
	active := false
	referenced := func(names ...string) bool {
		for _, n := range names {
			if active && n == "fn_doubleval" {
				return true
			}
		}
		return false
	}
	if err := EmitOrdinalFloat(p, referenced, label, emit); err != nil || count != 0 || len(labels) != 0 {
		t.Fatal(err, count, labels)
	}
	active = true
	if err := EmitOrdinalFloat(p, referenced, label, emit); err != nil || count != 1 || len(labels) != 2 || labels[0] != "fn_floatval" || labels[1] != "fn_doubleval" || len(p.Functions) != 0 {
		t.Fatal(err, count, labels)
	}
	p.Functions["fn_doubleval"] = NewFunction("fn_doubleval", TypeVoid)
	if err := EmitOrdinalFloat(p, referenced, label, emit); err == nil || count != 1 || len(labels) != 2 {
		t.Fatal("accepted duplicate alias")
	}
}
