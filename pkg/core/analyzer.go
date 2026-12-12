package core

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"

	semanticanalyzer "github.com/jossecurity/joss/pkg/analyzer"
	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/i18n"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
	"github.com/jossecurity/joss/std"
)

// AnalysisReport exposes the canonical structured diagnostics produced by the
// semantic analyzer. Consumers must not maintain parallel string lists.
type AnalysisReport struct {
	Diagnostics []diagnostics.Diagnostic
	Prepared    *semanticanalyzer.PreparedProgram
}

func (ar *AnalysisReport) HasIssues() bool { return len(ar.Diagnostics) > 0 }
func (ar *AnalysisReport) HasErrors() bool {
	return ar.Count(diagnostics.SeverityError) > 0
}

func (ar *AnalysisReport) Count(severity diagnostics.Severity) int {
	count := 0
	for _, item := range ar.Diagnostics {
		if item.Severity == severity {
			count++
		}
	}
	return count
}

func (ar *AnalysisReport) PrintReport() {
	ar.PrintReportTo(os.Stdout)
}

func (ar *AnalysisReport) PrintReportTo(w io.Writer) {
	if !ar.HasIssues() {
		fmt.Fprintln(w, i18n.Tr("analyzeSuccess"))
		return
	}
	fmt.Fprintln(w, "\nJoss static analysis")
	fmt.Fprintln(w, "------------------------------------------------------------")
	for _, item := range ar.Diagnostics {
		printAnalysisDiagnostic(w, item)
	}
	fmt.Fprintln(w, "------------------------------------------------------------")
	fmt.Fprintf(w, "%d error(s), %d warning(s)\n", ar.Count(diagnostics.SeverityError), ar.Count(diagnostics.SeverityWarning))
}

func (ar *AnalysisReport) PrintComplexityWarnings(w io.Writer) {
	for _, item := range ar.Diagnostics {
		switch item.Code {
		case diagnostics.CodeNestedDecision, diagnostics.CodeRepeatedSearch:
			printAnalysisDiagnostic(w, item)
		}
	}
}

func printAnalysisDiagnostic(w io.Writer, item diagnostics.Diagnostic) {
	fmt.Fprintln(w, item.String())
	if item.Suggestion != "" {
		fmt.Fprintf(w, "  suggestion: %s\n", item.Suggestion)
	}
}

// AnalyzeProgram analyzes an in-memory program. Project tooling should prefer
// AnalyzeSourceUnits so diagnostics retain their source file.
func AnalyzeProgram(program *parser.Program) *AnalysisReport {
	return AnalyzeSourceUnits([]semanticanalyzer.SourceUnit{{Path: "<memory>", Program: program}})
}

// AnalyzeSourceUnits performs project-aware, cross-file semantic analysis.
func AnalyzeSourceUnits(units []semanticanalyzer.SourceUnit) *AnalysisReport {
	return analyzeSourceUnits(units, false, nil)
}

// AnalyzeSourceUnitsForMigration includes finite deprecation diagnostics used
// by `joss check` and editor tooling while normal execution remains compatible.
func AnalyzeSourceUnitsForMigration(units []semanticanalyzer.SourceUnit) *AnalysisReport {
	return analyzeSourceUnits(units, true, nil)
}

// AnalyzeSourceUnits uses the bindings already loaded in this runtime.
func (r *Runtime) AnalyzeSourceUnits(units []semanticanalyzer.SourceUnit) *AnalysisReport {
	return analyzeSourceUnits(units, false, r)
}

// AnalyzeSourceUnitsForTarget selects standard library adapters for a native build.
func AnalyzeSourceUnitsForTarget(units []semanticanalyzer.SourceUnit, osName, arch string) *AnalysisReport {
	return analyzeTargetSourceUnits(units, false, nil, osName, arch)
}

func analyzeSourceUnits(units []semanticanalyzer.SourceUnit, migrationWarnings bool, rt *Runtime) *AnalysisReport {
	return analyzeTargetSourceUnits(units, migrationWarnings, rt, runtime.GOOS, runtime.GOARCH)
}

