package analyzer

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
)

// A resource is shared by local aliases but copied when control flow forks.
// Resolution at a join retains every possible disposition.
type manualStatus uint8

const (
	manualLive manualStatus = 1 << iota
	manualFreed
	manualTransferred
	manualUnresolved
)

type manualResource struct {
	returnedAt          parser.Token
	createdAt           string
	resizedFrom         parser.Token
	early               bool
	name, kind, release string
	token               parser.Token
	status              manualStatus
	freeLine            int
	loopDepth           int
	raw                 bool
}
type memVars = map[string]*memVarState

func manualOf(e parser.Expression, vars memVars) *manualResource {
	if id, ok := e.(*parser.Identifier); ok && vars[id.Value] != nil {
		return vars[id.Value].manual
	}
	return nil
}

func (a *Analyzer) allocation(e parser.Expression, id *parser.Identifier) *manualResource {
	if id == nil {
		return nil
	}
	r := &manualResource{token: id.Token, name: "$" + cleanName(id.Value), status: manualLive, loopDepth: a.memLoopDepth}
	switch n := e.(type) {
	case *parser.NewExpression:
		if n.Class == nil {
			return nil
		}
		r.kind = n.Class.Value
		switch r.kind {
		case "JossBuffer", "ByteBuffer", "StringBuilder", "JossRawArena", "JossRawVec", "JossRegion":
			r.release = "free"
		case "JossArena":
			r.release = "destroy"
		default:
			return nil
		}
		if c, exists := a.classes[r.kind]; exists && c.File != "" && !strings.HasPrefix(c.File, "<std/") {
			return nil
		}
	case *parser.CallExpression:
		if fn := a.resourceCallee(n); fn != nil {
			if factory := fn.result.factory; factory != nil {
				r.kind, r.release, r.createdAt = factory.kind, factory.release, factory.createdAt
				return r
			}
			return nil
		}
		switch a.memoryCall(n) {
		case "JossOS::allocRaw", "JossOS::reallocRaw":
			r.kind, r.release = a.memoryCall(n), "JossOS::freeRaw"
		case "__joss_raw_allocate":
			r.kind, r.release = "__joss_raw_allocate", "__joss_raw_release"
		case "malloc", "calloc":
			r.kind, r.release = a.memoryCall(n), "free"
		default:
			return nil
		}
		r.raw = true
	default:
		return nil
	}
	return r
}

func (a *Analyzer) memoryCall(c *parser.CallExpression) string {
	switch fn := c.Function.(type) {
	case *parser.Identifier:
		if _, ok := a.externs[fn.Value]; ok || fn.Value == "__joss_raw_allocate" || fn.Value == "__joss_raw_release" {
			return fn.Value
		}
	case *parser.MemberExpression:
		if id, ok := fn.Left.(*parser.Identifier); ok && id.Value == "JossOS" && fn.Property != nil {
			return "JossOS::" + fn.Property.Value
		}
	}
	return ""
}

func (a *Analyzer) memoryFinding(path string, t parser.Token, code, msg, why, fix string) {
	severity := diagnostics.SeverityError
	if code == diagnostics.CodeUncertainMemory {
		severity = diagnostics.SeverityWarning
	}
	start := diagnostics.Position{Line: t.Line, Column: t.Column}
	end := start
	end.Column += max(1, utf8.RuneCountInString(t.Literal))
	a.diagnostics.Add(diagnostics.Diagnostic{Code: code, Severity: severity, File: path, Range: diagnostics.Range{Start: start, End: end}, Message: msg, Explanation: why, Suggestion: fix})
}

func (r *manualResource) origin() string {
	if r.createdAt != "" {
		return fmt.Sprintf("%s (%s, línea %d, creado en %s)", r.name, r.kind, r.token.Line, r.createdAt)
	}
	return fmt.Sprintf("%s (%s, línea %d)", r.name, r.kind, r.token.Line)
}

