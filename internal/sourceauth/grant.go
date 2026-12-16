// Package sourceauth binds compile-time authority to the in-memory source unit
// issued by the host. Joss source, paths and serialized plugins carry no grants.
package sourceauth

import "github.com/jossecurity/joss/pkg/parser"

type Grant struct {
	path    string
	program *parser.Program
	raw     bool
}

// Embedded is used by the embedded module loader and trusted test fixtures.
// The program is immutable for the entire lifetime of its grant.
func Embedded(path string, program *parser.Program, raw bool) Grant {
	return Grant{path: path, program: program, raw: raw}
}

func (g Grant) Matches(path string, program *parser.Program) bool {
	return program != nil && g.program == program && g.path == path
}
func (g Grant) AllowsRaw(path string, program *parser.Program) bool {
	return g.raw && g.Matches(path, program)
}