func analyzeTargetSourceUnits(units []semanticanalyzer.SourceUnit, migrationWarnings bool, rt *Runtime, osName, arch string) *AnalysisReport {
	existingStdRel := make(map[string]bool)
	for _, u := range units {
		clean := strings.ReplaceAll(u.Path, "\\", "/")
		if strings.HasPrefix(clean, "<std/") && strings.HasSuffix(clean, ">") {
			existingStdRel[strings.TrimSuffix(strings.TrimPrefix(clean, "<std/"), ">")] = true
		} else if strings.HasPrefix(clean, "std/") {
			existingStdRel[strings.TrimPrefix(clean, "std/")] = true
		} else if idx := strings.Index(clean, "/std/"); idx >= 0 {
			existingStdRel[clean[idx+len("/std/"):]] = true
		}
	}
	stdUnits := std.GetStdlibUnitsForTarget(osName, arch)
	allUnits := make([]semanticanalyzer.SourceUnit, 0, len(units)+len(stdUnits))
	allUnits = append(allUnits, units...)
	for _, su := range stdUnits {
		rel := strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(su.Path, "\\", "/"), "<std/"), ">")
		if existingStdRel[rel] {
			continue
		}
		allUnits = append(allUnits, su)
	}

	if rt == nil {
		rt = NewRuntime()
		defer rt.Free()
	}
	environment := analysisEnvironmentFromRuntime(rt)
	environment.MigrationWarnings = migrationWarnings
	prepared := semanticanalyzer.PrepareProgram(allUnits, environment)
	return &AnalysisReport{Diagnostics: append([]diagnostics.Diagnostic(nil), prepared.Diagnostics...), Prepared: prepared}
}

func AnalysisReportFromDiagnostics(items []diagnostics.Diagnostic) *AnalysisReport {
	return &AnalysisReport{Diagnostics: append([]diagnostics.Diagnostic(nil), items...)}
}

// BuildAnalysisEnvironment adapts the runtime's actual registries. It avoids a
// second hand-maintained class/function table: core natives and loaded plugin
// symbol indexes are the source of truth for the analyzer as well as execution.
func BuildAnalysisEnvironment() semanticanalyzer.Environment {
	return buildAnalysisEnvironment()
}

func buildAnalysisEnvironment() semanticanalyzer.Environment {
	rt := NewRuntime()
	defer rt.Free()
	return analysisEnvironmentFromRuntime(rt)
}

