package analyzer

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
)

type memVarState struct {
	isOwn       bool
	moved       bool
	movedLine   int
	declDepth   int
	borrowDepth int
	regionDepth int
}

func childMemScope(vars map[string]*memVarState) map[string]*memVarState {
	child := make(map[string]*memVarState, len(vars))
	for name, state := range vars {
		child[name] = state
	}
	return child
}

func memBorrowDepth(expr parser.Expression, vars map[string]*memVarState, regionDepth int) int {
	if expr == nil {
		return 0
	}
	switch e := expr.(type) {
	case *parser.AddrOfExpression:
		return regionDepth
	case *parser.Identifier:
		if state := vars[e.Value]; state != nil {
			return state.borrowDepth
		}
	case *parser.DerefExpression:
		return memBorrowDepth(e.Target, vars, regionDepth)
	case *parser.IndexExpression:
		return memBorrowDepth(e.Left, vars, regionDepth)
	case *parser.MemberExpression:
		return memBorrowDepth(e.Left, vars, regionDepth)
	case *parser.TernaryExpression:
		left := memBorrowDepth(e.True, vars, regionDepth)
		right := memBorrowDepth(e.False, vars, regionDepth)
		if right > left {
			return right
		}
		return left
	}
	return 0
}

// checkProgramMemorySafety enforces Joss's compile-time Rust-inspired memory
// rules (JOSS-MEM-001..005) without requiring explicit lifetime annotations.
func (a *Analyzer) checkProgramMemorySafety(unit SourceUnit) {
	if unit.Program == nil {
		return
	}
	vars := make(map[string]*memVarState)
	a.checkMemStmts(unit.Path, unit.Program.Statements, vars, 0, 0)
}

func (a *Analyzer) addMemDiag(path string, tok parser.Token, code, msg, suggestion string) {
	pos := diagnostics.Position{Line: tok.Line, Column: tok.Column}
	a.diagnostics.Add(diagnostics.Diagnostic{
		Code:       code,
		Severity:   diagnostics.SeverityError,
		File:       path,
		Range:      diagnostics.Range{Start: pos, End: pos},
		Message:    msg,
		Suggestion: suggestion,
	})
}

func (a *Analyzer) checkMemStmts(path string, stmts []parser.Statement, vars map[string]*memVarState, unsafeDepth, regionDepth int) {
	for _, s := range stmts {
		a.checkMemStmt(path, s, vars, unsafeDepth, regionDepth)
	}
}

func (a *Analyzer) checkMemStmt(path string, stmt parser.Statement, vars map[string]*memVarState, unsafeDepth, regionDepth int) {
	if stmt == nil {
		return
	}
	switch node := stmt.(type) {
	case *parser.BlockStatement:
		a.checkMemStmts(path, node.Statements, childMemScope(vars), unsafeDepth, regionDepth)
	case *parser.UnsafeBlockStatement:
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, vars, unsafeDepth+1, regionDepth)
		}
	case *parser.RegionStatement:
		regionVars := childMemScope(vars)
		if node.Name != nil {
			regionVars[node.Name.Value] = &memVarState{declDepth: regionDepth + 1, regionDepth: regionDepth + 1}
		}
		if node.Capacity != nil {
			a.checkMemExpr(path, node.Capacity, vars, unsafeDepth, regionDepth)
		}
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, regionVars, unsafeDepth, regionDepth+1)
		}
	case *parser.LetStatement:
		rawType := strings.TrimSpace(node.Token.Literal)
		lowerType := strings.ToLower(rawType)
		// JOSS-MEM-005: fixed-width system types require `explicit`
		switch lowerType {
		case "u8", "u16", "u32", "u64", "i32", "usize":
			a.addMemDiag(
				path,
				node.Token,
				"JOSS-MEM-005",
				fmt.Sprintf("El tipo de ancho fijo `%s` requiere el modificador `explicit`.", rawType),
				fmt.Sprintf("Usa `explicit %s $%s = ...`.", rawType, node.Name.Value),
			)
		}
		if node.Value != nil {
			a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth)
		}
		if node.Name != nil {
			isOwn := strings.HasPrefix(lowerType, "own<") || strings.HasPrefix(lowerType, "explicit own<")
			vars[node.Name.Value] = &memVarState{
				isOwn:       isOwn,
				declDepth:   regionDepth,
				borrowDepth: memBorrowDepth(node.Value, vars, regionDepth),
				regionDepth: regionDepth,
			}
		}
	case *parser.ExpressionStatement:
		a.checkMemExpr(path, node.Expression, vars, unsafeDepth, regionDepth)
	case *parser.EchoStatement:
		a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth)
	case *parser.ReturnStatement:
		if node.ReturnValue != nil {
			if borrowDepth := memBorrowDepth(node.ReturnValue, vars, regionDepth); borrowDepth > 0 {
				a.addMemDiag(
					path,
					node.Token,
					"JOSS-MEM-003",
					"No se puede retornar un puntero prestado desde una `region` (escaparía de su arena).",
					"Copia el valor o devuelve un `own<T>` movido con `move`.",
				)
			}
			a.checkMemExpr(path, node.ReturnValue, vars, unsafeDepth, regionDepth)
		}
	case *parser.MethodStatement:
		if node.Body != nil {
			fnVars := make(map[string]*memVarState)
			a.checkMemStmts(path, node.Body.Statements, fnVars, unsafeDepth, 0)
		}
	case *parser.ClassStatement:
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, vars, unsafeDepth, 0)
		}
	case *parser.WhileStatement:
		a.checkMemExpr(path, node.Condition, vars, unsafeDepth, regionDepth)
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, vars, unsafeDepth, regionDepth)
		}
	case *parser.ForeachStatement:
		a.checkMemExpr(path, node.Iterable, vars, unsafeDepth, regionDepth)
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, vars, unsafeDepth, regionDepth)
		}
	}
}

