package parser

import (
	"fmt"
	"reflect"
	"strings"
)

func isNilStatement(s Statement) bool {
	if s == nil {
		return true
	}
	v := reflect.ValueOf(s)
	return v.Kind() == reflect.Ptr && v.IsNil()
}

func (p *Parser) parseStatement() Statement {
	stmt := p.parseStatementInternal()
	if isNilStatement(stmt) {
		return nil
	}
	return stmt
}

func (p *Parser) parseStatementInternal() Statement {
	if msg, removed := removedKeywordMessage(p.curToken); removed {
		p.addError(p.curToken, msg)
		for p.curToken.Type != SEMICOLON && p.curToken.Type != NEWLINE && p.curToken.Type != EOF {
			p.nextToken()
		}
		return nil
	}
	// Syntax Guard: Intercept unsupported control flow keywords from other languages
	lit := p.curToken.Literal
	if lit == "if" || lit == "else" || lit == "elif" {
		p.addError(p.curToken, fmt.Sprintf("La estructura '%s' no existe en Joss. Para condicionales utiliza expresiones ternarias ($cond ? $val1 : $val2) o 'match ($val) { ... }'.", lit))
		return nil
	}
	if lit == "switch" {
		p.addError(p.curToken, "La estructura 'switch' no existe en Joss. Utiliza 'match ($val) { case $x: ... default: ... }' en su lugar.")
		return nil
	}
	if lit == "for" {
		p.addError(p.curToken, "El bucle 'for' no existe en Joss. Utiliza 'foreach ($array as $item)' o 'while ($cond) { ... }' en su lugar.")
		return nil
	}
	if lit == "function" {
		p.addError(p.curToken, "La palabra clave 'function' no existe en Joss. Utiliza 'func' para declarar funciones.")
		return nil
	}
	if lit == "goto" {
		p.addError(p.curToken, "La instrucción 'goto' no existe en Joss.")
		return nil
	}

	// Modifiers before class, interface, enum, function or property: public, private, protected, static, abstract
	if p.curToken.Type == PUBLIC || p.curToken.Type == PRIVATE || p.curToken.Type == PROTECTED || p.curToken.Type == STATIC || p.curToken.Type == ABSTRACT {
		startTok := p.curToken
		vis := ""
		isStatic := false
		isAbstract := false

		for {
			if p.curToken.Type == PUBLIC || p.curToken.Type == PRIVATE || p.curToken.Type == PROTECTED {
				vis = p.curToken.Literal
			} else if p.curToken.Type == STATIC {
				isStatic = true
			} else if p.curToken.Type == ABSTRACT {
				isAbstract = true
			}
			if p.peekToken.Type == PUBLIC || p.peekToken.Type == PRIVATE || p.peekToken.Type == PROTECTED || p.peekToken.Type == STATIC || p.peekToken.Type == ABSTRACT {
				p.nextToken()
			} else {
				break
			}
		}

		if isStatic && vis == "" {
			p.addError(p.curToken, "`static` no implica visibilidad; escribe `public static`, `protected static` o `private static`.")
		}

		if p.peekToken.Type == CLASS || p.peekToken.Type == RECORD || p.peekToken.Type == STRUCT {
			isRecord := p.peekToken.Type == RECORD
			isStruct := p.peekToken.Type == STRUCT
			if vis == "protected" {
				p.addError(p.curToken, "Una clase, record o struct de proyecto sólo puede ser `public` o `private`; `protected` se reserva para miembros.")
			}
			if isStruct && (isAbstract || isStatic) {
				p.addError(p.curToken, "Un `struct` declara únicamente datos de instancia; no admite `abstract` ni `static`.")
			}
			p.nextToken() // move to CLASS or RECORD
			classStmt := p.parseClassStatement()
			if classStmt != nil {
				classStmt.StartToken = startTok
				classStmt.Visibility = vis
				classStmt.IsAbstract = isAbstract
				classStmt.IsRecord = isRecord
				classStmt.IsStruct = isStruct
			}
			return classStmt
		}

		if p.peekToken.Type == ENUM {
			if vis == "protected" {
				p.addError(p.curToken, "Un enum sólo puede ser `public` o `private`; `protected` se reserva para miembros.")
			}
			p.nextToken() // move to ENUM
			enumStmt := p.parseEnumStatement()
			if enumStmt != nil {
				enumStmt.Visibility = vis
			}
			return enumStmt
		}

		if p.peekToken.Type == INTERFACE {
			if vis == "protected" {
				p.addError(p.curToken, "Una interfaz sólo puede ser `public` o `private`; `protected` se reserva para miembros.")
			}
			p.nextToken() // move to INTERFACE
			ifaceStmt := p.parseInterfaceStatement()
			if ifaceStmt != nil {
				ifaceStmt.Visibility = vis
			}
			return ifaceStmt
		}

		if p.peekToken.Type == FUNCTION {
			if vis == "protected" {
				p.addError(p.curToken, "Una función global sólo puede ser `public` o `private`; `protected` se reserva para miembros.")
			}
			p.nextToken() // move to FUNCTION
			methodStmt := p.parseMethodStatement(isAbstract)
			if methodStmt != nil {
				methodStmt.StartToken = startTok
				methodStmt.Visibility = vis
				methodStmt.IsStatic = isStatic
				methodStmt.IsAbstract = isAbstract
			}
			return methodStmt
		}

		if p.peekToken.Type == CONST {
			p.nextToken()
			constant := p.parseConstStatement()
			if declaration, ok := constant.(*LetStatement); ok {
				declaration.Visibility = vis
				declaration.IsStatic = isStatic
			}
			return constant
		}

		// Property: public $x = 1, private string $y
		if p.peekToken.Type == VAR {
			p.nextToken() // move to VAR
			name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
			var value Expression
			if p.peekToken.Type == ASSIGN {
				p.nextToken()
				p.nextToken()
				value = p.parseExpression(LOWEST)
			}
			stmt := &LetStatement{
				Token:      Token{Type: IDENT, Literal: "mixed", Line: p.curToken.Line},
				Name:       name,
				Value:      value,
				Visibility: vis,
				IsStatic:   isStatic,
			}
			if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
				p.nextToken()
			}
			return stmt
		}

		if p.peekToken.Type == IDENT {
			p.nextToken() // move to type (e.g. string)
			typeTok := p.curToken
			letStmt := p.parseLetStatement()
			if ls, ok := letStmt.(*LetStatement); ok {
				ls.Visibility = vis
				ls.IsStatic = isStatic
				return ls
			}
			if mls, ok := letStmt.(*MultiLetStatement); ok {
				mls.Visibility = vis
				mls.IsStatic = isStatic
				return mls
			}
			return &LetStatement{Token: typeTok, Visibility: vis, IsStatic: isStatic}
		}
	}

	if p.curToken.Type == STRUCT {
		return p.parseClassStatement()
	}
	if p.curToken.Type == CLASS || p.curToken.Type == RECORD {
		p.addError(p.curToken, "Las clases y records requieren visibilidad explícita: `public class`, `public record`, etc.")
		classStmt := p.parseClassStatement()
		if classStmt != nil {
			classStmt.IsRecord = p.curToken.Type == RECORD
		}
		return classStmt
	}
	if p.curToken.Type == ENUM {
		p.addError(p.curToken, "Los enums requieren visibilidad explícita: `public enum` o `private enum`.")
		return p.parseEnumStatement()
	}
	if p.curToken.Type == INTERFACE {
		p.addError(p.curToken, "Las interfaces requieren visibilidad explícita: `public interface` o `private interface`.")
		return p.parseInterfaceStatement()
	}
	if p.curToken.Type == INIT {
		return p.parseInitStatement()
	}
	if p.curToken.Type == FOREACH {
		return p.parseForeachStatement()
	}
	if p.curToken.Type == FUNCTION {
		p.addError(p.curToken, "Las funciones con nombre requieren visibilidad explícita: `public func`, `protected func` o `private func`.")
		return p.parseMethodStatement()
	}
	if p.curToken.Type == ECHO || p.curToken.Type == PRINT {
		return p.parseEchoStatement()
	}

	if p.curToken.Type == WHILE {
		return p.parseWhileStatement()
	}
	if p.curToken.Type == GUARD {
		return p.parseGuardStatement()
	}
	if p.curToken.Type == DO {
		return p.parseDoWhileStatement()
	}
	if p.curToken.Type == TRY {
		return p.parseTryCatchStatement()
	}
	if p.curToken.Type == THROW {
		return p.parseThrowStatement()
	}
	if p.curToken.Type == RETURN {
		return p.parseReturnStatement()
	}
	if p.curToken.Type == BREAK {
		return p.parseBreakStatement()
	}
	if p.curToken.Type == CONTINUE {
		return p.parseContinueStatement()
	}
	if p.curToken.Type == DEFER {
		return p.parseDeferStatement()
	}
	if p.curToken.Type == ASYNC {
		return p.parseAsyncStatement()
	}
	if p.curToken.Type == GO {
		return p.parseGoStatement()
	}
	if p.curToken.Type == SELECT {
		return p.parseSelectStatement()
	}
	if p.curToken.Type == CONST {
		return p.parseConstStatement()
	}
	if p.curToken.Type == EXTERN {
		return p.parseExternLibraryStatement()
	}
	if p.curToken.Type == UNSAFE || (p.curToken.Type == IDENT && p.curToken.Literal == "unsafe" && p.peekToken.Type == LBRACE) {
		return p.parseUnsafeBlockStatement()
	}
	if p.curToken.Type == REGION {
		return p.parseRegionStatement()
	}
	if p.curToken.Type == EXPLICIT {
		return p.parseLetStatement()
	}
	if p.curToken.Type == ASTERISK && isTypeStart(p.peekToken) && p.peekToken.Type != VAR {
		return p.parseLetStatement()
	}
	// Check for 'let' keyword variable declaration: let int $x = 10, let $x = 10, let ($a, $b) = val
	if p.curToken.Type == LET || p.curToken.Literal == "let" {
		if p.peekToken.Type == LPAREN {
			return p.parseDestructureStatement()
		}
		if p.peekToken.Type == IDENT {
			p.nextToken() // move to type (e.g. int, string)
			statement := p.parseLetStatement()
			if declaration, ok := statement.(*LetStatement); ok {
				declaration.DeclarationStyle = DeclarationLegacyLet
			}
			return statement
		}
		if p.peekToken.Type == VAR {
			typeTok := Token{Type: IDENT, Literal: "mixed", Line: p.curToken.Line}
			p.nextToken() // move to VAR ($)
			if !p.expectPeek(IDENT) {
				return nil
			}
			name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
			var value Expression
			if p.peekToken.Type == ASSIGN {
				p.nextToken()
				p.nextToken()
				value = p.parseExpression(LOWEST)
			}
			stmt := &LetStatement{Token: typeTok, Name: name, Value: value, DeclarationStyle: DeclarationLegacyLet}
			if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
				p.nextToken()
			}
			return stmt
		}
	}
	// Check for typed variable declaration: type $name = value
	// Pointer declarations were handled above. A leading * followed by $
	// starts a dereference expression, including a store through the pointer.
	if p.curToken.Type != ASTERISK && isTypeStart(p.curToken) && (p.peekToken.Type == VAR || isTypeContinuation(p.peekToken.Type)) {
		return p.parseLetStatement()
	}
	// Check for Increment: $i++
	// $ is VAR, i is IDENT, ++ is INCREMENT
	// But parseStatement starts at current token.
	// If current is VAR ($), it might be expression statement or assignment.
	// If current is IDENT (variable name after $), wait.
	// In Joss, variables start with $.
	// So `$i` is `VAR` then `IDENT`.
	// `parseExpressionStatement` handles `$i`.
	// `parseExpression` handles `$i` (Identifier).
	// Then `parseExpressionStatement` checks for semicolon.
	// But `++` is postfix?
	// If we have `$i++`, `parseExpression` reads `$i`.
	// Then `peekToken` is `++`.
	// If `++` is registered as infix (postfix), it works.
	// But `++` is usually a statement or expression.
	// Let's register `++` as a postfix operator in `parser.go`?
	// Or handle it here.

	// If we register `++` as infix with high precedence, `$i ++` becomes `InfixExpression($i, ++, nil)`? No.
	// Postfix is `Left -> Operator`.
	// We don't have postfix support in `parser.go` loop yet.
	// Let's add it to `parseExpression` loop or handle as statement.

	// Simpler: Handle as statement if it appears at top level.
	// But it can be used in expression: `$x = $i++`.
	// So it must be an expression.

	// I need to register INCREMENT as a POSTFIX operator in `parser.go`.
	// `parser.go` loop: `infix := p.infixParseFns[p.peekToken.Type]`
	// I can register `INCREMENT` as infix, and the parse function will return `PostfixExpression`.

	return p.parseExpressionStatement()
}

