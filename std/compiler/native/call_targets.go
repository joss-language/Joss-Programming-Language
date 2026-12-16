package nativeleaf

import (
	"fmt"
	"strings"
)

type callKey struct{ scope, name, operand string }
type CallTarget struct{ Owner, Label, Inline string }

func parseCallTargets(lines *[]string, read func() (uint64, error)) (map[callKey]CallTarget, error) {
	if len(*lines) == 0 || (*lines)[0] != "calls-v1" {
		return nil, fmt.Errorf("missing call target table")
	}
	*lines = (*lines)[1:]
	count, err := read()
	if err != nil || count == 0 || count > 1024 || uint64(len(*lines)) < count*5 {
		return nil, fmt.Errorf("invalid call target count")
	}
	targets := make(map[callKey]CallTarget, count)
	for range count {
		row := (*lines)[:5]
		*lines = (*lines)[5:]
		key := callKey{row[0], row[1], row[2]}
		target := CallTarget{Owner: row[3], Label: row[4]}
		if target.Owner == "-" {
			target.Owner = ""
		}
		if key.scope != "direct" && key.scope != "runtime" && key.scope != "builtin" {
			return nil, fmt.Errorf("invalid call scope %q", key.scope)
		}
		if key.operand != "any" && key.operand != "integer" && key.operand != "float" && key.operand != "bool" && key.operand != "string" && key.operand != "ordinal-extra" {
			return nil, fmt.Errorf("invalid call operand %q", key.operand)
		}
		if key.name == "" {
			return nil, fmt.Errorf("missing call name")
		}
		switch target.Label {
		case "copy", "integer.toFloat", "float.truncate":
			if key.scope == "runtime" || target.Owner != "" || key.operand == "any" ||
				target.Label == "integer.toFloat" && key.operand != "integer" ||
				target.Label == "float.truncate" && key.operand != "float" {
				return nil, fmt.Errorf("invalid inline call %v", key)
			}
			target.Inline, target.Label = target.Label, ""
		default:
			if !(strings.HasPrefix(target.Label, "joss_") || strings.HasPrefix(target.Label, "fn_")) || target.Owner != "" && target.Label != "fn_"+target.Owner {
				return nil, fmt.Errorf("invalid call target %q", key.name)
			}
		}
		if _, ok := targets[key]; ok {
			return nil, fmt.Errorf("duplicate call target %v", key)
		}
		targets[key] = target
	}
	for key := range targets {
		key.operand = "any"
		if _, ok := targets[key]; !ok {
			return nil, fmt.Errorf("incomplete call target %s", key.name)
		}
	}
	return targets, nil
}

// A missing rule means ordinary symbol resolution, never a synthetic value.
func LookupCall(scope, name, operand string) (CallTarget, bool, error) {
	table, err := load()
	if err != nil {
		return CallTarget{}, false, err
	}
	target, ok := table.calls[callKey{scope, name, operand}]
	if !ok && operand != "any" {
		target, ok = table.calls[callKey{scope, name, "any"}]
	}
	return target, ok, nil
}
