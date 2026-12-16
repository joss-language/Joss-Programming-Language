// Package analyzer performs project-aware semantic analysis over the Joss AST.
// It deliberately depends only on language-layer packages; runtime symbols are
// supplied through Environment so the analyzer remains reusable and testable.
package analyzer

import (
	"github.com/jossecurity/joss/internal/sourceauth"
	"github.com/jossecurity/joss/pkg/parser"
	"github.com/jossecurity/joss/pkg/typesystem"
)

type SourceUnit struct {
	Authority  sourceauth.Grant
	Path       string
	Program    *parser.Program
	SourceHash [32]byte // SHA-256 of the input that produced Program, when available.
}

type Parameter struct {
	Name        string
	Type        typesystem.Type
	HasDefault  bool
	ByReference bool
}

type Callable struct {
	Name         string
	Parameters   []Parameter
	ReturnType   typesystem.Type
	Effects      []string
	FailureModes []string
	Capabilities []string
	Async        bool
	Variadic     bool
	Visibility   string
	Owner        string
	File         string
	IsAbstract   bool
	IsStatic     bool
}

type Field struct {
	Type       typesystem.Type
	Constant   bool
	Visibility string
	Owner      string
}

type Interface struct {
	Name       string
	Extends    []string
	Methods    map[string]Callable
	Visibility string
	File       string
}

type Class struct {
	Name           string
	TypeParameters []string
	SuperClass     string
	Interfaces     []string
	Methods        map[string]Callable
	Fields         map[string]Field
	Visibility     string
	File           string
	IsAbstract     bool
}

type Enum struct {
	Name        string
	BackingType typesystem.Type
	Cases       map[string]typesystem.Type
	Visibility  string
	File        string
}

type Environment struct {
	Builtins   map[string]Callable
	Classes    map[string]Class
	Interfaces map[string]Interface
	Enums      map[string]Enum
	Globals    map[string]typesystem.Type
	Functions  map[string]Callable
	// MigrationWarnings enables diagnostics for syntax accepted only during the
	// finite transition to the next major language semantics.
	MigrationWarnings bool
	// SuppressedComplexityWarnings disables individual advisory codes.
	SuppressedComplexityWarnings []string
}

func NewEnvironment() Environment {
	return Environment{
		Builtins:   make(map[string]Callable),
		Classes:    make(map[string]Class),
		Interfaces: make(map[string]Interface),
		Enums:      make(map[string]Enum),
		Globals:    make(map[string]typesystem.Type),
		Functions:  make(map[string]Callable),
	}
}