func (p *Parser) parseConstStatement() Statement {
	constToken := p.curToken
	typeToken := Token{Type: IDENT, Literal: "var", Line: constToken.Line, Column: constToken.Column}
	if p.peekToken.Type == IDENT {
		p.nextToken()
		typeToken = p.parseTypeReference()
	}
	if !p.expectPeek(VAR) || !p.expectPeek(IDENT) {
		return nil
	}
	name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
	if !p.expectPeek(ASSIGN) {
		p.addError(constToken, "Una constante requiere un inicializador.")
		return nil
	}
	p.nextToken()
	value := p.parseExpression(LOWEST)
	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}
	return &LetStatement{Token: typeToken, Name: name, Value: value, IsConst: true}
}

func (p *Parser) parseReturnStatement() *ReturnStatement {
	stmt := &ReturnStatement{Token: p.curToken}

	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE || p.peekToken.Type == RBRACE {
		if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
			p.nextToken()
		}
		return stmt
	}

	p.nextToken()

	if p.curToken.Type == SEMICOLON || p.curToken.Type == NEWLINE || p.curToken.Type == RBRACE {
		return stmt
	}

	stmt.ReturnValue = p.parseExpression(LOWEST)

	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	return stmt
}

func (p *Parser) parseBreakStatement() *BreakStatement {
	stmt := &BreakStatement{Token: p.curToken}

	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	return stmt
}

