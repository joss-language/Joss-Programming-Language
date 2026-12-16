package ir

import "testing"

func TestCollectionBuiltin(t *testing.T) {
	receiver := NewConstString("receiver")
	argument := NewConstString("argument")
	for _, tc := range []struct {
		kind, method string
		args         []Value
		want         string
	}{
		{"array<int>", "length", nil, "count"},
		{"map<string, int>", "count", []Value{receiver}, "count"},
		{"array", "pop", nil, "array_pop"},
		{"map", "pop", nil, ""},
		{"array", "length", []Value{argument}, ""},
		{"array", "push", []Value{receiver, argument}, ""},
		{"arrayish", "count", nil, ""},
	} {
		i := &CallPrimitiveMethodInst{TypeKind: tc.kind, MethodName: tc.method, Recv: receiver, Args: tc.args}
		got := i.CollectionBuiltin()
		if tc.want == "" {
			if got != nil {
				t.Errorf("unexpected builtin for %s", i)
			}
		} else if got == nil || got.BuiltinID != tc.want || len(got.Args) != 1 || got.Args[0] != receiver {
			t.Errorf("invalid conversion of %s to %v", i, got)
		}
	}
}
