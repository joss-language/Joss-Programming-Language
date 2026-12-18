package analyzer

import (
	"fmt"
	"strings"

	"github.com/jossecurity/joss/pkg/parser"
)

// Summarize only direct calls with a proven, straight-line effect. A result
// either owns a fresh allocation or aliases a positional argument. Recursive,
// indirect and branching bodies have no inferred contract.
type resourceFunction struct {
	body                    *parser.MethodStatement
	path                    string
	done, visiting, unknown bool
	result                  resourceResult
	releases                []resourceRelease
}
type resourceResult struct {
	factory *manualResource
	param   int // one-based, zero means unknown
}
type resourceRelease struct {
	param  int
	method string
	site   string
}

func (a *Analyzer) indexResourceFunctions(units []SourceUnit) {
	a.resourceFunctions = make(map[string]*resourceFunction)
	for _, unit := range units {
		if unit.Program == nil || unit.Authority.Matches(unit.Path, unit.Program) || strings.HasPrefix(unit.Path, "<plugin:") {
			continue
		}
		for _, s := range unit.Program.Statements {
			fn, ok := s.(*parser.MethodStatement)
			if !ok || fn.Name == nil || fn.Body == nil {
				continue
			}
			decl, ok := a.functions[fn.Name.Value]
			if !ok || decl.file != unit.Path || decl.token != fn.Name.Token {
				continue
			}
			key := symbolFact("function", fn.Name.Value, decl.callable.ReturnType, unit.Path).ID
			a.resourceFunctions[key] = &resourceFunction{body: fn, path: unit.Path}
		}
	}
}

func (a *Analyzer) resourceCallee(c *parser.CallExpression) *resourceFunction {
	if a.facts == nil {
		return nil
	}
	fact := a.facts.ResolvedCalls[c]
	if fact.Kind != CallKindFunction {
		return nil
	}
	fn := a.resourceFunctions[fact.TargetID]
	if fn != nil && !fn.done {
		if fn.visiting {
			fn.unknown = true
			return fn
		}
		fn.visiting = true
		fn.result, fn.releases = a.resourceSummary(fn)
		fn.done = true
		fn.visiting = false
		if fn.unknown {
			fn.result = resourceResult{}
			fn.releases = nil
		}
	}
	return fn
}

func (a *Analyzer) resourceSummary(fn *resourceFunction) (resourceResult, []resourceRelease) {
	locals := make(map[string]resourceResult)
	for i, p := range fn.body.Parameters {
		if p == nil || p.Name == nil || p.ByReference {
			fn.unknown = true
			return resourceResult{}, nil
		}
		locals[p.Name.Value] = resourceResult{param: i + 1}
	}
	var releases []resourceRelease
	// Forwarding wrappers may call one another repeatedly. Bound the summary
	// by the number of parameters, not the number of call paths.
	add := func(effect resourceRelease) {
		for _, old := range releases {
			if old.param == effect.param && old.method == effect.method {
				return
			}
		}
		releases = append(releases, effect)
	}
	resolve := func(expr parser.Expression) resourceResult {
		if id, ok := expr.(*parser.Identifier); ok {
			return locals[id.Value]
		}
		if call, ok := expr.(*parser.CallExpression); ok {
			if callee := a.resourceCallee(call); callee != nil {
				if callee.unknown {
					fn.unknown = true
				}
				if callee.result.factory != nil {
					return callee.result
				}
				i := callee.result.param
				if i > 0 && i <= len(call.Arguments) {
					if id, ok := call.Arguments[i-1].(*parser.Identifier); ok {
						return locals[id.Value]
					}
				}
				return resourceResult{}
			}
		}
		if r := a.allocation(expr, fn.body.Name); r != nil && !r.raw {
			r.createdAt = fmt.Sprintf("%s:%d", fn.path, tokenOfExpression(expr).Line)
			return resourceResult{factory: r}
		}
		return resourceResult{}
	}
	for _, s := range fn.body.Body.Statements {
		switch n := s.(type) {
		case *parser.LetStatement:
			if n.Name == nil || strings.Contains(n.Token.Literal, "own<") {
				fn.unknown = true
				return resourceResult{}, nil
			}
			locals[n.Name.Value] = resolve(n.Value)
		case *parser.ReturnStatement:
			return resolve(n.ReturnValue), releases
		case *parser.EchoStatement:
			// Reading a parameter or its length does not transfer ownership.
			if c, ok := n.Value.(*parser.CallExpression); ok {
				if callee := a.resourceCallee(c); callee != nil {
					fn.unknown = true
				}
			}
		case *parser.ExpressionStatement, *parser.DeferStatement:
			if d, ok := s.(*parser.DeferStatement); ok {
				s = d.Body
				if block, ok := s.(*parser.BlockStatement); ok && len(block.Statements) == 1 {
					s = block.Statements[0]
				}
			}
			stmt, ok := s.(*parser.ExpressionStatement)
			if !ok {
				fn.unknown = true
				return resourceResult{}, nil
			}
			call, ok := stmt.Expression.(*parser.CallExpression)
			if !ok {
				fn.unknown = true
				return resourceResult{}, nil
			}
			if m, ok := call.Function.(*parser.MemberExpression); ok && m.Property != nil && len(call.Arguments) == 0 {
				id, ok := m.Left.(*parser.Identifier)
				if !ok {
					fn.unknown = true
					return resourceResult{}, nil
				}
				if i := locals[id.Value].param; i > 0 && (m.Property.Value == "free" || m.Property.Value == "destroy") {
					add(resourceRelease{i, m.Property.Value, fmt.Sprintf("%s:%d", fn.path, m.Property.Token.Line)})
				}
			} else if callee := a.resourceCallee(call); callee != nil {
				if callee.unknown {
					fn.unknown = true
				}
				for _, release := range callee.releases {
					if release.param > len(call.Arguments) {
						continue
					}
					if id, ok := call.Arguments[release.param-1].(*parser.Identifier); ok {
						if i := locals[id.Value].param; i > 0 {
							release.param = i
							add(release)
						}
					}
				}
			}
		default:
			fn.unknown = true
			return resourceResult{}, nil
		}
	}
	return resourceResult{}, releases
}

// Resolve identity wrappers before checking both aliases and fresh values.
func (a *Analyzer) resourceSource(e parser.Expression) parser.Expression {
	for {
		c, ok := e.(*parser.CallExpression)
		if !ok {
			return e
		}
		fn := a.resourceCallee(c)
		if fn == nil || fn.result.param == 0 || fn.result.param > len(c.Arguments) {
			return e
		}
		e = c.Arguments[fn.result.param-1]
	}
}

func (a *Analyzer) resourceValue(e parser.Expression, vars memVars) *manualResource {
	return manualOf(a.resourceSource(e), vars)
}
