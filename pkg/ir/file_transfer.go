package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

// LinkWindowsStreams checks the owner and ABI of each synchronous adapter.
func LinkWindowsStreams(prog *Program) (*Program, error) {
	return linkRuntimeGroup(prog, fileOverlappedLibrary,
		runtimeEntry{"__joss_file_win_read_sync", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_win_write_sync", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_win_seek", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_win_size", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_win_close", fileOverlappedSource, TypeI64, []Type{TypeI64}},
		runtimeEntry{"__joss_file_win_sync", fileOverlappedSource, TypeI64, []Type{TypeI64}},
		runtimeEntry{"__joss_file_win_read", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_win_write", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_win_extent", fileOverlappedSource, TypeI64, []Type{TypeI64}},
	)
}

const (
	fileAIOSource        = "<std/sys/file_aio.darwin.joss>"
	fileOverlappedSource = "<std/sys/file_overlapped.windows.joss>"
)

func newFileTransferLibrary(osName string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		env := analyzer.NewEnvironment()
		env.Builtins["check_cancellation"] = analyzer.Callable{Name: "check_cancellation", ReturnType: typesystem.Type{Kind: typesystem.Void}}
		paths := map[string]bool{}
		if osName == "windows" {
			paths[fileOverlappedSource] = true
			paths["<std/sys/win32.joss>"] = true
			env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		} else {
			paths[fileAIOSource] = true
			env.Builtins["__joss_syscall"] = analyzer.Callable{Name: "__joss_syscall", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		}
		return prepareEmbeddedUnits("asynchronous file transfer", paths, env, std.GetStdlibUnitsForTarget(osName, "amd64"))
	})
}

var (
	fileAIOLibrary        = newFileTransferLibrary("darwin")
	fileOverlappedLibrary = newFileTransferLibrary("windows")
)

// LinkFileTransfer is reached only from the asynchronous platform adapters.
// Both architectures share one record layout and one policy on each OS.
func LinkFileTransfer(prog *Program, osName, arch string) (*Program, error) {
	switch osName + "/" + arch {
	case "darwin/amd64", "darwin/arm64":
		return linkRuntimeFunction(prog, "__joss_file_aio_wait", fileAIOSource, fileAIOLibrary, TypeI64, TypeI64, TypeBool, TypeI64)
	case "windows/amd64", "windows/arm64":
		return linkRuntimeGroup(prog, fileOverlappedLibrary,
			runtimeEntry{"__joss_file_overlapped_begin", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeBool}},
			runtimeEntry{"__joss_file_overlapped_complete", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeBool}},
		)
	}
	return nil, fmt.Errorf("no platform file transfer ABI for %s/%s", osName, arch)
}
