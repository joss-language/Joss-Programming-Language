package nativeleaf

import (
	"fmt"
	"math/bits"
	"strings"
)

type frameStep struct {
	form              registerForm
	operands          [4]uint32
	slot, shift, mask uint32
	negative          bool
}
type framePlan struct {
	maximum, zeroMask uint32
	entry, exit       []frameStep
}
type stackWalk struct {
	platform      string
	stride, extra uint32
	steps         []frameStep
}
type frameABI struct {
	walk               stackWalk
	stack              StackABI
	alignment, minimum uint32
	plans              []framePlan
}

func parseFrames(lines *[]string, read func() (uint64, error), forms map[string]registerForm) (map[string]frameABI, error) {
	count, err := read()
	if err != nil || count != 2 {
		return nil, fmt.Errorf("invalid frame ABI count")
	}
	out := make(map[string]frameABI, count)
	for range count {
		if len(*lines) == 0 {
			return nil, fmt.Errorf("missing frame ABI")
		}
		cpu := (*lines)[0]
		*lines = (*lines)[1:]
		if (cpu != "amd64" && cpu != "arm64") || out[cpu].alignment != 0 {
			return nil, fmt.Errorf("invalid frame ABI %q", cpu)
		}
		align, e1 := read()
		minimum, e2 := read()
		stack, err := parseStackABI(read, uint32(align))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", cpu, err)
		}
		if err := stack.readCall(cpu, read); err != nil {
			return nil, err
		}
		if err := stack.readInvocation(cpu, lines, read, forms); err != nil {
			return nil, err
		}
		if err := stack.readSaves(cpu, lines, read, forms); err != nil {
			return nil, err
		}
		if err := stack.readAddresses(cpu, lines, read, forms); err != nil {
			return nil, err
		}
		if len(*lines) == 0 {
			return nil, fmt.Errorf("%s: missing stack walk", cpu)
		}
		platform := (*lines)[0]
		*lines = (*lines)[1:]
		stride, sErr := read()
		extra, xErr := read()
		if platform == "" || sErr != nil || xErr != nil || stride < 1024 || stride > 65536 || stride&(stride-1) != 0 || extra >= stride {
			return nil, fmt.Errorf("%s: invalid stack walk", cpu)
		}
		walkSteps, err := parseFrameSteps(cpu, 1, framePlan{maximum: 1<<31 - 1}, true, lines, read, forms)
		if err != nil {
			return nil, err
		}
		n, e3 := read()
		if e1 != nil || e2 != nil || e3 != nil || align == 0 || align&(align-1) != 0 || minimum == 0 || minimum%align != 0 || n == 0 || n > 64 {
			return nil, fmt.Errorf("%s: invalid frame alignment or count", cpu)
		}
		abi := frameABI{walk: stackWalk{platform, uint32(stride), uint32(extra), walkSteps}, stack: stack, alignment: uint32(align), minimum: uint32(minimum)}
		abi.plans, err = parseFramePlans(cpu, abi.alignment, minimum, n, false, lines, read, forms)
		if err != nil {
			return nil, err
		}
		out[cpu] = abi
	}
	return out, nil
}

