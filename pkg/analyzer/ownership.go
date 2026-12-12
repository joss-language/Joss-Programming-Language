package analyzer

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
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

func forkMemScope(vars map[string]*memVarState) map[string]*memVarState {
	if len(vars) == 0 {
		return nil
	}
	fork := make(map[string]*memVarState, len(vars))
	for name, state := range vars {
		copy := *state
		fork[name] = &copy
	}
	return fork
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
	case *parser.ArrayLiteral:
		depth := 0
		for _, element := range e.Elements {
			depth = max(depth, memBorrowDepth(element, vars, regionDepth))
		}
		return depth
	case *parser.MapLiteral:
		depth := 0
		for _, value := range e.Pairs {
			depth = max(depth, memBorrowDepth(value, vars, regionDepth))
		}
		return depth
	case *parser.SpreadExpression:
		return memBorrowDepth(e.Expression, vars, regionDepth)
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
		if containsRawPointer(typesystem.Parse(rawType)) && unsafeDepth == 0 {
			a.addMemDiag(path, node.Token, "JOSS-MEM-004",
				fmt.Sprintf("El tipo de puntero crudo `%s` solo puede declararse dentro de `unsafe { ... }`.", rawType),
				"Mueve la declaración a un bloque `unsafe` o usa una referencia segura `ref`.")
		}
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
			if isOwn || regionDepth > 0 {
				vars[node.Name.Value] = &memVarState{
					isOwn:       isOwn,
					declDepth:   regionDepth,
					borrowDepth: memBorrowDepth(node.Value, vars, regionDepth),
					regionDepth: regionDepth,
				}
			} else {
				delete(vars, node.Name.Value)
			}
		}
	case *parser.ExpressionStatement:
		a.checkMemExpr(path, node.Expression, vars, unsafeDepth, regionDepth)
	case *parser.EchoStatement:
		a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth)
	case *parser.GuardStatement:
		a.checkMemExpr(path, node.Condition, vars, unsafeDepth, regionDepth)
		if node.Body != nil {
			a.checkMemStmt(path, node.Body, forkMemScope(vars), unsafeDepth, regionDepth)
		}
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
		for _, parameter := range node.Parameters {
			if parameter != nil && containsRawPointer(typesystem.Parse(parameter.Type.Literal)) && unsafeDepth == 0 {
				a.addMemDiag(path, parameter.Type, "JOSS-MEM-004",
					fmt.Sprintf("El parámetro de puntero crudo `%s` requiere `unsafe { ... }`.", parameter.Type.Literal),
					"Declara y usa la callable dentro del contexto unsafe que posee esa memoria.")
			}
		}
		if containsRawPointer(typesystem.Parse(node.ReturnType.Literal)) && unsafeDepth == 0 {
			a.addMemDiag(path, node.ReturnType, "JOSS-MEM-004",
				fmt.Sprintf("El retorno de puntero crudo `%s` requiere `unsafe { ... }`.", node.ReturnType.Literal),
				"Devuelve un valor seguro o limita la callable al contexto unsafe.")
		}
		if node.Body != nil {
			fnVars := make(map[string]*memVarState)
			a.checkMemStmts(path, node.Body.Statements, fnVars, unsafeDepth, 0)
		}
	case *parser.ClassStatement:
		if node.IsUnsafe {
			unsafeDepth++
		}
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, vars, unsafeDepth, 0)
		}
	case *parser.WhileStatement:
		a.checkMemExpr(path, node.Condition, vars, unsafeDepth, regionDepth)
		if node.Body != nil {
			a.checkMemStmt(path, node.Body, vars, unsafeDepth, regionDepth)
		}
	case *parser.ForeachStatement:
		a.checkMemExpr(path, node.Iterable, vars, unsafeDepth, regionDepth)
		if node.Body != nil {
			a.checkMemStmt(path, node.Body, vars, unsafeDepth, regionDepth)
		}
	case *parser.SelectStatement:
		for _, arm := range node.Cases {
			a.checkMemStmt(path, arm.Comm, vars, unsafeDepth, regionDepth)
			if arm.Body != nil {
				a.checkMemStmt(path, arm.Body, vars, unsafeDepth, regionDepth)
			}
		}
	}
}

