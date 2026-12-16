package ir

import "testing"

func scalarNeeds(name string) func(...string) bool {
	return func(names ...string) bool {
		for _, symbol := range names {
			if symbol == "fn_"+name {
				return true
			}
		}
		return false
	}
}

func TestScalarMathPartial(t *testing.T) {
	const mixed = "__joss_abs_mixed"
	p := NewProgram("partial")
	all, err := LinkScalarMath(p, scalarNeeds(mixed))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Functions) != 0 || len(all.Functions) != 3 {
		t.Fatalf("unexpected linked set %v", all.Functions)
	}
	p.AddFunction(all.Functions[mixed])
	linked, err := LinkScalarMath(p, scalarNeeds(mixed))
	if err != nil {
		t.Fatal(err)
	}
	if linked.Functions[mixed] != p.Functions[mixed] || len(p.Functions) != 1 {
		t.Fatal("replaced partial owner or mutated input")
	}
	for _, name := range []string{"__joss_abs_int", "__joss_host_Math_abs"} {
		if !scalarMathABI[name].valid(name, linked.Functions[name]) {
			t.Fatal(name)
		}
	}
}

func TestScalarMathABI(t *testing.T) {
	for name, abi := range scalarMathABI {
		t.Run(name, func(t *testing.T) {
			p := NewProgram(name)
			linked, err := LinkScalarMath(p, scalarNeeds(name))
			if err != nil {
				t.Fatal(err)
			}
			f := linked.Functions[name]
			if !abi.valid(name, f) {
				t.Fatal("missing owner")
			}
			for _, mutate := range []func(*Function){
				func(f *Function) { f.SourceFile = "user.joss" },
				func(f *Function) { f.ReturnType = TypeVoid },
				func(f *Function) { f.Params = nil },
				func(f *Function) { f.Params[0].ValueType = TypeVoid },
			} {
				bad := *f
				bad.Params = append([]*ParamValue(nil), f.Params...)
				param := *f.Params[0]
				bad.Params[0] = &param
				mutate(&bad)
				p.AddFunction(&bad)
				if _, err := LinkScalarMath(p, scalarNeeds(name)); err == nil {
					t.Fatal("accepted invalid owner")
				}
			}
		})
	}
}

func TestScalarMathAliases(t *testing.T) {
	for _, op := range []string{"abs", "min", "max"} {
		p := NewProgram(op)
		owner := "__joss_" + op + "_int"
		linked, err := LinkScalarMath(p, scalarNeeds(op))
		if err != nil {
			t.Fatal(err)
		}
		if !scalarMathABI[owner].valid(op, linked.Functions[op]) || linked.Functions[owner].Name != owner {
			t.Fatal(op)
		}
		linked.Functions[op].ReturnType = TypeF64
		if _, err := LinkScalarMath(linked, scalarNeeds(op)); err == nil {
			t.Fatal("accepted invalid alias")
		}
		p.AddFunction(NewFunction("fn_"+op, TypeI64))
		if _, err := LinkScalarMath(p, scalarNeeds(op)); err == nil {
			t.Fatal("accepted reserved alias")
		}
	}
}

func TestScalarMathRejectRawCalls(t *testing.T) {
	p := NewProgram("raw")
	main := NewFunction("main", TypeVoid)
	p.AddFunction(main)
	i := NewConstInt(1, TypeI64)
	for _, call := range []Instruction{
		&CallInst{Callee: "abs", Args: []Value{NewConstFloat(1, TypeF64)}},
		&CallInst{Callee: "fn_abs", Args: []Value{NewConstFloat(1, TypeF64)}},
		&CallBuiltinInst{BuiltinID: "abs", Args: []Value{i, i}},
		&CallInst{Callee: "abs", Args: []Value{i}, Dest: main.NewTemp(TypeF64, "bad")},
	} {
		main.EntryBlock.Instructions = []Instruction{call}
		if _, err := LinkScalarMath(p, scalarNeeds("abs")); err == nil {
			t.Fatalf("accepted %v", call)
		}
	}
}