func parseFramePlans(cpu string, alignment uint32, minimum, n uint64, both bool, lines *[]string, read func() (uint64, error), forms map[string]registerForm) ([]framePlan, error) {
	if n == 0 || n > 64 {
		return nil, fmt.Errorf("%s: invalid frame plan count", cpu)
	}
	plans := make([]framePlan, 0, n)
	var err error
	var previous uint64
	for range n {
		maximum, e1 := read()
		zero, e2 := read()
		if e1 != nil || e2 != nil || maximum < minimum || maximum <= previous || maximum > 1<<31-1 || zero > maximum {
			return nil, fmt.Errorf("%s: invalid frame size range", cpu)
		}
		if zero == 0 {
			previous = maximum
		}
		p := framePlan{maximum: uint32(maximum), zeroMask: uint32(zero)}
		p.entry, err = parseFrameSteps(cpu, alignment, p, true, lines, read, forms)
		if err != nil {
			return nil, err
		}
		p.exit, err = parseFrameSteps(cpu, alignment, p, both, lines, read, forms)
		if err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	if plans[len(plans)-1].zeroMask != 0 {
		return nil, fmt.Errorf("%s: incomplete frame alternatives", cpu)
	}
	return plans, nil
}

func parseFrameSteps(cpu string, alignment uint32, p framePlan, entry bool, lines *[]string, read func() (uint64, error), forms map[string]registerForm) ([]frameStep, error) {
	return parseValueSteps(cpu, uint64(alignment-1|p.zeroMask), bits.Len32(p.maximum), 32, entry, lines, read, forms)
}

// A plan consumes disjoint slices of one input, optionally negated for stack adjustments.
func parseValueSteps(cpu string, implicit uint64, requiredBits, limit int, entry bool, lines *[]string, read func() (uint64, error), forms map[string]registerForm) ([]frameStep, error) {
	length, err := read()
	if err != nil || length == 0 || length > 16 {
		return nil, fmt.Errorf("%s: invalid frame step count", cpu)
	}
	total := uint64(0)
	covered := implicit
	steps := make([]frameStep, 0, length)
	for range length {
		if len(*lines) == 0 {
			return nil, fmt.Errorf("%s: missing frame step", cpu)
		}
		name := (*lines)[0]
		*lines = (*lines)[1:]
		form, ok := forms[name]
		arity, err := read()
		total += form.size
		if !ok || !strings.HasPrefix(name, cpu+".") || err != nil || int(arity) != form.arity || total > 32 {
			return nil, fmt.Errorf("invalid frame step %q", name)
		}
		step := frameStep{form: form}
		for i := range form.arity {
			v, err := read()
			if err != nil || v > uint64(form.limits[i]) {
				return nil, fmt.Errorf("%s: invalid frame operand", name)
			}
			step.operands[i] = uint32(v)
		}
		slot, e1 := read()
		shift, e2 := read()
		width, e3 := read()
		neg, e4 := read()
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || slot > arity || width > 32 || shift+width > uint64(limit) || neg > 1 || (slot == 0) != (width == 0) || slot == 0 && (shift != 0 || neg != 0) {
			return nil, fmt.Errorf("%s: invalid frame field", name)
		}
		if slot != 0 {
			mask := uint32(1)<<width - 1
			if step.operands[slot-1] != 0 || mask > form.limits[slot-1] {
				return nil, fmt.Errorf("%s: frame field does not fit", name)
			}
			step.slot, step.shift, step.mask, step.negative = uint32(slot), uint32(shift), mask, neg != 0
			if covered & ^implicit & (uint64(mask)<<shift) != 0 {
				return nil, fmt.Errorf("%s: overlapping size fields", name)
			}
			covered |= uint64(mask) << shift
		}
		steps = append(steps, step)
	}
	// A fixed exit may restore the stack from a frame pointer.
	needsSize := entry || covered != implicit
	required := uint64(1)<<requiredBits - 1
	if needsSize && covered&required != required {
		return nil, fmt.Errorf("%s: incomplete frame displacement", cpu)
	}
	return steps, nil
}

// Frame materializes a complete entry or exit in a private buffer. No
// instruction is published when the request is outside the ABI's range.
func Frame(cpu string, requested int64, exit bool) ([32]byte, int, uint32, error) {
	var dst [32]byte
	t, err := load()
	if err != nil {
		return dst, 0, 0, err
	}
	abi, ok := t.frames[cpu]
	if !ok || requested < 0 || requested > 1<<31-1 {
		return dst, 0, 0, fmt.Errorf("%s: invalid frame request %d", cpu, requested)
	}
	size := (max(uint32(requested), abi.minimum) + abi.alignment - 1) & ^(abi.alignment - 1)
	for _, p := range abi.plans {
		if size > p.maximum || size&p.zeroMask != 0 {
			continue
		}
		steps := p.entry
		if exit {
			steps = p.exit
		}
		n, err := encodeFrameSteps(dst[:], steps, size)
		if err != nil {
			return [32]byte{}, 0, 0, err
		}
		return dst, n, size, nil
	}
	return dst, 0, 0, fmt.Errorf("%s: unrepresentable aligned frame %d", cpu, size)
}

func encodeFrameSteps(dst []byte, steps []frameStep, size uint32) (int, error) {
	return encodeValueSteps(dst, steps, uint64(size))
}

func encodeValueSteps(dst []byte, steps []frameStep, size uint64) (int, error) {
	n := 0
	for i := range steps {
		s := &steps[i]
		args := s.operands
		if s.slot != 0 {
			v := size
			if s.negative {
				v = -v
			}
			args[s.slot-1] = uint32(v>>s.shift) & s.mask
		}
		data, m, err := s.form.encode(args[:s.form.arity])
		if err != nil {
			return 0, err
		}
		if m > len(dst)-n {
			return 0, fmt.Errorf("native plan exceeds output size")
		}
		n += copy(dst[n:], data[:m])
	}

	return n, nil
}

// StackWalk supplies the ordered page reads required by the selected OS.
// It is also used when a caller temporarily allocates an outgoing argument area.
func StackWalk(cpu, platform string, size uint32, entry bool) ([]byte, error) {
	t, err := load()
	if err != nil {
		return nil, err
	}
	abi, ok := t.frames[cpu]
	if !ok || size > 1<<31-1 {
		return nil, fmt.Errorf("%s: invalid stack walk size %d", cpu, size)
	}
	w := abi.walk
	if platform != w.platform {
		return nil, nil
	}
	if entry {
		size += w.extra
	}
	if size < w.stride {
		return nil, nil
	}
	var dst []byte
	for offset := w.stride; ; offset += w.stride {
		var buf [32]byte
		n, err := encodeFrameSteps(buf[:], w.steps, min(offset, size))
		if err != nil {
			return nil, err
		}
		dst = append(dst, buf[:n]...)
		if offset >= size {
			break
		}
	}
	return dst, nil
}
