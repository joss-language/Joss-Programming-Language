package nativeleaf

import (
	"errors"
	"io"
	"testing"
)

func TestStackLayouts(t *testing.T) {
	amd64, err := Stack("amd64")
	if err != nil {
		t.Fatal(err)
	}
	if amd64.alignment != 16 || amd64.header != 0 || !amd64.descending || amd64.home != 32 || amd64.link != 16 {
		t.Fatalf("amd64 stack metadata = %#v", amd64)
	}
	if got := amd64.RegisterCount(); got != 4 {
		t.Fatalf("amd64 register count = %d, want 4", got)
	}
	for i, want := range []uint32{1, 2, 8, 9} {
		if got := amd64.Register(i); got != want {
			t.Errorf("amd64 register %d = %d, want %d", i, got, want)
		}
	}
	for _, tc := range []struct {
		name string
		got  func() (int32, error)
		want int32
	}{
		{"local0", func() (int32, error) { return amd64.Local(0) }, -8},
		{"local1", func() (int32, error) { return amd64.Local(1) }, -16},
		{"local bytes", func() (int32, error) { return amd64.LocalBytes(3) }, 24},
		{"outgoing arg4", func() (int32, error) { return amd64.Outgoing(4) }, 32},
		{"outgoing arg5", func() (int32, error) { return amd64.Outgoing(5) }, 40},
		{"incoming arg4", func() (int32, error) { return amd64.Incoming(4, 999) }, 48},
		{"incoming arg5", func() (int32, error) { return amd64.Incoming(5, 999) }, 56},
	} {
		got, err := tc.got()
		if err != nil || got != tc.want {
			t.Errorf("%s = %d, %v; want %d", tc.name, got, err, tc.want)
		}
	}

	arm64, err := Stack("arm64")
	if err != nil {
		t.Fatal(err)
	}
	if arm64.alignment != 16 || arm64.header != 16 || arm64.descending || arm64.home != 0 || arm64.link != 0 {
		t.Fatalf("arm64 stack metadata = %#v", arm64)
	}
	if got := arm64.RegisterCount(); got != 8 {
		t.Fatalf("arm64 register count = %d, want 8", got)
	}
	for i := range 8 {
		if got := arm64.Register(i); got != uint32(i) {
			t.Errorf("arm64 register %d = %d, want %d", i, got, i)
		}
	}
	for _, tc := range []struct {
		name string
		got  func() (int32, error)
		want int32
	}{
		{"local0", func() (int32, error) { return arm64.Local(0) }, 16},
		{"local1", func() (int32, error) { return arm64.Local(1) }, 24},
		{"local bytes", func() (int32, error) { return arm64.LocalBytes(3) }, 40},
		{"outgoing arg8", func() (int32, error) { return arm64.Outgoing(8) }, 0},
		{"outgoing arg9", func() (int32, error) { return arm64.Outgoing(9) }, 8},
		{"incoming arg8", func() (int32, error) { return arm64.Incoming(8, 16) }, 16},
		{"incoming arg9", func() (int32, error) { return arm64.Incoming(9, 16) }, 24},
	} {
		got, err := tc.got()
		if err != nil || got != tc.want {
			t.Errorf("%s = %d, %v; want %d", tc.name, got, err, tc.want)
		}
	}
	if _, err := Stack("unsupported"); err == nil {
		t.Error("accepted unknown CPU")
	}
}

func TestStackCallBytesAndBounds(t *testing.T) {
	amd64, _ := Stack("amd64")
	for _, tc := range []struct {
		count int
		want  uint32
	}{
		{0, 32}, {4, 32}, {5, 40}, {6, 48},
	} {
		got, err := amd64.CallBytes(tc.count)
		if err != nil || got != tc.want {
			t.Errorf("amd64 CallBytes(%d) = %d, %v; want %d", tc.count, got, err, tc.want)
		}
	}
	arm64, _ := Stack("arm64")
	for _, tc := range []struct {
		count int
		want  uint32
	}{
		{0, 0}, {8, 0}, {9, 16}, {10, 16}, {11, 32},
	} {
		got, err := arm64.CallBytes(tc.count)
		if err != nil || got != tc.want {
			t.Errorf("arm64 CallBytes(%d) = %d, %v; want %d", tc.count, got, err, tc.want)
		}
	}
	if _, err := amd64.CallBytes(-1); err == nil {
		t.Error("accepted negative argument count")
	}
	for _, tc := range []struct {
		name string
		got  func() (int32, error)
	}{
		{"amd64 outgoing register", func() (int32, error) { return amd64.Outgoing(3) }},
		{"arm64 incoming register", func() (int32, error) { return arm64.Incoming(7, 0) }},
		{"negative local", func() (int32, error) { return arm64.Local(-1) }},
		{"negative local bytes", func() (int32, error) { return arm64.LocalBytes(-1) }},
	} {
		if _, err := tc.got(); err == nil {
			t.Errorf("%s was accepted", tc.name)
		}
	}
	if _, err := arm64.Incoming(8, 1<<31); err == nil {
		t.Error("accepted overflowing incoming frame")
	}

	// Exercise the signed-displacement guard directly with a valid layout.
	nearLimit := StackABI{slot: 8, header: 0, home: 0, alignment: 8}
	if _, err := nearLimit.LocalBytes(1<<28 - 1); err != nil {
		t.Errorf("valid signed displacement rejected: %v", err)
	}
	if _, err := nearLimit.LocalBytes(1 << 28); err == nil {
		t.Error("accepted signed displacement overflow")
	}
}

