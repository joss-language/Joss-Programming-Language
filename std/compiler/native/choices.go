package nativeleaf

import (
	"fmt"
	"strconv"
)

type interval struct{ lo, hi int64 }
type choice struct {
	scale  int64
	form   *registerForm
	bounds []interval
}

// Verify every range before accepting the projection. An absent operand
// must be provably zero. Negative ranges must fit the signed field.
func parseChoices(lines *[]string, read func() (uint64, error), forms map[string]registerForm) (map[string][]choice, error) {
	n, err := read()
	if err != nil || n == 0 || n > 4096 {
		return nil, fmt.Errorf("invalid selector count")
	}
	result := make(map[string][]choice, n)
	for range n {
		if len(*lines) == 0 {
			return nil, fmt.Errorf("missing selector")
		}
		op := (*lines)[0]
		*lines = (*lines)[1:]
		count, err := read()
		if err != nil || count == 0 || count > 256 || result[op] != nil {
			return nil, fmt.Errorf("invalid selector %q", op)
		}
		for range count {
			if len(*lines) == 0 {
				return nil, fmt.Errorf("%s: missing alternative", op)
			}
			name := (*lines)[0]
			*lines = (*lines)[1:]
			form, ok := forms[name]
			scale, err := read()
			if err != nil || scale == 0 || scale&(scale-1) != 0 {
				return nil, fmt.Errorf("%s: invalid scale", name)
			}
			size, err := read()
			if !ok || err != nil || size == 0 || size%2 != 0 || size > 8 || int(size) > len(*lines) || int(size) < 2*form.arity {
				return nil, fmt.Errorf("%s: invalid alternative %q", op, name)
			}
			c := choice{scale: int64(scale), form: &form, bounds: make([]interval, size/2)}
			if prev := result[op]; len(prev) > 0 && len(prev[0].bounds) != len(c.bounds) {
				return nil, fmt.Errorf("%s: inconsistent input count", op)
			}
			for i := range c.bounds {
				lo, e1 := strconv.ParseInt((*lines)[0], 10, 64)
				hi, e2 := strconv.ParseInt((*lines)[1], 10, 64)
				*lines = (*lines)[2:]
				limit := int64(form.limits[i])
				min, max := int64(0), limit
				if lo < 0 {
					min = -(limit + 1) / 2
					max = limit / 2
				}
				if e1 != nil || e2 != nil || lo > hi || lo < min || hi > max {
					return nil, fmt.Errorf("%s: invalid range for operand %d", name, i)
				}
				c.bounds[i] = interval{lo, hi}
			}
			result[op] = append(result[op], c)
		}
	}
	return result, nil
}

// Select applies the ordered rules projected by Joss, independent of the ISA.
func Select(op string, inputs ...int64) ([8]byte, int, error) {
	t, err := load()
	if err != nil {
		return [8]byte{}, 0, err
	}
alternatives:
	for _, c := range t.choices[op] {
		if len(inputs) != len(c.bounds) {
			break
		}
		var fields [4]uint32
		form := c.form
		for i, v := range inputs {
			if i == len(inputs)-1 && c.scale != 1 {
				if v%c.scale != 0 {
					continue alternatives
				}
				v /= c.scale
			}
			if v < c.bounds[i].lo || v > c.bounds[i].hi {
				continue alternatives
			}
			fields[i] = uint32(v) & form.limits[i]
		}
		return form.encode(fields[:form.arity])
	}
	return [8]byte{}, 0, fmt.Errorf("no matching Joss form for %q with %v", op, inputs)
}