func (p *Parser) parseContinueStatement() *ContinueStatement {
	stmt := &ContinueStatement{Token: p.curToken}

	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	return stmt
}

func (p *Parser) parseClassStatement() *ClassStatement {
	stmt := &ClassStatement{Token: p.curToken, IsRecord: p.curToken.Type == RECORD, IsStruct: p.curToken.Type == STRUCT}

	if !p.expectPeek(IDENT) {
		return nil
	}

	stmt.Name = &Identifier{Token: p.curToken, Value: p.curToken.Literal}

	if stmt.IsStruct {
		if !p.expectPeek(LBRACE) {
			return nil
		}
		stmt.Body = p.parseStructBody()
		return stmt
	}

	if p.peekToken.Type == LT {
		stmt.TypeParameters = p.parseTypeParameterList()
	}

	if stmt.IsRecord && p.peekToken.Type == LPAREN {
		p.nextToken() // move to (
		params := p.parseFunctionParameters()
		recordBody := &BlockStatement{Token: Token{Type: LBRACE, Literal: "{"}}
		for _, param := range params {
			letStmt := &LetStatement{
				Token:      param.Type,
				Name:       param.Name,
				Visibility: "public",
				IsConst:    true,
			}
			recordBody.Statements = append(recordBody.Statements, letStmt)
		}
		stmt.Body = recordBody
		hasCustomInit := false
		if p.peekToken.Type == LBRACE {
			p.nextToken() // move to {
			customBody := p.parseClassBody()
			if customBody != nil {
				for _, s := range customBody.Statements {
					if ms, ok := s.(*MethodStatement); ok && ms.Name != nil && ms.Name.Value == "Init" {
						hasCustomInit = true
					}
					stmt.Body.Statements = append(stmt.Body.Statements, s)
				}
			}
		} else if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
			p.nextToken()
		}

		if !hasCustomInit {
			initParams := make([]*Parameter, len(params))
			initBody := &BlockStatement{Token: Token{Type: LBRACE, Literal: "{"}}
			for i, param := range params {
				initParams[i] = param
				fieldName := strings.TrimPrefix(param.Name.Value, "$")
				initBody.Statements = append(initBody.Statements, &ExpressionStatement{
					Expression: &AssignExpression{
						Token: Token{Type: ASSIGN, Literal: "="},
						Left: &MemberExpression{
							Token:    Token{Type: ARROW, Literal: "->"},
							Left:     &Identifier{Token: Token{Type: THIS, Literal: "$this"}, Value: "$this"},
							Property: &Identifier{Token: param.Name.Token, Value: fieldName},
						},
						Value: &Identifier{Token: param.Name.Token, Value: param.Name.Value},
					},
				})
			}
			initMethod := &MethodStatement{
				Token:      Token{Type: IDENT, Literal: "Init"},
				Name:       &Identifier{Token: Token{Type: IDENT, Literal: "Init"}, Value: "Init"},
				Parameters: initParams,
				Body:       initBody,
				Visibility: "public",
			}
			stmt.Body.Statements = append(stmt.Body.Statements, initMethod)
		}
		return stmt
	}

	if p.peekToken.Type == EXTENDS {
		p.nextToken()
		p.nextToken()
		stmt.SuperClass = &Identifier{Token: p.curToken, Value: p.curToken.Literal}
	}

	if p.peekToken.Type == IMPLEMENTS {
		p.nextToken() // consume IMPLEMENTS
		for {
			if !p.expectPeek(IDENT) {
				return nil
			}
			stmt.Interfaces = append(stmt.Interfaces, &Identifier{Token: p.curToken, Value: p.curToken.Literal})
			if p.peekToken.Type == COMMA {
				p.nextToken() // consume COMMA
			} else {
				break
			}
		}
	}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.Body = p.parseClassBody()

	return stmt
}