func TestPlanCallOrdersArgumentsAndProtectsClosureRegisters(t *testing.T) {
	collect := func(t *testing.T, abi StackABI, count int) (CallPlan, []Argument) {
		t.Helper()
		plan, err := abi.PlanCall(count)
		if err != nil {
			t.Fatal(err)
		}
		args := make([]Argument, 0, count+abi.RegisterCount())
		plan.Arguments(func(arg Argument) bool {
			args = append(args, arg)
			return true
		})
		return plan, args
	}
	checkClosureRegisters := func(t *testing.T, abi StackABI, args []Argument) {
		t.Helper()
		entry, environment := abi.call.entry, abi.call.environment
		for _, arg := range args {
			if arg.Reg == entry || arg.Reg == environment {
				t.Fatalf("argument %d overlaps closure register %d/%d: %#v", arg.Index, entry, environment, arg)
			}
		}
	}

	amd64, err := Stack("amd64")
	if err != nil {
		t.Fatal(err)
	}
	plan, args := collect(t, amd64, 6)
	if plan.StackBytes != 0 {
		t.Fatalf("amd64 StackBytes=%d, want reserved area 0", plan.StackBytes)
	}
	wantAMD64 := []Argument{
		{Index: 5, Reg: 0, Stack: true, Offset: 40},
		{Index: 4, Reg: 0, Stack: true, Offset: 32},
		{Index: 3, Reg: 9}, {Index: 2, Reg: 8}, {Index: 1, Reg: 2}, {Index: 0, Reg: 1},
	}
	if len(args) != len(wantAMD64) {
		t.Fatalf("amd64 arguments=%#v, want %#v", args, wantAMD64)
	}
	for i := range wantAMD64 {
		if args[i] != wantAMD64[i] {
			t.Errorf("amd64 argument %d=%#v, want %#v", i, args[i], wantAMD64[i])
		}
	}
	checkClosureRegisters(t, amd64, args)

	_, args = collect(t, amd64, 2)
	for _, arg := range args {
		if arg.Index < 2 && arg.Zero {
			t.Errorf("present amd64 argument marked Zero: %#v", arg)
		}
		if arg.Index >= 2 && !arg.Zero {
			t.Errorf("absent amd64 argument not marked Zero: %#v", arg)
		}
	}

	arm64, err := Stack("arm64")
	if err != nil {
		t.Fatal(err)
	}
	plan, args = collect(t, arm64, 10)
	if plan.StackBytes != 16 {
		t.Fatalf("arm64 StackBytes=%d, want 16", plan.StackBytes)
	}
	wantARM64 := []Argument{
		{Index: 8, Reg: 16, Stack: true, Offset: 0},
		{Index: 9, Reg: 16, Stack: true, Offset: 8},
		{Index: 0, Reg: 0}, {Index: 1, Reg: 1}, {Index: 2, Reg: 2}, {Index: 3, Reg: 3},
		{Index: 4, Reg: 4}, {Index: 5, Reg: 5}, {Index: 6, Reg: 6}, {Index: 7, Reg: 7},
	}
	if len(args) != len(wantARM64) {
		t.Fatalf("arm64 arguments=%#v, want %#v", args, wantARM64)
	}
	for i := range wantARM64 {
		if args[i] != wantARM64[i] {
			t.Errorf("arm64 argument %d=%#v, want %#v", i, args[i], wantARM64[i])
		}
	}
	checkClosureRegisters(t, arm64, args)

	_, args = collect(t, arm64, 6)
	for _, arg := range args {
		if arg.Index < 6 && arg.Zero {
			t.Errorf("present arm64 argument marked Zero: %#v", arg)
		}
		if arg.Index >= 6 && !arg.Zero {
			t.Errorf("absent arm64 argument not marked Zero: %#v", arg)
		}
	}

	for _, tc := range []struct {
		name  string
		abi   StackABI
		count int
	}{
		{"amd64 negative", amd64, -1},
		{"arm64 negative", arm64, -1},
		{"amd64 overflow", amd64, 1 << 28},
		{"arm64 overflow", arm64, (1 << 28) + 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.abi.PlanCall(tc.count); err == nil {
				t.Fatalf("PlanCall(%d) accepted invalid count", tc.count)
			}
		})
	}
}

