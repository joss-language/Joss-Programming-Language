package ir

import "fmt"

// A raw collection depends on an index of the live heap and on its pacing
// history. Both owners are roots of the verified IR. Missing or conflicting
// definitions must never select a second collector on just one CPU.
func VerifyCollectorOwners(prog *Program) error {
	const source = "<std/mem/gc.joss>"
	for _, entry := range []runtimeEntry{
		{"__joss_gc_mark_native", source, TypeBool, []Type{TypeI64, TypeI64, TypeI64, TypeI64, TypeI64, TypeI64}},
		{"__joss_gc_pace_native", source, TypeI64, []Type{TypeI64, TypeI64, TypeI64, TypeI64, TypeI64}},
		{"__joss_gc_record_pause", source, TypeVoid, []Type{TypeI64, TypeI64, TypeI64}},
	} {
		if prog == nil || prog.Functions["fn_"+entry.name] != nil || !entry.matches(prog.Functions[entry.name]) {
			return fmt.Errorf("invalid or missing collector owner %s in %s", entry.name, source)
		}
	}
	return nil
}
