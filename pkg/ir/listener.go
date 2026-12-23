package ir

import (
	"fmt"
	"maps"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const listenerEndpoint = "__joss_listener_fd"

// Direct IR clients have no PreparedProgram. Resolve the same embedded
// library as the source pipeline, without modifying the caller's IR.
var listenerLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareByteLibrary("listener", "<std/net/listener.joss>")
})

// Isolated libraries rely on the same authorized byte view and its extern
// declarations. Never duplicate those declarations in a collection owner.
func prepareByteLibrary(name string, sources ...string) (*analyzer.PreparedProgram, error) {
	paths := map[string]bool{"<std/mem/byte_view.joss>": true}
	for _, path := range sources {
		paths[path] = true
	}
	env := analyzer.NewEnvironment()
	env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	if paths[managedHeapSource] {
		env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	}
	return prepareEmbeddedLibrary(name, paths, env)
}

// Each isolated runtime library declares its own dependencies. Do not expose
// compiler-only builtins to unrelated libraries or to the caller's program.
func prepareEmbeddedLibrary(name string, paths map[string]bool, env analyzer.Environment) (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedUnits(name, paths, env, std.GetStdlibUnits())
}

func prepareEmbeddedUnits(name string, paths map[string]bool, env analyzer.Environment, available []analyzer.SourceUnit) (*analyzer.PreparedProgram, error) {
	var units []analyzer.SourceUnit
	for _, unit := range available {
		if paths[unit.Path] {
			units = append(units, unit)
			delete(paths, unit.Path)
		}
	}
	for path := range paths {
		return nil, fmt.Errorf("%s library: missing %s", name, path)
	}
	prepared := analyzer.PrepareProgram(units, env)
	for _, d := range prepared.Diagnostics {
		if d.Severity == diagnostics.SeverityError {
			return nil, fmt.Errorf("%s library: %s", name, d.String())
		}
	}
	return prepared, nil
}

const indexSource = "<std/mem/index_present.joss>"

// A partial standard library may omit the implicit owner of isset indexes.
var indexLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	for name, kind := range map[string]typesystem.Kind{"is_array": typesystem.Bool, "is_int": typesystem.Bool, "is_map": typesystem.Bool, "is_string": typesystem.Bool, "array_key_exists": typesystem.Bool, "intval": typesystem.Int, "count": typesystem.Int, "strval": typesystem.String} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
	}
	return prepareEmbeddedLibrary("index presence", map[string]bool{indexSource: true}, env)
})

func LinkIndexPresence(prog *Program) (*Program, error) {
	return linkRuntimeFunction(prog, "__joss_index_present", indexSource, indexLibrary, TypeBool, TypeMixed, TypeMixed)
}

const dialSource = "<std/net/dial.joss>"

var dialLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	return prepareEmbeddedLibrary("TCP dial", map[string]bool{dialSource: true}, env)
})

// TLS opens its transport through the same owner as Socket::tcp.
func LinkDial(prog *Program) (*Program, error) {
	return linkRuntimeFunction(prog, "__joss_dial_fd", dialSource, dialLibrary, TypeI64, TypeString, TypeString)
}

func LinkListener(prog *Program) (*Program, error) {
	return linkRuntimeFunction(prog, listenerEndpoint, "<std/net/listener.joss>", listenerLibrary, TypeI64, TypeString, TypeString)
}

// Reuse verified source owners. Direct IR and partial projects import the same
// declaration from the embedded standard library without mutating the input.
func linkRuntimeFunction(prog *Program, name, source string, prepare func() (*analyzer.PreparedProgram, error), result Type, params ...Type) (*Program, error) {
	if prog == nil || prog.Functions == nil {
		return nil, fmt.Errorf("missing program for %s", name)
	}
	if prog.Functions["fn_"+name] != nil {
		return nil, fmt.Errorf("reserved runtime alias %s", name)
	}
	entry := runtimeEntry{name, source, result, params}
	if f := prog.Functions[name]; f != nil {
		if !entry.matches(f) {
			return nil, fmt.Errorf("invalid %s owner or ABI", name)
		}
		return prog, nil
	}
	prepared, err := prepare()
	if err != nil {
		return nil, err
	}
	graph := analyzer.NewReachabilityGraph("")
	for _, unit := range prepared.Units {
		graph.LiveFiles[unit.Path] = true
	}
	graph.LiveFunctions[name] = true
	library, err := LowerAndVerify(prepared, name, graph)
	if err != nil {
		return nil, err
	}
	if !entry.matches(library.Functions[name]) {
		return nil, fmt.Errorf("missing Joss owner %s", name)
	}
	linked := *prog
	linked.Functions = maps.Clone(prog.Functions)
	for name, f := range library.Functions {
		if linked.Functions[name] != nil {
			return nil, fmt.Errorf("runtime library symbol conflict: %s", name)
		}
		linked.Functions[name] = f
	}
	return &linked, nil
}

