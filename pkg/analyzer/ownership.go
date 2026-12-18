package analyzer

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

type memVarState struct {
	manual                 *manualResource
	nullPointer, maybeNull bool
	isOwn                  bool
	isRegion               bool
	moved                  bool
	movedLine              int
	declDepth              int
	borrowDepth            int
	loanSource             string
	sharedLoanSource       string
	captured               bool
	regionDepth            int
}

func childMemScope(vars map[string]*memVarState) map[string]*memVarState {
	child := make(map[string]*memVarState, len(vars))
	for name, state := range vars {
		child[name] = state
	}
	return child
}

func forkMemScope(vars map[string]*memVarState) map[string]*memVarState {
	fork := make(map[string]*memVarState, len(vars))
	var copies map[*manualResource]*manualResource
	for name, state := range vars {
		copy := *state
		if state.manual != nil {
			if copies == nil {
				copies = make(map[*manualResource]*manualResource)
			}
			if copies[state.manual] == nil {
				r := *state.manual
				copies[state.manual] = &r
			}
			copy.manual = copies[state.manual]
		}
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
		return max(1, regionDepth)
	case *parser.Identifier:
		if state := vars[e.Value]; state != nil {
			return state.borrowDepth
		}
	case *parser.NamedArgument:
		return memBorrowDepth(e.Value, vars, regionDepth)
	case *parser.MoveExpression:
		return memBorrowDepth(e.Target, vars, regionDepth)
	case *parser.CallExpression:
		if owner, method := regionCall(e, vars); owner != nil && method == "allocChecked" {
			return owner.declDepth
		}
	case *parser.MatchExpression:
		depth := 0
		for _, arm := range e.Arms {
			depth = max(depth, memBorrowDepth(arm.Value, vars, regionDepth))
		}
		return depth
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
		for key, value := range e.Pairs {
			depth = max(depth, memBorrowDepth(key, vars, regionDepth), memBorrowDepth(value, vars, regionDepth))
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

// Track transfers and lexical loans independently in each source unit.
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
		Code:        code,
		Severity:    diagnostics.SeverityError,
		File:        path,
		Range:       diagnostics.Range{Start: pos, End: pos},
		Message:     msg,
		Explanation: "La operación debe respetar el origen, la duración y los permisos del recurso.",
		Suggestion:  suggestion,
	})
}

func (a *Analyzer) checkMemStmts(path string, stmts []parser.Statement, vars map[string]*memVarState, unsafeDepth, regionDepth int) {
	var deferred []parser.Statement
	base := len(a.memOwners)
	for _, s := range stmts {
		if d, ok := s.(*parser.DeferStatement); ok {
			deferred = append(deferred, d.Body)
			continue
		}
		a.checkMemStmt(path, s, vars, unsafeDepth, regionDepth)
		if statementTerminatesCallable(s) {
			break
		}
	}
	a.memDeferred++
	for i := len(deferred) - 1; i >= 0; i-- {
		a.checkMemStmt(path, deferred[i], vars, unsafeDepth, regionDepth)
	}
	a.memDeferred--
	for _, r := range a.memOwners[base:] {
		a.checkManualExit(path, r)
	}
	a.memOwners = a.memOwners[:base]
}