func containsRawPointer(value typesystem.Type) bool {
	if value.Kind == typesystem.Ptr {
		return true
	}
	if value.Kind == typesystem.Union {
		for _, member := range value.Members() {
			if containsRawPointer(member) {
				return true
			}
		}
	}
	if value.Element != nil && containsRawPointer(*value.Element) {
		return true
	}
	if value.Key != nil && containsRawPointer(*value.Key) {
		return true
	}
	return false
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
		if unsafeDepth == 0 && a.facts != nil && containsRawPointer(a.facts.InferredTypes[e]) {
			a.addMemDiag(path, e.Token, "JOSS-MEM-004",
				fmt.Sprintf("El puntero crudo `$%s` solo puede usarse dentro de `unsafe { ... }`.", e.Value),
				"Mueve la operación al bloque unsafe que valida la dirección y su lifetime.")
		}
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
		borrowDepth := memBorrowDepth(e.Value, vars, regionDepth)
		if ident, ok := e.Left.(*parser.Identifier); ok {
			state := vars[ident.Value]
			declDepth := 0
			if state != nil {
				declDepth = state.declDepth
			}
			if borrowDepth > declDepth {
				a.addMemDiag(
					path,
					e.Token,
					"JOSS-MEM-003",
					fmt.Sprintf("El puntero prestado por la `region` no puede guardarse en `$%s`, que vive fuera de ella.", ident.Value),
					"Mantén el binding dentro de la `region` o mueve una copia con ownership propio.",
				)
			}
			if state != nil {
				state.borrowDepth = borrowDepth
				state.moved = false
				state.movedLine = 0
			}
		} else {
			a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth)
			switch e.Left.(type) {
			case *parser.IndexExpression, *parser.MemberExpression:
				if borrowDepth > 0 {
					a.addMemDiag(path, e.Token, "JOSS-MEM-003",
						"Un contenedor o campo puede sobrevivir al puntero prestado de la región.",
						"Guarda una copia del valor o usa el puntero solo en un binding local.")
				}
			}
		}
	case *parser.BlockExpression:
		if e.Block != nil {
			a.checkMemStmt(path, e.Block, vars, unsafeDepth, regionDepth)
		}
	case *parser.TernaryExpression:
		a.checkMemExpr(path, e.Condition, vars, unsafeDepth, regionDepth)
		whenTrue, whenFalse := forkMemScope(vars), forkMemScope(vars)
		a.checkMemExpr(path, e.True, whenTrue, unsafeDepth, regionDepth)
		a.checkMemExpr(path, e.False, whenFalse, unsafeDepth, regionDepth)
		trueReturns := e.True != nil && expressionTerminatesCallable(e.True)
		falseReturns := e.False != nil && expressionTerminatesCallable(e.False)
		for name, state := range vars {
			left, right := whenTrue[name], whenFalse[name]
			switch {
			case trueReturns:
				*state = *right
			case falseReturns:
				*state = *left
			default:
				*state = *left
				if right.moved && !left.moved {
					state.moved, state.movedLine = true, right.movedLine
				}
				state.borrowDepth = max(left.borrowDepth, right.borrowDepth)
			}
		}
	case *parser.ArrayLiteral:
		for _, value := range e.Elements {
			a.checkMemExpr(path, value, vars, unsafeDepth, regionDepth)
		}
	case *parser.MapLiteral:
		for key, value := range e.Pairs {
			a.checkMemExpr(path, key, vars, unsafeDepth, regionDepth)
			a.checkMemExpr(path, value, vars, unsafeDepth, regionDepth)
		}
	case *parser.SpreadExpression:
		a.checkMemExpr(path, e.Expression, vars, unsafeDepth, regionDepth)
	case *parser.IndexExpression:
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth)
		a.checkMemExpr(path, e.Index, vars, unsafeDepth, regionDepth)
	case *parser.MemberExpression:
		if unsafeDepth == 0 && a.facts != nil && containsRawPointer(a.facts.InferredTypes[e]) {
			a.addMemDiag(path, e.Token, "JOSS-MEM-004",
				fmt.Sprintf("El campo `%s` contiene un puntero crudo y solo puede usarse dentro de `unsafe { ... }`.", e.Property.Value),
				"Mueve la lectura o escritura del campo al bloque unsafe que valida la vida del puntero.")
		}
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth)
	case *parser.InfixExpression:
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth)
		a.checkMemExpr(path, e.Right, vars, unsafeDepth, regionDepth)
	case *parser.PrefixExpression:
		a.checkMemExpr(path, e.Right, vars, unsafeDepth, regionDepth)
	case *parser.CallExpression:
		a.checkMemExpr(path, e.Function, vars, unsafeDepth, regionDepth)
		for _, arg := range e.Arguments {
			a.checkMemExpr(path, arg, vars, unsafeDepth, regionDepth)
		}
	case *parser.NewExpression:
		if unsafeDepth == 0 && e.Class != nil {
			if class, exists := a.classes[e.Class.Value]; exists {
				for _, field := range class.Fields {
					if containsRawPointer(field.Type) {
						a.addMemDiag(path, e.Token, "JOSS-MEM-004",
							fmt.Sprintf("La construcción de `%s` inicializa campos de puntero crudo y requiere `unsafe { ... }`.", e.Class.Value),
							"Construye el struct dentro del bloque unsafe que controla la vida de sus punteros.")
						break
					}
				}
			}
		}
		for _, arg := range e.Arguments {
			a.checkMemExpr(path, arg, vars, unsafeDepth, regionDepth)
		}
	}
}