// parseStructBody parses compact native aggregates:
//
//	struct Producto { string nombre, decimal precio, int stock }
//
// `$` before a field name and `;` separators are accepted as well. Fields are
// projected as public mutable properties and an Init constructor is generated,
// allowing the existing semantic, IR and native object-layout pipeline to own
// the executable representation.
func (p *Parser) parseStructBody() *BlockStatement {
	body := &BlockStatement{Token: p.curToken}
	params := []*Parameter{}
	p.nextToken()
	for p.curToken.Type != RBRACE && p.curToken.Type != EOF {
		if p.curToken.Type == NEWLINE || p.curToken.Type == COMMA || p.curToken.Type == SEMICOLON {
			p.nextToken()
			continue
		}
		if !isTypeStart(p.curToken) {
			p.addError(p.curToken, "Se esperaba un tipo de campo dentro del `struct`.")
			p.nextToken()
			continue
		}
		typeToken := p.parseTypeReference()
		if p.peekToken.Type == VAR {
			p.nextToken()
		}
		if !p.expectPeek(IDENT) {
			return body
		}
		name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
		body.Statements = append(body.Statements, &LetStatement{
			Token: typeToken, Name: name, Visibility: "public",
		})
		params = append(params, &Parameter{Type: typeToken, Name: name})
		p.nextToken()
	}

	initBody := &BlockStatement{Token: Token{Type: LBRACE, Literal: "{"}}
	for _, param := range params {
		fieldName := strings.TrimPrefix(param.Name.Value, "$")
		initBody.Statements = append(initBody.Statements, &ExpressionStatement{
			Expression: &AssignExpression{
				Token: Token{Type: ASSIGN, Literal: "="},
				Left: &MemberExpression{
					Token:    Token{Type: ARROW, Literal: "->"},
					Left:     &Identifier{Token: Token{Type: THIS, Literal: "$this"}, Value: "$this"},
					Property: &Identifier{Token: param.Name.Token, Value: fieldName},
				},
				Value: &Identifier{Token: param.Name.Token, Value: param.Name.Value},
			},
		})
	}
	body.Statements = append(body.Statements, &MethodStatement{
		Token:      Token{Type: INIT, Literal: "Init"},
		Name:       &Identifier{Token: Token{Type: INIT, Literal: "Init"}, Value: "Init"},
		Parameters: params, Body: initBody, Visibility: "public",
	})
	return body
}

func (p *Parser) parseInterfaceStatement() *InterfaceStatement {
	stmt := &InterfaceStatement{Token: p.curToken}

	if !p.expectPeek(IDENT) {
		return nil
	}

	stmt.Name = &Identifier{Token: p.curToken, Value: p.curToken.Literal}

	if p.peekToken.Type == EXTENDS {
		p.nextToken() // consume EXTENDS
		for {
			if !p.expectPeek(IDENT) {
				return nil
			}
			stmt.Extends = append(stmt.Extends, &Identifier{Token: p.curToken, Value: p.curToken.Literal})
			if p.peekToken.Type == COMMA {
				p.nextToken() // consume COMMA
			} else {
				break
			}
		}
	}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.Methods = p.parseInterfaceBody()

	return stmt
}

func (p *Parser) parseInterfaceBody() []*MethodStatement {
	methods := []*MethodStatement{}

	p.nextToken() // move past {

	for p.curToken.Type != RBRACE && p.curToken.Type != EOF {
		if p.curToken.Type == NEWLINE || p.curToken.Type == SEMICOLON {
			p.nextToken()
			continue
		}

		vis := "public"
		if p.curToken.Type == PUBLIC || p.curToken.Type == PRIVATE || p.curToken.Type == PROTECTED {
			vis = p.curToken.Literal
			if vis != "public" {
				p.addError(p.curToken, "Los métodos de una interfaz deben ser `public`.")
			}
			p.nextToken()
		}

		if p.curToken.Type != FUNCTION {
			p.addError(p.curToken, "Una interfaz sólo puede contener declaraciones de métodos (`public func ...`).")
			p.nextToken()
			continue
		}

		stmt := &MethodStatement{Token: p.curToken, Visibility: vis}

		if isIdentifierOrKeyword(p.peekToken.Type) {
			p.nextToken()
		} else if !p.expectPeek(IDENT) {
			return methods
		}
		stmt.Name = &Identifier{Token: p.curToken, Value: p.curToken.Literal}

		if !p.expectPeek(LPAREN) {
			return methods
		}

		stmt.Parameters = p.parseFunctionParameters()
		stmt.ReturnType = p.parseOptionalReturnType()

		// Interface methods must NOT have a body.
		if p.peekToken.Type == LBRACE {
			p.addError(p.peekToken, "Los métodos de una interfaz no pueden tener cuerpo `{ ... }`.")
			p.nextToken()
			p.parseBlockStatement()
		} else if p.peekToken.Type == SEMICOLON {
			p.nextToken() // consume ;
		}

		methods = append(methods, stmt)
		p.nextToken()
	}

	return methods
}