func (a *Analyzer) checkMemStmt(path string, stmt parser.Statement, vars map[string]*memVarState, unsafeDepth, regionDepth int) {
	if stmt == nil {
		return
	}
	switch node := stmt.(type) {
	case *parser.InitStatement:
		a.checkMemStmt(path, &parser.MethodStatement{Parameters: node.Parameters, Body: node.Body}, vars, unsafeDepth, 0)
	case *parser.MultiLetStatement:
		for _, decl := range node.Declarations {
			a.checkMemStmt(path, &parser.LetStatement{Token: node.TypeToken, Name: decl.Name, Value: decl.Value}, vars, unsafeDepth, regionDepth)
		}
	case *parser.DestructureStatement:
		a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth)
		a.rejectBorrowEscape(path, node.Token, node.Value, vars, regionDepth)
	case *parser.ThrowStatement:
		a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth)
		a.rejectBorrowEscape(path, node.Token, node.Value, vars, regionDepth)
	case *parser.TryCatchStatement:
		if node.TryBlock != nil {
			a.memTry++
			a.checkMemStmt(path, node.TryBlock, vars, unsafeDepth, regionDepth)
			a.memTry--
		}
		if node.CatchBlock != nil {
			handler := forkMemScope(vars)
			a.checkMemStmt(path, node.CatchBlock, handler, unsafeDepth, regionDepth)
			if !blockTerminatesCallable(node.CatchBlock) {
				mergeMemRisk(vars, handler)
			}
		}
	case *parser.DoWhileStatement:
		a.checkMemLoopBody(path, node.Body, node.Condition, vars, unsafeDepth, regionDepth, true)
	case *parser.BlockStatement:
		a.checkMemStmts(path, node.Statements, childMemScope(vars), unsafeDepth, regionDepth)
	case *parser.UnsafeBlockStatement:
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, childMemScope(vars), unsafeDepth+1, regionDepth+1)
		}
	case *parser.RegionStatement:
		regionVars := childMemScope(vars)
		if node.Name != nil {
			a.memoryEvent(path, node.Name.Token, "$"+cleanName(node.Name.Value), "region / scope-exit", node.Name.Token.Line)
			regionVars[node.Name.Value] = &memVarState{isRegion: true, declDepth: regionDepth + 1, borrowDepth: regionDepth + 1, regionDepth: regionDepth + 1}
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
		inferredRaw := node.Value != nil && a.facts != nil && containsRawPointer(a.facts.InferredTypes[node.Value])
		if (containsRawPointer(typesystem.Parse(rawType)) || inferredRaw) && unsafeDepth == 0 {
			a.addMemDiag(path, node.Token, "JOSS-MEM-004",
				fmt.Sprintf("El tipo de puntero crudo `%s` solo puede declararse dentro de `unsafe { ... }`.", rawType),
				"Mueve la declaración a un bloque `unsafe` o usa una referencia segura `ref`.")
		}
		// JOSS-MEM-005: fixed-width system types require `explicit`
		if !strings.HasPrefix(lowerType, "explicit ") && typesystem.Parse(rawType).IsFixedInteger() {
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
			a.checkLoanBinding(path, node.Token, node.Value, vars)
			if lowerType == "mixed" {
				a.rejectBorrowEscape(path, node.Token, node.Value, vars, regionDepth)
			}
		}
		if node.Name != nil {
			isOwn := strings.HasPrefix(lowerType, "own<") || strings.HasPrefix(lowerType, "explicit own<")
			loanSrc := loanSource(node.Value)
			sharedSrc := sharedLoanSourceOf(node.Value, vars)
			resource := a.trackBinding(path, node.Name, node.Value, isOwn, vars)
			isNull, possibleNull := pointerNullability(node.Value, vars)
			if resource != nil || isOwn || regionDepth > 0 || loanSrc != "" || sharedSrc != "" {
				vars[node.Name.Value] = &memVarState{
					isOwn:       isOwn,
					manual:      resource,
					nullPointer: isNull, maybeNull: possibleNull,
					declDepth:        regionDepth,
					borrowDepth:      memBorrowDepth(node.Value, vars, regionDepth),
					loanSource:       loanSrc,
					sharedLoanSource: sharedSrc,
					regionDepth:      regionDepth,
				}
			} else {
				delete(vars, node.Name.Value)
			}
		}
	case *parser.ExpressionStatement:
		a.checkMemExpr(path, node.Expression, vars, unsafeDepth, regionDepth)
		if call, ok := a.resourceSource(node.Expression).(*parser.CallExpression); ok {
			if fn := a.resourceCallee(call); fn != nil && fn.result.factory != nil {
				origin := fn.result.factory
				a.memoryFinding(path, tokenOfExpression(call.Function), diagnostics.CodeManualLeak,
					fmt.Sprintf("Se descarta el recurso %s creado en %s.", origin.kind, origin.createdAt),
					"El resultado requiere limpieza manual y se pierde al terminar la llamada.",
					"Guarda el resultado y registra defer { $recurso->"+origin.release+"() }.")
			}
		}
	case *parser.EchoStatement:
		a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth)
	case *parser.GuardStatement:
		a.checkMemExpr(path, node.Condition, vars, unsafeDepth, regionDepth)
		if node.Body != nil {
			branch := forkMemScope(vars)
			a.memConditional++
			a.checkMemStmt(path, node.Body, branch, unsafeDepth, regionDepth)
			a.memConditional--
			if blockTerminatesCallable(node.Body) {
				a.refineResize(path, node.Condition, vars)
				for name, st := range vars {
					if other := branch[name]; other != nil {
						noteEarlyExit(st.manual, other.manual)
					}
				}
			}
		}
	case *parser.ReturnStatement:
		if r := a.resourceValue(node.ReturnValue, vars); r != nil {
			a.checkReleased(path, node.Token, r, false)
			r.returnedAt = node.Token
			a.memoryEvent(path, node.Token, r.name, "return", r.token.Line)
			r.status = manualTransferred
		}
		if node.ReturnValue != nil {
			if borrowDepth := memBorrowDepth(node.ReturnValue, vars, regionDepth); borrowDepth > 0 {
				a.addMemDiag(
					path,
					node.Token,
					"JOSS-MEM-003",
					"No se puede retornar la dirección de un valor local o regional.",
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
			for _, param := range node.Parameters {
				if param != nil && param.Name != nil && typesystem.Parse(param.Type.Literal).Kind == typesystem.Own {
					fnVars[param.Name.Value] = &memVarState{isOwn: true}
				}
			}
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
		a.checkMemLoopBody(path, node.Body, node.Condition, vars, unsafeDepth, regionDepth, false)
	case *parser.ForeachStatement:
		a.checkMemLoopBody(path, node.Body, node.Iterable, vars, unsafeDepth, regionDepth, false)
	case *parser.SelectStatement:
		result := forkMemScope(vars)
		for _, arm := range node.Cases {
			branch := forkMemScope(vars)
			a.checkMemStmt(path, arm.Comm, branch, unsafeDepth, regionDepth)
			if arm.Body != nil {
				a.checkMemStmt(path, arm.Body, branch, unsafeDepth, regionDepth)
			}
			mergeMemRisk(result, branch)
		}
		mergeMemRisk(vars, result)
	}
}

func (a *Analyzer) checkMemLoopBody(path string, body parser.Statement, condOrIter parser.Expression, vars map[string]*memVarState, unsafeDepth, regionDepth int, postCond bool) {
	outerLiveOwn := make(map[string]bool)
	for name, st := range vars {
		if st != nil && st.isOwn && !st.moved {
			outerLiveOwn[name] = true
		}
	}
	a.memLoopDepth++
	defer func() { a.memLoopDepth-- }()

	loopVars := forkMemScope(vars)
	if !postCond && condOrIter != nil {
		a.checkMemExpr(path, condOrIter, loopVars, unsafeDepth, regionDepth)
	}
	if body != nil {
		a.checkMemStmt(path, body, loopVars, unsafeDepth, regionDepth)
	}
	if postCond && condOrIter != nil {
		a.checkMemExpr(path, condOrIter, loopVars, unsafeDepth, regionDepth)
	}
	for name, st := range vars {
		if other := loopVars[name]; other != nil {
			mergeNullability(st, st, other)
			mergeManual(st.manual, st.manual, other.manual)
		}
	}
	canRepeat := body != nil && !stmtAlwaysExitsLoop(body)
	needsSecondPass := false
	if canRepeat {
		for name := range outerLiveOwn {
			if st := loopVars[name]; st != nil && st.moved {
				needsSecondPass = true
				vars[name].moved, vars[name].movedLine = true, st.movedLine
			}
		}
	}
	if needsSecondPass {
		events := 0
		if a.facts != nil {
			events = len(a.facts.MemoryEvents)
		}
		pass2 := forkMemScope(loopVars)
		a.checkMemStmt(path, body, pass2, unsafeDepth, regionDepth)
		if a.facts != nil {
			a.facts.MemoryEvents = a.facts.MemoryEvents[:events]
		}
	}
}

func stmtAlwaysExitsLoop(stmt parser.Statement) bool {
	if stmt == nil {
		return false
	}
	switch s := stmt.(type) {
	case *parser.ReturnStatement, *parser.ThrowStatement, *parser.BreakStatement:
		return true
	case *parser.BlockStatement:
		for _, inner := range s.Statements {
			if stmtAlwaysExitsLoop(inner) {
				return true
			}
		}
	case *parser.UnsafeBlockStatement:
		return s.Body != nil && stmtAlwaysExitsLoop(s.Body)
	case *parser.RegionStatement:
		return s.Body != nil && stmtAlwaysExitsLoop(s.Body)
	case *parser.ExpressionStatement:
		return expressionTerminatesLoop(s.Expression)
	}
	return false
}

func expressionTerminatesLoop(expr parser.Expression) bool {
	switch e := expr.(type) {
	case *parser.BlockExpression:
		return e.Block != nil && stmtAlwaysExitsLoop(e.Block)
	case *parser.TernaryExpression:
		return e.True != nil && e.False != nil && expressionTerminatesLoop(e.True) && expressionTerminatesLoop(e.False)
	}
	return false
}

func mergeMemRisk(dst, src map[string]*memVarState) {
	for name, v := range dst {
		if other := src[name]; other != nil {
			mergeNullability(v, v, other)
			mergeManual(v.manual, v.manual, other.manual)
			if other.loanSource != "" {
				v.loanSource = other.loanSource
			}
			if other.sharedLoanSource != "" {
				v.sharedLoanSource = other.sharedLoanSource
			}
			if other.moved {
				v.moved, v.movedLine = true, other.movedLine
			}
			v.borrowDepth = max(v.borrowDepth, other.borrowDepth)
		}
	}
}

func loanSource(value parser.Expression) string {
	if address, ok := value.(*parser.AddrOfExpression); ok {
		if id, ok := address.Target.(*parser.Identifier); ok {
			return id.Value
		}
	}
	return ""
}

func sharedLoanSourceOf(value parser.Expression, vars map[string]*memVarState) string {
	switch v := value.(type) {
	case *parser.NewExpression:
		if v.Class != nil && (v.Class.Value == "JossIntView" || v.Class.Value == "JossByteView") && len(v.Arguments) >= 1 {
			if id, ok := v.Arguments[0].(*parser.Identifier); ok {
				if st := vars[id.Value]; st != nil && st.sharedLoanSource != "" {
					return st.sharedLoanSource
				}
				return id.Value
			}
		}
	case *parser.CallExpression:
		if member, ok := v.Function.(*parser.MemberExpression); ok && member.Property != nil && member.Property.Value == "subview" {
			if id, ok := member.Left.(*parser.Identifier); ok {
				if st := vars[id.Value]; st != nil && st.sharedLoanSource != "" {
					return st.sharedLoanSource
				}
			}
		}
	case *parser.Identifier:
		if st := vars[v.Value]; st != nil && st.sharedLoanSource != "" {
			return st.sharedLoanSource
		}
	}
	return ""
}

func hasExclusiveLoan(vars map[string]*memVarState, target string) bool {
	if target == "" {
		return false
	}
	for _, st := range vars {
		if st.loanSource == target {
			return true
		}
	}
	return false
}

func rootLoanIdentifier(expr parser.Expression) *parser.Identifier {
	for expr != nil {
		switch e := expr.(type) {
		case *parser.Identifier:
			return e
		case *parser.IndexExpression:
			expr = e.Left
		case *parser.MemberExpression:
			expr = e.Left
		default:
			return nil
		}
	}
	return nil
}

func isMutatingMethodName(name string) bool {
	switch name {
	case "free", "push", "pop", "append", "appendByte", "appendInt", "appendString", "set", "clear", "reserve":
		return true
	default:
		return false
	}
}

func regionCall(call *parser.CallExpression, vars map[string]*memVarState) (*memVarState, string) {
	member, ok := call.Function.(*parser.MemberExpression)
	if !ok || member.Property == nil {
		return nil, ""
	}
	id, ok := member.Left.(*parser.Identifier)
	if !ok {
		return nil, ""
	}
	owner := vars[id.Value]
	if owner == nil || !owner.isRegion {
		return nil, ""
	}
	return owner, member.Property.Value
}

func (a *Analyzer) checkLoanBinding(path string, tok parser.Token, expr parser.Expression, vars map[string]*memVarState) {
	if id, ok := expr.(*parser.Identifier); ok {
		if src := vars[id.Value]; src != nil && (src.loanSource != "" || src.isOwn) {
			a.addMemDiag(path, tok, "JOSS-MEM-003", "Un préstamo mutable o un propietario no admite una segunda copia.", "Usa el préstamo existente o transfiere el propietario mediante move.")
		}
	}
}

func (a *Analyzer) checkExclusiveUse(path string, expr parser.Expression, vars map[string]*memVarState) {
	id := rootLoanIdentifier(expr)
	if id == nil || id.Value == "" {
		return
	}
	for _, st := range vars {
		if st.loanSource == id.Value {
			a.addMemDiag(path, id.Token, "JOSS-MEM-003", "La variable ya tiene un préstamo mutable activo.", "Usa el puntero existente o termina su bloque antes de modificar o mover la variable.")
			return
		}
		if st.sharedLoanSource == id.Value {
			a.addMemDiag(path, id.Token, "JOSS-MEM-003", "La variable tiene un préstamo de lectura activo y no puede mutarse ni moverse.", "Termina el ámbito de la vista o copia antes de modificar o transferir el propietario.")
			return
		}
	}
}

func (a *Analyzer) rejectBorrowEscape(path string, tok parser.Token, expr parser.Expression, vars map[string]*memVarState, depth int) {
	if memBorrowDepth(expr, vars, depth) > 0 {
		a.addMemDiag(path, tok, "JOSS-MEM-003", "La dirección prestada puede sobrevivir al almacenamiento local.", "Copia el valor mientras el dueño siga activo.")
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
	if value.Kind == typesystem.Callable {
		for _, param := range value.CallableParameters() {
			if containsRawPointer(param) {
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
	case *parser.FunctionLiteral:
		local := forkMemScope(vars)
		for _, st := range local {
			st.captured = true
		}
		for _, p := range e.Parameters {
			if p != nil && p.Name != nil {
				delete(local, p.Name.Value)
			}
		}
		if e.Body != nil {
			a.checkMemStmts(path, e.Body.Statements, local, 0, 0)
		}
	case *parser.NamedArgument:
		a.checkMemExpr(path, e.Value, vars, unsafeDepth, regionDepth)
	case *parser.ReferenceExpression:
		a.checkExclusiveUse(path, e.Target, vars)
		a.checkMemExpr(path, e.Target, vars, unsafeDepth, regionDepth)
	case *parser.PostfixExpression:
		a.checkExclusiveUse(path, e.Left, vars)
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth)
	case *parser.IsExpression:
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth)
	case *parser.IssetExpression:
		for _, arg := range e.Arguments {
			a.checkMemExpr(path, arg, vars, unsafeDepth, regionDepth)
		}
	case *parser.EmptyExpression:
		a.checkMemExpr(path, e.Argument, vars, unsafeDepth, regionDepth)
	case *parser.MatchExpression:
		a.checkMemExpr(path, e.Subject, vars, unsafeDepth, regionDepth)
		result := forkMemScope(vars)
		for _, arm := range e.Arms {
			branch := forkMemScope(vars)
			for _, key := range arm.Keys {
				a.checkMemExpr(path, key, branch, unsafeDepth, regionDepth)
			}
			a.checkMemExpr(path, arm.Value, branch, unsafeDepth, regionDepth)
			mergeMemRisk(result, branch)
		}
		mergeMemRisk(vars, result)
	case *parser.YieldExpression:
		for _, v := range []parser.Expression{e.Key, e.Value} {
			a.checkMemExpr(path, v, vars, unsafeDepth, regionDepth)
			a.rejectBorrowEscape(path, e.Token, v, vars, regionDepth)
		}
	case *parser.AddrOfExpression:
		a.checkExclusiveUse(path, e.Target, vars)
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
		if id, ok := e.Target.(*parser.Identifier); ok && vars[id.Value] != nil {
			state := vars[id.Value]
			a.checkReleased(path, e.Token, state.manual, false)
			if state.maybeNull && !state.nullPointer {
				a.memoryFinding(path, e.Token, diagnostics.CodeUncertainMemory, "El puntero $"+cleanName(id.Value)+" puede ser nulo.", "Una rama deja la dirección sin inicializar.", "Inicializa el puntero en todas las rutas antes de usarlo.")
			} else if state.nullPointer {
				a.memoryFinding(path, e.Token, diagnostics.CodeInvalidPointer, "Desreferencia de un puntero nulo.", "La dirección no apunta a un objeto válido.", "Inicializa el puntero con una dirección válida antes de usarlo.")
			}
		}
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
		a.checkExclusiveUse(path, e.Target, vars)
		if v, ok := e.Target.(*parser.Identifier); ok {
			if st, exists := vars[v.Value]; exists && st.isOwn {
				if st.captured {
					a.addMemDiag(path, e.Token, "JOSS-MEM-003", "Una closure no puede mover un recurso capturado.", "Transfiere la propiedad mediante un parámetro explícito.")
				}
				if st.moved {
					a.addMemDiag(
						path,
						e.Token,
						"JOSS-MEM-002",
						fmt.Sprintf("La variable `own` `$%s` ya fue movida en la línea %d.", v.Value, st.movedLine),
						"No puedes mover dos veces la misma propiedad.",
					)
				} else {
					a.memoryEvent(path, e.Token, "$"+cleanName(v.Value), "move", e.Token.Line)
					st.moved = true
					st.movedLine = e.Token.Line
				}
			}
		} else {
			a.checkMemExpr(path, e.Target, vars, unsafeDepth, regionDepth)
		}
	case *parser.Identifier:
		if st := vars[e.Value]; st != nil && st.isRegion {
			a.addMemDiag(path, e.Token, "JOSS-MEM-003", "El dueño de una región solo puede usarse como receptor dentro de su bloque.", "Usa sus métodos de reserva y acceso sin transferir la región.")
			return
		}
		if st := vars[e.Value]; st != nil && st.captured && (st.borrowDepth > 0 || st.isOwn) {
			a.addMemDiag(path, e.Token, "JOSS-MEM-003", "Una closure puede sobrevivir al préstamo o al dueño capturado.", "Captura una copia del valor.")
		}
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
		a.checkExclusiveUse(path, e.Left, vars)
		a.checkLoanBinding(path, e.Token, e.Value, vars)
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
			loanSrc := loanSource(e.Value)
			sharedSrc := sharedLoanSourceOf(e.Value, vars)
			if state != nil {
				state.nullPointer, state.maybeNull = pointerNullability(e.Value, vars)
				state.manual = a.trackBinding(path, ident, e.Value, state.isOwn, vars)
				state.borrowDepth = borrowDepth
				state.loanSource = loanSrc
				state.sharedLoanSource = sharedSrc
				state.moved = false
				state.movedLine = 0
			} else if r := a.trackBinding(path, ident, e.Value, false, vars); r != nil || loanSrc != "" || sharedSrc != "" {
				vars[ident.Value] = &memVarState{manual: r,
					declDepth:        regionDepth,
					borrowDepth:      borrowDepth,
					loanSource:       loanSrc,
					sharedLoanSource: sharedSrc,
					regionDepth:      regionDepth,
				}
			}
		} else {
			a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth)
			switch e.Left.(type) {
			case *parser.IndexExpression, *parser.MemberExpression:
				if r := a.resourceValue(e.Value, vars); r != nil {
					a.memoryEvent(path, e.Token, r.name, "store", r.token.Line)
					r.status = manualTransferred
				}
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
		refineAllocation(e.Condition, whenTrue, whenFalse)
		a.memConditional++
		a.checkMemExpr(path, e.True, whenTrue, unsafeDepth, regionDepth)
		a.checkMemExpr(path, e.False, whenFalse, unsafeDepth, regionDepth)
		a.memConditional--
		trueReturns := e.True != nil && (expressionTerminatesCallable(e.True) || (a.memLoopDepth > 0 && expressionTerminatesLoop(e.True)))
		falseReturns := e.False != nil && (expressionTerminatesCallable(e.False) || (a.memLoopDepth > 0 && expressionTerminatesLoop(e.False)))
		for name, state := range vars {
			left, right := whenTrue[name], whenFalse[name]
			resource := state.manual
			switch {
			case trueReturns:
				*state = *right
			case falseReturns:
				*state = *left
			default:
				*state = *left
				mergeNullability(state, left, right)
				if right.moved && !left.moved {
					state.moved, state.movedLine = true, right.movedLine
				}
				if state.sharedLoanSource == "" && right.sharedLoanSource != "" {
					state.sharedLoanSource = right.sharedLoanSource
				}
				state.borrowDepth = max(left.borrowDepth, right.borrowDepth)
			}
			if resource != nil {
				if trueReturns && right.manual != nil {
					*resource = *right.manual
				} else if falseReturns && left.manual != nil {
					*resource = *left.manual
				} else {
					mergeManual(resource, left.manual, right.manual)
				}
				if expressionTerminatesCallable(e.True) {
					noteEarlyExit(resource, left.manual)
				}
				if expressionTerminatesCallable(e.False) {
					noteEarlyExit(resource, right.manual)
				}
				state.manual = resource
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

		if unsafeDepth == 0 && a.facts != nil && containsRawPointer(a.facts.InferredTypes[e]) {
			a.addMemDiag(path, e.Token, "JOSS-MEM-004",
				"Una llamada que devuelve un puntero crudo solo puede realizarse dentro de `unsafe { ... }`.",
				"Envuelve la llamada en `unsafe { ... }` o usa una interfaz segura.")
		}
		if member, ok := e.Function.(*parser.MemberExpression); ok && member.Property != nil && isMutatingMethodName(member.Property.Value) {
			a.checkExclusiveUse(path, member.Left, vars)
		} else if id, ok := e.Function.(*parser.Identifier); ok && (id.Value == "array_push" || id.Value == "array_pop") && len(e.Arguments) >= 1 {
			a.checkExclusiveUse(path, e.Arguments[0], vars)
		}
		owner, method := regionCall(e, vars)
		if owner != nil {
			if owner.captured || method == "free" || method == "Init" {
				a.addMemDiag(path, e.Token, "JOSS-MEM-003", "El bloque region controla la inicialización y liberación de su almacenamiento.", "Usa la región directamente dentro del bloque que la declara.")
			}
		} else {
			a.checkMemExpr(path, e.Function, vars, unsafeDepth, regionDepth)
		}
		for i, arg := range e.Arguments {
			a.checkMemExpr(path, arg, vars, unsafeDepth, regionDepth)
			if depth := memBorrowDepth(arg, vars, regionDepth); depth > 0 && !a.rawAllowed {
				if owner != nil && i == 0 && owner.declDepth == depth && (method == "readWord" || method == "writeWord" || method == "isHandleValid") {
					continue
				}
				if id, ok := e.Function.(*parser.Identifier); ok && unsafeDepth > 0 {
					if internal, exists := a.externs[id.Value]; exists && !internal {
						continue
					}
				}
				a.rejectBorrowEscape(path, e.Token, arg, vars, regionDepth)
			}
		}
		a.manualCall(path, e, vars)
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
		if sharedSrc := sharedLoanSourceOf(e, vars); hasExclusiveLoan(vars, sharedSrc) {
			a.addMemDiag(path, e.Token, "JOSS-MEM-003",
				"La variable ya tiene un préstamo mutable activo; no puede tomarse una vista compartida.",
				"Finaliza el préstamo mutable antes de crear vistas compartidas.")
		}
		for _, arg := range e.Arguments {
			a.checkMemExpr(path, arg, vars, unsafeDepth, regionDepth)
			a.rejectBorrowEscape(path, e.Token, arg, vars, regionDepth)
		}
	}
}

func (a *Analyzer) checkRawMemoryReference(expression parser.Expression) {
	a.checkMemoryAccess(expression, false)
}

func (a *Analyzer) checkMemoryAccess(expression parser.Expression, directCall bool) {
	if a.rawAllowed {
		return
	}
	switch node := expression.(type) {
	case *parser.Identifier:
		if !isInternalPrivilegedSymbol(node.Value) {
			// Builtins such as send and recv take precedence over platform
			// declarations with the same name (e.g. Winsock).
			if _, builtin := a.environment.Builtins[node.Value]; builtin {
				return
			}
			internal, external := a.externs[node.Value]
			if !external {
				return
			}
			if !internal {
				if !directCall || a.unsafeDepth == 0 {
					a.addMemDiag(a.file, node.Token, "JOSS-MEM-004", "Una función externa solo admite llamadas directas dentro de unsafe.", "Realiza la llamada en un bloque unsafe tras validar la firma y la biblioteca.")
				}
				return
			}
		}
	case *parser.MemberExpression:
		owner, ok := node.Left.(*parser.Identifier)
		if !ok || node.Token.Literal != "::" || node.Property == nil {
			return
		}
		if !isInternalPrivilegedMember(owner.Value, node.Property.Value) {
			return
		}
	case *parser.NewExpression:
		if node.Class == nil || !isInternalPrivilegedClass(node.Class.Value) {
			return
		}
	default:
		return
	}
	a.addMemDiag(a.file, tokenOfExpression(expression), "JOSS-MEM-006",
		"Las operaciones de memoria cruda están reservadas para la biblioteca estándar.",
		"Usa referencias seguras o un ámbito JossArena::withScope(...).")
}
