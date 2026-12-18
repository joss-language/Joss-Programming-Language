package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jossecurity/joss/pkg/ir"
)

// Ask the same IR publishers used by the native builders for every available
// entry. A binding proves the declared source and ABI, not target execution.
// Never execute user code or emit an executable image while indexing.
func (inv *inventory) scanBindings(owners map[string][]string) error {
	prog := ir.NewProgram("nativeinventory")
	all := func(...string) bool { return true }
	target, family := "any/any", "values"
	var aliases []string
	label := func(s string) { aliases = append(aliases, s) }
	emit := func(f *ir.Function) error {
		source := strings.TrimSuffix(strings.TrimPrefix(f.SourceFile, "<"), ">") + ":" + f.Name
		if !slices.Contains(owners[f.Name], source) {
			return fmt.Errorf("unindexed runtime owner %s", source)
		}
		var refs []string
		for _, block := range f.Blocks {
			for _, inst := range block.Instructions {
				switch call := inst.(type) {
				case *ir.CallInst:
					refs = append(refs, call.Callee)
				case *ir.CallRuntimeInst:
					refs = append(refs, call.Func)
				case *ir.ExternCallInst:
					refs = append(refs, call.Symbol)
				}
			}
		}
		groups := map[string][]string{}
		for _, name := range append(aliases, f.Name) {
			key := strings.TrimPrefix(name, "fn_")
			groups[key] = append(groups[key], name)
		}
		aliases = nil
		for key, labels := range groups {
			id := "symbol:" + key
			v := &variant{Source: source, Platform: target, Mode: "JIT+AOT", Labels: sorted(labels), Refs: slices.Clone(refs), Binding: "runtime"}
			// Direct IR can lack the decimal library. Its throwing handler is
			// neither the production decimal implementation nor a success path.
			if (key == "__joss_decimal_format" || key == "__joss_decimal_truthy") && key != f.Name {
				v.Binding = "missing-decimal-error"
			}
			if old := inv.Operations[id]; old != nil {
				for _, prev := range old.Variants {
					if prev.Platform == target && prev.Binding != "" {
						return fmt.Errorf("duplicate runtime binding %s for %s", key, target)
					}
				}
			}
			inv.add(id, v)
			op := inv.Operations[id]
			op.Family = family
			if f.SourceFile == "<std/mem/managed_heap.joss>" {
				op.Family = "memory"
			}
			if v.Binding == "runtime" {
				op.Owners = append(op.Owners, source)
			} else if v.Binding == "missing-decimal-error" {
				// The empty program selects the throw path. Ordinary lowering supplies
				// the decimal library when a boxed decimal is reachable. Keep the two
				// sources distinct and require the same origin as the ABI checks in IR.
				owner := "std/math/decimal.joss:" + key
				if !slices.Contains(owners[key], owner) {
					return fmt.Errorf("missing decimal library owner %s", owner)
				}
				inv.add(id, &variant{Source: owner, Platform: target, Mode: "JIT+AOT", Labels: []string{"fn_" + key}, Binding: "decimal-library"})
				op.Owners = append(op.Owners, owner)
			}
		}
		return nil
	}
	for _, publish := range []func(*ir.Program, func(...string) bool, func(string), func(*ir.Function) error) error{
		ir.EmitManagedCollections, ir.EmitValueWords, ir.EmitWordFormat,
	} {
		if err := publish(prog, all, label, emit); err != nil {
			return err
		}
	}
	if err := ir.EmitFloatFormat(prog, label, emit); err != nil {
		return err
	}
	if err := ir.EmitCheckedDivision(prog, all, emit); err != nil {
		return err
	}
	family = "database"
	if err := ir.EmitGranDBStore(prog, label, emit); err != nil {
		return err
	}
	family = "tasks"
	if err := ir.EmitTimers(prog, true, true, label, emit); err != nil {
		return err
	}
	family = "socket"
	if err := ir.EmitSocketLifecycle(prog, all, label, emit); err != nil {
		return err
	}
	for _, osName := range []string{"linux", "darwin", "windows", "android"} {
		family, target = "system", osName+"/any"
		if err := ir.EmitClock(prog, osName, true, true, label, emit); err != nil {
			return err
		}
		if err := ir.EmitTimezoneData(prog, osName, label, emit); err != nil {
			return err
		}
		if osName == "android" {
			continue
		}
		family = "socket"
		for _, arch := range []string{"amd64", "arm64"} {
			target = osName + "/" + arch
			if osName == "windows" {
				if err := ir.EmitWindowsSocketTLS(prog, arch, emit); err != nil {
					return err
				}
			} else if err := ir.EmitSocketTransfer(prog, osName, arch, label, emit); err != nil {
				return err
			}
		}
	}
	if len(aliases) > 0 {
		return fmt.Errorf("unbound runtime labels %v", aliases)
	}
	return nil
}