func (p *Parser) parseClassBody() *BlockStatement {
	block := &BlockStatement{Token: p.curToken}
	block.Statements = []Statement{}

	p.nextToken()

	for p.curToken.Type != RBRACE && p.curToken.Type != EOF {
		if p.curToken.Type == NEWLINE {
			p.nextToken()
			continue
		}

		var stmt Statement
		if p.curToken.Type == PUBLIC || p.curToken.Type == PRIVATE || p.curToken.Type == PROTECTED || p.curToken.Type == STATIC || p.curToken.Type == ABSTRACT {
			startTok := p.curToken
			vis := ""
			isStatic := false
			isAbstract := false

			for {
				if p.curToken.Type == PUBLIC || p.curToken.Type == PRIVATE || p.curToken.Type == PROTECTED {
					vis = p.curToken.Literal
				} else if p.curToken.Type == STATIC {
					isStatic = true
				} else if p.curToken.Type == ABSTRACT {
					isAbstract = true
				}
				if p.peekToken.Type == PUBLIC || p.peekToken.Type == PRIVATE || p.peekToken.Type == PROTECTED || p.peekToken.Type == STATIC || p.peekToken.Type == ABSTRACT {
					p.nextToken()
				} else {
					break
				}
			}

			if isStatic && vis == "" {
				p.addError(p.curToken, "`static` no implica visibilidad; escribe `public static`, `protected static` o `private static`.")
			}

			if p.peekToken.Type == FUNCTION {
				p.nextToken() // move to FUNCTION
				mStmt := p.parseMethodStatement(isAbstract)
				if mStmt != nil {
					mStmt.StartToken = startTok
					mStmt.Visibility = vis
					mStmt.IsStatic = isStatic
					mStmt.IsAbstract = isAbstract
					stmt = mStmt
				}
			} else if p.peekToken.Type == CONST {
				p.nextToken()
				stmt = p.parseConstStatement()
				if declaration, ok := stmt.(*LetStatement); ok {
					declaration.Visibility = vis
					declaration.IsStatic = isStatic
				}
			} else if p.peekToken.Type == VAR {
				p.nextToken() // move to VAR
				name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
				var value Expression
				if p.peekToken.Type == ASSIGN {
					p.nextToken()
					p.nextToken()
					value = p.parseExpression(LOWEST)
				}
				stmt = &LetStatement{
					Token:      Token{Type: IDENT, Literal: "mixed", Line: p.curToken.Line},
					Name:       name,
					Value:      value,
					Visibility: vis,
					IsStatic:   isStatic,
				}
				if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
					p.nextToken()
				}
			} else if p.peekToken.Type == IDENT {
				p.nextToken() // move to type (e.g. string)
				letStmt := p.parseLetStatement()
				if ls, ok := letStmt.(*LetStatement); ok {
					ls.Visibility = vis
					ls.IsStatic = isStatic
					stmt = ls
				} else if mls, ok := letStmt.(*MultiLetStatement); ok {
					mls.Visibility = vis
					mls.IsStatic = isStatic
					stmt = mls
				}
			}
		} else if p.curToken.Type == FUNCTION {
			p.addError(p.curToken, "Los métodos requieren visibilidad explícita: `public func`, `protected func` o `private func`.")
			stmt = p.parseMethodStatement()
		} else if p.curToken.Type == INIT {
			stmt = p.parseInitStatement()
		} else if p.curToken.Type == CONST {
			p.addError(p.curToken, "Las propiedades constantes requieren visibilidad explícita: `public const`, `protected const` o `private const`.")
			stmt = p.parseConstStatement()
		} else if (p.curToken.Type == LET || p.curToken.Literal == "let") && p.peekToken.Type == IDENT {
			p.addError(p.curToken, "Las propiedades requieren visibilidad explícita antes de `let`.")
			p.nextToken()
			stmt = p.parseLetStatement()
		} else if (p.curToken.Type == LET || p.curToken.Literal == "let") && p.peekToken.Type == VAR {
			p.addError(p.curToken, "Las propiedades requieren visibilidad explícita antes de `let`.")
			typeTok := Token{Type: IDENT, Literal: "mixed", Line: p.curToken.Line}
			p.nextToken()
			name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
			var value Expression
			if p.peekToken.Type == ASSIGN {
				p.nextToken()
				p.nextToken()
				value = p.parseExpression(LOWEST)
			}
			stmt = &LetStatement{
				Token:      typeTok,
				Name:       name,
				Value:      value,
				Visibility: "",
			}
			if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
				p.nextToken()
			}
		} else if isTypeStart(p.curToken) && (p.peekToken.Type == VAR || isTypeContinuation(p.peekToken.Type)) { // Property: string $x
			p.addError(p.curToken, "Las propiedades requieren visibilidad explícita: `public`, `protected` o `private`.")
			stmt = p.parseLetStatement()
		} else if p.curToken.Type == VAR { // Property without type: $x = 10
			p.addError(p.curToken, "Las propiedades requieren visibilidad explícita: `public`, `protected` o `private`.")
			name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
			var value Expression
			if p.peekToken.Type == ASSIGN {
				p.nextToken()
				p.nextToken()
				value = p.parseExpression(LOWEST)
			}
			stmt = &LetStatement{
				Token:      Token{Type: IDENT, Literal: "mixed", Line: p.curToken.Line},
				Name:       name,
				Value:      value,
				Visibility: "",
			}
			if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
				p.nextToken()
			}
		} else {
			// Skip or error? For now skip to avoid infinite loop if unknown
			p.nextToken()
			continue
		}

		if stmt != nil {
			block.Statements = append(block.Statements, stmt)
		}
		p.nextToken()
	}

	return block
}

func (p *Parser) parseInitStatement() *InitStatement {
	stmt := &InitStatement{Token: p.curToken}

	if p.peekToken.Type == IDENT {
		p.nextToken()
		stmt.Name = &Identifier{Token: p.curToken, Value: p.curToken.Literal}
	} else if p.peekToken.Type == LPAREN {
		stmt.Name = &Identifier{Token: p.curToken, Value: "Init"}
	} else {
		p.expectPeek(IDENT)
		return nil
	}

	if !p.expectPeek(LPAREN) {
		return nil
	}

	// Parse parameters
	stmt.Parameters = p.parseFunctionParameters()

	if p.peekToken.Type == COLON {
		p.parseOptionalReturnType()
	}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.Body = p.parseBlockStatement()

	return stmt
}

func (p *Parser) parseBlockStatement() *BlockStatement {
	block := &BlockStatement{Token: p.curToken}
	block.Statements = []Statement{}

	p.nextToken()

	for p.curToken.Type != RBRACE && p.curToken.Type != EOF {
		if p.curToken.Type == NEWLINE {
			p.nextToken()
			continue
		}
		stmt := p.parseStatement()
		if stmt != nil {
			block.Statements = append(block.Statements, stmt)
		}
		p.nextToken()
	}

	return block
}

func (p *Parser) parseLetStatement() Statement {
	typeToken := p.parseTypeReference()

	if !p.expectPeek(VAR) {
		return nil
	}

	if !p.expectPeek(IDENT) {
		return nil
	}

	name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
	var value Expression

	if p.peekToken.Type == ASSIGN {
		p.nextToken()
		p.nextToken()
		value = p.parseExpression(LOWEST)
	}

	if p.peekToken.Type == COMMA {
		return p.parseMultiLetStatement(typeToken, name, value)
	}

	stmt := &LetStatement{Token: typeToken, Name: name, Value: value, DeclarationStyle: DeclarationCanonical}

	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	return stmt
}

