package ir

import (
	"testing"
)

func TestLinkGranDBStore_UnseededAndSeededVerifyCleanly(t *testing.T) {
	base := NewProgram("grandb_unit")
	mainFn := NewFunction("main", TypeI64)
	tbl := mainFn.NewTemp(ArrayType(TypeMixed), "tbl")
	mainFn.EntryBlock.AddInstruction(&CallBuiltinInst{
		Dest:      tbl,
		BuiltinID: "__joss_db_get_table",
		Args:      []Value{NewConstString("users")},
	})
	setOk := mainFn.NewTemp(TypeBool, "ok")
	mainFn.EntryBlock.AddInstruction(&CallBuiltinInst{
		Dest:      setOk,
		BuiltinID: "__joss_db_set_table",
		Args:      []Value{NewConstString("users"), tbl},
	})
	mainFn.EntryBlock.SetTerminator(&ReturnTerminator{Val: NewConstInt(0, TypeI64)})
	base.AddFunction(mainFn)

	unseeded, err := LinkGranDBStore(base, nil)
	if err != nil {
		t.Fatalf("LinkGranDBStore(nil) failed: %v", err)
	}
	if err := NewVerifier().Verify(unseeded); err != nil {
		t.Fatalf("unseeded GranDB IR failed verification: %v", err)
	}
	for _, fnName := range []string{"__joss_db_get_table", "__joss_db_set_table", "__joss_grandb_ensure_store", "__joss_grandb_seed_tables"} {
		if unseeded.Functions[fnName] == nil {
			t.Fatalf("missing GranDB store function %q", fnName)
		}
	}
	for _, globalName := range []string{"JossGranDBStore::$tables", "JossGranDBStore::$initialized"} {
		if unseeded.Globals[globalName] == nil {
			t.Fatalf("missing GranDB store global %q", globalName)
		}
	}

	seeds := map[string][]map[string]string{
		"users": {
			{"id": "1", "name": "Ada"},
			{"id": "2", "name": "Grace"},
		},
	}
	seeded, err := LinkGranDBStore(base, seeds)
	if err != nil {
		t.Fatalf("LinkGranDBStore(seeds) failed: %v", err)
	}
	if err := NewVerifier().Verify(seeded); err != nil {
		t.Fatalf("seeded GranDB IR failed verification: %v", err)
	}
	seedFn := seeded.Functions["__joss_grandb_seed_tables"]
	if seedFn == nil || len(seedFn.EntryBlock.Instructions) == 0 {
		t.Fatalf("expected synthesized seed instructions in __joss_grandb_seed_tables")
	}
}

func TestEmitGranDBStore_PublishesFullChain(t *testing.T) {
	prog := NewProgram("emit_grandb")
	labels := make(map[string]bool)
	emitted := make(map[string]bool)
	err := EmitGranDBStore(
		prog,
		func(label string) { labels[label] = true },
		func(fn *Function) error {
			emitted[fn.Name] = true
			return nil
		},
	)
	if err != nil {
		t.Fatalf("EmitGranDBStore failed: %v", err)
	}
	for _, wantLabel := range []string{"fn___joss_db_get_table", "fn___joss_db_set_table"} {
		if !labels[wantLabel] {
			t.Fatalf("missing label %q", wantLabel)
		}
	}
	for _, wantFn := range []string{"__joss_grandb_store_get", "__joss_grandb_store_set", "__joss_grandb_ensure_store", "__joss_grandb_seed_tables"} {
		if !emitted[wantFn] {
			t.Fatalf("missing emitted function %q", wantFn)
		}
	}
}
