package ir

import (
	"fmt"
	"maps"
	"slices"

	"github.com/jossecurity/joss/pkg/analyzer"
)

type runtimeEntry struct {
	name, source string
	result       Type
	params       []Type
}

func (entry runtimeEntry) matches(f *Function) bool {
	if f == nil || f.SourceFile != entry.source || len(f.Params) != len(entry.params) || !f.ReturnType.Equal(entry.result) {
		return false
	}
	for n, arg := range entry.params {
		if !f.Params[n].Type().Equal(arg) {
			return false
		}
	}
	return true
}

// linkRuntimeGroup validates a closed group of hooks as a unit. Lowering a
// caller may also emit a callee already present in a partial IR program.
// Verify both signatures, preserving the caller's original function objects.
func linkRuntimeGroup(prog *Program, prepare func() (*analyzer.PreparedProgram, error), entries ...runtimeEntry) (*Program, error) {
	if prog == nil || prog.Functions == nil {
		return nil, fmt.Errorf("missing runtime program")
	}
	missing := false
	for _, entry := range entries {
		if prog.Functions["fn_"+entry.name] != nil {
			return nil, fmt.Errorf("reserved runtime alias %s", entry.name)
		}
		if f := prog.Functions[entry.name]; f == nil {
			missing = true
		} else if !entry.matches(f) {
			return nil, fmt.Errorf("invalid %s owner or ABI", entry.name)
		}
	}
	if !missing {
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
	for _, entry := range entries {
		graph.LiveFunctions[entry.name] = true
	}
	library, err := LowerAndVerify(prepared, entries[0].name, graph, PipelineOptions{runtimeRoots: slices.Sorted(maps.Keys(graph.LiveFunctions))})
	if err != nil {
		return nil, err
	}
	if len(library.Functions) != len(entries) {
		return nil, fmt.Errorf("unexpected runtime dependency in %s: %v", entries[0].name, slices.Sorted(maps.Keys(library.Functions)))
	}
	linked := *prog
	linked.Functions = maps.Clone(prog.Functions)
	for _, entry := range entries {
		f := library.Functions[entry.name]
		if !entry.matches(f) {
			return nil, fmt.Errorf("missing Joss owner %s", entry.name)
		}
		if linked.Functions[entry.name] == nil {
			linked.Functions[entry.name] = f
		}
	}
	return &linked, nil
}
