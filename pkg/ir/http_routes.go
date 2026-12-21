package ir

import (
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

const routeSelectorSource = "<std/http/route_dispatch.joss>"

// A direct compiler user can supply a project with just the session module.
// Import the same source for that case, without retaining an HTTP server,
// WebSocket loop, middleware, or transport in a project that has none.
var routeSelectorLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	env := analyzer.NewEnvironment()
	for name, kind := range map[string]typesystem.Kind{
		"__joss_string_byte_at": typesystem.Int,
		"__joss_byte_string":    typesystem.String,
		"count":                 typesystem.Int, "intval": typesystem.Int,
		"implode": typesystem.String,
	} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
	}
	return prepareEmbeddedLibrary("HTTP route selector", map[string]bool{
		routeSelectorSource: true, "<std/http/route_matching.joss>": true,
	}, env)
})

func (l *Lowerer) linkRouteSelector() error {
	linked, err := linkRuntimeFunction(l.prog, "__joss_http_route_request", routeSelectorSource, routeSelectorLibrary, TypeString,
		TypeString, TypeString, TypeMixed, PtrType(StructType("map", nil)), ArrayType(TypeString), PtrType(StructType("map", nil)), ArrayType(TypeI64), TypeBool,
		TypeMixed, TypeMixed, TypeMixed, TypeMixed)
	if err != nil {
		return err
	}
	l.prog = linked
	return nil
}
