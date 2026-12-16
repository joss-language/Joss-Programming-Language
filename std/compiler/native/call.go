package nativeleaf

import "fmt"

type callRecipe struct {
	output, preserve, invoke    []frameStep
	direct, spill               []frameStep
	spillBase                   uint32
	zero                        [][]byte
	areas                       []framePlan
	scratch, entry, environment uint32
	reverse                     bool
	order                       []int
}

func (a *StackABI) readCall(cpu string, read func() (uint64, error)) error {
	var r callRecipe
	// The adapter that unboxes a closure defines the register contract.
	// Reject a mismatched seed before any argument can clobber it.
	var used uint32
	for _, reg := range a.registers {
		used |= 1 << reg
	}
	for _, dst := range []*uint32{&r.scratch, &r.entry, &r.environment} {
		n, err := read()
		if err != nil || n >= 31 || used&(1<<n) != 0 {
			return fmt.Errorf("%s: invalid internal call register", cpu)
		}
		*dst = uint32(n)
		used |= 1 << n
	}
	if r.environment != 10 || (cpu == "amd64" && (r.entry != 11 || r.scratch != 0)) ||
		(cpu == "arm64" && (r.entry != 9 || r.scratch != 16)) {
		return fmt.Errorf("%s: incompatible closure ABI", cpu)
	}
	direction, err := read()
	if err != nil || direction > 1 {
		return fmt.Errorf("%s: invalid argument order", cpu)
	}
	r.reverse = direction != 0
	var seen uint32
	for range a.registers {
		i, err := read()
		if err != nil || i >= uint64(a.RegisterCount()) || seen&(1<<i) != 0 {
			return fmt.Errorf("%s: invalid argument index", cpu)
		}
		seen |= 1 << i
		r.order = append(r.order, int(i))
	}
	a.call = r
	return nil
}

type CallPlan struct {
	StackBytes uint32
	abi        *StackABI
	count      int
}
type Argument struct {
	Index       int
	Reg         uint32
	Offset      int32
	Stack, Zero bool
}

// Validate the entire outgoing range once, before emitting any moves.
// A descending frame already reserves space for its widest call.
func (a *StackABI) PlanCall(count int) (CallPlan, error) {
	if a == nil || len(a.call.order) == 0 || len(a.call.order) != len(a.registers) {
		return CallPlan{}, fmt.Errorf("missing internal call plan")
	}
	size, err := a.CallBytes(count)
	if err != nil {
		return CallPlan{}, err
	}
	if a.descending {
		size = 0
	}
	return CallPlan{size, a, count}, nil
}

// Arguments expands the Joss permutation without allocating a slice per call.
func (p CallPlan) Arguments(yield func(Argument) bool) {
	a := p.abi
	n := a.RegisterCount()
	for i := n; i < p.count; i++ {
		index := i
		if a.call.reverse {
			index = p.count - 1 - (i - n)
		}
		off := a.home + uint32(index-n)*a.slot
		if !yield(Argument{Index: index, Reg: a.call.scratch, Stack: true, Offset: int32(off)}) {
			return
		}
	}
	for _, i := range a.call.order {
		if !yield(Argument{Index: i, Reg: a.Register(i), Zero: i >= p.count}) {
			return
		}
	}
}

// Parameter maps an incoming argument to its local slot. A stack argument
// uses the same transfer register as the caller and a frame-relative source.
func (a StackABI) Parameter(index int, frame uint32) (Argument, int32, error) {
	if len(a.call.order) == 0 {
		return Argument{}, 0, fmt.Errorf("missing parameter ABI")
	}
	local, err := a.Local(index)
	if err != nil {
		return Argument{}, 0, err
	}
	arg := Argument{Index: index}
	if index < a.RegisterCount() {
		arg.Reg = a.Register(index)
	} else {
		arg.Reg = a.call.scratch
		arg.Stack = true
		arg.Offset, err = a.Incoming(index, frame)
		if err != nil {
			return Argument{}, 0, err
		}
	}
	return arg, local, nil
}

func (a StackABI) FrameBase() uint32 { return a.saves.base }

