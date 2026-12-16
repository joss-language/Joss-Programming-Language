package nativeleaf

import (
	"fmt"
	"strings"
)

type arithmeticRule struct {
	minimum, maximum int64
	steps            []frameStep
}

func parseArithmetic(lines *[]string, read func() (uint64, error), forms map[string]registerForm) (map[string][]arithmeticRule, error) {
	count, err := read()
	if err != nil || count == 0 || count > 256 {
		return nil, fmt.Errorf("invalid arithmetic rule count")
	}
	rules := make(map[string][]arithmeticRule)
	for range count {
		if len(*lines) == 0 {
			return nil, fmt.Errorf("missing arithmetic operation")
		}
		name := (*lines)[0]
		*lines = (*lines)[1:]
		cpu, rest, ok := strings.Cut(name, ".")
		domain, op, hasOp := strings.Cut(rest, ".")
		lo, e1 := read()
		hi, e2 := read()
		width, e3 := read()
		if !ok || !hasOp || op == "" || (cpu != "amd64" && cpu != "arm64") || e1 != nil || e2 != nil || e3 != nil || hi < lo || hi > 1<<32-1 || width > 32 {
			return nil, fmt.Errorf("invalid arithmetic range for %q", name)
		}
		min, max := int64(lo)-(1<<31), int64(hi)-(1<<31)
		switch domain {
		case "integer", "float":
			if min != 0 || max != 0 || width != 0 {
				return nil, fmt.Errorf("invalid fixed arithmetic rule %s", name)
			}
		case "stack", "immediate":
			if width == 0 {
				if domain != "immediate" || min != max {
					return nil, fmt.Errorf("missing arithmetic field for %s", name)
				}
			} else {
				limit := int64(1) << (width - 1)
				if min != -limit || max != limit-1 {
					return nil, fmt.Errorf("invalid signed arithmetic field for %s", name)
				}
			}
		default:
			return nil, fmt.Errorf("unknown arithmetic domain %q", domain)
		}
		for _, prev := range rules[name] {
			if min >= prev.minimum && max <= prev.maximum {
				return nil, fmt.Errorf("unreachable arithmetic rule %s", name)
			}
		}
		steps, err := parseValueSteps(cpu, 0, int(width), int(width), true, lines, read, forms)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		rules[name] = append(rules[name], arithmeticRule{min, max, steps})
	}
	return rules, nil
}

// Arithmetic requires a matching plan, including for stack displacements.
func Arithmetic(name string, value int64) ([32]byte, int, error) {
	data, n, _, err := selectArithmetic(name, value, false)
	return data, n, err
}

// TryImmediate reports a miss only if a register operation exists.
func TryImmediate(op string, value int64) ([32]byte, int, bool, error) {
	return selectArithmetic("amd64.immediate."+op, value, true)
}

func selectArithmetic(name string, value int64, optional bool) ([32]byte, int, bool, error) {
	var data [32]byte
	t, err := load()
	if err != nil {
		return data, 0, false, err
	}
	for _, rule := range t.arithmetic[name] {
		if value < rule.minimum || value > rule.maximum {
			continue
		}
		n, err := encodeValueSteps(data[:], rule.steps, uint64(value))
		if err != nil {
			return [32]byte{}, 0, false, err
		}
		return data, n, true, nil
	}
	if op, ok := strings.CutPrefix(name, "amd64.immediate."); optional && ok && len(t.arithmetic["amd64.integer."+op]) != 0 {
		return data, 0, false, nil
	}
	return data, 0, false, fmt.Errorf("unsupported native arithmetic %s (%d)", name, value)
}
