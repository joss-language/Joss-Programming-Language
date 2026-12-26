package analyzer

import (
	"fmt"
	"sort"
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
	movedFields            map[string]int
	declDepth              int
	scopeDepth             int
	borrowDepth            int
	loanSource             string
	sharedLoanSource       string
	captured               bool
	capturedInGo           bool
	capturedByClosure      bool
	isRef                  bool
	isParam                bool
	isLocal                bool
	goOuter                *memVarState
	regionDepth            int
	unsafeDeclDepth        int
	checkedRawPtr          bool
	unsafeStructClass      string
}

func cloneMovedFields(fields map[string]int) map[string]int {
	if len(fields) == 0 {
		return nil
	}
	copy := make(map[string]int, len(fields))
	for k, v := range fields {
		copy[k] = v
	}
	return copy
}

func mergeMovedFields(dst *memVarState, src map[string]int) {
	if len(src) == 0 {
		return
	}
	if dst.movedFields == nil {
		dst.movedFields = make(map[string]int, len(src))
	}
	for field, line := range src {
		if _, exists := dst.movedFields[field]; !exists {
			dst.movedFields[field] = line
		}
	}
}

func firstMovedField(fields map[string]int) (string, int) {
	if len(fields) == 0 {
		return "", 0
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys[0], fields[keys[0]]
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
		if len(state.movedFields) > 0 {
			copy.movedFields = cloneMovedFields(state.movedFields)
		}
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
	a.checkMemStmts(unit.Path, unit.Program.Statements, vars, 0, 0, 0, 0)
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

func (a *Analyzer) addUnsafeEscapeDiag(path string, tok parser.Token) {
	a.addMemDiag(
		path,
		tok,
		diagnostics.CodeMemoryUnsafeEscape,
		"Un puntero crudo `*T` no puede escapar fuera de su ámbito `unsafe` (retorno, global, campo, contenedor, closure o tarea concurrente).",
		"Desreferencia y copia el valor dentro de `unsafe { ... }` o utiliza `own<T>` / `ref`.",
	)
}

func (a *Analyzer) checkMemStmts(path string, stmts []parser.Statement, vars map[string]*memVarState, unsafeDepth, regionDepth, goDepth, blockDepth int) {
	var deferred []parser.Statement
	base := len(a.memOwners)
	for _, s := range stmts {
		if d, ok := s.(*parser.DeferStatement); ok {
			deferred = append(deferred, d.Body)
			continue
		}
		a.checkMemStmt(path, s, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		if statementTerminatesCallable(s) || (a.memLoopDepth > 0 && stmtExitsBlockOrLoop(s)) {
			break
		}
		if _, isBreak := s.(*parser.BreakStatement); isBreak {
			break
		}
		if _, isContinue := s.(*parser.ContinueStatement); isContinue {
			break
		}
	}
	a.memDeferred++
	for i := len(deferred) - 1; i >= 0; i-- {
		a.checkMemStmt(path, deferred[i], vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	}
	a.memDeferred--
	for _, r := range a.memOwners[base:] {
		a.checkManualExit(path, r)
	}
	a.memOwners = a.memOwners[:base]
}

func (a *Analyzer) checkMemStmt(path string, stmt parser.Statement, vars map[string]*memVarState, unsafeDepth, regionDepth, goDepth, blockDepth int) {
	if stmt == nil {
		return
	}
	switch node := stmt.(type) {
	case *parser.InitStatement:
		a.checkMemStmt(path, &parser.MethodStatement{Parameters: node.Parameters, Body: node.Body}, vars, unsafeDepth, 0, goDepth, 0)
	case *parser.MultiLetStatement:
		for _, decl := range node.Declarations {
			a.checkMemStmt(path, &parser.LetStatement{Token: node.TypeToken, Name: decl.Name, Value: decl.Value}, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		}
	case *parser.DestructureStatement:
		a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		a.rejectBorrowEscape(path, node.Token, node.Value, vars, regionDepth)
	case *parser.BreakStatement, *parser.ContinueStatement:
		if a.memLoopDepth > 0 {
			noteEarlyExitVars(vars, true, a.memLoopDepth)
		}
	case *parser.ThrowStatement:
		a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		a.rejectBorrowEscape(path, node.Token, node.Value, vars, regionDepth)
		if !a.rawAllowed && a.containsRawPointerExpr(node.Value) {
			a.addUnsafeEscapeDiag(path, node.Token)
		}
		if a.memTry == 0 {
			noteEarlyExitVars(vars, false, 0)
		}
	case *parser.TryCatchStatement:
		if node.TryBlock != nil {
			a.memTry++
			a.checkMemStmt(path, node.TryBlock, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
			a.memTry--
		}
		if node.CatchBlock != nil {
			handler := forkMemScope(vars)
			a.checkMemStmt(path, node.CatchBlock, handler, unsafeDepth, regionDepth, goDepth, blockDepth)
			if !blockTerminatesCallable(node.CatchBlock) {
				mergeMemRisk(vars, handler)
			}
		}
	case *parser.DoWhileStatement:
		a.checkMemLoopBody(path, node.Body, node.Condition, vars, unsafeDepth, regionDepth, goDepth, blockDepth, true)
	case *parser.BlockStatement:
		a.checkMemStmts(path, node.Statements, childMemScope(vars), unsafeDepth, regionDepth, goDepth, blockDepth+1)
	case *parser.UnsafeBlockStatement:
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, childMemScope(vars), unsafeDepth+1, regionDepth+1, goDepth, blockDepth+1)
		}
	case *parser.RegionStatement:
		regionVars := childMemScope(vars)
		if node.Name != nil {
			a.memoryEvent(path, node.Name.Token, "$"+cleanName(node.Name.Value), "region / scope-exit", node.Name.Token.Line)
			regionVars[node.Name.Value] = &memVarState{
				isRegion:    true,
				declDepth:   regionDepth + 1,
				scopeDepth:  blockDepth + 1,
				borrowDepth: regionDepth + 1,
				regionDepth: regionDepth + 1,
			}
		}
		if node.Capacity != nil {
			a.checkMemExpr(path, node.Capacity, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		}
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, regionVars, unsafeDepth, regionDepth+1, goDepth, blockDepth+1)
		}
	case *parser.LetStatement:
		rawType := strings.TrimSpace(node.Token.Literal)
		lowerType := strings.ToLower(rawType)
		inferredRaw := node.Value != nil && a.facts != nil && containsRawPointer(a.facts.InferredTypes[node.Value])
		isRaw := containsRawPointer(typesystem.Parse(rawType)) || inferredRaw
		if isRaw && goDepth > 0 {
			a.addMemDiag(path, node.Token, diagnostics.CodeMemorySend,
				fmt.Sprintf("El tipo de puntero crudo `%s` no puede declararse ni usarse dentro de una tarea `go`.", rawType),
				"Usa un valor copiable o transfiere la propiedad mediante `own<T>` y `move`.")
		} else if isRaw && unsafeDepth == 0 {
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
			a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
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
			isNull, possibleNull := pointerNullability(node.Value, vars, !a.rawAllowed && isRaw)
			vars[node.Name.Value] = &memVarState{
				isOwn:            isOwn,
				isLocal:          true,
				manual:           resource,
				nullPointer:      isNull,
				maybeNull:        possibleNull,
				declDepth:        regionDepth,
				scopeDepth:       blockDepth,
				borrowDepth:      memBorrowDepth(node.Value, vars, regionDepth),
				loanSource:       loanSrc,
				sharedLoanSource: sharedSrc,
				regionDepth:      regionDepth,
				unsafeDeclDepth:  unsafeDepth,
				checkedRawPtr:    !a.rawAllowed && isRaw,
			}
		}
	case *parser.ExpressionStatement:
		a.checkMemExpr(path, node.Expression, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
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
		a.checkMemExpr(path, node.Value, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.GuardStatement:
		a.checkMemExpr(path, node.Condition, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		if node.Body != nil {
			branch := forkMemScope(vars)
			refinePointerNullability(node.Condition, nil, branch)
			a.memConditional++
			a.checkMemStmt(path, node.Body, branch, unsafeDepth, regionDepth, goDepth, blockDepth)
			a.memConditional--
			terminatesFn := blockTerminatesCallable(node.Body)
			exitsLoop := !terminatesFn && a.memLoopDepth > 0 && stmtExitsBlockOrLoop(node.Body)
			if terminatesFn || exitsLoop {
				a.refineResize(path, node.Condition, vars)
				refinePointerNullability(node.Condition, vars, nil)
				for name, st := range vars {
					if other := branch[name]; other != nil {
						if terminatesFn {
							noteEarlyExit(st.manual, other.manual)
						} else {
							noteEarlyExitInLoop(st.manual, other.manual, a.memLoopDepth)
						}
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
			} else if src := borrowedLocalSource(node.ReturnValue, vars); src != "" {
				a.addMemDiag(
					path,
					node.Token,
					diagnostics.CodeMemoryLifetime,
					fmt.Sprintf("El préstamo o vista sobre `$%s` no puede escapar mediante `return` porque su propietario local termina al salir de la función.", src),
					"Copia el contenido antes de retornar o devuelve un propietario `own<T>` movido con `move`.",
				)
			}
			if !a.rawAllowed && a.containsRawPointerExpr(node.ReturnValue) {
				a.addUnsafeEscapeDiag(path, node.Token)
			}
			a.checkMemExpr(path, node.ReturnValue, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		}
		if a.memTry == 0 {
			noteEarlyExitVars(vars, false, 0)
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
			if thisState := vars["this"]; thisState != nil && thisState.unsafeStructClass != "" {
				fnVars["this"] = &memVarState{unsafeStructClass: thisState.unsafeStructClass}
			}
			for _, param := range node.Parameters {
				if param != nil && param.Name != nil {
					fnVars[param.Name.Value] = &memVarState{
						isOwn:           typesystem.Parse(param.Type.Literal).Kind == typesystem.Own,
						isRef:           param.ByReference,
						isParam:         true,
						unsafeDeclDepth: unsafeDepth,
						checkedRawPtr:   !a.rawAllowed && containsRawPointer(typesystem.Parse(param.Type.Literal)),
					}
				}
			}
			a.checkMemStmts(path, node.Body.Statements, fnVars, unsafeDepth, 0, goDepth, 0)
		}
	case *parser.ClassStatement:
		classVars := vars
		if node.IsUnsafe {
			unsafeDepth++
			if node.Name != nil {
				classVars = childMemScope(vars)
				classVars["this"] = &memVarState{unsafeStructClass: node.Name.Value}
			}
		}
		if node.Body != nil {
			a.checkMemStmts(path, node.Body.Statements, classVars, unsafeDepth, 0, goDepth, 0)
		}
	case *parser.WhileStatement:
		a.checkMemLoopBody(path, node.Body, node.Condition, vars, unsafeDepth, regionDepth, goDepth, blockDepth, false)
	case *parser.ForeachStatement:
		a.checkMemLoopBody(path, node.Body, node.Iterable, vars, unsafeDepth, regionDepth, goDepth, blockDepth, false)
	case *parser.SelectStatement:
		result := forkMemScope(vars)
		for _, arm := range node.Cases {
			branch := forkMemScope(vars)
			a.checkMemStmt(path, arm.Comm, branch, unsafeDepth, regionDepth, goDepth, blockDepth)
			if arm.Body != nil {
				a.checkMemStmt(path, arm.Body, branch, unsafeDepth, regionDepth, goDepth, blockDepth)
			}
			mergeMemRisk(result, branch)
		}
		mergeMemRisk(vars, result)
	}
}

func (a *Analyzer) checkMemLoopBody(path string, body parser.Statement, condOrIter parser.Expression, vars map[string]*memVarState, unsafeDepth, regionDepth, goDepth, blockDepth int, postCond bool) {
	outerLiveOwn := make(map[string]bool)
	outerLiveFields := make(map[string]map[string]int)
	for name, st := range vars {
		if st != nil && st.isOwn && !st.moved {
			outerLiveOwn[name] = true
		}
		if st != nil && !st.moved {
			outerLiveFields[name] = cloneMovedFields(st.movedFields)
		}
	}
	a.memLoopDepth++
	defer func() { a.memLoopDepth-- }()

	loopVars := forkMemScope(vars)
	if !postCond && condOrIter != nil {
		a.checkMemExpr(path, condOrIter, loopVars, unsafeDepth, regionDepth, goDepth, blockDepth)
	}
	if body != nil {
		a.checkMemStmt(path, body, loopVars, unsafeDepth, regionDepth, goDepth, blockDepth)
	}
	if postCond && condOrIter != nil {
		a.checkMemExpr(path, condOrIter, loopVars, unsafeDepth, regionDepth, goDepth, blockDepth)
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
		for name, prevFields := range outerLiveFields {
			st := loopVars[name]
			if st == nil || len(st.movedFields) == 0 {
				continue
			}
			for field, line := range st.movedFields {
				if _, already := prevFields[field]; !already {
					needsSecondPass = true
					if vars[name].movedFields == nil {
						vars[name].movedFields = make(map[string]int)
					}
					if _, exists := vars[name].movedFields[field]; !exists {
						vars[name].movedFields[field] = line
					}
				}
			}
		}
	}
	if needsSecondPass {
		events := 0
		if a.facts != nil {
			events = len(a.facts.MemoryEvents)
		}
		pass2 := forkMemScope(loopVars)
		a.checkMemStmt(path, body, pass2, unsafeDepth, regionDepth, goDepth, blockDepth)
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

func stmtExitsBlockOrLoop(stmt parser.Statement) bool {
	if stmt == nil {
		return false
	}
	switch s := stmt.(type) {
	case *parser.ReturnStatement, *parser.ThrowStatement, *parser.BreakStatement, *parser.ContinueStatement:
		return true
	case *parser.BlockStatement:
		for _, inner := range s.Statements {
			if stmtExitsBlockOrLoop(inner) {
				return true
			}
		}
	case *parser.UnsafeBlockStatement:
		return s.Body != nil && stmtExitsBlockOrLoop(s.Body)
	case *parser.RegionStatement:
		return s.Body != nil && stmtExitsBlockOrLoop(s.Body)
	case *parser.ExpressionStatement:
		return expressionExitsBlockOrLoop(s.Expression)
	}
	return false
}

func expressionExitsBlockOrLoop(expr parser.Expression) bool {
	switch e := expr.(type) {
	case *parser.BlockExpression:
		return e.Block != nil && stmtExitsBlockOrLoop(e.Block)
	case *parser.TernaryExpression:
		return e.True != nil && e.False != nil && expressionExitsBlockOrLoop(e.True) && expressionExitsBlockOrLoop(e.False)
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
			mergeMovedFields(v, other.movedFields)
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
			return sharedLoanSourceOf(member.Left, vars)
		}
	case *parser.Identifier:
		if st := vars[v.Value]; st != nil && st.sharedLoanSource != "" {
			return st.sharedLoanSource
		}
	}
	return ""
}

func borrowedLocalSource(expr parser.Expression, vars map[string]*memVarState) string {
	if expr == nil {
		return ""
	}
	switch e := expr.(type) {
	case *parser.Identifier, *parser.NewExpression, *parser.CallExpression:
		src := sharedLoanSourceOf(e, vars)
		if src == "" {
			return ""
		}
		if srcSt := vars[src]; srcSt != nil && srcSt.isLocal && !srcSt.isParam {
			return src
		}
		return ""
	case *parser.ArrayLiteral:
		for _, el := range e.Elements {
			if src := borrowedLocalSource(el, vars); src != "" {
				return src
			}
		}
	case *parser.MapLiteral:
		best := ""
		for k, v := range e.Pairs {
			for _, candidate := range []string{borrowedLocalSource(k, vars), borrowedLocalSource(v, vars)} {
				if candidate != "" && (best == "" || candidate < best) {
					best = candidate
				}
			}
		}
		return best
	case *parser.TernaryExpression:
		if src := borrowedLocalSource(e.True, vars); src != "" {
			return src
		}
		return borrowedLocalSource(e.False, vars)
	case *parser.MatchExpression:
		for _, arm := range e.Arms {
			if src := borrowedLocalSource(arm.Value, vars); src != "" {
				return src
			}
		}
	case *parser.SpreadExpression:
		return borrowedLocalSource(e.Expression, vars)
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
	case "free", "push", "pop", "append", "appendByte", "appendInt", "appendString", "set", "clear", "reserve",
		"destroy", "reset", "resize", "writeU8", "writeU16BE", "writeU32BE", "writeBytes", "put", "remove",
		"delete", "shift", "unshift", "splice", "sort", "reverse", "truncate", "close":
		return true
	default:
		return false
	}
}

func isMutatingBuiltinName(name string) bool {
	switch name {
	case "array_push", "array_pop", "array_shift", "array_unshift", "array_splice", "sort", "append":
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

func (a *Analyzer) containsRawPointerExpr(expr parser.Expression) bool {
	if expr == nil {
		return false
	}
	if a.facts != nil && containsRawPointer(a.facts.InferredTypes[expr]) {
		return true
	}
	switch e := expr.(type) {
	case *parser.AddrOfExpression:
		return true
	case *parser.ArrayLiteral:
		for _, el := range e.Elements {
			if a.containsRawPointerExpr(el) {
				return true
			}
		}
	case *parser.MapLiteral:
		for k, v := range e.Pairs {
			if a.containsRawPointerExpr(k) || a.containsRawPointerExpr(v) {
				return true
			}
		}
	case *parser.TernaryExpression:
		return a.containsRawPointerExpr(e.True) || a.containsRawPointerExpr(e.False)
	case *parser.MatchExpression:
		for _, arm := range e.Arms {
			if a.containsRawPointerExpr(arm.Value) {
				return true
			}
		}
	case *parser.SpreadExpression:
		return a.containsRawPointerExpr(e.Expression)
	case *parser.NamedArgument:
		return a.containsRawPointerExpr(e.Value)
	case *parser.MoveExpression:
		return a.containsRawPointerExpr(e.Target)
	}
	return false
}

func (a *Analyzer) checkMemExpr(path string, expr parser.Expression, vars map[string]*memVarState, unsafeDepth, regionDepth, goDepth, blockDepth int) {
	a.checkMemExprWithFieldAccess(path, expr, vars, unsafeDepth, regionDepth, goDepth, blockDepth, false)
}

func (a *Analyzer) checkMemExprWithFieldAccess(path string, expr parser.Expression, vars map[string]*memVarState, unsafeDepth, regionDepth, goDepth, blockDepth int, fieldAccess bool) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *parser.FunctionLiteral:
		local := forkMemScope(vars)
		for _, st := range local {
			st.captured = true
			st.capturedByClosure = true
		}
		for _, p := range e.Parameters {
			if p != nil && p.Name != nil {
				delete(local, p.Name.Value)
			}
		}
		if e.Body != nil {
			a.checkMemStmts(path, e.Body.Statements, local, 0, 0, goDepth, 0)
		}
	case *parser.NamedArgument:
		a.checkMemExpr(path, e.Value, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.ReferenceExpression:
		if goDepth > 0 {
			a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
				"No se puede capturar ni pasar una referencia `ref` a una tarea `go`.",
				"Copia el valor en una variable local o transfiere un `own<T>` con `move`.")
			return
		}
		a.checkExclusiveUse(path, e.Target, vars)
		a.checkMemExpr(path, e.Target, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.PostfixExpression:
		a.checkExclusiveUse(path, e.Left, vars)
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.IsExpression:
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.IssetExpression:
		for _, arg := range e.Arguments {
			a.checkMemExpr(path, arg, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		}
	case *parser.EmptyExpression:
		a.checkMemExpr(path, e.Argument, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.MatchExpression:
		a.checkMemExpr(path, e.Subject, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		result := forkMemScope(vars)
		for _, arm := range e.Arms {
			branch := forkMemScope(vars)
			for _, key := range arm.Keys {
				a.checkMemExpr(path, key, branch, unsafeDepth, regionDepth, goDepth, blockDepth)
			}
			a.checkMemExpr(path, arm.Value, branch, unsafeDepth, regionDepth, goDepth, blockDepth)
			mergeMemRisk(result, branch)
		}
		mergeMemRisk(vars, result)
	case *parser.YieldExpression:
		for _, v := range []parser.Expression{e.Key, e.Value} {
			a.checkMemExpr(path, v, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
			a.rejectBorrowEscape(path, e.Token, v, vars, regionDepth)
		}
	case *parser.AddrOfExpression:
		if goDepth > 0 {
			a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
				"No se puede crear ni usar un puntero crudo con `&` dentro de una tarea `go`.",
				"Copia el valor o transfiere la propiedad mediante `own<T>` y `move`.")
			if !a.rawAllowed {
				a.addUnsafeEscapeDiag(path, e.Token)
			}
			return
		}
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
		a.checkMemExpr(path, e.Target, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.DerefExpression:
		if goDepth > 0 {
			a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
				"No se puede desreferenciar un puntero crudo `*` dentro de una tarea `go`.",
				"Copia el valor antes de lanzar la tarea `go`.")
			if !a.rawAllowed {
				if id, ok := e.Target.(*parser.Identifier); ok && vars[id.Value] != nil && vars[id.Value].capturedInGo {
					a.addUnsafeEscapeDiag(path, e.Token)
				} else if a.containsRawPointerExpr(e.Target) {
					a.addUnsafeEscapeDiag(path, e.Token)
				}
			}
			return
		}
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
		a.checkMemExpr(path, e.Target, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.MoveExpression:
		if v, ok := e.Target.(*parser.Identifier); ok {
			if st, exists := vars[v.Value]; exists && st.capturedInGo {
				if st.isRef || st.loanSource != "" || st.sharedLoanSource != "" || st.borrowDepth > 0 {
					a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
						fmt.Sprintf("La variable `$%s` no puede enviarse a una tarea `go` porque es una referencia o préstamo activo.", v.Value),
						"Copia los datos necesarios o termina el préstamo antes de usar `go`.")
					if !a.rawAllowed && (st.checkedRawPtr || a.containsRawPointerExpr(e.Target)) {
						a.addUnsafeEscapeDiag(path, e.Token)
					}
					return
				}
			}
		}
		if goDepth > 0 && a.containsRawPointerExpr(e.Target) {
			a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
				"Un puntero crudo no puede moverse ni enviarse a una tarea `go`.",
				"Usa un valor copiable o transfiere la propiedad mediante `own<T>` y `move`.")
			if !a.rawAllowed {
				a.addUnsafeEscapeDiag(path, e.Token)
			}
			return
		}
		if member, ok := e.Target.(*parser.MemberExpression); ok && member.Property != nil && member.Token.Type != parser.DOUBLE_COLON {
			if base, ok := member.Left.(*parser.Identifier); ok {
				if st := vars[base.Value]; st != nil && st.capturedInGo {
					if st.isRef || st.loanSource != "" || st.sharedLoanSource != "" || st.borrowDepth > 0 {
						a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
							fmt.Sprintf("La variable `$%s` no puede enviarse a una tarea `go` porque es una referencia o préstamo activo.", base.Value),
							"Copia los datos necesarios o termina el préstamo antes de usar `go`.")
						return
					}
				}
				a.checkExclusiveUse(path, member.Left, vars)
				st := vars[base.Value]
				if st == nil {
					st = &memVarState{}
					vars[base.Value] = st
				}
				if st.isOwn && st.captured && (!st.capturedInGo || st.capturedByClosure) {
					a.addMemDiag(path, e.Token, "JOSS-MEM-003", "Una closure no puede mover un recurso capturado.", "Transfiere la propiedad mediante un parámetro explícito.")
				}
				field := member.Property.Value
				if st.moved {
					a.addMemDiag(
						path,
						e.Token,
						"JOSS-MEM-002",
						fmt.Sprintf("La variable `own` `$%s` ya fue movida en la línea %d.", base.Value, st.movedLine),
						"No puedes mover un campo de un propietario ya movido.",
					)
				} else if line, already := st.movedFields[field]; already {
					a.addMemDiag(
						path,
						e.Token,
						"JOSS-MEM-002",
						fmt.Sprintf("El campo `$%s->%s` ya fue movido en la línea %d.", base.Value, field, line),
						"No puedes mover dos veces el mismo campo; reasígnalo antes de volver a moverlo.",
					)
				} else {
					a.memoryEvent(path, e.Token, "$"+cleanName(base.Value), "move ."+field, e.Token.Line)
					if st.movedFields == nil {
						st.movedFields = make(map[string]int)
					}
					st.movedFields[field] = e.Token.Line
					if st.capturedInGo {
						for cur := st.goOuter; cur != nil; cur = cur.goOuter {
							if cur.movedFields == nil {
								cur.movedFields = make(map[string]int)
							}
							cur.movedFields[field] = e.Token.Line
						}
					}
				}
				return
			}
		}
		a.checkExclusiveUse(path, e.Target, vars)
		if v, ok := e.Target.(*parser.Identifier); ok {
			if st, exists := vars[v.Value]; exists {
				if st.isOwn {
					if st.captured && (!st.capturedInGo || st.capturedByClosure) {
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
						return
					}
				}
				if len(st.movedFields) > 0 {
					field, line := firstMovedField(st.movedFields)
					a.addMemDiag(
						path,
						e.Token,
						"JOSS-MEM-002",
						fmt.Sprintf("No se puede mover `$%s` porque su campo `$%s->%s` ya fue movido en la línea %d.", v.Value, v.Value, field, line),
						"Reasigna el campo movido antes de transferir el objeto completo.",
					)
					return
				}
				if st.isOwn {
					a.memoryEvent(path, e.Token, "$"+cleanName(v.Value), "move", e.Token.Line)
					st.moved = true
					st.movedLine = e.Token.Line
					if st.capturedInGo {
						for cur := st.goOuter; cur != nil; cur = cur.goOuter {
							cur.moved = true
							cur.movedLine = e.Token.Line
						}
					}
				}
			}
		} else {
			a.checkMemExpr(path, e.Target, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		}
	case *parser.Identifier:
		st := vars[e.Value]
		isRawIdent := (st != nil && st.checkedRawPtr) || (a.facts != nil && containsRawPointer(a.facts.InferredTypes[e]))
		if st != nil && st.capturedInGo {
			if st.isRef {
				a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
					fmt.Sprintf("La variable `ref` `$%s` no puede capturarse ni enviarse a una tarea `go`.", e.Value),
					"Copia el valor en una variable local antes de lanzarla con `go`.")
				return
			}
			if st.loanSource != "" || st.sharedLoanSource != "" || st.borrowDepth > 0 {
				a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
					fmt.Sprintf("El préstamo o vista `$%s` no puede capturarse ni enviarse a una tarea `go`.", e.Value),
					"Copia los datos necesarios o espera a que termine el préstamo antes de usar `go`.")
				if !a.rawAllowed && isRawIdent {
					a.addUnsafeEscapeDiag(path, e.Token)
				}
				return
			}
		}
		if goDepth > 0 && isRawIdent {
			a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
				fmt.Sprintf("El puntero crudo `$%s` no puede usarse ni enviarse en una tarea `go`.", e.Value),
				"Usa un valor copiable o transfiere la propiedad mediante `own<T>` y `move`.")
			if !a.rawAllowed {
				a.addUnsafeEscapeDiag(path, e.Token)
			}
			return
		}
		if st != nil && st.isRegion {
			a.addMemDiag(path, e.Token, "JOSS-MEM-003", "El dueño de una región solo puede usarse como receptor dentro de su bloque.", "Usa sus métodos de reserva y acceso sin transferir la región.")
			return
		}
		if st != nil && st.isOwn && st.moved {
			a.addMemDiag(
				path,
				e.Token,
				"JOSS-MEM-001",
				fmt.Sprintf("Uso de la variable `$%s` después de `move` (línea %d).", e.Value, st.movedLine),
				"Usa `move` solo en el último punto donde necesites el valor.",
			)
			return
		}
		if st != nil && len(st.movedFields) > 0 && !fieldAccess {
			field, line := firstMovedField(st.movedFields)
			a.addMemDiag(
				path,
				e.Token,
				"JOSS-MEM-001",
				fmt.Sprintf("Uso de la variable `$%s` con el campo `$%s->%s` movido (línea %d).", e.Value, e.Value, field, line),
				"Accede solo a los campos que no fueron movidos o reasigna el campo movido antes de usar el objeto completo.",
			)
			return
		}
		if st != nil && st.captured && !st.capturedInGo && !a.rawAllowed && isRawIdent {
			a.addUnsafeEscapeDiag(path, e.Token)
		}
		if st != nil && st.captured && (st.borrowDepth > 0 || st.isOwn) {
			if st.capturedInGo {
				a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
					fmt.Sprintf("La variable `own` `$%s` debe transferirse con `move` para usarse en una tarea `go`.", e.Value),
					fmt.Sprintf("Usa `move $%s` al pasarla a `go`.", e.Value))
				return
			}
			a.addMemDiag(path, e.Token, "JOSS-MEM-003", "Una closure puede sobrevivir al préstamo o al dueño capturado.", "Captura una copia del valor.")
		}
		if unsafeDepth == 0 && a.facts != nil && containsRawPointer(a.facts.InferredTypes[e]) {
			a.addMemDiag(path, e.Token, "JOSS-MEM-004",
				fmt.Sprintf("El puntero crudo `$%s` solo puede usarse dentro de `unsafe { ... }`.", e.Value),
				"Mueve la operación al bloque unsafe que valida la dirección y su lifetime.")
		}
	case *parser.AssignExpression:
		a.checkExclusiveUse(path, e.Left, vars)
		a.checkLoanBinding(path, e.Token, e.Value, vars)
		a.checkMemExpr(path, e.Value, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		borrowDepth := memBorrowDepth(e.Value, vars, regionDepth)
		if ident, ok := e.Left.(*parser.Identifier); ok {
			state := vars[ident.Value]
			identIsRaw := (state != nil && state.checkedRawPtr) || (a.facts != nil && containsRawPointer(a.facts.InferredTypes[ident]))
			if state != nil && state.capturedInGo && (state.isRef || state.loanSource != "" || state.sharedLoanSource != "" || state.borrowDepth > 0 || state.isOwn) {
				a.addMemDiag(path, ident.Token, diagnostics.CodeMemorySend,
					fmt.Sprintf("No se puede modificar ni capturar `$%s` desde una tarea `go`.", ident.Value),
					"Usa un canal o transfiere la propiedad mediante `own<T>` y `move`.")
				if !a.rawAllowed && identIsRaw {
					a.addUnsafeEscapeDiag(path, ident.Token)
				}
			} else if goDepth > 0 && identIsRaw {
				a.addMemDiag(path, ident.Token, diagnostics.CodeMemorySend,
					fmt.Sprintf("El puntero crudo `$%s` no puede usarse ni modificarse en una tarea `go`.", ident.Value),
					"Usa un valor copiable o transfiere la propiedad mediante `own<T>` y `move`.")
				if !a.rawAllowed {
					a.addUnsafeEscapeDiag(path, ident.Token)
				}
			}
			if !a.rawAllowed && state != nil && state.unsafeDeclDepth < unsafeDepth && a.containsRawPointerExpr(e.Value) {
				a.addUnsafeEscapeDiag(path, e.Token)
			}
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
			if sharedSrc != "" && state != nil {
				if srcState := vars[sharedSrc]; srcState != nil && srcState.isLocal && !srcState.isParam && state.scopeDepth < srcState.scopeDepth {
					a.addMemDiag(
						path,
						e.Token,
						diagnostics.CodeMemoryLifetime,
						fmt.Sprintf("El préstamo o vista sobre `$%s` no puede almacenarse en `$%s` porque su propietario local termina antes.", sharedSrc, ident.Value),
						"Mantén la vista dentro del mismo ámbito que su propietario o copia los datos.",
					)
				}
			}
			if state != nil {
				state.nullPointer, state.maybeNull = pointerNullability(e.Value, vars, !a.rawAllowed && identIsRaw)
				state.manual = a.trackBinding(path, ident, e.Value, state.isOwn, vars)
				state.borrowDepth = borrowDepth
				state.loanSource = loanSrc
				state.sharedLoanSource = sharedSrc
				state.moved = false
				state.movedLine = 0
				state.movedFields = nil
			} else {
				isRawValue := a.containsRawPointerExpr(e.Value)
				isNull, possibleNull := pointerNullability(e.Value, vars, !a.rawAllowed && isRawValue)
				vars[ident.Value] = &memVarState{
					isLocal:          true,
					manual:           a.trackBinding(path, ident, e.Value, false, vars),
					nullPointer:      isNull,
					maybeNull:        possibleNull,
					declDepth:        regionDepth,
					scopeDepth:       blockDepth,
					borrowDepth:      borrowDepth,
					loanSource:       loanSrc,
					sharedLoanSource: sharedSrc,
					regionDepth:      regionDepth,
					unsafeDeclDepth:  unsafeDepth,
					checkedRawPtr:    !a.rawAllowed && isRawValue,
				}
			}
		} else {
			if member, ok := e.Left.(*parser.MemberExpression); ok && member.Property != nil && member.Token.Type != parser.DOUBLE_COLON {
				if base, ok := member.Left.(*parser.Identifier); ok {
					if st := vars[base.Value]; st != nil && len(st.movedFields) > 0 {
						delete(st.movedFields, member.Property.Value)
						if len(st.movedFields) == 0 {
							st.movedFields = nil
						}
					}
				}
			}
			a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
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
				if !a.rawAllowed && a.containsRawPointerExpr(e.Value) {
					allowUnsafeStructField := false
					if unsafeDepth > 0 && goDepth == 0 && borrowDepth == 0 {
						if member, ok := e.Left.(*parser.MemberExpression); ok && member.Token.Type != parser.DOUBLE_COLON && member.Property != nil {
							if thisIdent, ok := member.Left.(*parser.Identifier); ok && cleanName(thisIdent.Value) == "this" {
								if thisSt := vars["this"]; thisSt != nil && thisSt.unsafeStructClass != "" {
									if cls, exists := a.classes[thisSt.unsafeStructClass]; exists {
										if field, ok := cls.Fields[member.Property.Value]; ok && containsRawPointer(field.Type) {
											allowUnsafeStructField = true
										}
									}
								}
							}
						}
					}
					if !allowUnsafeStructField {
						a.addUnsafeEscapeDiag(path, e.Token)
					}
				}
			}
		}
	case *parser.BlockExpression:
		if e.Block != nil {
			a.checkMemStmt(path, e.Block, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		}
	case *parser.TernaryExpression:
		a.checkMemExpr(path, e.Condition, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		whenTrue, whenFalse := forkMemScope(vars), forkMemScope(vars)
		refineAllocation(e.Condition, whenTrue, whenFalse)
		refinePointerNullability(e.Condition, whenTrue, whenFalse)
		a.memConditional++
		a.checkMemExpr(path, e.True, whenTrue, unsafeDepth, regionDepth, goDepth, blockDepth)
		a.checkMemExpr(path, e.False, whenFalse, unsafeDepth, regionDepth, goDepth, blockDepth)
		a.memConditional--
		trueReturns := e.True != nil && (expressionTerminatesCallable(e.True) || (a.memLoopDepth > 0 && expressionExitsBlockOrLoop(e.True)))
		falseReturns := e.False != nil && (expressionTerminatesCallable(e.False) || (a.memLoopDepth > 0 && expressionExitsBlockOrLoop(e.False)))
		for name, state := range vars {
			left, right := whenTrue[name], whenFalse[name]
			resource := state.manual
			switch {
			case trueReturns:
				*state = *right
				state.movedFields = cloneMovedFields(right.movedFields)
			case falseReturns:
				*state = *left
				state.movedFields = cloneMovedFields(left.movedFields)
			default:
				*state = *left
				state.movedFields = cloneMovedFields(left.movedFields)
				mergeMovedFields(state, right.movedFields)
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
				} else if a.memLoopDepth > 0 && expressionExitsBlockOrLoop(e.True) {
					noteEarlyExitInLoop(resource, left.manual, a.memLoopDepth)
				}
				if expressionTerminatesCallable(e.False) {
					noteEarlyExit(resource, right.manual)
				} else if a.memLoopDepth > 0 && expressionExitsBlockOrLoop(e.False) {
					noteEarlyExitInLoop(resource, right.manual, a.memLoopDepth)
				}
				state.manual = resource
			}
		}
	case *parser.ArrayLiteral:
		for _, value := range e.Elements {
			a.checkMemExpr(path, value, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		}
	case *parser.MapLiteral:
		for key, value := range e.Pairs {
			a.checkMemExpr(path, key, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
			a.checkMemExpr(path, value, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		}
	case *parser.SpreadExpression:
		a.checkMemExpr(path, e.Expression, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.IndexExpression:
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		a.checkMemExpr(path, e.Index, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.MemberExpression:
		if a.facts != nil && containsRawPointer(a.facts.InferredTypes[e]) {
			if goDepth > 0 {
				a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
					fmt.Sprintf("El campo `%s` contiene un puntero crudo y no puede usarse en una tarea `go`.", e.Property.Value),
					"Copia el valor antes de lanzar la tarea `go`.")
				if !a.rawAllowed {
					a.addUnsafeEscapeDiag(path, e.Token)
				}
			} else if unsafeDepth == 0 {
				a.addMemDiag(path, e.Token, "JOSS-MEM-004",
					fmt.Sprintf("El campo `%s` contiene un puntero crudo y solo puede usarse dentro de `unsafe { ... }`.", e.Property.Value),
					"Mueve la lectura o escritura del campo al bloque unsafe que valida la vida del puntero.")
			}
		}
		if base, ok := e.Left.(*parser.Identifier); ok && e.Property != nil && e.Token.Type != parser.DOUBLE_COLON {
			if st := vars[base.Value]; st != nil {
				if st.moved && (st.isOwn || len(st.movedFields) == 0) {
					a.addMemDiag(
						path,
						e.Token,
						"JOSS-MEM-001",
						fmt.Sprintf("Uso de la variable `$%s` después de `move` (línea %d).", base.Value, st.movedLine),
						"Usa `move` solo en el último punto donde necesites el valor.",
					)
					return
				}
				if line, moved := st.movedFields[e.Property.Value]; moved {
					a.addMemDiag(
						path,
						e.Token,
						"JOSS-MEM-001",
						fmt.Sprintf("Uso del campo `$%s->%s` después de `move` (línea %d).", base.Value, e.Property.Value, line),
						"Usa el campo antes de moverlo o reasígnalo antes de volver a leerlo.",
					)
					return
				}
			}
			a.checkMemExprWithFieldAccess(path, e.Left, vars, unsafeDepth, regionDepth, goDepth, blockDepth, true)
			return
		}
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.InfixExpression:
		a.checkMemExpr(path, e.Left, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		a.checkMemExpr(path, e.Right, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.PrefixExpression:
		a.checkMemExpr(path, e.Right, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
	case *parser.CallExpression:
		if e.Token.Type == parser.GO && len(e.Arguments) == 1 {
			if fn, ok := e.Arguments[0].(*parser.FunctionLiteral); ok {
				goScope := forkMemScope(vars)
				for name, st := range goScope {
					st.captured = true
					st.capturedInGo = true
					st.goOuter = vars[name]
				}
				for _, p := range fn.Parameters {
					if p != nil && p.Name != nil {
						delete(goScope, p.Name.Value)
					}
				}
				if fn.Body != nil {
					a.checkMemStmts(path, fn.Body.Statements, goScope, 0, 0, goDepth+1, 0)
				}
				return
			}
		}
		if a.facts != nil && containsRawPointer(a.facts.InferredTypes[e]) {
			if goDepth > 0 {
				a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
					"Una llamada que devuelve un puntero crudo no puede usarse dentro de una tarea `go`.",
					"Usa una interfaz segura o copia el valor antes de lanzar la tarea `go`.")
				if !a.rawAllowed {
					a.addUnsafeEscapeDiag(path, e.Token)
				}
			} else if unsafeDepth == 0 {
				a.addMemDiag(path, e.Token, "JOSS-MEM-004",
					"Una llamada que devuelve un puntero crudo solo puede realizarse dentro de `unsafe { ... }`.",
					"Envuelve la llamada en `unsafe { ... }` o usa una interfaz segura.")
			}
		}
		if member, ok := e.Function.(*parser.MemberExpression); ok && member.Property != nil && isMutatingMethodName(member.Property.Value) {
			a.checkExclusiveUse(path, member.Left, vars)
		} else if id, ok := e.Function.(*parser.Identifier); ok && isMutatingBuiltinName(id.Value) && len(e.Arguments) >= 1 {
			a.checkExclusiveUse(path, e.Arguments[0], vars)
		}
		owner, method := regionCall(e, vars)
		if owner != nil {
			if owner.captured || method == "free" || method == "Init" {
				a.addMemDiag(path, e.Token, "JOSS-MEM-003", "El bloque region controla la inicialización y liberación de su almacenamiento.", "Usa la región directamente dentro del bloque que la declara.")
			}
		} else {
			a.checkMemExpr(path, e.Function, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
		}
		for i, arg := range e.Arguments {
			a.checkMemExpr(path, arg, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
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
		if (unsafeDepth == 0 || goDepth > 0) && e.Class != nil {
			if class, exists := a.classes[e.Class.Value]; exists {
				for _, field := range class.Fields {
					if containsRawPointer(field.Type) {
						if goDepth > 0 {
							a.addMemDiag(path, e.Token, diagnostics.CodeMemorySend,
								fmt.Sprintf("La construcción de `%s` inicializa campos de puntero crudo y no puede usarse en una tarea `go`.", e.Class.Value),
								"Construye el valor fuera de `go` y copia solo los datos seguros.")
						} else {
							a.addMemDiag(path, e.Token, "JOSS-MEM-004",
								fmt.Sprintf("La construcción de `%s` inicializa campos de puntero crudo y requiere `unsafe { ... }`.", e.Class.Value),
								"Construye el struct dentro del bloque unsafe que controla la vida de sus punteros.")
						}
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
			a.checkMemExpr(path, arg, vars, unsafeDepth, regionDepth, goDepth, blockDepth)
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
