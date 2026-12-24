package ir

import (
	"fmt"
	"strings"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
)

const wordFormatSource = "<std/mem/word_format.joss>"

var wordFormatLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareByteLibrary("word formatting", wordFormatSource)
})

// EmitWordFormat validates each internal word ABI. The decimal formatter is
// optional for direct IR, but a decimal reaching that path must fail loudly.
func EmitWordFormat(prog *Program, needs func(...string) bool, label func(string), emit func(*Function) error) error {
	printMixed := needs("joss_print_mixed")
	strMixed := needs("joss_to_string", "fn_to_string", "fn_strval")
	panicMixed := prog.RuntimeRequirements["mixed_throw"]
	display := printMixed || strMixed || panicMixed
	printFloat := needs("joss_print_f64")
	printBool := needs("joss_print_bool")
	printInt := needs("joss_print_i64")
	printText := needs("joss_print_string") || printInt || printMixed || printFloat || printBool
	printErr := needs("fn_Console_error")
	console := printText || printErr
	// Formatting a float also formats its integral and fractional parts.
	integer := printInt || display || printFloat || needs("joss_str_concat_i64", "joss_f64_to_string", "joss_i64_to_str", "fn_joss_i64_to_str")
	boolean := display || printBool || needs("joss_bool_to_str")
	if !integer && !boolean && !console {
		return nil
	}
	decimal := prog.Functions["__joss_decimal_format"]
	if display && decimal != nil && (decimal.SourceFile != "<std/math/decimal.joss>" || len(decimal.Params) != 1 || decimal.Params[0].Type().Kind != TypeKindPtr || !decimal.ReturnType.Equal(TypeString)) {
		return fmt.Errorf("invalid decimal formatting owner or ABI")
	}
	entries := []struct {
		enabled bool
		name    string
		aliases []string
		result  Type
		args    int
	}{
		{display && decimal == nil, "__joss_missing_decimal_format", []string{"fn___joss_decimal_format"}, TypeI64, 1},
		{integer, "__joss_format_i64", []string{"joss_i64_to_str", "fn_joss_i64_to_str"}, TypeI64, 1},
		{boolean, "__joss_format_bool", []string{"joss_bool_to_str"}, TypeI64, 1},
		{display, "__joss_display_word", nil, TypeI64, 1},
		{panicMixed, "__joss_panic_report", nil, TypeVoid, 4},
		{strMixed, "__joss_format_mixed", []string{"joss_to_string", "fn_to_string", "fn_strval"}, TypeI64, 1},
		{console, "__joss_console_write", nil, TypeVoid, 3},
		{console, "__joss_console_line", nil, TypeVoid, 2},
		{printText, "__joss_print_string", []string{"joss_print_string"}, TypeVoid, 1},
		{printErr, "__joss_print_error", []string{"fn_Console_error"}, TypeVoid, 1},
		{printInt, "__joss_print_i64", []string{"joss_print_i64"}, TypeVoid, 1},
		{printMixed, "__joss_print_mixed", []string{"joss_print_mixed"}, TypeVoid, 1},
		{printFloat, "__joss_print_f64", []string{"joss_print_f64"}, TypeVoid, 1},
		{printBool, "__joss_print_bool", []string{"joss_print_bool"}, TypeVoid, 1},
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[wordFormatSource] = true
	const storageName = "__joss_view_storage"
	const storageSource = "<std/mem/byte_view.joss>"
	graph.LiveFiles[storageSource] = true
	graph.LiveFunctions[storageName] = true
	for _, e := range entries {
		if !e.enabled {
			continue
		}
		for _, symbol := range append([]string{e.name}, e.aliases...) {
			name := strings.TrimPrefix(symbol, "fn_")
			if prog.Functions[name] != nil || prog.Functions["fn_"+name] != nil {
				return fmt.Errorf("reserved word formatting symbol %s", name)
			}
		}
		graph.LiveFunctions[e.name] = true
	}
	prep, err := wordFormatLibrary()
	if err != nil {
		return err
	}
	lib, err := LowerAndVerify(prep, "word_format", graph)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.enabled {
			continue
		}
		f := lib.Functions[e.name]
		if f == nil || f.SourceFile != wordFormatSource || len(f.Params) != e.args || !f.ReturnType.Equal(e.result) {
			return fmt.Errorf("invalid word formatting ABI for %s", e.name)
		}
		for _, param := range f.Params {
			if !param.Type().Equal(TypeI64) {
				return fmt.Errorf("invalid word formatting argument for %s", e.name)
			}
		}
	}
	storage := prog.Functions[storageName]
	shared := storage != nil
	if !shared {
		storage = lib.Functions[storageName]
	}
	if prog.Functions["fn_"+storageName] != nil || storage == nil || storage.SourceFile != storageSource || len(storage.Params) != 1 || !storage.Params[0].Type().Equal(TypeString) || !storage.ReturnType.Equal(TypeI64) {
		return fmt.Errorf("invalid word formatting storage owner or ABI")
	}
	if !shared {
		if err := emit(storage); err != nil {
			return err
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

// EmitConsolePayload links the shared byte view after console and panic sites.
func EmitConsolePayload(prog *Program, emit func(*Function) error) error {
	const name = "__joss_console_string_payload"
	if prog.Functions[name] != nil {
		return fmt.Errorf("reserved console payload owner")
	}
	linked, err := linkRuntimeFunction(prog, name, wordFormatSource, wordFormatLibrary, TypeI64, TypeI64, TypeI64)
	if err != nil {
		return err
	}
	return emit(linked.Functions[name])
}

// IsExceptionUnwinder identifies the trusted handler transition.
func IsExceptionUnwinder(fn *Function) bool {
	return fn != nil && fn.SourceFile == wordFormatSource && fn.Name == "__joss_unwind_exception"
}

// EmitExceptionUnwind links the handler transition only for throw trampolines.
func EmitExceptionUnwind(prog *Program, emit func(*Function) error) error {
	const name = "__joss_unwind_exception"
	if prog.Functions[name] != nil {
		return fmt.Errorf("reserved exception unwind owner")
	}
	linked, err := linkRuntimeFunction(prog, name, wordFormatSource, wordFormatLibrary, TypeI64, TypeI64, TypeI64, TypeI64, TypeI64)
	if err != nil {
		return err
	}
	return emit(linked.Functions[name])
}

// EmitTracePush resolves the allocation-free owner used by Joss unwind edges.
func EmitTracePush(prog *Program, emit func(*Function) error) error {
	const name = "__joss_trace_push"
	if prog.Functions[name] != nil || prog.Functions["fn_"+name] != nil {
		return fmt.Errorf("reserved stack trace owner")
	}
	linked, err := linkRuntimeFunction(prog, name, wordFormatSource, wordFormatLibrary, TypeVoid, TypeI64, TypeI64)
	if err != nil {
		return err
	}
	return emit(linked.Functions[name])
}

// EmitPanicReport resolves the diagnostic path after all potential throw sites.
func EmitPanicReport(prog *Program, emit func(*Function) error) error {
	const name = "__joss_panic_text"
	if prog.Functions[name] != nil || prog.Functions["__joss_panic_report"] != nil || prog.Functions["fn___joss_panic_report"] != nil {
		return fmt.Errorf("reserved panic report owner")
	}
	linked, err := linkRuntimeFunction(prog, name, wordFormatSource, wordFormatLibrary, TypeVoid, TypeI64, TypeI64, TypeI64, TypeI64)
	if err != nil {
		return err
	}
	text := linked.Functions[name]
	// String-only programs can use the text writer directly at the common
	// entry point. Never mutate the linked library shared by other builds.
	if !prog.RuntimeRequirements["mixed_throw"] {
		entry := *text
		entry.Name = "__joss_panic_report"
		return emit(&entry)
	}
	return emit(text)
}