func (a *Analyzer) checkManualExit(path string, r *manualResource) {
	if r == nil || (r.status&manualLive == 0 && !r.early) {
		return
	}
	code, msg := diagnostics.CodeManualLeak, "Falta liberar "
	if r.status != manualLive {
		code, msg = diagnostics.CodeUncertainMemory, "Hay una ruta que podría dejar sin liberar "
	}
	a.memoryEvent(path, r.token, r.name, code, r.token.Line)
	cleanup := r.name + "->" + r.release + "()"
	if r.raw {
		cleanup = r.release + "(" + r.name + ")"
	}
	a.memoryFinding(path, r.token, code, msg+r.origin()+".", "El GC no libera el almacenamiento manual asociado a esta reserva.",
		"Registra defer { "+cleanup+" } tras validar la reserva o transfiere su propiedad al devolverla.")
}

func (a *Analyzer) checkReleased(path string, t parser.Token, r *manualResource, release bool) {
	if r == nil || r.status&manualFreed == 0 {
		return
	}
	if release && !r.raw {
		return
	} // Buffer cleanup is idempotent.
	code := diagnostics.CodeReleasedMemory
	msg := "Uso posterior a la liberación de "
	if release {
		msg = "Segunda liberación de "
	}
	if r.status != manualFreed {
		code = diagnostics.CodeUncertainMemory
		msg = "Posible acceso a memoria liberada de "
	}
	a.memoryFinding(path, t, code, msg+r.origin()+".", fmt.Sprintf("La liberación de la línea %d también afecta a los alias.", r.freeLine),
		"Mantén un único dueño y termina todos los accesos antes de liberar.")
}

func (a *Analyzer) manualCall(path string, c *parser.CallExpression, vars memVars) {
	if fn := a.resourceCallee(c); fn != nil {
		if fn.unknown {
			for _, arg := range c.Arguments {
				if r := a.resourceValue(arg, vars); r != nil && !r.raw && r.status&manualLive != 0 {
					r.status |= manualUnresolved
					a.memoryEvent(path, c.Token, r.name, "? "+fn.body.Name.Value, r.token.Line)
				}
			}
			return
		}
		for _, effect := range fn.releases {
			if effect.param > len(c.Arguments) {
				continue
			}
			obj := a.resourceValue(c.Arguments[effect.param-1], vars)
			if obj == nil || obj.raw || obj.release != effect.method {
				continue
			}
			a.recordRelease(path, c.Token, obj, effect.method+" @ "+effect.site)
		}
		return
	}
	if id, ok := c.Function.(*parser.Identifier); ok && len(c.Arguments) >= 2 && a.rawAllowed {
		_, field := c.Arguments[0].(*parser.MemberExpression)
		if id.Value == "__joss_mem_write_word" || (id.Value == "array_push" && field) {
			if o := manualOf(c.Arguments[1], vars); o != nil && o.raw {
				o.status = manualTransferred
			}
		}
	}
	var r *manualResource
	release := false
	if member, ok := c.Function.(*parser.MemberExpression); ok && member.Property != nil {
		if obj := a.resourceValue(member.Left, vars); obj != nil && !obj.raw {
			r = obj
			method := member.Property.Value
			release = method == r.release
			if !release {
				// Both operations check the cleared handle and return a failure sentinel.
				if (r.kind == "JossRawVec" && method == "reserve") || (r.kind == "JossRawArena" && method == "alloc") {
					return
				}
				switch method {
				case "len", "cap", "ensure", "toString", "isHandleValid", "chunkCount", "free", "destroy":
					return
				}
				if a.memTry == 0 {
					a.checkReleased(path, member.Property.Token, r, false)
					return
				}
				if r.status&manualFreed != 0 {
					a.memoryFinding(path, member.Property.Token, diagnostics.CodeUncertainMemory, "Operación sobre un recurso cerrado: "+r.origin()+".", fmt.Sprintf("Se liberó en la línea %d. La operación puede lanzar una excepción.", r.freeLine), "Comprueba su vigencia o crea un recurso nuevo.")
				}
				return
			}
		}
	}
	if r == nil && len(c.Arguments) > 0 {
		name := a.memoryCall(c)
		if name == "JossOS::copyRaw" && len(c.Arguments) > 1 {
			src := manualOf(c.Arguments[1], vars)
			if src != nil && src.raw && src != manualOf(c.Arguments[0], vars) {
				a.checkReleased(path, c.Token, src, false)
			}
		}
		r = manualOf(c.Arguments[0], vars)
		if r == nil || !r.raw {
			return
		}
		release = name == r.release
		if !release && name != "JossOS::copyRaw" && name != "JossOS::zeroRaw" && name != "JossOS::reallocRaw" {
			return
		}
	}
	if r == nil {
		return
	}
	a.checkReleased(path, c.Token, r, release)
	if release {
		a.recordRelease(path, c.Token, r, r.release)
	}
}

