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

func TestStructABILayout(t *testing.T) {
	parseStruct := func(src string) *parser.ClassStatement {
		t.Helper()
		p := parser.NewParser(parser.NewLexer(src))
		prog := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatalf("parse errors for %s: %v", src, p.Errors())
		}
		return prog.Statements[0].(*parser.ClassStatement)
	}

	hdr, err := StructABILayout(parseStruct(`struct ImageHeader {
		u32 width,
		u32 height,
		u16 channels,
		u16 depth
	}`))
	if err != nil {
		t.Fatalf("ImageHeader layout failed: %v", err)
	}
	if hdr.Size != 12 || hdr.Align != 4 ||
		hdr.FieldOffsets["width"] != 0 || hdr.FieldOffsets["height"] != 4 ||
		hdr.FieldOffsets["channels"] != 8 || hdr.FieldOffsets["depth"] != 10 {
		t.Fatalf("unexpected ImageHeader ABI layout: %+v", hdr)
	}

	padded, err := StructABILayout(parseStruct(`struct Padded {
		u8 flag,
		u64 ptr,
		u16 tail
	}`))
	if err != nil {
		t.Fatalf("Padded layout failed: %v", err)
	}
	if padded.Size != 24 || padded.Align != 8 ||
		padded.FieldOffsets["flag"] != 0 || padded.FieldOffsets["ptr"] != 8 || padded.FieldOffsets["tail"] != 16 ||
		padded.FieldSizes["flag"] != 1 || padded.FieldAligns["ptr"] != 8 {
		t.Fatalf("unexpected Padded ABI layout: %+v", padded)
	}

	for _, bad := range []string{
		`struct Empty {}`,
		`struct Dup { u8 x, u16 x }`,
		`struct Reserved { u64 __joss_cls }`,
		`struct WithVoid { void bad }`,
	} {
		if _, err := StructABILayout(parseStruct(bad)); err == nil {
			t.Errorf("expected error for invalid ABI struct %s", bad)
		}
	}
}