// parseMultiLetStatement parses: type $a[=val],$b[=val],...
// Call only when a COMMA is detected after the first var in a LetStatement.
func (p *Parser) parseMultiLetStatement(typeToken Token, firstName *Identifier, firstValue Expression) *MultiLetStatement {
	stmt := &MultiLetStatement{TypeToken: typeToken}

	// Add first declaration
	stmt.Declarations = append(stmt.Declarations, SingleDecl{Name: firstName, Value: firstValue})

	// Consume each comma-separated declaration
	for p.peekToken.Type == COMMA {
		p.nextToken() // consume COMMA
		if !p.expectPeek(VAR) {
			break
		}
		if !p.expectPeek(IDENT) {
			break
		}
		name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
		var value Expression
		if p.peekToken.Type == ASSIGN {
			p.nextToken() // consume =
			p.nextToken() // move to value
			value = p.parseExpression(LOWEST)
		}
		stmt.Declarations = append(stmt.Declarations, SingleDecl{Name: name, Value: value})
	}

	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	return stmt
}

func (p *Parser) parseExpressionStatement() *ExpressionStatement {
	stmt := &ExpressionStatement{Token: p.curToken}
	stmt.Expression = p.parseExpression(LOWEST)

	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	return stmt
}

func (p *Parser) parseForeachStatement() *ForeachStatement {
	stmt := &ForeachStatement{Token: p.curToken}

	if !p.expectPeek(LPAREN) {
		return nil
	}

	p.nextToken()
	stmt.Iterable = p.parseExpression(LOWEST)

	if !p.expectPeek(AS) {
		return nil
	}

	// Expect variable: $val or $key => $val
	// In parser, VAR is '$', then IDENT
	if !p.expectPeek(VAR) {
		return nil
	}
	if !p.expectPeek(IDENT) {
		return nil
	}
	firstVar := p.curToken.Literal

	if p.peekTokenIs(FAT_ARROW) {
		p.nextToken() // consume =>
		if !p.expectPeek(VAR) {
			return nil
		}
		if !p.expectPeek(IDENT) {
			return nil
		}
		stmt.Key = firstVar
		stmt.Value = p.curToken.Literal
	} else {
		stmt.Value = firstVar
	}

	if !p.expectPeek(RPAREN) {
		return nil
	}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.Body = p.parseBlockStatement()

	return stmt
}

func (p *Parser) parseDeferStatement() *DeferStatement {
	stmt := &DeferStatement{Token: p.curToken}
	p.nextToken() // consume DEFER

	if p.curTokenIs(LBRACE) {
		stmt.Body = p.parseBlockStatement()
		return stmt
	}

	expr := p.parseExpression(LOWEST)
	if expr != nil {
		stmt.Body = &ExpressionStatement{Token: stmt.Token, Expression: expr}
	}
	if p.peekTokenIs(SEMICOLON) {
		p.nextToken()
	}
	return stmt
}

func (p *Parser) parseEchoStatement() *EchoStatement {
	stmt := &EchoStatement{Token: p.curToken}

	p.nextToken() // consume ECHO/PRINT

	// Optional parentheses: echo("foo")
	if p.curToken.Type == LPAREN {
		p.nextToken()
		stmt.Value = p.parseExpression(LOWEST)
		if p.peekToken.Type == RPAREN {
			p.nextToken()
		}
	} else {
		stmt.Value = p.parseExpression(LOWEST)
	}

	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	return stmt
}

func (p *Parser) parseWhileStatement() *WhileStatement {
	stmt := &WhileStatement{Token: p.curToken}

	if !p.expectPeek(LPAREN) {
		return nil
	}

	p.nextToken()
	stmt.Condition = p.parseExpression(LOWEST)

	if !p.expectPeek(RPAREN) {
		return nil
	}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.Body = p.parseBlockStatement()

	return stmt
}

func (p *Parser) parseGuardStatement() *GuardStatement {
	stmt := &GuardStatement{Token: p.curToken}

	for p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	if !p.expectPeek(LPAREN) {
		return nil
	}

	p.nextToken()
	stmt.Condition = p.parseExpression(LOWEST)

	if !p.expectPeek(RPAREN) {
		return nil
	}

	for p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	if p.peekToken.Type == COLON || p.peekToken.Type == ELSE || p.peekToken.Literal == "else" {
		p.nextToken() // consume ':' or 'else'
	} else {
		p.addError(p.peekToken, "La sentencia `guard` requiere `:` antes del bloque de salida, ejemplo: `guard ($cond) : { return }`.")
		return nil
	}

	for p.peekToken.Type == NEWLINE {
		p.nextToken()
	}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.Body = p.parseBlockStatement()
	return stmt
}

func (p *Parser) parseDoWhileStatement() *DoWhileStatement {
	stmt := &DoWhileStatement{Token: p.curToken}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.Body = p.parseBlockStatement()

	if !p.expectPeek(WHILE) {
		return nil
	}

	if !p.expectPeek(LPAREN) {
		return nil
	}

	p.nextToken()
	stmt.Condition = p.parseExpression(LOWEST)

	if !p.expectPeek(RPAREN) {
		return nil
	}

	if p.peekToken.Type == SEMICOLON {
		p.nextToken()
	}

	return stmt
}

func (p *Parser) parseTryCatchStatement() *TryCatchStatement {
	stmt := &TryCatchStatement{Token: p.curToken}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.TryBlock = p.parseBlockStatement()

	if !p.expectPeek(CATCH) {
		return nil
	}
	stmt.CatchToken = p.curToken

	if !p.expectPeek(LPAREN) {
		return nil
	}

	// Expect variable: $e
	if !p.expectPeek(VAR) {
		return nil
	}
	if !p.expectPeek(IDENT) {
		return nil
	}
	stmt.CatchVar = p.curToken.Literal

	if !p.expectPeek(RPAREN) {
		return nil
	}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.CatchBlock = p.parseBlockStatement()

	return stmt
}

func (p *Parser) parseThrowStatement() *ThrowStatement {
	stmt := &ThrowStatement{Token: p.curToken}

	p.nextToken()
	stmt.Value = p.parseExpression(LOWEST)

	if p.peekToken.Type == SEMICOLON {
		p.nextToken()
	}

	return stmt
}

