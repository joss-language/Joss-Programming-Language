package parser

import (
	"slices"
	"testing"
)

func TestGoKeywordLexingAndRegistry(t *testing.T) {
	lexer := NewLexer("go")
	tok := lexer.NextToken()
	if tok.Type != GO || tok.Literal != "go" {
		t.Fatalf("lexed %q as (%q, %q), want (%q, %q)", "go", tok.Type, tok.Literal, GO, "go")
	}
	if eof := lexer.NextToken(); eof.Type != EOF {
		t.Fatalf("expected EOF after go keyword, got %q", eof.Type)
	}
	if !slices.Contains(KeywordNames(), "go") {
		t.Fatal("KeywordNames() does not include \"go\"")
	}
}

func assertGoAsyncCall(t *testing.T, expr Expression) *FunctionLiteral {
	t.Helper()
	call, ok := expr.(*CallExpression)
	if !ok {
		t.Fatalf("expected *CallExpression, got %T", expr)
	}
	if call.Token.Type != GO || call.Token.Literal != "go" {
		t.Fatalf("expected CallExpression.Token to be GO, got (%q, %q)", call.Token.Type, call.Token.Literal)
	}
	fnIdent, ok := call.Function.(*Identifier)
	if !ok || fnIdent.Value != "async" {
		t.Fatalf("expected CallExpression.Function to be Identifier(\"async\"), got %#v", call.Function)
	}
	if len(call.Arguments) != 1 {
		t.Fatalf("expected 1 argument, got %d", len(call.Arguments))
	}
	fnLit, ok := call.Arguments[0].(*FunctionLiteral)
	if !ok {
		t.Fatalf("expected Arguments[0] to be *FunctionLiteral, got %T", call.Arguments[0])
	}
	return fnLit
}

func TestGoKeywordPositiveStatements(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantBlock bool
	}{
		{name: "function call", input: "go fn(1)", wantBlock: false},
		{name: "instance method call", input: "go $obj->m(2)", wantBlock: false},
		{name: "static method call", input: "go Cls::m(3)", wantBlock: false},
		{name: "closure call", input: "go $closure(4)", wantBlock: false},
		{name: "block", input: "go { print(1) }", wantBlock: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := NewParser(NewLexer(tc.input))
			program := p.ParseProgram()
			if len(p.Errors()) != 0 {
				t.Fatalf("unexpected parse errors for %q: %v", tc.input, p.Errors())
			}
			if len(program.Statements) != 1 {
				t.Fatalf("expected 1 statement, got %d", len(program.Statements))
			}
			exprStmt, ok := program.Statements[0].(*ExpressionStatement)
			if !ok {
				t.Fatalf("expected *ExpressionStatement, got %T", program.Statements[0])
			}
			if exprStmt.Token.Type != GO {
				t.Fatalf("expected ExpressionStatement.Token.Type == GO, got %q", exprStmt.Token.Type)
			}
			fnLit := assertGoAsyncCall(t, exprStmt.Expression)
			if len(fnLit.Parameters) != 0 {
				t.Fatalf("expected 0 parameters on wrapped function, got %d", len(fnLit.Parameters))
			}
			if len(fnLit.Body.Statements) != 1 {
				t.Fatalf("expected 1 statement in wrapped body, got %d", len(fnLit.Body.Statements))
			}
			if !tc.wantBlock {
				retStmt, ok := fnLit.Body.Statements[0].(*ReturnStatement)
				if !ok {
					t.Fatalf("expected wrapped call in *ReturnStatement, got %T", fnLit.Body.Statements[0])
				}
				if _, ok := retStmt.ReturnValue.(*CallExpression); !ok {
					t.Fatalf("expected ReturnValue to be *CallExpression, got %T", retStmt.ReturnValue)
				}
			}
		})
	}
}