// Physical listener adapters call this Joss function through their internal ABI.
func callsListener(inst Instruction) bool {
	var name string
	switch c := inst.(type) {
	case *CallHostServiceInst:
		return c.ClassName == "Socket" && c.MethodName == "listen"
	case *CallInst:
		name = c.Callee
	case *CallRuntimeInst:
		name = c.Func
	case *CallBuiltinInst:
		name = c.BuiltinID
	}
	return name == "Socket_listen" || name == "fn_Socket_listen"
}

const socketObjectSource = "<std/net/socket_object.joss>"

var socketObjectLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	env.Builtins["__joss_value_kind"] = analyzer.Callable{Name: "__joss_value_kind", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	return prepareEmbeddedLibrary("socket object", map[string]bool{socketObjectSource: true, "<std/mem/byte_view.joss>": true}, env)
})

// EmitSocketLifecycle links the same object layout for accept, listen, dial
// and numeric Linux connections. TLS also closes sockets on failed handshakes.
func EmitSocketLifecycle(prog *Program, needs func(...string) bool, label func(string), emit func(*Function) error) error {
	accept := needs("fn_Socket_accept", "Socket_accept")
	tls := needs("fn_Socket_tls", "Socket_tls")
	tcp := tls || needs("fn_Socket_tcp", "Socket_tcp")
	closeSocket := tls || needs("fn_Socket_close", "Socket_close") || (needs("fn_close") && prog.Functions["close"] == nil)
	listen := needs("fn_Socket_listen", "Socket_listen")
	adopt := listen || tcp || accept || needs("joss_linux_socket_adopt")
	send := needs("fn___joss_socket_send_raw")
	receive := needs("__joss_socket_receive_into")
	step := needs("fn___joss_tls_step")
	if !step && !accept && !closeSocket && !adopt && !send && !receive {
		return nil
	}
	prepared, err := socketObjectLibrary()
	if err != nil {
		return err
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[socketObjectSource] = true
	closeNames := []string{"fn_Socket_close", "Socket_close"}
	if prog.Functions["close"] == nil {
		closeNames = append(closeNames, "fn_close")
	}
	entries := []struct {
		enabled bool
		name    string
		args    []Type
		result  Type
		aliases []string
	}{
		{accept || closeSocket || send || receive, "__joss_socket_address", []Type{TypeMixed}, TypeI64, nil},
		{adopt, "__joss_socket_adopt_fd", []Type{TypeI64}, TypeMixed, []string{"joss_linux_socket_adopt"}},
		{accept, "__joss_accept_socket", []Type{TypeMixed}, TypeMixed, []string{"fn_Socket_accept", "Socket_accept"}},
		{closeSocket, "__joss_dispose_socket", []Type{TypeI64}, TypeI64, nil},
		{closeSocket && !tls, "__joss_close_socket", []Type{TypeMixed}, TypeVoid, closeNames},
		{listen, "__joss_listen_socket", []Type{TypeMixed, TypeMixed}, TypeMixed, []string{"fn_Socket_listen", "Socket_listen"}},
		{tcp, "__joss_tcp_socket", []Type{TypeString, TypeString}, TypeMixed, []string{"fn_Socket_tcp", "Socket_tcp"}},
		{tls, "__joss_close_tls_socket", []Type{TypeMixed}, TypeVoid, closeNames},
		{step, "__joss_tls_step", []Type{TypeI64, TypeI64, TypeI64, TypeI64}, TypeI64, nil},
		{tls, "__joss_tls_handshake", []Type{TypeI64, TypeI64, TypeString}, TypeI64, nil},
		{tls, "__joss_tls_socket", []Type{TypeString, TypeString}, TypeMixed, []string{"fn_Socket_tls", "Socket_tls"}},
		{send || receive, "__joss_socket_io_address", []Type{TypeMixed, TypeI64, TypeI64}, TypeI64, nil},
		{send, "__joss_socket_send_checked", []Type{TypeMixed, TypeI64, TypeI64}, TypeI64, []string{"fn___joss_socket_send_raw"}},
		{receive, "__joss_socket_read_checked", []Type{TypeMixed, TypeI64, TypeI64}, TypeI64, []string{"__joss_socket_receive_into"}},
	}
	for _, e := range entries {
		if !e.enabled {
			continue
		}
		for _, name := range append([]string{e.name, "fn_" + e.name}, e.aliases...) {
			if prog.Functions[name] != nil {
				return fmt.Errorf("reserved socket symbol %s", name)
			}
		}
		graph.LiveFunctions[e.name] = true
	}
	lib, err := LowerAndVerify(prepared, "socket_object", graph)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.enabled {
			continue
		}
		f := lib.Functions[e.name]
		if f == nil || f.SourceFile != socketObjectSource || len(f.Params) != len(e.args) || !f.ReturnType.Equal(e.result) {
			return fmt.Errorf("invalid socket ABI for %s", e.name)
		}
		for i, arg := range e.args {
			if !f.Params[i].Type().Equal(arg) {
				return fmt.Errorf("invalid socket ABI for %s parameter %d", e.name, i)
			}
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