func (p *Parser) parseMethodStatement(isAbstract ...bool) *MethodStatement {
	stmt := &MethodStatement{Token: p.curToken}
	if len(isAbstract) > 0 && isAbstract[0] {
		stmt.IsAbstract = true
	}

	if isIdentifierOrKeyword(p.peekToken.Type) {
		p.nextToken()
	} else if !p.expectPeek(IDENT) {
		return nil
	}
	stmt.Name = &Identifier{Token: p.curToken, Value: p.curToken.Literal}

	if p.peekToken.Type == LT {
		stmt.TypeParameters = p.parseTypeParameterList()
	}

	if !p.expectPeek(LPAREN) {
		return nil
	}

	stmt.Parameters = p.parseFunctionParameters()
	stmt.ReturnType = p.parseOptionalReturnType()

	if stmt.IsAbstract {
		if p.peekToken.Type == LBRACE {
			p.addError(p.peekToken, "Los métodos abstractos no pueden tener cuerpo `{ ... }`.")
			p.nextToken()
			p.parseBlockStatement()
			return stmt
		}
		if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
			p.nextToken()
		}
		return stmt
	}

	if p.peekToken.Type == SEMICOLON {
		stmt.IsAbstract = true
		p.nextToken()
		return stmt
	}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.Body = p.parseBlockStatement()

	return stmt
}

func (p *Parser) parseEnumStatement() *EnumStatement {
	stmt := &EnumStatement{Token: p.curToken}

	if !p.expectPeek(IDENT) {
		return nil
	}
	stmt.Name = &Identifier{Token: p.curToken, Value: p.curToken.Literal}

	if p.peekToken.Type == COLON {
		p.nextToken() // consume :
		if !p.expectPeek(IDENT) {
			return nil
		}
		stmt.BackingType = p.curToken
	}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	stmt.Cases = p.parseEnumBody()

	return stmt
}

func (p *Parser) parseEnumBody() []*EnumCaseStatement {
	cases := []*EnumCaseStatement{}
	p.nextToken() // move past {

	for p.curToken.Type != RBRACE && p.curToken.Type != EOF {
		if p.curToken.Type == NEWLINE || p.curToken.Type == SEMICOLON {
			p.nextToken()
			continue
		}

		if p.curToken.Type != CASE {
			p.addError(p.curToken, "Un enum solo puede contener declaraciones de casos (`case Nombre;` o `case Nombre = valor;`).")
			p.nextToken()
			continue
		}

		caseTok := p.curToken
		if !p.expectPeek(IDENT) {
			p.nextToken()
			continue
		}

		caseStmt := &EnumCaseStatement{
			Token: caseTok,
			Name:  &Identifier{Token: p.curToken, Value: p.curToken.Literal},
		}

		if p.peekToken.Type == ASSIGN {
			p.nextToken() // consume =
			p.nextToken()
			caseStmt.Value = p.parseExpression(LOWEST)
		}

		if p.peekToken.Type == SEMICOLON {
			p.nextToken()
		}

		cases = append(cases, caseStmt)
		p.nextToken()
	}

	return cases
}

func (p *Parser) parseSelectStatement() *SelectStatement {
	stmt := &SelectStatement{Token: p.curToken}

	if !p.expectPeek(LBRACE) {
		return nil
	}

	p.nextToken() // move past {

	for p.curToken.Type != RBRACE && p.curToken.Type != EOF {
		if p.curToken.Type == NEWLINE || p.curToken.Type == SEMICOLON {
			p.nextToken()
			continue
		}

		if p.curToken.Type == CASE {
			caseTok := p.curToken
			p.nextToken()
			comm := p.parseStatement()
			if p.peekToken.Type == COLON {
				p.nextToken()
			}
			p.nextToken()
			block := &BlockStatement{Token: p.curToken, Statements: []Statement{}}
			for p.curToken.Type != CASE && p.curToken.Type != DEFAULT && p.curToken.Type != RBRACE && p.curToken.Type != EOF {
				if p.curToken.Type == NEWLINE || p.curToken.Type == SEMICOLON || p.curToken.Type == COLON {
					p.nextToken()
					continue
				}
				subStmt := p.parseStatement()
				if subStmt != nil {
					block.Statements = append(block.Statements, subStmt)
				}
				p.nextToken()
			}
			stmt.Cases = append(stmt.Cases, &SelectCaseStatement{
				Token: caseTok,
				Comm:  comm,
				Body:  block,
			})
			continue
		}

		if p.curToken.Type == DEFAULT {
			defTok := p.curToken
			if p.peekToken.Type == COLON {
				p.nextToken()
			}
			p.nextToken()
			block := &BlockStatement{Token: p.curToken, Statements: []Statement{}}
			for p.curToken.Type != CASE && p.curToken.Type != DEFAULT && p.curToken.Type != RBRACE && p.curToken.Type != EOF {
				if p.curToken.Type == NEWLINE || p.curToken.Type == SEMICOLON {
					p.nextToken()
					continue
				}
				subStmt := p.parseStatement()
				if subStmt != nil {
					block.Statements = append(block.Statements, subStmt)
				}
				p.nextToken()
			}
			stmt.Cases = append(stmt.Cases, &SelectCaseStatement{
				Token:     defTok,
				IsDefault: true,
				Body:      block,
			})
			continue
		}

		p.addError(p.curToken, "Se esperaba `case` o `default` dentro de `select`.")
		p.nextToken()
	}

	return stmt
}

func (p *Parser) parseAsyncStatement() Statement {
	tok := p.curToken
	if p.peekToken.Type == LBRACE {
		p.nextToken() // move to {
		block := p.parseBlockStatement()
		fn := &FunctionLiteral{
			Token:      Token{Type: FUNCTION, Literal: "func", Line: tok.Line},
			Parameters: []*Parameter{},
			Body:       block,
		}
		call := &CallExpression{
			Token:     Token{Type: IDENT, Literal: "async", Line: tok.Line},
			Function:  &Identifier{Token: Token{Type: IDENT, Literal: "async", Line: tok.Line}, Value: "async"},
			Arguments: []Expression{fn},
		}
		return &ExpressionStatement{Token: tok, Expression: call}
	}
	if p.peekToken.Type == LPAREN {
		msg := "'async' requiere la sintaxis de bloque 'async { ... }'; 'async(func() ...)' fue eliminado."
		p.addError(tok, msg)
		return nil
	}
	p.nextToken()
	exp := p.parseExpression(LOWEST)
	call := &CallExpression{
		Token:     Token{Type: IDENT, Literal: "async", Line: tok.Line},
		Function:  &Identifier{Token: Token{Type: IDENT, Literal: "async", Line: tok.Line}, Value: "async"},
		Arguments: []Expression{exp},
	}
	return &ExpressionStatement{Token: tok, Expression: call}
}