func TestGoKeywordPositiveExpressionsAndMember(t *testing.T) {
	t.Run("var assignment call", func(t *testing.T) {
		p := NewParser(NewLexer("var $t = go fn(1)"))
		program := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatalf("unexpected parse errors: %v", p.Errors())
		}
		if len(program.Statements) != 1 {
			t.Fatalf("expected 1 statement, got %d", len(program.Statements))
		}
		letStmt, ok := program.Statements[0].(*LetStatement)
		if !ok {
			t.Fatalf("expected *LetStatement, got %T", program.Statements[0])
		}
		fnLit := assertGoAsyncCall(t, letStmt.Value)
		if len(fnLit.Body.Statements) != 1 {
			t.Fatalf("expected 1 statement in wrapped body, got %d", len(fnLit.Body.Statements))
		}
		retStmt, ok := fnLit.Body.Statements[0].(*ReturnStatement)
		if !ok {
			t.Fatalf("expected *ReturnStatement, got %T", fnLit.Body.Statements[0])
		}
		if _, ok := retStmt.ReturnValue.(*CallExpression); !ok {
			t.Fatalf("expected ReturnValue to be *CallExpression, got %T", retStmt.ReturnValue)
		}
	})

	t.Run("var assignment block", func(t *testing.T) {
		p := NewParser(NewLexer("var $t = go { return 7 }"))
		program := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatalf("unexpected parse errors: %v", p.Errors())
		}
		if len(program.Statements) != 1 {
			t.Fatalf("expected 1 statement, got %d", len(program.Statements))
		}
		letStmt, ok := program.Statements[0].(*LetStatement)
		if !ok {
			t.Fatalf("expected *LetStatement, got %T", program.Statements[0])
		}
		fnLit := assertGoAsyncCall(t, letStmt.Value)
		if len(fnLit.Body.Statements) != 1 {
			t.Fatalf("expected 1 statement in wrapped body, got %d", len(fnLit.Body.Statements))
		}
		retStmt, ok := fnLit.Body.Statements[0].(*ReturnStatement)
		if !ok {
			t.Fatalf("expected *ReturnStatement, got %T", fnLit.Body.Statements[0])
		}
		intLit, ok := retStmt.ReturnValue.(*IntegerLiteral)
		if !ok || intLit.Value != 7 {
			t.Fatalf("expected ReturnValue 7, got %#v", retStmt.ReturnValue)
		}
	})

	t.Run("method named go", func(t *testing.T) {
		p := NewParser(NewLexer("$obj->go()"))
		program := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatalf("unexpected parse errors: %v", p.Errors())
		}
		if len(program.Statements) != 1 {
			t.Fatalf("expected 1 statement, got %d", len(program.Statements))
		}
		exprStmt, ok := program.Statements[0].(*ExpressionStatement)
		if !ok {
			t.Fatalf("expected *ExpressionStatement, got %T", program.Statements[0])
		}
		call, ok := exprStmt.Expression.(*CallExpression)
		if !ok {
			t.Fatalf("expected *CallExpression, got %T", exprStmt.Expression)
		}
		member, ok := call.Function.(*MemberExpression)
		if !ok || member.Property == nil || member.Property.Value != "go" {
			t.Fatalf("expected MemberExpression property \"go\", got %#v", call.Function)
		}
	})

	t.Run("multiline statements", func(t *testing.T) {
		input := "go fn(1)\ngo { print(2) }\nprint(3)"
		p := NewParser(NewLexer(input))
		program := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatalf("unexpected parse errors: %v", p.Errors())
		}
		if len(program.Statements) != 3 {
			t.Fatalf("expected 3 statements, got %d", len(program.Statements))
		}
		for i := 0; i < 2; i++ {
			es, ok := program.Statements[i].(*ExpressionStatement)
			if !ok || es.Token.Type != GO {
				t.Fatalf("statement %d: expected GO ExpressionStatement, got %#v", i, program.Statements[i])
			}
			assertGoAsyncCall(t, es.Expression)
		}
	})

	t.Run("semicolon separated", func(t *testing.T) {
		p := NewParser(NewLexer("go fn(1); go { print(2) }; print(3)"))
		program := p.ParseProgram()
		if len(p.Errors()) != 0 {
			t.Fatalf("unexpected parse errors: %v", p.Errors())
		}
		if len(program.Statements) != 3 {
			t.Fatalf("expected 3 statements, got %d", len(program.Statements))
		}
	})
}

func TestGoKeywordNegative(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{name: "parenthesized form", input: "go(fn)"},
		{name: "integer literal", input: "go 123"},
		{name: "variable expression", input: "go $x"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewParser(NewLexer(tc.input))
			p.ParseProgram()
			if len(p.Errors()) == 0 {
				t.Fatalf("expected parse error for %q, got none", tc.input)
			}
		})
	}
}
