package analyzer

import (
	"sort"

	"github.com/jossecurity/joss/pkg/diagnostics"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

type functionDeclaration struct {
	callable Callable
	token    parser.Token
	file     string
}

type Analyzer struct {
	resourceFunctions                   map[string]*resourceFunction
	environment                         Environment
	diagnostics                         diagnostics.Bag
	functions                           map[string]functionDeclaration
	classes                             map[string]Class
	classTokens                         map[string]functionDeclaration
	interfaces                          map[string]Interface
	interfaceTokens                     map[string]functionDeclaration
	enums                               map[string]Enum
	enumTokens                          map[string]functionDeclaration
	file                                string
	rawAllowed                          bool
	unsafeDepth                         int
	externs                             map[string]bool
	movingOwner                         parser.Expression
	memLoopDepth                        int
	memDeferred, memConditional, memTry int
	memOwners                           []*manualResource
	currentClass                        string
	inConstructor                       bool
	currentReturnType                   typesystem.Type
	currentReturnTypes                  []typesystem.Type
	currentTypeParams                   map[string]bool
	suppressUndefined                   int
	facts                               *AnalysisFacts
	loopOuter                           *scope
	complexityReported                  map[parser.Node]bool
}

func Analyze(units []SourceUnit, environment Environment) []diagnostics.Diagnostic {
	items, _, _ := analyzeWithFacts(units, environment)
	return items
}

func analyzeWithFacts(units []SourceUnit, environment Environment) ([]diagnostics.Diagnostic, *AnalysisFacts, Environment) {
	facts := NewAnalysisFacts()
	a := &Analyzer{
		environment:       environment,
		externs:           make(map[string]bool),
		functions:         make(map[string]functionDeclaration),
		classes:           make(map[string]Class),
		classTokens:       make(map[string]functionDeclaration),
		interfaces:        make(map[string]Interface),
		interfaceTokens:   make(map[string]functionDeclaration),
		enums:             make(map[string]Enum),
		enumTokens:        make(map[string]functionDeclaration),
		currentReturnType: typesystem.Type{Kind: typesystem.Unknown},
		currentTypeParams: make(map[string]bool),
		facts:             facts,
	}
	for name, class := range environment.Classes {
		a.classes[name] = class
	}
	for name, iface := range environment.Interfaces {
		a.interfaces[name] = iface
	}
	for name, enumVal := range environment.Enums {
		a.enums[name] = enumVal
	}
	a.collectDeclarations(units)
	global := a.projectScope()
	a.validateNominalContracts(units, global)
	a.analyzeSourceBodies(units, global)
	a.collectAnalysisFacts(global)
	items := a.diagnostics.Items()
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].File != items[j].File {
			return items[i].File < items[j].File
		}
		if items[i].Range.Start.Line != items[j].Range.Start.Line {
			return items[i].Range.Start.Line < items[j].Range.Start.Line
		}
		if items[i].Range.Start.Column != items[j].Range.Start.Column {
			return items[i].Range.Start.Column < items[j].Range.Start.Column
		}
		return items[i].Code < items[j].Code
	})
	return items, facts, a.environment
}

func (a *Analyzer) withSourceUnit(unit SourceUnit, analyze func()) {
	previousFile, previousRaw := a.file, a.rawAllowed
	a.file = unit.Path
	a.rawAllowed = unit.Authority.AllowsRaw(unit.Path, unit.Program)
	defer func() { a.file, a.rawAllowed = previousFile, previousRaw }()
	analyze()
}
