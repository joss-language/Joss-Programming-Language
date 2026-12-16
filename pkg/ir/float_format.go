package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

const floatFormatSource = "<std/math/float_format.joss>"

var floatFormatLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	for name, kind := range map[string]typesystem.Kind{"intval": typesystem.Int, "floatval": typesystem.Float, "strval": typesystem.String, "count": typesystem.Int} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
	}
	return prepareEmbeddedLibrary("float format", map[string]bool{floatFormatSource: true}, env)
})

// The runtime calls this entry with the binary64 bits in the ordinary
// scalar argument register. Publish the alias only after verifying both owners.
func EmitFloatFormat(prog *Program, label func(string), emit func(*Function) error) error {
	prepared, err := floatFormatLibrary()
	if err != nil {
		return err
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[floatFormatSource] = true
	names := []string{"__joss_format_f64", "__joss_format_wide_f64"}
	for _, name := range names {
		if prog.Functions[name] != nil || prog.Functions["fn_"+name] != nil || prog.Functions["joss_f64_to_string"] != nil {
			return fmt.Errorf("reserved float formatter %s", name)
		}
		graph.LiveFunctions[name] = true
	}
	library, err := LowerAndVerify(prepared, "float_format", graph)
	if err != nil {
		return err
	}
	for _, name := range names {
		f := library.Functions[name]
		if f == nil || f.SourceFile != floatFormatSource || len(f.Params) != 1 || !f.Params[0].Type().Equal(TypeF64) || !f.ReturnType.Equal(TypeString) {
			return fmt.Errorf("invalid float format ABI for %s", name)
		}
	}
	label("joss_f64_to_string")
	for _, name := range names {
		if err := emit(library.Functions[name]); err != nil {
			return err
		}
	}
	return nil
}

// EmitOrdinalFloat supplies the addressable entry used for conversions
// through a function value. Direct typed calls normally stay inline.
func EmitOrdinalFloat(prog *Program, referenced func(...string) bool, label func(string), emit func(*Function) error) error {
	const name = "__joss_ordinal_float"
	if !referenced("fn_floatval", "fn_doubleval") {
		return nil
	}
	for _, reserved := range []string{name, "fn_" + name, "floatval", "doubleval", "fn_floatval", "fn_doubleval"} {
		if prog.Functions[reserved] != nil {
			return fmt.Errorf("reserved ordinal conversion %s", reserved)
		}
	}
	linked, err := linkRuntimeFunction(prog, name, floatFormatSource, floatFormatLibrary, TypeF64, TypeI64)
	if err != nil {
		return err
	}
	label("fn_floatval")
	label("fn_doubleval")
	return emit(linked.Functions[name])
}
