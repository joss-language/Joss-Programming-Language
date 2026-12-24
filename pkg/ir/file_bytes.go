package ir

import (
	"fmt"
	"maps"
	"runtime"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

// The reader is linked even for direct IR clients without a standard library.
// Each prepared library belongs to its target, not the compiler host.
func newFileByteLibrary(osName, arch string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		env := analyzer.NewEnvironment()
		env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		env.Builtins["file_get_contents"] = analyzer.Callable{Name: "file_get_contents", ReturnType: typesystem.Type{Kind: typesystem.Mixed}, Variadic: true}
		env.Builtins["check_cancellation"] = analyzer.Callable{Name: "check_cancellation", ReturnType: typesystem.Type{Kind: typesystem.Void}}
		paths := map[string]bool{
			"<std/sys/file_reader.joss>":              true,
			"<std/mem/byte_view.joss>":                true,
			"<std/system/file_bytes.joss>":            true,
			"<std/sys/file_open." + osName + ".joss>": true,
		}
		if osName != "windows" {
			paths["<std/sys/file_open.posix.joss>"] = true
		}
		return prepareEmbeddedUnits("file bytes", paths, env, std.GetStdlibUnitsForTarget(osName, arch))
	})
}

var fileByteLibraries = map[string]func() (*analyzer.PreparedProgram, error){
	"windows/amd64": newFileByteLibrary("windows", "amd64"),
	"windows/arm64": newFileByteLibrary("windows", "arm64"),
	"linux/amd64":   newFileByteLibrary("linux", "amd64"),
	"linux/arm64":   newFileByteLibrary("linux", "arm64"),
	"darwin/amd64":  newFileByteLibrary("darwin", "amd64"),
	"darwin/arm64":  newFileByteLibrary("darwin", "arm64"),
}

func fileByteLibrary(osName, arch string) (*analyzer.PreparedProgram, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := fileByteLibraries[osName+"/"+arch]
	if prepare == nil {
		return nil, fmt.Errorf("no file reader ABI for %s/%s", osName, arch)
	}
	return prepare()
}

func LinkPOSIXStreams(prog *Program, osName, arch string) (*Program, error) {
	const source = "<std/sys/file_open.posix.joss>"
	prepare := func() (*analyzer.PreparedProgram, error) { return fileByteLibrary(osName, arch) }
	return linkRuntimeGroup(prog, prepare,
		runtimeEntry{"__joss_file_posix_read", source, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_posix_write", source, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_posix_seek", source, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_posix_sync", source, TypeI64, []Type{TypeI64}},
		runtimeEntry{"__joss_file_posix_close", source, TypeI64, []Type{TypeI64}},
	)
}

// LinkFileReader supplies the builtin and the TZif adapter with one Joss owner.
// Link before capability selection so the storage externs remain visible.
func LinkFileReader(prog *Program, bytes bool) (*Program, error) {
	return LinkFileReaderForTarget(prog, bytes, runtime.GOOS, runtime.GOARCH)
}

func LinkFileReaderForTarget(prog *Program, bytes bool, targetOS, targetArch string) (*Program, error) {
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
	prepared, err := fileByteLibrary(targetOS, targetArch)
	if err != nil {
		return nil, err
	}
	graph := analyzer.NewReachabilityGraph("")
	for _, unit := range prepared.Units {
		graph.LiveFiles[unit.Path] = true
	}
	graph.LiveFunctions["joss_stream_open"] = true
	graph.LiveFunctions["__joss_stream_read_retry"] = true
	if targetOS != "windows" {
		graph.LiveFunctions["__joss_file_open_flags"] = true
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
		if linked.Functions["fn_"+name] != nil {
			return nil, fmt.Errorf("file byte library symbol conflict: fn_%s", name)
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

// Timezone entry points are architecture-independent and historically
// take only the OS. Android shares the Linux ARM64 stream ABI.
func timezoneArch(targetOS string) string {
	if targetOS == "android" {
		return "arm64"
	}
	return runtime.GOARCH
}

// LinkTimezoneData binds __joss_timezone_data to the pure-Joss owner in
// std/system/file_bytes.joss for the target OS without manual ISA emitters.
func LinkTimezoneData(prog *Program, targetOS string) (*Program, error) {
	const symbol = "__joss_timezone_data"
	if prog == nil || prog.Functions == nil {
		return nil, fmt.Errorf("missing timezone program")
	}
	if prog.Functions[symbol] != nil || prog.Functions["fn_"+symbol] != nil {
		return nil, fmt.Errorf("reserved timezone symbol %s", symbol)
	}
	if targetOS != "windows" && (prog.Functions["file_get_contents"] == nil || prog.Functions["__joss_view_bytes"] == nil) {
		var err error
		prog, err = LinkFileReaderForTarget(prog, true, targetOS, timezoneArch(targetOS))
		if err != nil {
			return nil, err
		}
	}
	owner := "__joss_timezone_data_posix"
	if targetOS == "windows" {
		owner = "__joss_timezone_data_empty"
	}
	prepared, err := fileByteLibrary(targetOS, timezoneArch(targetOS))
	if err != nil {
		return nil, err
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles["<std/system/file_bytes.joss>"] = true
	graph.LiveFunctions[owner] = true
	library, err := LowerAndVerify(prepared, "timezone_data", graph)
	if err != nil {
		return nil, err
	}
	f := library.Functions[owner]
	if f == nil || f.SourceFile != "<std/system/file_bytes.joss>" || len(f.Params) != 0 || !f.ReturnType.Equal(ArrayType(TypeI64)) {
		return nil, fmt.Errorf("invalid Joss timezone ABI for %s", owner)
	}
	copied := *f
	copied.Name = symbol
	linked := *prog
	linked.Functions = maps.Clone(prog.Functions)
	linked.Functions[symbol] = &copied
	return &linked, nil
}

// EmitTimezoneData exposes the timezone data owners to nativeinventory bindings.
func EmitTimezoneData(prog *Program, targetOS string, label func(string), emit func(*Function) error) error {
	if prog == nil || prog.Functions == nil {
		return fmt.Errorf("missing timezone program")
	}
	if prog.Functions["__joss_timezone_data"] != nil || prog.Functions["fn___joss_timezone_data"] != nil {
		return fmt.Errorf("reserved timezone symbol __joss_timezone_data")
	}
	owner := "__joss_timezone_data_posix"
	if targetOS == "windows" {
		owner = "__joss_timezone_data_empty"
	}
	prepared, err := fileByteLibrary(targetOS, timezoneArch(targetOS))
	if err != nil {
		return err
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles["<std/system/file_bytes.joss>"] = true
	graph.LiveFunctions[owner] = true
	library, err := LowerAndVerify(prepared, "timezone_data", graph)
	if err != nil {
		return err
	}
	f := library.Functions[owner]
	if f == nil || f.SourceFile != "<std/system/file_bytes.joss>" || len(f.Params) != 0 || !f.ReturnType.Equal(ArrayType(TypeI64)) {
		return fmt.Errorf("invalid Joss timezone ABI for %s", owner)
	}
	label("fn___joss_timezone_data")
	return emit(f)
}
