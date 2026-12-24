package ir

import (
	"fmt"
	"maps"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

const numberSource = "<std/math/number_text.joss>"

var numberLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	for name, kind := range map[string]typesystem.Kind{"__joss_value_kind": typesystem.Int, "intval": typesystem.Int, "floatval": typesystem.Float, "strval": typesystem.String, "__joss_binary_length": typesystem.Int} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
	}
	return prepareEmbeddedLibrary("numeric text", map[string]bool{numberSource: true, "<std/math/integer_value.joss>": true, "<std/mem/byte_view.joss>": true}, env)
})

// LinkNumberText also handles implicit integer conversions generated for mixed
// operations. Reuse byte views already linked by the application or file reader.
func LinkNumberText(prog *Program, integer, floating bool) (*Program, error) {
	if prog == nil || prog.Functions == nil {
		return nil, fmt.Errorf("missing numeric conversion program")
	}
	order := prog.RuntimeRequirements["mixed_order"]
	if !integer && !floating && !order {
		return prog, nil
	}
	prepared, err := numberLibrary()
	if err != nil {
		return nil, err
	}
	graph := analyzer.NewReachabilityGraph("")
	for _, unit := range prepared.Units {
		graph.LiveFiles[unit.Path] = true
	}
	names := []string{"__joss_view_size", "__joss_view_byte", "__joss_view_base", "__joss_mem_read_word", "__joss_number_skip_space", "__joss_number_scale", "__joss_parse_float"}
	if order {
		names = append(names, "__joss_mixed_order")
	}
	if integer {
		if prog.Functions["intval"] != nil || prog.Functions["fn_intval"] != nil || prog.Functions["fn___joss_decimal_to_int"] != nil {
			return nil, fmt.Errorf("reserved integer conversion symbol")
		}
		names = append(names, "__joss_parse_integer", "__joss_integer_value")
		if decimal := prog.Functions["__joss_decimal_to_int"]; decimal == nil {
			names = append(names, "__joss_missing_decimal_integer")
		} else if decimal.SourceFile != "<std/math/decimal.joss>" || len(decimal.Params) != 1 || decimal.Params[0].Type().Kind != TypeKindPtr || !decimal.ReturnType.Equal(TypeI64) {
			return nil, fmt.Errorf("invalid decimal integer conversion ABI")
		}
	}
	for _, name := range names {
		graph.LiveFunctions[name] = true
	}
	lib, err := LowerAndVerify(prepared, "number_text", graph)
	if err != nil {
		return nil, err
	}
	var missing []*Function
	for _, name := range names {
		f := lib.Functions[name]
		if f == nil || prog.Functions["fn_"+name] != nil {
			return nil, fmt.Errorf("invalid numeric symbol %s", name)
		}
		if name == "__joss_parse_integer" || name == "__joss_parse_float" {
			result := TypeF64
			if name == "__joss_parse_integer" {
				result = TypeI64
			}
			if f.SourceFile != numberSource || len(f.Params) != 1 || !f.Params[0].Type().Equal(TypeString) || !f.ReturnType.Equal(result) {
				return nil, fmt.Errorf("invalid numeric ABI for %s", name)
			}
		}
		switch name {
		case "__joss_mixed_order":
			if f.SourceFile != "<std/math/integer_value.joss>" || len(f.Params) != 2 || !f.Params[0].Type().Equal(TypeMixed) || !f.Params[1].Type().Equal(TypeMixed) || !f.ReturnType.Equal(TypeI64) {
				return nil, fmt.Errorf("invalid mixed ordering ABI")
			}
		case "__joss_integer_value":
			if f.SourceFile != "<std/math/integer_value.joss>" || len(f.Params) != 1 || !f.Params[0].Type().Equal(TypeMixed) || !f.ReturnType.Equal(TypeI64) {
				return nil, fmt.Errorf("invalid integer conversion ABI")
			}
			f.Name = "intval"
		case "__joss_missing_decimal_integer":
			f.Name = "__joss_decimal_to_int"
		}
		if existing := prog.Functions[name]; existing != nil {
			if name != f.Name {
				return nil, fmt.Errorf("reserved integer conversion owner %s", name)
			}
			if existing.SourceFile != f.SourceFile || !existing.ReturnType.Equal(f.ReturnType) || len(existing.Params) != len(f.Params) {
				return nil, fmt.Errorf("numeric symbol conflict: %s", name)
			}
			for i, p := range f.Params {
				if !existing.Params[i].Type().Equal(p.Type()) {
					return nil, fmt.Errorf("numeric parameter conflict: %s", name)
				}
			}
			continue
		}
		missing = append(missing, f)
	}
	linked := *prog
	linked.Functions = maps.Clone(prog.Functions)
	for _, f := range missing {
		linked.Functions[f.Name] = f
	}
	return &linked, nil
}
