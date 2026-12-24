package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

// A raw collection depends on an index of the live heap and on its pacing
// history. Both owners are roots of the verified IR. Missing or conflicting
// definitions must never select a second collector on just one CPU.
func VerifyCollectorOwners(prog *Program) error {
	const source = "<std/mem/gc.joss>"
	for _, entry := range []runtimeEntry{
		{"__joss_gc_mark_native", source, TypeBool, []Type{TypeI64, TypeI64, TypeI64, TypeI64, TypeI64, TypeI64}},
		{"__joss_gc_pace_native", source, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64, TypeI64}},
		{"__joss_gc_record_pause", source, TypeVoid, []Type{TypeI64, TypeI64, TypeI64}},
		{"__joss_gc_sample", source, TypeVoid, []Type{TypeI64, TypeI64, TypeI64, TypeI64}},
	} {
		if prog == nil || prog.Functions["fn_"+entry.name] != nil || !entry.matches(prog.Functions[entry.name]) {
			return fmt.Errorf("invalid or missing collector owner %s in %s", entry.name, source)
		}
	}
	return nil
}

func collectorProbeSource(os string) string { return "<std/sys/gc_probe." + os + ".joss>" }

func collectorProbe(os string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		paths := map[string]bool{collectorProbeSource(os): true}
		switch os {
		case "linux":
			paths[posixABISource] = true
		case "darwin":
			paths[posixClockSource], paths[pagesSource], paths["<std/sys/worker_capacity.darwin.joss>"] = true, true, true
		}
		env := analyzer.NewEnvironment()
		for name, kind := range map[string]typesystem.Kind{"__joss_syscall": typesystem.Int, "__joss_bit_and": typesystem.Int, "intval": typesystem.Int, "floatval": typesystem.Float} {
			env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
		}
		return prepareEmbeddedUnits("collector measurements", paths, env, std.GetStdlibUnitsForTarget(os, "amd64"))
	})
}

var collectorProbes = map[string]func() (*analyzer.PreparedProgram, error){
	"windows": collectorProbe("windows"),
	"linux":   collectorProbe("linux"),
	"darwin":  collectorProbe("darwin"),
}

func LinkCollectorProbe(prog *Program, os string) (*Program, error) {
	if os == "android" {
		os = "linux"
	}
	prepare := collectorProbes[os]
	if prepare == nil {
		return nil, fmt.Errorf("unsupported collector platform %s", os)
	}
	entries := []runtimeEntry{{"__joss_gc_measure", collectorProbeSource(os), TypeI64, []Type{TypeI64, TypeI64}}}
	if os == "darwin" {
		entries = append(entries,
			runtimeEntry{"__joss_posix_monotonic", posixClockSource, TypeI64, []Type{TypeI64, TypeI64}},
			runtimeEntry{"__joss_darwin_gc_pressure", "<std/sys/worker_capacity.darwin.joss>", TypeI64, []Type{TypeI64}},
		)
	}
	return linkRuntimeGroup(prog, prepare, entries...)
}
