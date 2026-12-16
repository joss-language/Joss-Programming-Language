package core

import "testing"

func TestFixedIntegerRuntime(t *testing.T) {
	r := &Runtime{}
	if !r.checkType(int64(-128), "explicit i8") || r.checkType(int64(128), "i8") || r.checkType(int64(-1), "u16") || r.checkType("1", "i64") || r.getZeroValue("i16") != int64(0) {
		t.Fatal("fixed integer runtime contract")
	}
}
