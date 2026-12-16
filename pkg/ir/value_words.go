package ir

import (
	"fmt"
	"strings"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
)

const wordSource = "<std/mem/value_words.joss>"

var wordLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareByteLibrary("value words", wordSource)
})

// EmitValueWords supplies the same checked owners to source and direct IR callers.
// Validate the complete requested ABI before publishing the first alias.
func EmitValueWords(prog *Program, needs func(...string) bool, label func(string), emit func(*Function) error) error {
	type owner struct {
		enabled bool
		name    string
		aliases []string
		result  Type
	}
	bind := func(name string, result Type, aliases ...string) owner {
		return owner{needs(aliases...), name, aliases, result}
	}
	predicates := []owner{
		bind("__joss_word_is_int", TypeBool, "fn_is_int", "fn_is_integer"),
		bind("__joss_word_is_float", TypeBool, "fn_is_float", "fn_is_double"),
		bind("__joss_word_is_null", TypeBool, "fn_is_null"),
		bind("__joss_word_is_string", TypeBool, "fn_is_string"),
		bind("__joss_word_is_array", TypeBool, "joss_is_array", "fn_is_array"),
		bind("__joss_word_is_map", TypeBool, "joss_is_map", "fn_is_map"),
	}
	kind := bind("__joss_word_kind", TypeI64, "fn___joss_value_kind")
	for _, predicate := range predicates {
		kind.enabled = kind.enabled || predicate.enabled
	}
	truth := bind("__joss_word_truthy", TypeBool, "joss_is_truthy", "fn_is_truthy", "fn_boolval")
	unbox := bind("__joss_word_payload", TypeI64, "joss_unbox_value")
	present := bind("__joss_word_present", TypeBool, "joss_is_not_null", "fn_is_not_null")
	if !unbox.enabled && !present.enabled && !truth.enabled && !kind.enabled {
		return nil
	}
	decimal := prog.Functions["__joss_decimal_truthy"]
	if truth.enabled && decimal != nil && (decimal.SourceFile != "<std/math/decimal.joss>" || len(decimal.Params) != 1 || decimal.Params[0].Type().Kind != TypeKindPtr || !decimal.ReturnType.Equal(TypeBool)) {
		return fmt.Errorf("invalid decimal truth owner or ABI")
	}
	missing := owner{truth.enabled && decimal == nil, "__joss_word_missing_decimal", []string{"fn___joss_decimal_truthy"}, TypeBool}
	entries := append([]owner{missing, truth, kind, unbox, present}, predicates...)
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[wordSource] = true
	for _, e := range entries {
		if !e.enabled {
			continue
		}
		for _, symbol := range append([]string{e.name}, e.aliases...) {
			name := strings.TrimPrefix(symbol, "fn_")
			if prog.Functions[name] != nil || prog.Functions["fn_"+name] != nil {
				return fmt.Errorf("reserved value symbol %s", name)
			}
		}
		graph.LiveFunctions[e.name] = true
	}
	prepared, err := wordLibrary()
	if err != nil {
		return err
	}
	lib, err := LowerAndVerify(prepared, "value_words", graph)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.enabled {
			continue
		}
		f := lib.Functions[e.name]
		if f == nil || f.SourceFile != wordSource || len(f.Params) != 1 || !f.Params[0].Type().Equal(TypeI64) || !f.ReturnType.Equal(e.result) {
			return fmt.Errorf("invalid value ABI for %s", e.name)
		}
	}
	for _, e := range entries {
		if !e.enabled {
			continue
		}
		for _, alias := range e.aliases {
			label(alias)
		}
		if err := emit(lib.Functions[e.name]); err != nil {
			return err
		}
	}
	return nil
}
