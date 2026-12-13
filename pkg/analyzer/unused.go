package analyzer

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

// UnusedDeclarations reports project code unreachable from this executable.
// Its graph must never drive pruning: a dynamic caller may exist outside the AST.
func UnusedDeclarations(prepared *PreparedProgram, opts ReachabilityOptions) []diagnostics.Diagnostic {
	if prepared == nil || prepared.HasErrors() || opts.Entrypoint == "" {
		return nil
	}
	graph := buildReachabilityGraph(prepared, opts, true)
	var warnings []diagnostics.Diagnostic
	for _, unit := range prepared.Units {
		path := canonicalSourcePath(unit.Path)
		if unit.Program == nil || strings.HasPrefix(path, "<") || !parser.IsJossSourceFile(path) || parser.IsTestSourceFile(path) ||
			strings.HasPrefix(path, "std/") || strings.HasPrefix(path, "stdlib/") || strings.HasPrefix(path, "app/database/migrations/") {
			continue
		}
		warn := func(kind, qualified string, id *parser.Identifier) {
			start := diagnostics.Position{Line: id.Token.Line, Column: id.Token.Column}
			end := start
			end.Column += utf8.RuneCountInString(id.Value)
			warnings = append(warnings, diagnostics.Diagnostic{
				Code: diagnostics.CodeUnusedDeclaration, Severity: diagnostics.SeverityWarning,
				File: unit.Path, Range: diagnostics.Range{Start: start, End: end},
				Message:     fmt.Sprintf("%s '%s' sin uso detectable desde %s.", kind, qualified, opts.Entrypoint),
				Explanation: "El análisis estático no encontró una referencia alcanzable desde este punto de entrada.",
				Suggestion:  "Comprueba las llamadas dinámicas y otros puntos de entrada antes de borrar la declaracián.",
			})
		}
		for _, stmt := range unit.Program.Statements {
			switch decl := stmt.(type) {
			case *parser.MethodStatement:
				if decl.Name != nil && decl.Body != nil && !graph.IsFunctionReachable(decl.Name.Value) && !graph.LiveSymbols[decl.Name.Value] {
					warn("FunciÃ³n", decl.Name.Value, decl.Name)
				}
			case *parser.ClassStatement:
				if decl.Name == nil || decl.IsRecord || decl.IsStruct {
					continue
				}
				name := decl.Name.Value
				if !graph.IsClassReachable(name) && !graph.LiveSymbols[name] {
					warn("Clase", name, decl.Name)
					continue
				}
				if decl.Body == nil {
					continue
				}
				for _, member := range decl.Body.Statements {
					method, ok := member.(*parser.MethodStatement)
					if !ok || method.Visibility != "private" || method.Body == nil || method.Name == nil {
						continue
					}
					m := method.Name.Value
					if !graph.IsMethodReachable(name, m) && !graph.LiveSymbols[name+"::"+m] {
						warn("MÃ©todo privado", name+"::"+m, method.Name)
					}
				}
			}
		}
	}
	return warnings
}

// Consider callable values, type-only uses and expressions that don't normally
// require retaining executable code. Exact string names may be callbacks.
func (ctx *reachabilityContext) scanUsageReferences(node parser.Node) {
	switch n := node.(type) {
	case *parser.Identifier:
		ctx.markUsageName(n.Value)
	case *parser.StringLiteral:
		ctx.markUsageName(n.Value)
	case *parser.MethodStatement:
		ctx.scanSignature(n.Parameters, n.ReturnType)
	case *parser.InitStatement:
		ctx.scanSignature(n.Parameters, parser.Token{})
	case *parser.FunctionLiteral:
		ctx.scanSignature(n.Parameters, n.ReturnType)
	case *parser.MultiLetStatement:
		ctx.scanUsageType(typesystem.Parse(n.TypeToken.Literal))
	case *parser.LetStatement:
		ctx.scanUsageType(typesystem.Parse(n.Token.Literal))
	case *parser.IsExpression:
		ctx.scanUsageType(typesystem.Parse(n.TargetType.Literal))
		ctx.scanNode(n.Left)
	case *parser.MemberExpression:
		if n.Property != nil && n.Token.Literal == "->" {
			ctx.seenMethodCalls[n.Property.Value] = true
		}
		if id, ok := n.Left.(*parser.Identifier); ok && n.Token.Literal == "::" && n.Property != nil {
			ctx.markMethodLive(id.Value, n.Property.Value)
		}
	case *parser.UnsafeBlockStatement:
		if n.Body != nil {
			ctx.scanNode(n.Body)
		}
	case *parser.SpreadExpression:
		ctx.scanNode(n.Expression)
	case *parser.YieldExpression:
		ctx.scanNode(n.Key)
		ctx.scanNode(n.Value)
	case *parser.IssetExpression:
		for _, arg := range n.Arguments {
			ctx.scanNode(arg)
		}
	case *parser.EmptyExpression:
		ctx.scanNode(n.Argument)
	case *parser.MoveExpression:
		ctx.scanNode(n.Target)
	case *parser.AddrOfExpression:
		ctx.scanNode(n.Target)
	case *parser.ReferenceExpression:
		ctx.scanNode(n.Target)
	case *parser.DerefExpression:
		ctx.scanNode(n.Target)
	}
}

func (ctx *reachabilityContext) markUsageName(name string) {
	if ctx.funcDeclMap[name] != nil {
		ctx.markFunctionLive(name)
	}
	if ctx.classDeclMap[name] != nil {
		ctx.markClassLive(name)
	}
}

func (ctx *reachabilityContext) scanSignature(params []*parser.Parameter, result parser.Token) {
	ctx.scanUsageType(typesystem.Parse(result.Literal))
	for _, p := range params {
		ctx.scanUsageType(typesystem.Parse(p.Type.Literal))
		ctx.scanNode(p.DefaultValue)
	}
}

func (ctx *reachabilityContext) scanUsageType(t typesystem.Type) {
	for _, member := range t.Members() {
		if member.Kind == typesystem.Class && ctx.classDeclMap[member.Name] != nil {
			ctx.markClassLive(member.Name)
		}
		if member.Key != nil {
			ctx.scanUsageType(*member.Key)
		}
		if member.Element != nil {
			ctx.scanUsageType(*member.Element)
		}
	}
}