func TestParseStackABIRejectsInvalidLayouts(t *testing.T) {
	valid := []uint64{8, 0, 1, 32, 16, 4, 1, 2, 8, 9}
	if got, err := parseStackABI(reader(valid), 16); err != nil || got.RegisterCount() != 4 || !got.descending {
		t.Fatalf("valid stack ABI = %#v, %v", got, err)
	}
	cases := [][]uint64{
		{}, {8}, {70000, 0, 1, 32, 16, 1, 1},
		{4, 0, 1, 32, 16, 1, 1}, {8, 1, 1, 32, 16, 1, 1},
		{8, 0, 2, 32, 16, 1, 1}, {8, 0, 1, 31, 16, 1, 1},
		{8, 0, 1, 32, 15, 1, 1}, {8, 0, 1, 32, 16, 0},
		{8, 0, 1, 32, 16, 17}, {8, 0, 1, 32, 16, 2, 1, 1},
		{8, 0, 1, 32, 16, 2, 1, 1, 1}, {8, 0, 1, 32, 16, 1, 31},
	}
	for i, fields := range cases {
		if _, err := parseStackABI(reader(fields), 16); err == nil {
			t.Errorf("malformed stack ABI case %d was accepted: %v", i, fields)
		}
	}
	for _, alignment := range []uint32{0, 10, 24} {
		if _, err := parseStackABI(reader(valid), alignment); err == nil {
			t.Errorf("accepted alignment %d", alignment)
		}
	}
	if _, err := parseStackABI(func() (uint64, error) { return 0, errors.New("read failed") }, 16); err == nil {
		t.Error("accepted reader failure")
	}
}

func reader(values []uint64) func() (uint64, error) {
	i := 0
	return func() (uint64, error) {
		if i == len(values) {
			return 0, io.ErrUnexpectedEOF
		}
		v := values[i]
		i++
		return v, nil
	}
}

func TestCallRecipeRejectsConflicts(t *testing.T) {
	for _, fields := range [][]uint64{
		{}, {0, 11, 10, 1, 3, 2, 1}, {0, 11, 10, 1, 3, 2, 1, 1}, {0, 11, 10, 1, 4, 2, 1, 0},
		{0, 11, 10, 2, 3, 2, 1, 0}, {1, 11, 10, 1, 3, 2, 1, 0}, {0, 10, 10, 1, 3, 2, 1, 0},
		{0, 12, 10, 1, 3, 2, 1, 0}, {0, 11, 31, 1, 3, 2, 1, 0},
	} {
		abi := StackABI{registers: []uint32{1, 2, 8, 9}}
		if abi.readCall("amd64", reader(fields)) == nil {
			t.Fatalf("accepted call recipe %v", fields)
		}
		if _, err := abi.PlanCall(0); err == nil {
			t.Fatal("published malformed call recipe")
		}
	}
}

func TestIncomingCallMatchesCaller(t *testing.T) {
	for _, cpu := range []string{"amd64", "arm64"} {
		abi, err := Stack(cpu)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := abi.Parameter(-1, 64); err == nil {
			t.Fatal("negative parameter accepted")
		}
		if _, _, err := abi.Parameter(abi.RegisterCount(), 1<<31); err == nil {
			t.Fatal("invalid frame accepted")
		}
		for _, count := range []int{1, 4, 5, 8, 9, 12, 4130} {
			plan, err := abi.PlanCall(count)
			if err != nil {
				t.Fatal(err)
			}
			for arg := range plan.Arguments {
				if arg.Zero {
					continue
				}
				const frame = 65536
				incoming, slot, err := abi.Parameter(arg.Index, frame)
				if err != nil {
					t.Fatal(err)
				}
				want := arg
				if arg.Stack {
					if cpu == "amd64" {
						want.Offset += 16
					} else {
						want.Offset += frame
					}
				}
				if incoming != want {
					t.Fatalf("%s: got %+v want %+v", cpu, incoming, want)
				}
				if _, _, err := abi.FrameAccess(arg.Reg, abi.FrameBase(), slot, false); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