func (a *Analyzer) checkRawMemoryReference(expression parser.Expression) {
	if strings.HasPrefix(a.file, "<std/") && strings.HasSuffix(a.file, ">") {
		return
	}
	switch node := expression.(type) {
	case *parser.Identifier:
		switch node.Value {
		case "__joss_mem_read_word", "__joss_mem_write_word",
			"__joss_raw_allocate", "__joss_raw_resize", "__joss_raw_reallocate", "__joss_raw_release",
			"__joss_arena_new_chunk", "__joss_arena_create", "__joss_arena_alloc",
			"__joss_arena_bytes_used", "__joss_arena_reset", "__joss_arena_destroy",
			"__joss_owned_scope_create", "__joss_owned_scope_destroy",
			"__joss_gc_free_object", "__joss_gc_sweep", "__joss_gc_mark_candidate", "__joss_gc_mark_native",
			"__joss_gc_scan_range", "__joss_gc_scan_roots", "__joss_gc_trace_children",
			"__joss_gc_trace", "__joss_gc_allocate", "__joss_gc_pace_native",
			"joss_channel_event_new", "joss_channel_event_wait", "joss_channel_event_signal",
			"joss_channel_event_destroy", "joss_channel_share_request", "joss_channel_is_valid", "joss_channel_lock_new",
			"__joss_channel_operation", "__joss_channel_select",
			"joss_task_cancel_address", "joss_atomic_i32_load_callback",
			"__joss_file_syscall_fcntl",
			"__joss_sched_queue_push", "__joss_sched_queue_pop":
		default:
			return
		}
	case *parser.MemberExpression:
		owner, ok := node.Left.(*parser.Identifier)
		if !ok || node.Token.Literal != "::" || node.Property == nil {
			return
		}
		switch owner.Value + "::" + node.Property.Value {
		case "JossOS::allocRaw", "JossOS::freeRaw", "JossOS::reallocRaw", "JossOS::zeroRaw",
			"JossOS::copyRaw", "JossOS::freadRaw", "JossOS::fwriteRaw", "JossNativeChannel::selectOperation":
		default:
			return
		}
	case *parser.NewExpression:
		if node.Class == nil || (node.Class.Value != "JossRawArena" && node.Class.Value != "JossRawVec") {
			return
		}
	default:
		return
	}
	a.addMemDiag(a.file, tokenOfExpression(expression), "JOSS-MEM-006",
		"Las operaciones de memoria cruda están reservadas para la biblioteca estándar.",
		"Usa referencias seguras o un ámbito JossArena::withScope(...).")
}
