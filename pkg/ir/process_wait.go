package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const processWaitSource = "<std/sys/process_wait.posix.joss>"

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
		return prepareEmbeddedUnits("process events", map[string]bool{processEventsSource(osName): true}, env, std.GetStdlibUnitsForTarget(osName, "amd64"))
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
