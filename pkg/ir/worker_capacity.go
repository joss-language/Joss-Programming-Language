package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

const capacitySource = "<std/system/worker_capacity.joss>"

func newCapacityLibrary(osName, arch string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		paths := map[string]bool{capacitySource: true, "<std/sys/worker_capacity." + osName + ".joss>": true}
		env := analyzer.NewEnvironment()
		env.Builtins["__joss_bit_and"] = analyzer.Callable{Name: "__joss_bit_and", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		if osName == "linux" {
			paths["<std/sys/worker_capacity.linux-"+arch+".joss>"] = true
			paths[pagesSource] = true
			env.Builtins["__joss_syscall"] = analyzer.Callable{Name: "__joss_syscall", ReturnType: typesystem.Type{Kind: typesystem.Int}, Variadic: true}
		}
		return prepareEmbeddedUnits("worker capacity", paths, env, std.GetStdlibUnitsForTarget(osName, arch))
	})
}

var capacityLibraries = map[string]func() (*analyzer.PreparedProgram, error){
	"linux/amd64":   newCapacityLibrary("linux", "amd64"),
	"linux/arm64":   newCapacityLibrary("linux", "arm64"),
	"windows/amd64": newCapacityLibrary("windows", "amd64"),
	"windows/arm64": newCapacityLibrary("windows", "arm64"),
	"darwin/amd64":  newCapacityLibrary("darwin", "amd64"),
	"darwin/arm64":  newCapacityLibrary("darwin", "arm64"),
}

// LinkWorkerCapacity also supports IR-only programs. Check every helper
// independently, including the target of an already linked call.
func LinkWorkerCapacity(prog *Program, osName, arch string) (*Program, error) {
	if osName == "android" && arch == "arm64" {
		osName = "linux"
	}
	prepare := capacityLibraries[osName+"/"+arch]
	if prepare == nil {
		return nil, fmt.Errorf("unknown worker capacity target %s/%s", osName, arch)
	}
	entries := []runtimeEntry{
		{"__joss_worker_capacity", capacitySource, TypeI64, []Type{TypeI64}},
		{"__joss_worker_query", "<std/sys/worker_capacity." + osName + ".joss>", TypeI64, []Type{TypeI64}},
	}
	if osName != "darwin" {
		entries = append(entries, runtimeEntry{"__joss_affinity_bits", capacitySource, TypeI64, []Type{TypeI64}})
	}
	if osName == "linux" {
		entries = append(entries, runtimeEntry{"__joss_worker_affinity", "<std/sys/worker_capacity.linux-" + arch + ".joss>", TypeI64, []Type{TypeI64, TypeI64}})
	}
	return linkRuntimeGroup(prog, prepare, entries...)
}