func analysisEnvironmentFromRuntime(runtime *Runtime) semanticanalyzer.Environment {
	environment := semanticanalyzer.NewEnvironment()
	if value := os.Getenv("JOSS_SUPPRESS_COMPLEXITY"); value != "" {
		for _, code := range strings.Split(value, ",") {
			environment.SuppressedComplexityWarnings = append(environment.SuppressedComplexityWarnings, strings.TrimSpace(code))
		}
	}
	for _, definition := range builtinDefinitions {
		callable := semanticanalyzer.Callable{
			Name: definition.name, ReturnType: definition.returnType, Variadic: true,
		}
		if definition.name == "len" || definition.name == "count" {
			callable.Variadic = false
			callable.Parameters = []semanticanalyzer.Parameter{{Name: "collection", Type: typesystem.Type{Kind: typesystem.Mixed}}}
		}
		environment.Builtins[definition.name] = callable
	}

	classNames := make([]string, 0, len(runtime.Classes))
	for name := range runtime.Classes {
		classNames = append(classNames, name)
	}
	sort.Strings(classNames)
	for _, name := range classNames {
		classNode := runtime.Classes[name]
		class := semanticanalyzer.Class{Name: name, Methods: make(map[string]semanticanalyzer.Callable), Fields: make(map[string]semanticanalyzer.Field)}
		if classNode != nil && classNode.SuperClass != nil {
			class.SuperClass = classNode.SuperClass.Value
		}
		if classNode != nil && classNode.Body != nil {
			for _, statement := range classNode.Body.Statements {
				if statement == nil {
					continue
				}
				switch method := statement.(type) {
				case *parser.MethodStatement:
					if method != nil && method.Name != nil {
						class.Methods[method.Name.Value] = analysisCallable(method.Name.Value, method.Parameters, method.ReturnType, method.Body == nil)
					}
				case *parser.InitStatement:
					if method != nil && method.Name != nil {
						class.Methods[method.Name.Value] = analysisCallable(method.Name.Value, method.Parameters, parser.Token{Literal: "void"}, method.Body == nil)
					}
				case *parser.LetStatement:
					if method != nil && method.Name != nil {
						class.Fields[method.Name.Value] = semanticanalyzer.Field{Type: typesystem.Parse(method.Token.Literal), Constant: method.IsConst}
					}
				}
			}
		}
		if classNode != nil {
			for _, iface := range classNode.Interfaces {
				if iface != nil {
					class.Interfaces = append(class.Interfaces, iface.Value)
				}
			}
		}
		environment.Classes[name] = class
	}
	// Native runtime implementations expose semantic contracts through
	// NativeMethodDefinition. Legacy definitions deliberately remain variadic
	// until their arity is migrated and verified.
	for className, definitions := range GetNativeMethodDefinitions() {
		class := environment.Classes[className]
		if class.Methods == nil {
			class = semanticanalyzer.Class{Name: className, Methods: make(map[string]semanticanalyzer.Callable), Fields: make(map[string]semanticanalyzer.Field)}
		}
		for _, definition := range definitions {
			parameters := make([]semanticanalyzer.Parameter, 0, len(definition.Parameters))
			for _, parameter := range definition.Parameters {
				parameters = append(parameters, semanticanalyzer.Parameter{Name: parameter.Name, Type: parameter.Type, HasDefault: parameter.HasDefault, ByReference: parameter.ByReference})
			}
			class.Methods[definition.Name] = semanticanalyzer.Callable{Name: definition.Name, Parameters: parameters, ReturnType: definition.ReturnType, Effects: append([]string(nil), definition.Effects...), FailureModes: append([]string(nil), definition.FailureModes...), Capabilities: append([]string(nil), definition.Capabilities...), Async: definition.Async, Variadic: definition.Variadic || !definition.ArityKnown, Owner: className}
		}
		environment.Classes[className] = class
	}

	ifaceNames := make([]string, 0, len(runtime.Interfaces))
	for name := range runtime.Interfaces {
		ifaceNames = append(ifaceNames, name)
	}
	sort.Strings(ifaceNames)
	for _, name := range ifaceNames {
		ifaceNode := runtime.Interfaces[name]
		if ifaceNode == nil {
			continue
		}
		iface := semanticanalyzer.Interface{
			Name:       name,
			Methods:    make(map[string]semanticanalyzer.Callable),
			Extends:    make([]string, 0, len(ifaceNode.Extends)),
			Visibility: ifaceNode.Visibility,
		}
		for _, ext := range ifaceNode.Extends {
			if ext != nil {
				iface.Extends = append(iface.Extends, ext.Value)
			}
		}
		for _, method := range ifaceNode.Methods {
			if method != nil && method.Name != nil {
				iface.Methods[method.Name.Value] = analysisCallable(method.Name.Value, method.Parameters, method.ReturnType, false)
			}
		}
		environment.Interfaces[name] = iface
	}

	// Plugin symbol indexes carry signatures even for non-AST plugin formats.
	if runtime.PluginRegistry != nil {
		for _, plugin := range runtime.PluginRegistry.List() {
			for _, symbolClass := range plugin.Symbols.Classes {
				class := environment.Classes[symbolClass.Name]
				if class.Name == "" {
					class = semanticanalyzer.Class{Name: symbolClass.Name, Methods: make(map[string]semanticanalyzer.Callable), Fields: make(map[string]semanticanalyzer.Field)}
				}
				if class.Methods == nil {
					class.Methods = make(map[string]semanticanalyzer.Callable)
				}
				class.SuperClass = symbolClass.SuperClass
				for _, method := range symbolClass.Methods {
					parameters := make([]semanticanalyzer.Parameter, 0, len(method.Parameters))
					for _, parameter := range method.Parameters {
						parameterType := typesystem.Type{Kind: typesystem.Mixed}
						if parameter.Type != "" {
							parameterType = typesystem.Parse(parameter.Type)
						}
						parameters = append(parameters, semanticanalyzer.Parameter{Name: parameter.Name, Type: parameterType})
					}
					returnType := typesystem.Type{Kind: typesystem.Unknown}
					if method.ReturnType != "" {
						returnType = typesystem.Parse(method.ReturnType)
					}
					class.Methods[method.Name] = semanticanalyzer.Callable{Name: method.Name, Parameters: parameters, ReturnType: returnType}
				}
				environment.Classes[class.Name] = class
			}
			for _, function := range plugin.Symbols.Functions {
				returnType := typesystem.Type{Kind: typesystem.Unknown}
				if function.ReturnType != "" {
					returnType = typesystem.Parse(function.ReturnType)
				}
				environment.Builtins[function.Name] = semanticanalyzer.Callable{Name: function.Name, ReturnType: returnType, Variadic: true}
			}
		}
	}
	for name := range runtime.Variables {
		environment.Globals[name] = typesystem.Type{Kind: typesystem.Unknown}
	}
	return environment
}

func analysisCallable(name string, parameters []*parser.Parameter, returnToken parser.Token, signatureUnknown bool) semanticanalyzer.Callable {
	returnType := typesystem.Type{Kind: typesystem.Unknown}
	if returnToken.Literal != "" {
		returnType = typesystem.Parse(returnToken.Literal)
	}
	result := semanticanalyzer.Callable{Name: name, ReturnType: returnType, Variadic: signatureUnknown}
	for _, parameter := range parameters {
		if parameter == nil || parameter.Name == nil {
			continue
		}
		parameterType := typesystem.Type{Kind: typesystem.Mixed}
		if parameter.Type.Literal != "" && parameter.Type.Type != parser.VAR {
			parameterType = typesystem.Parse(parameter.Type.Literal)
		}
		result.Parameters = append(result.Parameters, semanticanalyzer.Parameter{Name: parameter.Name.Value, Type: parameterType, HasDefault: parameter.DefaultValue != nil, ByReference: parameter.ByReference})
	}
	return result
}
