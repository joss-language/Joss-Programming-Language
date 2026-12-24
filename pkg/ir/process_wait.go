package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const processWaitSource = "<std/sys/process_wait.posix.joss>"

const windowsProcessWaitSource = "<std/sys/process_events.windows.joss>"

const posixProcessTaskSource = "<std/sys/process_task.posix.joss>"

func processTaskSource(osName string) string {
	return "<std/sys/process_task." + osName + ".joss>"
}

const posixProcessLaunchSource = "<std/sys/process_launch.posix.joss>"

func processLaunchSource(target string) string {
	return "<std/sys/process_launch." + target + ".joss>"
}

func newProcessLaunchLibrary(osName, arch string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		env := analyzer.NewEnvironment()
		for _, name := range []string{"__joss_binary_length", "__joss_syscall", "__joss_bit_and"} {
			env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		}
		paths := map[string]bool{posixProcessLaunchSource: true, processLaunchSource(osName): true, "<std/mem/byte_view.joss>": true}
		for _, path := range []string{posixProcessTaskSource, processTaskSource(osName), futureWaitSource, futureCancelSource, futureIOSource, "<std/system/events.joss>"} {
			paths[path] = true
		}
		paths[posixABISource] = true
		paths[posixFileTaskSource(osName)] = true
		return prepareEmbeddedUnits("POSIX process launch", paths, env, std.GetStdlibUnitsForTarget(osName, arch))
	})
}

var processLaunchLibraries = map[string]func() (*analyzer.PreparedProgram, error){
	"linux/amd64":  newProcessLaunchLibrary("linux", "amd64"),
	"linux/arm64":  newProcessLaunchLibrary("linux", "arm64"),
	"darwin/amd64": newProcessLaunchLibrary("darwin", "amd64"),
	"darwin/arm64": newProcessLaunchLibrary("darwin", "arm64"),
}