func (a *StackABI) readInvocation(cpu string, lines *[]string, read func() (uint64, error), forms map[string]registerForm) error {
	var err error
	a.call.output, err = parseValueSteps(cpu, 0, 0, 0, true, lines, read, forms)
	if err != nil {
		return err
	}
	a.call.preserve, err = parseValueSteps(cpu, 0, 0, 0, true, lines, read, forms)
	if err != nil {
		return err
	}
	width := 0
	if cpu == "amd64" {
		width = 32
	}
	a.call.invoke, err = parseValueSteps(cpu, 0, width, width, true, lines, read, forms)
	if err != nil {
		return err
	}
	// AMD64 reserves a fixed outgoing area and passes argc. ARM64 uses
	// its ordinary frame-access plans and has no direct-call prelude.
	for _, dst := range []*[]frameStep{&a.call.direct, &a.call.spill} {
		if cpu == "amd64" {
			*dst, err = parseValueSteps(cpu, 0, 32, 32, true, lines, read, forms)
			if err != nil {
				return err
			}
		} else if n, err := read(); err != nil || n != 0 {
			return fmt.Errorf("%s: unexpected direct call or spill steps", cpu)
		}
	}
	base, err := read()
	if err != nil || cpu == "amd64" && base != 4 || cpu == "arm64" && base != 31 {
		return fmt.Errorf("%s: invalid outgoing stack base", cpu)
	}
	a.call.spillBase = uint32(base)
	for range a.registers {
		steps, err := parseValueSteps(cpu, 0, 0, 0, true, lines, read, forms)
		if err != nil {
			return err
		}
		var buf [32]byte
		n, err := encodeFrameSteps(buf[:], steps, 0)
		if err != nil || n == 0 {
			return fmt.Errorf("%s: invalid empty argument", cpu)
		}
		a.call.zero = append(a.call.zero, buf[:n:n])
	}
	n, err := read()
	if err != nil || (n == 0) != a.descending {
		return fmt.Errorf("%s: inconsistent outgoing area", cpu)
	}
	if n != 0 {
		a.call.areas, err = parseFramePlans(cpu, a.alignment, uint64(a.alignment), n, true, lines, read, forms)
		if err != nil {
			return err
		}
		if a.call.areas[len(a.call.areas)-1].maximum < 1<<31-1 {
			return fmt.Errorf("%s: incomplete outgoing range", cpu)
		}
	}
	return nil
}

// ClosureOutput reserves one word outside the argument home area.
func (a *StackABI) ClosureOutput() ([32]byte, int, error) {
	var data [32]byte
	if len(a.call.output) == 0 {
		return data, 0, fmt.Errorf("missing closure output plan")
	}
	n, err := encodeFrameSteps(data[:], a.call.output, 0)
	return data, n, err
}

// ClosureStep surrounds argument loading. The entry register is reserved
// before the first transfer and consumed only after the last one.
func (a StackABI) ClosureStep(invoke bool, count int) ([32]byte, int, error) {
	var data [32]byte
	steps := a.call.preserve
	if invoke {
		steps = a.call.invoke
	}
	if len(steps) == 0 || count < 0 || count > 1<<31-1 || (!invoke && count != 0) {
		return data, 0, fmt.Errorf("invalid closure step")
	}
	n, err := encodeFrameSteps(data[:], steps, uint32(count))
	return data, n, err
}

func (a StackABI) CallArea(size uint32, restore bool) ([32]byte, int, error) {
	var data [32]byte
	if a.alignment == 0 || size%a.alignment != 0 {
		return data, 0, fmt.Errorf("unaligned outgoing area %d", size)
	}
	if size == 0 {
		return data, 0, nil
	}
	for _, p := range a.call.areas {
		if size > p.maximum || size&p.zeroMask != 0 {
			continue
		}
		steps := p.entry
		if restore {
			steps = p.exit
		}
		n, err := encodeFrameSteps(data[:], steps, size)
		return data, n, err
	}
	return data, 0, fmt.Errorf("unsupported outgoing area %d", size)
}

// Transfer materializes only the architecture-specific part of a planned
// argument. The backend loads live values before requesting a stack store.
func (p CallPlan) Transfer(arg Argument) ([40]byte, int, error) {
	var buf [40]byte
	a := p.abi
	if a == nil || arg.Index < 0 || arg.Zero == arg.Stack {
		return buf, 0, fmt.Errorf("invalid argument transfer")
	}
	if arg.Zero {
		if arg.Index < p.count || arg.Index >= len(a.call.zero) || arg.Reg != a.Register(arg.Index) {
			return buf, 0, fmt.Errorf("invalid empty register")
		}
		n := copy(buf[:], a.call.zero[arg.Index])
		return buf, n, nil
	}
	if arg.Index < a.RegisterCount() || arg.Index >= p.count || arg.Reg != a.call.scratch || arg.Offset < 0 || uint32(arg.Offset) != a.home+uint32(arg.Index-a.RegisterCount())*a.slot {
		return buf, 0, fmt.Errorf("invalid outgoing stack slot")
	}
	if !a.descending {
		return a.FrameAccess(arg.Reg, a.call.spillBase, arg.Offset, false)
	}
	if len(a.call.spill) == 0 {
		return buf, 0, fmt.Errorf("missing outgoing store")
	}
	n, err := encodeFrameSteps(buf[:], a.call.spill, uint32(arg.Offset))
	return buf, n, err
}

// DirectCall terminates preparation without consuming the closure environment.
func (p CallPlan) DirectCall() ([32]byte, int, error) {
	var buf [32]byte
	if p.abi == nil || p.abi.descending != (len(p.abi.call.direct) != 0) {
		return buf, 0, fmt.Errorf("invalid direct invocation")
	}
	n, err := encodeFrameSteps(buf[:], p.abi.call.direct, uint32(p.count))
	return buf, n, err
}
