package parser

import "testing"

func TestFixedIntegerPointerAndProduct(t *testing.T) {
	p := NewParser(NewLexer("explicit i8 $a = 1; explicit i16 $b = 2; explicit i64 $c = 3; explicit *i8 $p = &$a; *$p = 66; echo $b * $c;"))
	prog := p.ParseProgram()
	if len(p.Errors()) > 0 || len(prog.Statements) != 6 {
		t.Fatalf("unexpected errors %v, statements %v", p.Errors(), len(prog.Statements))
	}
	for i, typ := range []string{"explicit i8", "explicit i16", "explicit i64", "explicit *i8"} {
		decl, ok := prog.Statements[i].(*LetStatement)
		if !ok || decl.Token.Literal != typ {
			t.Fatalf("wrong declaration %v", prog.Statements[i])
		}
	}
	store, ok := prog.Statements[4].(*ExpressionStatement)
	if !ok {
		t.Fatal("expected store")
	}
	if _, ok := store.Expression.(*AssignExpression); !ok {
		t.Fatalf("expected assignment, got %T", store.Expression)
	}
	if product, ok := prog.Statements[5].(*EchoStatement).Value.(*InfixExpression); !ok || product.Operator != "*" {
		t.Fatal("lost product")
	}
}