// LinkPOSIXProcessLaunch validates the complete set of ABI owners before
// making the public entry point visible to a native program.
func LinkPOSIXProcessLaunch(prog *Program, osName, arch string, cancellable bool) (*Program, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := processLaunchLibraries[osName+"/"+arch]
	if prepare == nil {
		return nil, fmt.Errorf("no process launch ABI for %s/%s", osName, arch)
	}
	entries := []runtimeEntry{
		{"__joss_process_run", posixProcessLaunchSource, TypeI64, []Type{TypeI64}},
		{"__joss_process_start", posixProcessLaunchSource, TypeI64, []Type{TypeI64, TypeI64}},
		{"__joss_process_spawn", processLaunchSource(osName), TypeI64, []Type{TypeI64}},
	}
	source := processLaunchSource(osName)
	if osName == "linux" {
		entries = append(entries, runtimeEntry{"__joss_process_clone", source, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64}})
	}
	entries = append(entries, runtimeEntry{"__joss_process_wait_raw", source, TypeI64, []Type{TypeI64, TypeI64}})
	if osName == "darwin" {
		entries = append(entries,
			runtimeEntry{"__joss_darwin_process_error", source, TypeI64, nil},
			runtimeEntry{"__joss_mem_read_u32_le", "<std/mem/byte_view.joss>", TypeI64, []Type{TypeI64}})
	}
	if cancellable {
		platform := processTaskSource(osName)
		pollArgs := []Type{TypeI64}
		if osName == "darwin" {
			pollArgs = append(pollArgs, TypeI64)
			entries = append(entries, runtimeEntry{"__joss_file_aio_cancel", posixFileTaskSource(osName), TypeVoid, []Type{TypeI64}}, runtimeEntry{"__joss_process_subscribe", platform, TypeI64, []Type{TypeI64, TypeI64, TypeI64}})
		}
		entries = append(entries,
			runtimeEntry{"__joss_process_run_task", posixProcessTaskSource, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_process_reap", posixProcessTaskSource, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_posix_io_register", posixProcessTaskSource, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_posix_io_release", posixProcessTaskSource, TypeVoid, []Type{TypeI64}},
			runtimeEntry{"__joss_future_io_update", futureIOSource, TypeI64, []Type{TypeI64, TypeI64}},
			runtimeEntry{"__joss_posix_io_signal", platform, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_process_eventfd", platform, TypeI64, nil},
			runtimeEntry{"__joss_process_register", platform, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_process_poll", platform, TypeI64, pollArgs},
			runtimeEntry{"__joss_process_close", platform, TypeI64, []Type{TypeI64}},
		)
	}
	return linkRuntimeGroup(prog, prepare, entries...)
}

func LinkWindowsProcessWait(prog *Program, cancellable bool) (*Program, error) {
	entries := []runtimeEntry{{"__joss_process_wait_one", windowsProcessWaitSource, TypeI64, []Type{TypeI64, TypeI64}}}
	if cancellable {
		entries = append(entries,
			runtimeEntry{"__joss_process_wait_task", windowsProcessWaitSource, TypeI64, []Type{TypeI64, TypeI64}},
			runtimeEntry{"__joss_process_events", processEventsSource("windows"), TypeI64, []Type{TypeI64, TypeI64}},
			runtimeEntry{"__joss_process_eventfd", windowsProcessWaitSource, TypeI64, nil},
			runtimeEntry{"__joss_process_register", windowsProcessWaitSource, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_process_poll", windowsProcessWaitSource, TypeI64, []Type{TypeI64}},
			runtimeEntry{"__joss_process_close", windowsProcessWaitSource, TypeI64, []Type{TypeI64}},
		)
	}
	return linkRuntimeGroup(prog, processEventLibraries["windows"], entries...)
}

// No host-specific declarations are visible here. The POSIX owner uses a
// single wait4 adapter with the same two-word ABI on all supported targets.
var processWaitLibrary = sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
	return prepareEmbeddedUnits("POSIX process wait", map[string]bool{processWaitSource: true}, analyzer.NewEnvironment(), std.GetStdlibUnitsForTarget("linux", "amd64"))
})

// LinkProcessWait is also used by IR-only clients that bypass source lowering.
func LinkProcessWait(prog *Program, osName, arch string) (*Program, error) {
	switch osName + "/" + arch {
	case "linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "android/arm64":
		return linkRuntimeFunction(prog, "__joss_process_wait", processWaitSource, processWaitLibrary, TypeI64, TypeI64, TypeI64, TypeI64)
	}
	return nil, fmt.Errorf("no POSIX process wait ABI for %s/%s", osName, arch)
}

func processEventsSource(osName string) string {
	return "<std/sys/process_events." + osName + ".joss>"
}

func newProcessEventsLibrary(osName, builtin string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		env := analyzer.NewEnvironment()
		env.Builtins[builtin] = analyzer.Callable{Name: builtin, ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		paths := map[string]bool{processEventsSource(osName): true}
		if osName == "windows" {
			paths["<std/system/events.joss>"] = true
		}
		return prepareEmbeddedUnits("process events", paths, env, std.GetStdlibUnitsForTarget(osName, "amd64"))
	})
}

// Both supported CPUs use the same event records on a given OS.
var processEventLibraries = map[string]func() (*analyzer.PreparedProgram, error){
	"linux":   newProcessEventsLibrary("linux", "__joss_syscall"),
	"darwin":  newProcessEventsLibrary("darwin", "__joss_bit_and"),
	"windows": newProcessEventsLibrary("windows", "__joss_bit_or"),
}

// LinkProcessEvents only links cancellable waits. A process started from
// the main thread uses the ordinary blocking wait even in an async image.
func LinkProcessEvents(prog *Program, osName, arch string) (*Program, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := processEventLibraries[osName]
	if prepare == nil || (arch != "amd64" && arch != "arm64") {
		return nil, fmt.Errorf("no process event ABI for %s/%s", osName, arch)
	}
	source := processEventsSource(osName)
	entries := []runtimeEntry{{"__joss_process_events", source, TypeI64, []Type{TypeI64, TypeI64}}}
	if osName == "darwin" {
		entries = append(entries, runtimeEntry{"__joss_process_signal", source, TypeI64, []Type{TypeI64, TypeI64}})
	}
	return linkRuntimeGroup(prog, prepare, entries...)
}
