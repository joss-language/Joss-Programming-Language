package ir

import (
	"fmt"
	"maps"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

var fileByteLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	env.Builtins["file_get_contents"] = analyzer.Callable{Name: "file_get_contents", ReturnType: typesystem.Type{Kind: typesystem.Mixed}, Variadic: true}
	env.Builtins["check_cancellation"] = analyzer.Callable{Name: "check_cancellation", ReturnType: typesystem.Type{Kind: typesystem.Void}}
	return prepareEmbeddedLibrary("file bytes", map[string]bool{"<std/sys/file_reader.joss>": true, "<std/mem/byte_view.joss>": true, "<std/system/file_bytes.joss>": true}, env)
})

// LinkFileReader supplies the builtin and the TZif adapter with one Joss owner.
// Link before capability selection so the storage externs remain visible.
func LinkFileReader(prog *Program, bytes bool) (*Program, error) {
	const symbol = "__joss_file_get_bytes"
	const owner = "__joss_read_file_bytes"
	if prog == nil || prog.Functions == nil {
		return nil, fmt.Errorf("missing file byte program")
	}
	if prog.Functions["file_get_contents"] != nil || prog.Functions["fn_file_get_contents"] != nil {
		return nil, fmt.Errorf("reserved file_get_contents symbol")
	}
	if prog.Functions[symbol] != nil || prog.Functions["fn_"+symbol] != nil {
		return nil, fmt.Errorf("reserved file byte symbol %s", symbol)
	}
	prepared, err := fileByteLibrary()
	if err != nil {
		return nil, err
	}
	graph := analyzer.NewReachabilityGraph("")
	for _, unit := range prepared.Units {
		graph.LiveFiles[unit.Path] = true
	}
	for _, name := range []string{"__joss_read_contents", "__joss_read_open_file", "__joss_view_size", "__joss_view_storage", "__joss_view_has_nul", "__joss_view_init_binary", "__joss_mem_write_word"} {
		graph.LiveFunctions[name] = true
	}
	if bytes {
		for _, name := range []string{owner, "__joss_view_bytes", "__joss_view_base", "__joss_mem_read_word"} {
			graph.LiveFunctions[name] = true
		}
	}
	library, err := LowerAndVerify(prepared, "file_bytes", graph)
	if err != nil {
		return nil, err
	}
	contents := library.Functions["__joss_read_contents"]
	if contents == nil || len(contents.Params) != 1 || !contents.Params[0].Type().Equal(TypeString) || !contents.ReturnType.Equal(TypeMixed) {
		return nil, fmt.Errorf("invalid Joss file reader ABI")
	}
	if bytes {
		reader := library.Functions[owner]
		if reader == nil || len(reader.Params) != 1 || !reader.Params[0].Type().Equal(TypeString) || !reader.ReturnType.Equal(ArrayType(TypeI64)) {
			return nil, fmt.Errorf("invalid Joss file byte reader ABI")
		}
	}
	linked := *prog
	linked.Functions = maps.Clone(prog.Functions)
	for name, f := range library.Functions {
		if name == "__joss_read_contents" {
			name = "file_get_contents"
			f.Name = name
		}
		if name == owner {
			name = symbol
			f.Name = symbol
		}
		if existing := linked.Functions[name]; existing != nil {
			if existing.SourceFile != f.SourceFile || !existing.ReturnType.Equal(f.ReturnType) || len(existing.Params) != len(f.Params) {
				return nil, fmt.Errorf("file byte library symbol conflict: %s", name)
			}
			for i, p := range f.Params {
				if !existing.Params[i].Type().Equal(p.Type()) {
					return nil, fmt.Errorf("file byte library parameter conflict: %s", name)
				}
			}
			continue
		}
		linked.Functions[name] = f
	}
	return &linked, nil
}
