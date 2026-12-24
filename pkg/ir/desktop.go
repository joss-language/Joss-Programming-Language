package ir

import (
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const (
	desktopSource            = "<std/sys/desktop.windows.joss>"
	desktopUnavailableSource = "<std/sys/desktop_unavailable.joss>"
)

var desktopLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	paths := map[string]bool{desktopSource: true, "<std/sys/win32.joss>": true, "<std/mem/byte_view.joss>": true}
	env := analyzer.NewEnvironment()
	for _, name := range []string{"__joss_binary_length", "__joss_bit_and"} {
		env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
	}
	return prepareEmbeddedUnits("Windows desktop", paths, env, std.GetStdlibUnitsForTarget("windows", "amd64"))
})

var desktopUnavailableLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedLibrary("desktop unavailable", map[string]bool{desktopUnavailableSource: true}, analyzer.NewEnvironment())
})

// LinkDesktop binds the application-only entry and both Win64 callbacks as
// one verified unit. A server must not carry shell or window imports.
func LinkDesktop(prog *Program, windowsApp bool) (*Program, error) {
	if !windowsApp {
		return linkRuntimeFunction(prog, "__joss_desktop_unavailable", desktopUnavailableSource, desktopUnavailableLibrary, TypeBool, TypeString)
	}
	return linkRuntimeGroup(prog, desktopLibrary,
		runtimeEntry{"__joss_desktop_open", desktopSource, TypeBool, []Type{TypeString}},
		runtimeEntry{"__joss_desktop_find_window", desktopSource, TypeI64, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_desktop_watch", desktopSource, TypeVoid, []Type{TypeI64, TypeI64}},
	)
}
