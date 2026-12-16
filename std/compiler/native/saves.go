package nativeleaf

import (
	"fmt"
	"slices"
	"strings"
)

// saveABI is the pair of frame-relative forms declared by the Joss ABI.
// Its register order is also the allocator's preference order.
type addressPlan struct {
	scratch uint32
	steps   []frameStep
}

type saveABI struct {
	addresses   map[uint32]addressPlan
	pool        []int
	base, scale uint32
	store, load registerForm
}

func (a *StackABI) readSaves(cpu string, lines *[]string, read func() (uint64, error), forms map[string]registerForm) error {
	if len(*lines) < 2 {
		return fmt.Errorf("%s: truncated save plan", cpu)
	}
	var plan saveABI
	for _, field := range []*registerForm{&plan.store, &plan.load} {
		name := (*lines)[0]
		*lines = (*lines)[1:]
		form, ok := forms[name]
		if !ok || !strings.HasPrefix(name, cpu+".") || form.arity != 3 {
			return fmt.Errorf("%s: invalid save form %q", cpu, name)
		}
		*field = form
	}
	if plan.store.base == plan.load.base || plan.store.limits != plan.load.limits {
		return fmt.Errorf("%s: incompatible save forms", cpu)
	}
	base, e1 := read()
	scale, e2 := read()
	count, e3 := read()
	if e1 != nil || e2 != nil || e3 != nil || base > uint64(plan.store.limits[1]) || base >= 31 || scale == 0 || scale > uint64(a.slot) || uint64(a.slot)%scale != 0 || count == 0 || count > 30 {
		return fmt.Errorf("%s: invalid save layout", cpu)
	}
	plan.base = uint32(base)
	plan.scale = uint32(scale)
	seen := uint32(1) << base
	for _, r := range a.registers {
		if r > plan.store.limits[0] || seen&(1<<r) != 0 {
			return fmt.Errorf("%s: invalid argument register %d", cpu, r)
		}
		seen |= 1 << r
	}
	for range count {
		r, err := read()
		if err != nil || r >= 31 || r > uint64(plan.store.limits[0]) || seen&(1<<r) != 0 {
			return fmt.Errorf("%s: invalid saved register %d", cpu, r)
		}
		seen |= 1 << r
		plan.pool = append(plan.pool, int(r))
	}
	a.saves = plan
	return nil
}

func (a StackABI) Preserved() []int { return slices.Clone(a.saves.pool) }

// SavedRegister binds a local slot to its physical save or restore form.
// Local checks the displacement before scaling or conversion to two's complement.
func (a StackABI) SavedRegister(reg, slot int, restore bool) ([40]byte, int, error) {
	if !slices.Contains(a.saves.pool, reg) {
		return [40]byte{}, 0, fmt.Errorf("register %d outside save plan", reg)
	}
	offset, err := a.Local(slot)
	if err != nil {
		return [40]byte{}, 0, err
	}
	return a.FrameAccess(uint32(reg), a.saves.base, offset, restore)
}

func (a *StackABI) readAddresses(cpu string, lines *[]string, read func() (uint64, error), forms map[string]registerForm) error {
	n, err := read()
	if err != nil || n > 2 {
		return fmt.Errorf("%s: invalid stack address plan count", cpu)
	}
	if n == 0 {
		return nil
	}
	a.saves.addresses = make(map[uint32]addressPlan, n)
	for range n {
		base, e1 := read()
		scratch, e2 := read()
		if e1 != nil || e2 != nil || base > uint64(a.saves.store.limits[1]) || scratch >= 31 || scratch == base || scratch == uint64(a.saves.base) || slices.Contains(a.registers, uint32(scratch)) || slices.Contains(a.saves.pool, int(scratch)) || a.saves.addresses[uint32(base)].steps != nil {
			return fmt.Errorf("%s: invalid stack address registers", cpu)
		}
		steps, err := parseFrameSteps(cpu, 1, framePlan{maximum: 1<<31 - 1}, true, lines, read, forms)
		if err != nil {
			return err
		}
		a.saves.addresses[uint32(base)] = addressPlan{uint32(scratch), steps}
	}
	if a.saves.addresses[a.saves.base].steps == nil {
		return fmt.Errorf("%s: missing frame address plan", cpu)
	}
	return nil
}

// FrameAccess materializes the address only when the direct displacement
// cannot represent the slot. Up to 32 bytes precede the final memory form.
func (a StackABI) FrameAccess(reg, base uint32, offset int32, load bool) ([40]byte, int, error) {
	var dst [40]byte
	f := &a.saves.store
	if load {
		f = &a.saves.load
	}
	if a.slot == 0 || reg > f.limits[0] || base > f.limits[1] || base != a.saves.base && a.saves.addresses[base].steps == nil || offset%int32(a.slot) != 0 || offset < 0 && !a.descending {
		return dst, 0, fmt.Errorf("invalid frame access r%d base %d displacement %d", reg, base, offset)
	}
	disp := uint32(offset / int32(a.saves.scale))
	n := 0
	if disp > f.limits[2] {
		plan, ok := a.saves.addresses[base]
		if !ok || reg == plan.scratch {
			return dst, 0, fmt.Errorf("unrepresentable frame displacement %d for r%d", offset, reg)
		}
		var err error
		n, err = encodeFrameSteps(dst[:32], plan.steps, uint32(offset))
		if err != nil {
			return [40]byte{}, 0, err
		}
		base, disp = plan.scratch, 0
	}
	data, m, err := f.encode([]uint32{reg, base, disp})
	if err != nil {
		return [40]byte{}, 0, err
	}
	return dst, n + copy(dst[n:], data[:m]), nil
}

// RegisterPools projects the public allocator snapshots during seed generation.
// Formatting and checking source files must not load the native compiler at startup.
func RegisterPools(data []byte) ([]int, []int, error) {
	table, err := plans(data)
	if err != nil {
		return nil, nil, err
	}
	return table.frames["amd64"].stack.Preserved(), table.frames["arm64"].stack.Preserved(), nil
}
