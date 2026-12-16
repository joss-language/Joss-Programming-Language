package nativeleaf

import (
	"encoding/hex"
	"io"
	"strconv"
	"strings"
	"testing"
)

func TestFramePlans(t *testing.T) {
	for _, tt := range []struct {
		cpu         string
		size        int64
		aligned     uint32
		entry, exit string
	}{
		{"amd64", 0, 32, "554889e54883ec20", "4889ec5dc3"},
		{"amd64", 112, 112, "554889e54883ec70", "4889ec5dc3"},
		{"amd64", 113, 128, "554889e54881ec80000000", "4889ec5dc3"},
		{"arm64", 1, 16, "fd7bbfa9fd030091", "fd7bc1a8c0035fd6"},
		{"arm64", 496, 496, "fd7ba1a9fd030091", "fd7bdfa8c0035fd6"},
		{"arm64", 497, 512, "ff0308d1fd7b00a9fd030091", "fd7b40a9ff030891c0035fd6"},
		{"arm64", 4080, 4080, "ffc33fd1fd7b00a9fd030091", "fd7b40a9ffc33f91c0035fd6"},
		{"arm64", 4081, 4096, "090082d2ff6329cbfd7b00a9fd030091", "fd7b40a9090082d2ff63298bc0035fd6"},
		{"arm64", 65520, 65520, "09fe9fd2ff6329cbfd7b00a9fd030091", "fd7b40a909fe9fd2ff63298bc0035fd6"},
		{"arm64", 65536, 65536, "2900a0d2ff6329cbfd7b00a9fd030091", "fd7b40a92900a0d2ff63298bc0035fd6"},
		{"arm64", 65537, 65552, "090280d22900a0f2ff6329cbfd7b00a9fd030091", "fd7b40a9090280d22900a0f2ff63298bc0035fd6"},
		{"arm64", 2147483632, 2147483632, "09fe9fd2e9ffaff2ff6329cbfd7b00a9fd030091", "fd7b40a909fe9fd2e9ffaff2ff63298bc0035fd6"},
	} {
		for _, exit := range []bool{false, true} {
			want := tt.entry
			if exit {
				want = tt.exit
			}
			data, n, size, err := Frame(tt.cpu, tt.size, exit)
			if err != nil || size != tt.aligned || hex.EncodeToString(data[:n]) != want {
				t.Errorf("%s %d exit=%t: %x (%d) %v want %s", tt.cpu, tt.size, exit, data[:n], size, err, want)
			}
		}
	}
	for _, v := range []int64{-1, 1<<31 - 1, 1 << 31, 1 << 32} {
		if _, n, _, err := Frame("arm64", v, false); n != 0 || err == nil {
			t.Errorf("accepted invalid size %d", v)
		}
	}
	if _, _, _, err := Frame("unsupported", 16, true); err == nil {
		t.Error("accepted unsupported ABI")
	}
}

func TestFrameRejectsMalformedSteps(t *testing.T) {
	const valid = "1 arm64.SaveFrame 1 0 1 3 7 1"
	table, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{valid, "0", "1 arm64.SaveFrame 1 0 1 3 7", "1 arm64.SaveFrame 1 0 1 3 8 1", "1 arm64.SaveFrame 1 0 1 3 5 1", "1 arm64.SaveFrame 1 0 1 3 7 2", "1 arm64.SaveFrame 1 128 0 0 0 0", "1 amd64.PushLow 1 0 1 3 3 0", "2 arm64.SaveFrame 1 0 1 3 7 1 arm64.SaveFrame 1 0 1 3 7 1"} {
		lines := strings.Fields(source)
		read := func() (uint64, error) {
			if len(lines) == 0 {
				return 0, io.ErrUnexpectedEOF
			}
			word := lines[0]
			lines = lines[1:]
			return strconv.ParseUint(word, 10, 32)
		}
		_, err := parseFrameSteps("arm64", 16, framePlan{maximum: 504}, true, &lines, read, table.registers)
		if (err == nil) != (source == valid) {
			t.Errorf("%q: %v", source, err)
		}
	}
}

