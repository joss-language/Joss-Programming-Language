package ir_test

import (
	"strings"
	"testing"
)

func TestFixedIntegerLayout(t *testing.T) {
	_, dump := compileSourceToIR(t, `
explicit i8 $i8 = -128
explicit i16 $i16 = 1024
explicit i32 $i32 = -70000
explicit i64 $i64 = 42
explicit u8 $u8 = 250
explicit u16 $u16 = 65000
explicit u32 $u32 = 4000000000
explicit u64 $u64 = 123456789012
explicit usize $us = 64
explicit u16? $nu16 = null
mixed $bx = $u16
echo $i8; echo $i16; echo $i32; echo $i64; echo $u8; echo $u16; echo $u32; echo $u64; echo $us; echo $nu16; echo $bx
echo sizeof(i8); echo alignof(i16); echo sizeof(u32); echo alignof(usize)
`)
	if strings.Count(dump, "alloca i64") < 9 {
		t.Fatalf("expected word slots for all fixed integers: %s", dump)
	}
	if !strings.Contains(dump, "box_value") {
		t.Fatalf("expected boxing for fixed integer stored into mixed: %s", dump)
	}
}