func (a *Analyzer) recordRelease(path string, t parser.Token, r *manualResource, action string) {
	if r.returnedAt.Line > 0 && a.memDeferred > 0 && !r.raw && r.status == manualTransferred {
		a.memoryFinding(path, r.returnedAt, diagnostics.CodeReleasedMemory, "Se devuelve un recurso que se libera al salir: "+r.origin()+".",
			fmt.Sprintf("El defer de la línea %d se ejecuta antes de que quien llama pueda usar el recurso.", t.Line),
			"Transfiere el recurso sin cerrarlo o devuelve una copia independiente.")
	}
	a.memoryEvent(path, t, r.name, action, r.token.Line)
	if a.memDeferred > 0 {
		r.early = false
	}
	r.status = manualFreed
	r.freeLine = t.Line
}

func mergeManual(dst, left, right *manualResource) {
	if dst == nil || left == nil || right == nil {
		return
	}
	dst.early = left.early || right.early
	dst.status = left.status | right.status
	dst.freeLine = max(left.freeLine, right.freeLine)
}

// MemoryEvent describes a source location, never an observed GC timestamp.
type MemoryEvent struct {
	File, Name, Action    string
	Line, Column, Origin  int
	Deferred, Conditional bool
}

func (a *Analyzer) memoryEvent(path string, t parser.Token, name, action string, origin int) {
	if a.facts == nil || strings.HasPrefix(path, "<std/") {
		return
	}
	event := MemoryEvent{path, name, action, t.Line, t.Column, origin, a.memDeferred > 0, a.memConditional > 0 || a.memLoopDepth > 0}
	a.facts.MemoryEvents = append(a.facts.MemoryEvents, event)
}
func (a *Analyzer) trackBinding(path string, id *parser.Identifier, value parser.Expression, own bool, vars memVars) *manualResource {
	name := "$" + cleanName(id.Value)
	if own {
		a.memoryEvent(path, id.Token, name, "own / scope-exit", id.Token.Line)
		return nil
	}
	value = a.resourceSource(value)
	if r := manualOf(value, vars); r != nil {
		a.memoryEvent(path, id.Token, name, "alias "+r.name, r.token.Line)
		return r
	}
	if r := a.allocation(value, id); r != nil {
		if r.kind == "JossOS::reallocRaw" {
			call := value.(*parser.CallExpression)
			if len(call.Arguments) > 0 {
				if old := manualOf(call.Arguments[0], vars); old != nil && old.raw {
					r.resizedFrom = old.token
				}
			}
		}
		a.memOwners = append(a.memOwners, r)
		action := "alloc " + r.kind + " / manual / " + r.release
		if r.createdAt != "" {
			action += " @ " + r.createdAt
		}
		a.memoryEvent(path, id.Token, name, action, r.token.Line)
		return r
	}
	switch n := value.(type) {
	case *parser.NewExpression:
		if n.Class != nil {
			a.memoryEvent(path, id.Token, name, "new "+n.Class.Value+" / GC", id.Token.Line)
		}
	case *parser.AddrOfExpression:
		a.memoryEvent(path, id.Token, name, "borrow", id.Token.Line)
	}
	return nil
}

// A failed raw allocation owns nothing on the null branch.
func refineAllocation(cond parser.Expression, yes, no memVars) {
	cmp, ok := cond.(*parser.InfixExpression)
	if !ok {
		return
	}
	target, zero := cmp.Left, cmp.Right
	if _, ok := target.(*parser.IntegerLiteral); ok {
		target, zero = zero, target
	}
	lit, ok := zero.(*parser.IntegerLiteral)
	if !ok || lit.Value != 0 {
		return
	}
	switch cmp.Operator {
	case "!=", "!==":
		yes = no
	case "==", "===":
	default:
		return
	}
	if r := manualOf(target, yes); r != nil && r.raw && r.status == manualLive {
		r.status = 0
	}
}

