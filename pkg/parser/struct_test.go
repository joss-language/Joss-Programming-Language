package parser

import "testing"

func TestStructDeclarationBuildsMutableFieldsAndConstructor(t *testing.T) {
	p := NewParser(NewLexer(`
struct Producto {
    string nombre,
    decimal precio,
    int stock
}
`))
	program := p.ParseProgram()
	if errs := p.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected parser errors: %v", errs)
	}
	if len(program.Statements) != 1 {
		t.Fatalf("expected one declaration, got %d", len(program.Statements))
	}
	declaration, ok := program.Statements[0].(*ClassStatement)
	if !ok || !declaration.IsStruct {
		t.Fatalf("expected struct declaration, got %T", program.Statements[0])
	}
	if declaration.Name == nil || declaration.Name.Value != "Producto" {
		t.Fatalf("unexpected struct name: %#v", declaration.Name)
	}
	if declaration.Body == nil || len(declaration.Body.Statements) != 4 {
		t.Fatalf("expected three fields and generated Init, got %#v", declaration.Body)
	}
	for index, want := range []string{"string", "decimal", "int"} {
		field, ok := declaration.Body.Statements[index].(*LetStatement)
		if !ok || field.Token.Literal != want || field.Visibility != "public" || field.IsConst {
			t.Fatalf("unexpected field %d: %#v", index, declaration.Body.Statements[index])
		}
	}
}

func TestUnsafeStructNormalizesPostfixPointers(t *testing.T) {
	p := NewParser(NewLexer(`
unsafe {
    struct Nodo {
        int valor,
        Nodo* anterior,
        Nodo* siguiente
    }
}
`))
	program := p.ParseProgram()
	if errs := p.Errors(); len(errs) != 0 {
		t.Fatalf("unexpected parser errors: %v", errs)
	}
	declaration, ok := program.Statements[0].(*ClassStatement)
	if !ok || !declaration.IsStruct || !declaration.IsUnsafe {
		t.Fatalf("expected hoisted unsafe struct, got %#v", program.Statements[0])
	}
	for _, index := range []int{1, 2} {
		field := declaration.Body.Statements[index].(*LetStatement)
		if field.Token.Literal != "*Nodo" {
			t.Fatalf("field %d was not normalized: %q", index, field.Token.Literal)
		}
	}
}

func TestStructRejectsClassOnlyModifiers(t *testing.T) {
	p := NewParser(NewLexer(`public abstract struct Invalid { int value }`))
	p.ParseProgram()
	if len(p.Errors()) == 0 {
		t.Fatal("expected abstract struct to be rejected")
	}
}

func TestPostfixPointerUnionAndExplicit(t *testing.T) {
	p := NewParser(NewLexer(`
null|u8* $nullablePtr = null
explicit u8* $fixedPtr = null
u8** $doublePtr = null
`))
	program := p.ParseProgram()
	if errs := p.Errors(); len(errs) != 0 || len(program.Statements) != 3 {
		t.Fatalf("unexpected parse errors=%v stmts=%d", errs, len(program.Statements))
	}
	want := []string{"null|*u8", "explicit *u8", "**u8"}
	for idx, expected := range want {
		decl := program.Statements[idx].(*LetStatement)
		if decl.Token.Literal != expected {
			t.Fatalf("stmt %d: got %q, want %q", idx, decl.Token.Literal, expected)
		}
	}
}
