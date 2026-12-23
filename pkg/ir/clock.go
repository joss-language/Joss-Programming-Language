package ir

import (
	"fmt"
	"sync"

	"github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/typesystem"
)

const windowsClockSource = "<std/date/windows_clock.joss>"

const posixClockSource = "<std/date/posix_clock.joss>"

var windowsClockLibrary = clockLibrary(windowsClockSource)
var posixClockLibrary = clockLibrary(posixClockSource)

func clockLibrary(source string) func() (*analyzer.PreparedProgram, error) {
	return sync.OnceValues(func() (*analyzer.PreparedProgram, error) {
		env := analyzer.NewEnvironment()
		for name, kind := range map[string]typesystem.Kind{"intval": typesystem.Int, "floatval": typesystem.Float, "__joss_bit_and": typesystem.Int} {
			env.Builtins[name] = analyzer.Callable{Name: name, ReturnType: typesystem.Type{Kind: kind}, Variadic: true}
		}
		paths := map[string]bool{source: true, pagesSource: true}
		return prepareEmbeddedLibrary("system clock", paths, env)
	})
}

// EmitClock also supplies the same owners for partial programs and direct IR.
func EmitClock(prog *Program, os string, seconds, precise bool, label func(string), emit func(*Function) error) error {
	return EmitClockOwners(prog, os, seconds, precise, false, label, emit)
}

// EmitClockOwners also supplies the current UTC offset for native images.
func EmitClockOwners(prog *Program, os string, seconds, precise, offset bool, label func(string), emit func(*Function) error) error {
	if !seconds && !precise && !offset {
		return nil
	}
	source, prepare, primitive := posixClockSource, posixClockLibrary, "joss_posix_clock"
	timeOwner, instantOwner := "__joss_posix_time", "__joss_posix_microtime"
	offsetOwner := "__joss_posix_local_offset"
	switch os {
	case "windows":
		source, prepare, primitive = windowsClockSource, windowsClockLibrary, "joss_windows_clock_ticks"
		timeOwner, instantOwner = "__joss_windows_time", "__joss_windows_microtime"
		offsetOwner = "__joss_windows_local_offset"
	case "darwin":
		instantOwner = "__joss_darwin_microtime"
	case "linux", "android":
	default:
		return fmt.Errorf("unsupported clock platform %s", os)
	}
	prepared, err := prepare()
	if err != nil {
		return err
	}
	graph := analyzer.NewReachabilityGraph("")
	graph.LiveFiles[source] = true
	owners := []struct {
		enabled      bool
		owner, alias string
		arg          Type
		result       Type
	}{
		{seconds, timeOwner, "time", TypeVoid, TypeI64},
		{precise, instantOwner, "microtime", TypeBool, TypeF64},
		{offset, offsetOwner, "__joss_local_utc_offset", TypeVoid, TypeI64},
		{os != "windows" && (seconds || precise), "__joss_posix_instant", "", TypeF64, TypeF64},
	}
	for _, entry := range owners {
		if !entry.enabled {
			continue
		}
		names := []string{entry.owner, "fn_" + entry.owner, primitive}
		if entry.alias != "" {
			names = append(names, entry.alias, "fn_"+entry.alias)
		}
		for _, name := range names {
			if prog.Functions[name] != nil {
				return fmt.Errorf("reserved clock symbol %s", name)
			}
		}
		graph.LiveFunctions[entry.owner] = true
	}
	lib, err := LowerAndVerify(prepared, "system_clock", graph)
	if err != nil {
		return err
	}
	for _, entry := range owners {
		if !entry.enabled {
			continue
		}
		f := lib.Functions[entry.owner]
		arity := 1
		if entry.arg.Equal(TypeVoid) {
			arity = 0
		}
		if f == nil || f.SourceFile != source || len(f.Params) != arity || !f.ReturnType.Equal(entry.result) || (arity == 1 && !f.Params[0].Type().Equal(entry.arg)) {
			return fmt.Errorf("invalid clock ABI for %s", entry.owner)
		}
		if entry.alias != "" {
			label("fn_" + entry.alias)
		}
		if err := emit(f); err != nil {
			return err
		}
	}
	return nil
}