func (a *Analyzer) checkMemExpr(path string, expr parser.Expression, vars map[string]*memVarState, unsafeDepth, regionDepth int) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *parser.AddrOfExpression:
		if unsafeDepth == 0 {
			a.addMemDiag(
				path,
				e.Token,
				"JOSS-MEM-004",
				"El operador de dirección `&` sobre punteros crudos solo está permitido dentro de un bloque `unsafe { ... }`.",
				"Envuelve la operación en `unsafe { ... }` o usa `ref` para parámetros seguros.",
			)
		}
		a.checkMemExpr(path, e.Target, vars, unsafeDepth, regionDepth)
	case *parser.DerefExpression:
		if unsafeDepth == 0 {
			a.addMemDiag(
				path,
				e.Token,
				"JOSS-MEM-004",
				"La desreferencia de puntero `*` solo está permitida dentro de un bloque `unsafe { ... }`.",
				"Envuelve la lectura o escritura del puntero en `unsafe { ... }`.",
			)
		}
		a.checkMemExpr(path, e.Target, vars, unsafeDepth, regionDepth)
	case *parser.MoveExpression:
		if v, ok := e.Target.(*parser.Identifier); ok {
			if st, exists := vars[v.Value]; exists && st.isOwn {
				if st.moved {
					a.addMemDiag(
						path,
						e.Token,
						"JOSS-MEM-002",
						fmt.Sprintf("La variable `own` `$%s` ya fue movida en la línea %d.", v.Value, st.movedLine),
						"No puedes mover dos veces la misma propiedad.",
					)
				} else {
					st.moved = true
					st.movedLine = e.Token.Line
				}
			}
		}
	case *parser.Identifier:
		if st, exists := vars[e.Value]; exists && st.isOwn && st.moved {
			a.addMemDiag(
				path,
				e.Token,
				"JOSS-MEM-001",
				fmt.Sprintf("Uso de la variable `$%s` después de `move` (línea %d).", e.Value, st.movedLine),
				"Usa `move` solo en el último punto donde necesites el valor.",
			)
		}
	case *parser.AssignExpression:
		a.checkMemExpr(path, e.Value, vars, unsafeDepth, regionDepth)
		if ident, ok := e.Left.(*parser.Identifier); ok {
			if state := vars[ident.Value]; state != nil {
				borrowDepth := memBorrowDepth(e.Value, vars, regionDepth)
				if borrowDepth > state.declDepth {
					a.addMemDiag(
						path,
						e.Token,
						"JOSS-MEM-003",
						fmt.Sprintf("El puntero prestado por la `region` no puede guardarse en `$%s`, que vive fuera de ella.", ident.Value),
						"Mantén el binding dentro de la `region` o mueve una copia con ownership propio.",
					)
				}
				state.borrowDepth = borrowDepth
				state.moved = false
				state.movedLine = 0
			}
		} else {
			a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth)
		}
	case *parser.InfixExpression:
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth)
		a.checkMemExpr(path, e.Right, vars, unsafeDepth, regionDepth)
	case *parser.PrefixExpression:
		a.checkMemExpr(path, e.Right, vars, unsafeDepth, regionDepth)
	case *parser.CallExpression:
		if memExpr, ok := e.Function.(*parser.MemberExpression); ok && memExpr.Token.Literal == "::" {
			if leftIdent, okLeft := memExpr.Left.(*parser.Identifier); okLeft && leftIdent.Value == "JossOS" && memExpr.Property != nil {
				switch memExpr.Property.Value {
				case "allocRaw", "freeRaw", "reallocRaw":
					normPath := strings.ReplaceAll(path, `\`, "/")
					isStdInternal := strings.HasPrefix(normPath, "<std/") || strings.HasPrefix(normPath, "std/") || strings.Contains(normPath, "/std/")
					if !isStdInternal {
						a.addMemDiag(
							path,
							e.Token,
							"JOSS-MEM-006",
							"No se permite asignación cruda con JossOS::allocRaw/freeRaw en código de usuario; usa JossGC (por defecto) o JossArena::withScope.",
							"Usa asignaciones administradas por JossGC o un bloque seguro JossArena::withScope(...).",
						)
					}
				}
			}
		}
		a.checkMemExpr(path, e.Function, vars, unsafeDepth, regionDepth)
		for _, arg := range e.Arguments {
			a.checkMemExpr(path, arg, vars, unsafeDepth, regionDepth)
		}
	}
}
