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
			for _, path := range []string{futureWaitSource, futureCancelSource, futureIOSource, "<std/system/events.joss>", "<std/mem/byte_view.joss>"} {
				paths[path] = true
			}
			env.Builtins["__joss_binary_length"] = analyzer.Callable{Name: "__joss_binary_length", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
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

const inactiveFileSource = "<std/sys/io_unavailable.joss>"

var inactiveFileLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedLibrary("inactive file adapter", map[string]bool{inactiveFileSource: true}, analyzer.NewEnvironment())
})

func LinkInactiveFileIO(prog *Program) (*Program, error) {
	return linkRuntimeFunction(prog, "__joss_file_unavailable", inactiveFileSource, inactiveFileLibrary, TypeI64)
}

func posixFileTaskSource(osName string) string { return "<std/sys/io_async." + osName + ".joss>" }

// File and process waits publish through the same per-Future slot. Select
// only the operations used by file transfer on the current system.
func LinkPOSIXTaskStreams(prog *Program, osName, arch string) (*Program, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := processLaunchLibraries[osName+"/"+arch]
	if prepare == nil {
		return nil, fmt.Errorf("no asynchronous stream ABI for %s/%s", osName, arch)
	}
	source := posixFileTaskSource(osName)
	entries := []runtimeEntry{
		{"__joss_posix_io_register", posixProcessTaskSource, TypeI64, []Type{TypeI64}},
		{"__joss_future_io_update", futureIOSource, TypeI64, []Type{TypeI64, TypeI64}},
	}
	if osName == "linux" {
		platform := processTaskSource(osName)
		entries = append(entries,
			runtimeEntry{"__joss_posix_io_release", posixProcessTaskSource, TypeVoid, []Type{TypeI64}},
			runtimeEntry{"__joss_posix_io_signal", platform, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_process_eventfd", platform, TypeI64, nil},
			runtimeEntry{"__joss_process_poll", platform, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_file_ring_page_bytes", source, TypeI64, nil},
			runtimeEntry{"__joss_file_ring_setup", source, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_file_ring_enter", source, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
			runtimeEntry{"__joss_file_ring_register", source, TypeBool, []Type{TypeI64}},
		)
	} else {
		entries = append(entries,
			runtimeEntry{"__joss_file_aio_active", source, TypeBool, nil},
			runtimeEntry{"__joss_file_aio_append", source, TypeBool, []Type{TypeI64}},
			runtimeEntry{"__joss_file_aio_transfer", source, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64, TypeBool}},
			runtimeEntry{"__joss_file_aio_suspend", source, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_file_aio_result", source, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_file_aio_cancel", source, TypeVoid, []Type{TypeI64}},
			runtimeEntry{"__joss_file_aio_release", source, TypeVoid, []Type{TypeI64}},
		)
	}
	return linkRuntimeGroup(prog, prepare, entries...)
}

func LinkWindowsTaskStreams(prog *Program) (*Program, error) {
	p, err := LinkWindowsStreams(prog)
	if err != nil {
		return nil, err
	}
	return linkRuntimeGroup(p, fileOverlappedLibrary,
		runtimeEntry{"__joss_future_io_update", futureIOSource, TypeI64, []Type{TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_overlapped_begin", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeBool}},
		runtimeEntry{"__joss_file_overlapped_complete", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeBool}},
		runtimeEntry{"__joss_file_win_register", fileOverlappedSource, TypeI64, []Type{TypeI64}},
		runtimeEntry{"__joss_file_win_cancel", fileOverlappedSource, TypeVoid, []Type{TypeI64}},
		runtimeEntry{"__joss_file_win_result", fileOverlappedSource, TypeI64, []Type{TypeI64}},
		runtimeEntry{"__joss_file_win_available", fileOverlappedSource, TypeBool, nil},
		runtimeEntry{"__joss_file_win_cursor", fileOverlappedSource, TypeBool, []Type{TypeI64}},
		runtimeEntry{"__joss_file_win_receive", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_win_send", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_win_transfer", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeBool}},
		runtimeEntry{"__joss_file_win_begin", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeBool}},
		runtimeEntry{"__joss_file_win_read_task", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
		runtimeEntry{"__joss_file_win_write_task", fileOverlappedSource, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
	)
}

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
