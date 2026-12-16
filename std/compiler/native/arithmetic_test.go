package nativeleaf

import (
	"fmt"
	"testing"
)

func TestArithmeticPlans(t *testing.T) {
	for _, cpu := range []string{"amd64", "arm64"} {
		for domain, ops := range map[string][]string{
			"integer": {"add", "sub", "mul", "div", "mod", "and", "or", "xor", "shl", "shr", "neg", "not"},
			"float":   {"add", "sub", "mul", "div", "neg"},
		} {
			for _, op := range ops {
				name := cpu + "." + domain + "." + op
				if _, n, err := Arithmetic(name, 0); err != nil || n == 0 || cpu == "arm64" && n%4 != 0 {
					t.Errorf("%s: %d %v", name, n, err)
				}
			}
		}
	}
	for _, tc := range []struct {
		x    int64
		want string
	}{
		{1, "48ffc0"}, {-1, "48ffc8"}, {127, "4883c07f"}, {-128, "4883c080"},
		{128, "480580000000"}, {-129, "48057fffffff"}, {1<<31 - 1, "4805ffffff7f"}, {-1 << 31, "480500000080"},
	} {
		b, n, ok, err := TryImmediate("add", tc.x)
		if !ok || err != nil || fmt.Sprintf("%x", b[:n]) != tc.want {
			t.Errorf("add %d: %x %v %v", tc.x, b[:n], ok, err)
		}
	}
	for _, x := range []int64{1 << 31, -1<<31 - 1} {
		if _, n, ok, err := TryImmediate("add", x); err != nil || ok || n != 0 {
			t.Errorf("register fallback %d: %d %v %v", x, n, ok, err)
		}
		if _, _, err := Arithmetic("amd64.stack.add", x); err == nil {
			t.Fatal("stack offset overflow accepted")
		}
	}
	if _, _, _, err := TryImmediate("unknown", 1); err == nil {
		t.Fatal("missing register plan")
	}
	for _, name := range []string{"arm64.integer.unknown", "amd64.float.mod", "amd64.immediate.div"} {
		if _, _, err := Arithmetic(name, 0); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func TestScalarConversionPlans(t *testing.T) {
	for name, want := range map[string]string{
		"amd64.integer.rawByte": "0fb600", "arm64.integer.rawByte": "00004039",
		"amd64.integer.toFloat":         "f2480f2ac066480f7ec0",
		"amd64.integer.argumentToFloat": "f2480f2ac166480f7ec0",
		"amd64.float.truncate":          "66480f6ec0f2480f2cc0",
		"arm64.integer.toFloat":         "0000629e0000669e",
		"arm64.float.truncate":          "0000679e0000789e",
	} {
		data, n, err := Arithmetic(name, 0)
		if err != nil || fmt.Sprintf("%x", data[:n]) != want {
			t.Errorf("%s: %x %v want %s", name, data[:n], err, want)
		}
	}
}
