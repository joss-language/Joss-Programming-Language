package ir_test

import (
	"strings"
	"testing"
)

func TestFixedIntegerLayout(t *testing.T) {
	_, dump := compileSourceToIR(t, "explicit i8 $a = -128; explicit i16 $b = 1024; explicit i64 $c = 42; echo $a; echo $b; echo $c; echo sizeof(i8); echo alignof(i16);")
	if strings.Count(dump, "alloca i64") < 3 {
		t.Fatalf("expected word slots: %s", dump)
	}
}
