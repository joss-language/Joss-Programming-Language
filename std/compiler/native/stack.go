package nativeleaf

import "fmt"

// StackABI describes internal Joss calls only. Foreign calls follow their
// platform ABI and do not share these register or stack assignments.
type StackABI struct {
	saves                               saveABI
	call                                callRecipe
	alignment, header, slot, home, link uint32
	descending                          bool
	registers                           []uint32
}

func parseStackABI(read func() (uint64, error), alignment uint32) (StackABI, error) {
	var fields [6]uint32
	for i := range fields {
		v, err := read()
		if err != nil || v > 65535 {
			return StackABI{}, fmt.Errorf("invalid stack field %d", i)
		}
		fields[i] = uint32(v)
	}
	slot, header, direction, home, link, count := fields[0], fields[1], fields[2], fields[3], fields[4], fields[5]
	if slot != 8 || alignment == 0 || alignment&(alignment-1) != 0 || alignment%slot != 0 || header%slot != 0 || home%slot != 0 || link%slot != 0 || direction > 1 || count == 0 || count > 16 {
		return StackABI{}, fmt.Errorf("invalid stack layout")
	}
	a := StackABI{alignment: alignment, slot: slot, header: header, descending: direction != 0, home: home, link: link}
	var seen uint32
	for range count {
		v, err := read()
		if err != nil || v >= 31 || seen&(1<<v) != 0 {
			return StackABI{}, fmt.Errorf("invalid argument register")
		}
		seen |= 1 << v
		a.registers = append(a.registers, uint32(v))
	}
	return a, nil
}

func Stack(cpu string) (StackABI, error) {
	t, err := load()
	if err != nil {
		return StackABI{}, err
	}
	a, ok := t.frames[cpu]
	if !ok {
		return StackABI{}, fmt.Errorf("unknown stack ABI %q", cpu)
	}
	return a.stack, nil
}

func (a StackABI) RegisterCount() int    { return len(a.registers) }
func (a StackABI) Register(i int) uint32 { return a.registers[i] }

// Check before multiplication and before narrowing a displacement.
func (a StackABI) offset(base uint32, index int) (int32, error) {
	if a.slot == 0 || index < 0 || base > 1<<31-1 || uint64(index) > uint64((1<<31-1-base)/a.slot) {
		return 0, fmt.Errorf("stack displacement outside signed 32-bit range: base=%d slot=%d", base, index)
	}
	return int32(base + uint32(index)*a.slot), nil
}

func (a StackABI) Local(index int) (int32, error) {
	if a.descending {
		v, err := a.offset(a.header+a.slot, index)
		return -v, err
	}
	return a.offset(a.header, index)
}
func (a StackABI) LocalBytes(count int) (int32, error) { return a.offset(a.header, count) }
func (a StackABI) Outgoing(index int) (int32, error) {
	if index < a.RegisterCount() {
		return 0, fmt.Errorf("argument %d has no outgoing stack slot", index)
	}
	return a.offset(a.home, index-a.RegisterCount())
}
func (a StackABI) Incoming(index int, frame uint32) (int32, error) {
	if index < a.RegisterCount() || frame > 1<<31-1 {
		return 0, fmt.Errorf("invalid incoming stack argument %d", index)
	}
	base := a.home + a.link
	if !a.descending {
		base += frame
	}
	return a.offset(base, index-a.RegisterCount())
}
func (a StackABI) CallBytes(count int) (uint32, error) {
	if count < 0 {
		return 0, fmt.Errorf("negative argument count")
	}
	n, err := a.offset(a.home, max(0, count-a.RegisterCount()))
	if err != nil {
		return 0, err
	}
	// A separate outgoing area must preserve stack alignment. An area
	// included in a descending frame is aligned with the entire frame.
	size := uint32(n)
	if !a.descending {
		size = (size + a.alignment - 1) & ^(a.alignment - 1)
	}
	if size > 1<<31-1 {
		return 0, fmt.Errorf("outgoing area too large")
	}
	return size, nil
}