func (p *Parser) parseGoStatement() Statement {
	tok := p.curToken
	expr := p.parseGoExpression()
	if expr == nil {
		return nil
	}
	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}
	return &ExpressionStatement{Token: tok, Expression: expr}
}

func (p *Parser) parseTypeParameterList() []*Identifier {
	p.nextToken() // move to '<'
	params := []*Identifier{}
	for p.peekToken.Type != GT && p.peekToken.Type != SHIFT_RIGHT && p.peekToken.Type != EOF {
		p.nextToken() // move to type parameter IDENT
		if p.curToken.Type == IDENT {
			params = append(params, &Identifier{Token: p.curToken, Value: p.curToken.Literal})
		}
		if p.peekToken.Type == COMMA {
			p.nextToken() // consume COMMA
		}
	}
	if p.peekToken.Type == GT {
		p.nextToken() // consume '>'
	} else if p.peekToken.Type == SHIFT_RIGHT {
		p.curToken = Token{Type: GT, Literal: ">", Line: p.peekToken.Line, Column: p.peekToken.Column}
		p.peekToken = Token{Type: GT, Literal: ">", Line: p.peekToken.Line, Column: p.peekToken.Column + 1}
	}
	return params
}

func (p *Parser) parseDestructureStatement() *DestructureStatement {
	tok := p.curToken
	if tok.Type == LET || tok.Literal == "let" {
		p.nextToken() // move to LPAREN
	}
	names := []*Identifier{}
	for p.curToken.Type != RPAREN && p.curToken.Type != EOF {
		if p.peekToken.Type == VAR {
			p.nextToken() // move to $
			if p.expectPeek(IDENT) {
				names = append(names, &Identifier{Token: p.curToken, Value: p.curToken.Literal})
			}
		} else if p.peekToken.Type == IDENT {
			p.nextToken() // move to IDENT
			names = append(names, &Identifier{Token: p.curToken, Value: p.curToken.Literal})
		}
		if p.peekToken.Type == COMMA {
			p.nextToken() // consume COMMA
		} else if p.peekToken.Type == RPAREN {
			p.nextToken() // consume RPAREN
			break
		} else {
			p.nextToken()
			break
		}
	}
	if !p.expectPeek(ASSIGN) {
		return nil
	}
	p.nextToken() // move to value
	value := p.parseExpression(LOWEST)
	if p.peekToken.Type == SEMICOLON || p.peekToken.Type == NEWLINE {
		p.nextToken()
	}
	return &DestructureStatement{
		Token: tok,
		Names: names,
		Value: value,
	}
}

// parseExternLibraryStatement parses: extern "C" library "libname.dll" { public func ...; }
func (p *Parser) parseExternLibraryStatement() Statement {
	tok := p.curToken // 'extern'

	if !p.expectPeek(STRING) {
		p.addError(p.curToken, "Se esperaba la especificación de ABI (ej: \"C\") tras 'extern'")
		return nil
	}
	abi := p.curToken.Literal

	// Expect identifier or keyword 'library'
	p.nextToken()
	if p.curToken.Literal != "library" {
		p.addError(p.curToken, "Se esperaba 'library' tras la especificación de ABI en bloque 'extern'")
		return nil
	}

	if !p.expectPeek(STRING) {
		p.addError(p.curToken, "Se esperaba la ruta o nombre de la biblioteca dinámica (ej: \"user32.dll\") tras 'library'")
		return nil
	}
	libPath := p.curToken.Literal

	if !p.expectPeek(LBRACE) {
		p.addError(p.curToken, "Se esperaba '{' para iniciar el cuerpo de declaraciones externas")
		return nil
	}

	stmt := &ExternLibraryStatement{
		Token:       tok,
		ABI:         abi,
		LibraryPath: libPath,
		Functions:   make([]*MethodStatement, 0),
	}

	p.nextToken() // move inside LBRACE
	for p.curToken.Type != RBRACE && p.curToken.Type != EOF {
		if p.curToken.Type == NEWLINE || p.curToken.Type == SEMICOLON {
			p.nextToken()
			continue
		}

		// Inside extern library, methods are declared: public func Name(...): Type;
		vis := "public"
		if p.curToken.Type == PUBLIC || p.curToken.Type == PRIVATE {
			vis = p.curToken.Literal
			p.nextToken()
		}

		if p.curToken.Type == FUNCTION {
			method := p.parseMethodStatement(true)
			if method != nil {
				method.IsAbstract = false
				method.Visibility = vis
				stmt.Functions = append(stmt.Functions, method)
			}
		} else {
			p.addError(p.curToken, fmt.Sprintf("Token inesperado '%s' dentro del bloque extern library; solo se permiten declaraciones de funciones", p.curToken.Literal))
			p.nextToken()
		}
	}

	return stmt
}

func (p *Parser) parseUnsafeBlockStatement() Statement {
	tok := p.curToken
	if !p.expectPeek(LBRACE) {
		return nil
	}
	body := p.parseBlockStatement()
	// A declaration-only unsafe block is a project-level declaration, not a
	// runtime block. Hoisting it keeps the nominal pipeline single-source while
	// retaining the fact that raw pointer fields were explicitly authorized.
	if body != nil && len(body.Statements) == 1 {
		if declaration, ok := body.Statements[0].(*ClassStatement); ok && declaration.IsStruct {
			declaration.IsUnsafe = true
			return declaration
		}
	}
	return &UnsafeBlockStatement{Token: tok, Body: body}
}

func (p *Parser) parseRegionStatement() Statement {
	tok := p.curToken
	if !p.expectPeek(VAR) || !p.expectPeek(IDENT) {
		return nil
	}
	name := &Identifier{Token: p.curToken, Value: p.curToken.Literal}
	var capExpr Expression
	if p.peekToken.Type == LPAREN {
		p.nextToken() // '('
		p.nextToken() // expr
		capExpr = p.parseExpression(LOWEST)
		if !p.expectPeek(RPAREN) {
			return nil
		}
	}
	if !p.expectPeek(LBRACE) {
		return nil
	}
	body := p.parseBlockStatement()
	return &RegionStatement{Token: tok, Name: name, Capacity: capExpr, Body: body}
}