// Preserve a possible leak when a branch leaves the function before a
// later release. Allocation failure paths for raw pointers need separate
// null checks, so this summary is limited to successfully constructed objects.
func noteEarlyExit(dst, branch *manualResource) {
	if dst != nil && branch != nil && !dst.raw && dst.token == branch.token && branch.status&manualLive != 0 {
		dst.early = true
	}
}

func noteEarlyExitInLoop(dst, branch *manualResource, loopDepth int) {
	if dst != nil && dst.loopDepth >= loopDepth {
		noteEarlyExit(dst, branch)
	}
}

func noteEarlyExitVars(vars memVars, loopOnly bool, loopDepth int) {
	for _, st := range vars {
		if st == nil || st.manual == nil {
			continue
		}
		if loopOnly {
			noteEarlyExitInLoop(st.manual, st.manual, loopDepth)
		} else {
			noteEarlyExit(st.manual, st.manual)
		}
	}
}

// A copied pointer retains the nullability of its source until reassigned.
func pointerNullability(value parser.Expression, vars memVars, isRawPtr bool) (definite, possible bool) {
	switch n := value.(type) {
	case *parser.NullLiteral:
		return true, true
	case *parser.IntegerLiteral:
		if isRawPtr && n.Value == 0 {
			return true, true
		}
	case *parser.Identifier:
		if st := vars[n.Value]; st != nil {
			return st.nullPointer, st.maybeNull
		}
	}
	return false, false
}

func isNullSentinel(expr parser.Expression) bool {
	switch n := expr.(type) {
	case *parser.NullLiteral:
		return true
	case *parser.IntegerLiteral:
		return n.Value == 0
	}
	return false
}

// refinePointerNullability narrows pointer nullability on branches guarded by
// comparisons against 0 or null without altering raw allocation tracking.
func refinePointerNullability(cond parser.Expression, yes, no memVars) {
	cmp, ok := cond.(*parser.InfixExpression)
	if !ok {
		return
	}
	target, sentinel := cmp.Left, cmp.Right
	if isNullSentinel(target) && !isNullSentinel(sentinel) {
		target, sentinel = sentinel, target
	}
	if !isNullSentinel(sentinel) {
		return
	}
	id, ok := target.(*parser.Identifier)
	if !ok {
		return
	}
	nonNull, isNull := yes, no
	switch cmp.Operator {
	case "!=", "!==":
	case "==", "===":
		nonNull, isNull = no, yes
	default:
		return
	}
	if nonNull != nil {
		if st := nonNull[id.Value]; st != nil {
			st.nullPointer = false
			st.maybeNull = false
		}
	}
	if isNull != nil {
		if st := isNull[id.Value]; st != nil && st.checkedRawPtr {
			st.nullPointer = true
			st.maybeNull = true
		}
	}
}

func mergeNullability(dst, l, r *memVarState) {
	dst.nullPointer = l.nullPointer && r.nullPointer
	dst.maybeNull = l.maybeNull || r.maybeNull
}

// reallocRaw preserves the old allocation on failure. Only retire its
// aliases on the path where the result is known to be nonzero.
func (a *Analyzer) refineResize(path string, condition parser.Expression, vars memVars) {
	cmp, ok := condition.(*parser.InfixExpression)
	if !ok {
		return
	}
	value, zero := cmp.Left, cmp.Right
	if _, ok := value.(*parser.IntegerLiteral); ok {
		value, zero = zero, value
	}
	lit, ok := zero.(*parser.IntegerLiteral)
	if !ok || lit.Value != 0 {
		return
	}
	r := manualOf(value, vars)
	if r == nil || r.kind != "JossOS::reallocRaw" {
		return
	}
	switch cmp.Operator {
	case "==", "===":
		r.status = 0
	case "!=", "!==":
		if r.resizedFrom.Line == 0 {
			return
		}
		for _, st := range vars {
			old := st.manual
			if old != nil && old.token == r.resizedFrom && old.status == manualLive {
				old.status = manualFreed
				old.freeLine = r.token.Line
				a.memoryEvent(path, r.token, old.name, "reallocRaw", old.token.Line)
			}
		}
	}
}