func TestOutgoingAreasAndInvocation(t *testing.T) {
	for _, tt := range []struct{ cpu, hold, invoke string }{
		{"amd64", "4c8b5424204883c4104989c3", "4c89d041ba0c00000041ffd3"},
		{"arm64", "ea0340f9ff430091e90300aa", "20013fd6"},
	} {
		a, err := Stack(tt.cpu)
		if err != nil {
			t.Fatal(err)
		}
		output, bytes, err := a.ClosureOutput()
		want := map[string]string{"amd64": "4883ec10488d542420", "arm64": "ff4300d1e1030091"}[tt.cpu]
		if err != nil || hex.EncodeToString(output[:bytes]) != want {
			t.Fatalf("%s closure output %x %v", tt.cpu, output[:bytes], err)
		}
		for _, step := range []struct {
			invoke bool
			count  int
			want   string
		}{{false, 0, tt.hold}, {true, 12, tt.invoke}} {
			buf, n, err := a.ClosureStep(step.invoke, step.count)
			if err != nil || hex.EncodeToString(buf[:n]) != step.want {
				t.Fatalf("%s invocation %v: %x, %v", tt.cpu, step.invoke, buf[:n], err)
			}
		}
		if _, _, err := a.ClosureStep(true, -1); err == nil {
			t.Fatal("accepted negative argument count")
		}
		if _, _, err := a.ClosureStep(false, 3); err == nil {
			t.Fatal("entry preservation consumed arguments")
		}
		if _, _, err := a.CallArea(7, false); err == nil {
			t.Fatal("accepted unaligned area")
		}
		if _, _, err := a.CallArea(1<<31, true); err == nil {
			t.Fatal("accepted overflowing area")
		}
		if _, n, err := a.CallArea(0, false); err != nil || n != 0 {
			t.Fatal("unexpected zero area operation")
		}
		if tt.cpu == "amd64" {
			if _, _, err := a.CallArea(32, false); err == nil {
				t.Fatal("accepted second AMD64 call area")
			}
			continue
		}
		for _, tc := range []struct {
			size             uint32
			reserve, release string
		}{
			{16, "ff4300d1", "ff430091"},
			{4080, "ffc33fd1", "ffc33f91"},
			{4096, "100082d21000a0f2ff6330cb", "100082d21000a0f2ff63308b"},
			{65552, "100280d23000a0f2ff6330cb", "100280d23000a0f2ff63308b"},
		} {
			for i, want := range []string{tc.reserve, tc.release} {
				buf, n, err := a.CallArea(tc.size, i == 1)
				if err != nil || hex.EncodeToString(buf[:n]) != want {
					t.Fatalf("area %d restore %d: %x, %v, want %s", tc.size, i, buf[:n], err, want)
				}
			}
		}
	}
}

func TestInternalTransferPlans(t *testing.T) {
	for _, cpu := range []string{"amd64", "arm64"} {
		a, err := Stack(cpu)
		if err != nil {
			t.Fatal(err)
		}
		for _, count := range []int{0, 1, 4, 5, 8, 9, 12, 521, 4105} {
			plan, err := a.PlanCall(count)
			if err != nil {
				t.Fatal(err)
			}
			data, n, err := plan.DirectCall()
			if err != nil {
				t.Fatal(err)
			}
			if cpu == "amd64" {
				if n != 6 || data[0] != 0x41 || data[1] != 0xba || uint32(data[2])|uint32(data[3])<<8|uint32(data[4])<<16|uint32(data[5])<<24 != uint32(count) {
					t.Fatalf("%s argc %d: %x", cpu, count, data[:n])
				}
			} else if n != 0 {
				t.Fatalf("arm64 clobbered argument registers: %x", data[:n])
			}
			transfers := 0
			for arg := range plan.Arguments {
				if !arg.Zero && !arg.Stack {
					continue
				}
				transfers++
				buf, n, err := plan.Transfer(arg)
				if err != nil || n == 0 {
					t.Fatalf("%s/%d %+v %v", cpu, count, arg, err)
				}
				if arg.Zero {
					want := map[string][]string{"amd64": {"31c9", "31d2", "4531c0", "4531c9"}, "arm64": {"000080d2", "010080d2", "020080d2", "030080d2", "040080d2", "050080d2", "060080d2", "070080d2"}}[cpu][arg.Index]
					if hex.EncodeToString(buf[:n]) != want {
						t.Fatalf("%s r%d: %x", cpu, arg.Reg, buf[:n])
					}
				} else if arg.Index == a.RegisterCount() {
					want := map[string]string{"amd64": "4889842420000000", "arm64": "f00300f9"}[cpu]
					if hex.EncodeToString(buf[:n]) != want {
						t.Fatalf("%s spill: %x", cpu, buf[:n])
					}
				}
				arg.Reg = a.call.environment
				if _, _, err := plan.Transfer(arg); err == nil {
					t.Fatal("environment register accepted")
				}
			}
			if transfers != max(count-a.RegisterCount(), a.RegisterCount()-count) {
				t.Fatal("incomplete transfers", count, transfers)
			}
		}
	}
	var absent CallPlan
	if _, _, err := absent.DirectCall(); err == nil {
		t.Fatal("uninitialized direct call")
	}
}
