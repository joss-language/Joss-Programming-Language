package typesystem

import (
	"github.com/jossecurity/joss/pkg/parser"
	"testing"
)

func TestStructLayoutAndPadding(t *testing.T) {
	for _, tt := range []struct {
		src  string
		size uint32
	}{
		{"struct S { i8 x }", 16},
		{"struct S { i8 x, i16 y }", 32},
		{"struct S { i8 x, i16 y, string z }", 32},
		{"struct S { int x, string x }", 0},
		{"struct S { int __joss_cls }", 0},
	} {
		p := parser.NewParser(parser.NewLexer(tt.src))
		prog := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatal(p.Errors())
		}
		l, err := StructLayout(prog.Statements[0].(*parser.ClassStatement))
		if tt.size == 0 {
			if err == nil {
				t.Errorf("accepted %s", tt.src)
			}
			continue
		}
		if err != nil || l.AllocSize != tt.size || l.FieldOffsets["x"] != 8 || l.FieldTypes["x"].Kind != I8 {
			t.Errorf("layout %s: %v %v", tt.src, l, err)
		}
	}
}
