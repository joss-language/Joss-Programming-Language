package nativeleaf

import "fmt"

type constantTable struct {
	amd64 [16][4][]frameStep
	arm64 [31][16][]frameStep
}

func parseConstants(lines *[]string, read func() (uint64, error), forms map[string]registerForm) (*constantTable, error) {
	t := new(constantTable)
	plan := func(cpu string, required uint64) ([]frameStep, error) {
		steps, err := parseValueSteps(cpu, ^required, 64, 64, true, lines, read, forms)
		if err != nil {
			return nil, fmt.Errorf("%s constant: %w", cpu, err)
		}
		for _, s := range steps {
			if s.negative || (uint64(s.mask)<<s.shift)&^required != 0 {
				return nil, fmt.Errorf("%s: invalid constant field", cpu)
			}
		}
		return steps, nil
	}
	for reg := range t.amd64 {
		for kind, required := range [...]uint64{0, 0xffffffff, 0xffffffff, ^uint64(0)} {
			steps, err := plan("amd64", required)
			if err != nil {
				return nil, err
			}
			t.amd64[reg][kind] = steps
		}
	}
	for reg := range t.arm64 {
		for mask := range t.arm64[reg] {
			var required uint64
			for lane := range 4 {
				if mask&(1<<lane) != 0 {
					required |= uint64(0xffff) << (lane * 16)
				}
			}
			steps, err := plan("arm64", required)
			if err != nil {
				return nil, err
			}
			t.arm64[reg][mask] = steps
		}
	}
	return t, nil
}

type ConstantMode uint8

const (
	Integer ConstantMode = iota
	FloatBits
	PreserveFlags
)

// Constant returns a whole verified move sequence, including its literal bytes.
func Constant(cpu string, reg uint32, value uint64, mode ConstantMode) ([32]byte, int, error) {
	var data [32]byte
	t, err := load()
	if err != nil {
		return data, 0, err
	}
	if mode > PreserveFlags {
		return data, 0, fmt.Errorf("unknown constant mode %d", mode)
	}
	var steps []frameStep
	switch {
	case cpu == "amd64" && reg < uint32(len(t.constants.amd64)):
		kind := 3
		switch {
		case value == 0 && mode != PreserveFlags:
			kind = 0
		case mode == Integer && value <= 0x7fffffff:
			kind = 1
		case mode == Integer && int64(value) < 0 && int64(value) >= -0x80000000:
			kind = 2
		}
		steps = t.constants.amd64[reg][kind]
	case cpu == "arm64" && reg < uint32(len(t.constants.arm64)):
		mask := 0
		for lane := range 4 {
			if uint16(value>>(lane*16)) != 0 {
				mask |= 1 << lane
			}
		}
		steps = t.constants.arm64[reg][mask]
	default:
		return data, 0, fmt.Errorf("%s: invalid constant destination %d", cpu, reg)
	}
	n, err := encodeValueSteps(data[:], steps, value)
	if err != nil {
		return [32]byte{}, 0, err
	}
	return data, n, nil
}
